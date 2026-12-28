package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/syncxml"
)

var (
	ErrSyncLimitExceeded = errors.New("sync exhausted")
	ErrInvalidSyncNumber = errors.New("invalid sync_number")
)

const maxSyncLogsPerUser = 200

type ClientState struct {
	ClientID    int64
	SyncNumber  int64
	Remain      int64
	AccountType string
}

type clientRow struct {
	ClientState
	SyncDay   string
	SyncCount int64
}

type ClientInfo struct {
	ClientID   int64
	SyncNumber int64
	SyncDay    string
	SyncCount  int64
	LastSyncAt string
}

type SyncLog struct {
	ClientName    string
	ClientVersion string
	OS            string
	SyncNumber    int64
	CreatedAt     string
}

// ReplaceSnapshot はクライアントの同期リクエストを保存済みスナップショットへ
// マージし、マージ後の保存済みスナップショット全体を返す。
//
// フォークの意味論 (上流 MonaSync から変更): 上流はリクエストを
// 完全なスナップショットとして扱い、そこに含まれない保存済みスレをすべて
// 削除していた。しかし ChMate は差分スタイルのクライアントであり、
// 変更なし同期では空のお気に入りグループを送ってくる。そのため
// "absent from the request" を "deleted" とみなしてはならない。
// よってこのフォークはマージのみを行う:
//
//   - リクエストに含まれるスレはアップサートされる (read/now/count は
//     最大値でマージ)。その URL の墓石はアップサートをブロックしない:
//     バックアップから復元されたクライアントは、管理者の削除が墓石に
//     したスレを正当に再送信するため、それらを拒否するとその
//     クライアントのデータを消してしまう。DeleteThread は帳簿付けの
//     ために今も墓石を記録するが、削除をクライアントへ伝播することはない。
//   - リクエストに含まれないスレはそのまま保持され、返されるレコードに
//     含まれる (クライアントの sync_number の後に変更されていれば
//     state "a"、そうでなければ "n")。
//
// トレードオフ: あるデバイスで消されたお気に入りは他では消えず、
// 戻ってくることもある。保存データの安全を削除伝播より優先している。
//
// 削除同期 (Phase 4) は厳しいガードの下でのみこれを緩和する: 管理者
// 設定 deletion_sync_enabled が ON であること (デフォルトは OFF)、
// リクエストの sync_number が非ゼロであること、リクエストがお気に入り
// スレを最低 1 つ含んでいること。そのとき — そのときに限り —
// リクエストに含まれない保存済みスレは、保持される代わりにゴミ箱へ移される
// (deleted_threads に復元のためのデータを保持する)。設定が
// OFF であれば上記のコードパスは変わらない。
//
// ガードが成立していても例外が 1 つ適用される: ServerAdded フラグが
// 立ったスレ (サーバー自身がお気に入りに入れたもの — 板ページからの
// 追加またはゴミ箱からの復元 — で、まだどのクライアントも送り返していない
// スレ) は決して削除解釈されない。クライアントはそのスレが
// 存在すること自体まだ知らないため、欠けていることに削除の
// 意図はなく、削除解釈するとクライアントが受け取る前に
// ゴミ箱行きにしてしまう。フラグはそのスレがタイトル付きでリクエストに
// 初めて現れたときに消え、それ以降は他のどのスレとも同じように
// 解釈される。
func (s *Store) ReplaceSnapshot(ctx context.Context, username string, req syncxml.Request, dailyLimit int64) ([]ThreadRecord, ClientState, error) {
	if req.SyncNumber < 0 || req.SyncNumber == math.MaxInt64 {
		return nil, ClientState{}, ErrInvalidSyncNumber
	}
	// dirByID はリクエストだけから作る純粋な計算なので、tx の外で作成する。
	dirByID := make(map[string]string, len(req.Entities.Threads))
	collectDirIDs(req.ThreadGroup.Dirs, "", dirByID)

	type snapshotOut struct {
		records []ThreadRecord
		state   ClientState
	}
	out, err := withWriteTxResult(s, ctx, func(tx *sql.Tx) (snapshotOut, error) {
		records, state, txErr := s.replaceSnapshotTx(ctx, tx, username, req, dailyLimit, dirByID)
		return snapshotOut{records: records, state: state}, txErr
	})
	if err != nil {
		return nil, ClientState{}, err
	}
	return out.records, out.state, nil
}

func collectDirIDs(dirs []syncxml.RequestDir, parent string, dirByID map[string]string) {
	for _, dir := range dirs {
		effective := parent
		if strings.TrimSpace(dir.Name) != "" {
			effective = normalizeDirName(dir.Name)
		} else if effective == "" {
			effective = normalizeDirName("")
		}
		for _, id := range splitIDs(dir.IDList) {
			dirByID[id] = effective
		}
		for _, th := range dir.THs {
			if id := strings.TrimSpace(th.ID); id != "" {
				dirByID[id] = effective
			}
		}
		for _, th := range dir.Threads {
			if id := strings.TrimSpace(th.ID); id != "" {
				dirByID[id] = effective
			}
		}
		if len(dir.Dirs) > 0 {
			collectDirIDs(dir.Dirs, effective, dirByID)
		}
	}
}

func (s *Store) replaceSnapshotTx(ctx context.Context, tx *sql.Tx, username string, req syncxml.Request, dailyLimit int64, dirByID map[string]string) ([]ThreadRecord, ClientState, error) {
	if req.SyncNumber < 0 || req.SyncNumber == math.MaxInt64 {
		return nil, ClientState{}, ErrInvalidSyncNumber
	}

	clientState, err := loadOrCreateClient(ctx, tx, username, req.ClientID, req.SyncNumber, req.ClientName, req.ClientVer, req.OS, dailyLimit, nowFunc())
	if err != nil {
		return nil, ClientState{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sync_logs (username, client_name, client_version, os, sync_number, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, username, req.ClientName, req.ClientVer, req.OS, clientState.SyncNumber, nowFunc().UTC().Format(time.RFC3339Nano)); err != nil {
		return nil, ClientState{}, fmt.Errorf("insert sync log: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM sync_logs
		WHERE username = ?
		  AND id NOT IN (
			SELECT id FROM sync_logs
			WHERE username = ?
			ORDER BY created_at DESC, id DESC
			LIMIT ?
		  )
	`, username, username, maxSyncLogsPerUser); err != nil {
		return nil, ClientState{}, fmt.Errorf("prune sync logs: %w", err)
	}

	existing, err := loadExistingThreads(ctx, tx, username)
	if err != nil {
		return nil, ClientState{}, err
	}
	deleted, err := loadDeletedThreads(ctx, tx, username)
	if err != nil {
		return nil, ClientState{}, err
	}

	requestSyncNumber := req.SyncNumber
	currentSyncNumber := clientState.SyncNumber
	now := nowFunc().UTC().Format(time.RFC3339Nano)

	recordsByURL := make(map[string]ThreadRecord, len(existing)+len(req.Entities.Threads))
	deletedByURL := make(map[string]DeletedThreadRecord, len(deleted))
	for url, record := range deleted {
		deletedByURL[url] = record
	}
	seen := make(map[string]struct{}, len(req.Entities.Threads))
	for _, thread := range req.Entities.Threads {
		if strings.TrimSpace(thread.URL) == "" {
			continue
		}
		url := strings.TrimSpace(thread.URL)

		record := ThreadRecord{
			URL:   url,
			Title: strings.TrimSpace(thread.Title),
			Dir:   strings.TrimSpace(dirByID[thread.ID]),
			Read:  thread.Read,
			Now:   thread.Now,
			Count: thread.Count,
			RT:    thread.RT,
			PT:    thread.PT,
			State: "n",
			Sync:  currentSyncNumber,
		}

		if prevInReq, dupInReq := recordsByURL[record.URL]; dupInReq {
			// 同一リクエスト内に同じ URL が重複している場合は、先のエントリの進捗と
			// サーバー由来の属性を落とさないようマージする。
			record = mergeThreadRecord(prevInReq, record)
			record.Dir = normalizeDirName(record.Dir)
			record.Folder = prevInReq.Folder
			record.Archived = prevInReq.Archived
			record.UpdatedAt = prevInReq.UpdatedAt
			record.Sync = prevInReq.Sync
			record.State = prevInReq.State
			if prevExisting, ok := existing[record.URL]; ok {
				if threadPayloadChanged(prevExisting, record) {
					record.Sync = currentSyncNumber
				}
				if threadProgressChanged(prevExisting, record) {
					record.UpdatedAt = now
				}
			}
		} else if prev, ok := existing[record.URL]; ok {
			clientRecord := normalizeComparableRecord(record)
			record = mergeThreadRecord(prev, record)
			record.Dir = normalizeDirName(record.Dir)
			record.UpdatedAt = prev.UpdatedAt
			// folder はクライアントが送ってこない WebUI 専用の値である。
			// merge は current (folder は空) を土台にするため、
			// ここで既存の値を引き継がないと、同期の全消し＋
			// 入れ直しでフォルダが消えてしまう。
			record.Folder = prev.Folder
			// archived も同じく WebUI 専用の値である。クライアントは
			// 送ってこないため、ここで引き継がないと同期のたびに
			// 消えてしまう。
			record.Archived = prev.Archived
			serverChanged := prev.Sync > requestSyncNumber
			if serverChanged {
				// サーバー側にクライアント未見の変更があるときは、WebUI 等で
				// 変えた星 (Dir) をクライアントの古い値で上書きさせない。
				// サーバー値を正として後ろの recordChanged / State="u" 判定へ渡し、
				// 応答の新しい Dir グループで端末へ押し戻す。
				record.Dir = normalizeDirName(prev.Dir)
			}
			recordChanged := threadPayloadChanged(prev, record)
			progressChanged := threadProgressChanged(prev, record)
			if recordChanged {
				record.Sync = currentSyncNumber
			} else {
				record.Sync = prev.Sync
			}
			if progressChanged {
				record.UpdatedAt = now
			}
			if serverChanged && threadPayloadChanged(record, clientRecord) {
				record.State = "u"
			}
		} else {
			// 新しいスレか、墓石がまだファイルに残っているスレ。
			record.Dir = normalizeDirName(record.Dir)
			record.UpdatedAt = now
		}

		if record.Title == "" {
			continue
		}
		// 受理したスレについてのみ墓石を消す (空タイトルで弾かれた
		// エントリが墓石を消してしまわないようにするため)。
		delete(deletedByURL, record.URL)

		// クライアントがこのスレをタイトル付きで送ってきたので、クライアントは
		// これを保持している。サーバー追加の保護は役目を終えて
		// 消える。タイトルなしの送信は採用の証拠ではない —
		// 上のマージは空のタイトルを保存済みレコードから埋めるため、
		// 判定に使うのは生のリクエストタイトルである — その場合は
		// 保護が残る。(クライアントが初めて送るスレについては
		// フラグはそもそも立っていないため、これは no-op。)
		if strings.TrimSpace(thread.Title) != "" {
			record.ServerAdded = false
		} else if prevInReq, dupInReq := recordsByURL[record.URL]; dupInReq {
			record.ServerAdded = prevInReq.ServerAdded
		} else if prev, ok := existing[record.URL]; ok {
			record.ServerAdded = prev.ServerAdded
		}

		recordsByURL[record.URL] = record
		seen[record.URL] = struct{}{}
	}

	deletionEnabled, err := loadDeletionSyncEnabled(ctx, tx, username)
	if err != nil {
		return nil, ClientState{}, err
	}
	// 削除解釈はオプトイン (設定 deletion_sync_enabled、
	// デフォルトは OFF) かつガード付きである。ChMate は差分を送るため、
	// 欠けていることが "deleted on this device" を意味するのはリクエストが
	// 本物のスナップショットのときだけ — sync_number > 0 かつ
	// 実際に受理されたお気に入りスレが最低 1 件あること。さらに複数端末運用で
	// 古い sync_number の端末が他端末で後から追加・更新されたスレを誤削除
	// しないよう、record.Sync <= requestSyncNumber のスレだけを削除解釈する。
	interpretDeletions := deletionEnabled && requestSyncNumber > 0 && len(seen) >= 1

	for url, record := range existing {
		if _, ok := seen[url]; ok {
			continue
		}
		if interpretDeletions && !record.ServerAdded && record.Sync <= requestSyncNumber {
			deletedByURL[url] = DeletedThreadRecord{
				URL:       record.URL,
				Sync:      currentSyncNumber,
				Title:     record.Title,
				Dir:       record.Dir,
				Folder:    record.Folder,
				Archived:  record.Archived,
				Read:      record.Read,
				Now:       record.Now,
				Count:     record.Count,
				UpdatedAt: now,
			}
			continue
		}
		if record.Sync > requestSyncNumber {
			record.State = "a"
		} else {
			record.State = "n"
		}
		recordsByURL[url] = record
	}

	// ChMate は返されたエンティティからお気に入りリストを再構築して同期
	// 応答を適用する。"n" と印されたエンティティは title/read/now/
	// count のペイロードを運ばないため (buildResponse を参照)、
	// 再構築スタイルのクライアントはそれを再構築できずに落としてしまう —
	// このサーバー相手の完全な往復で、全スレが保存・返却されていたのに
	// ChMate のお気に入りが消し飛んだ (2026-12-03 に実験で確認済み)。
	// ペイロードなしのエンティティは決して返してはならない: 全レコードを
	// "a" として報告する (マージが既にそう決めている場合は "u")。
	// そうすればペイロードは常に含まれる。
	for url, record := range recordsByURL {
		if record.State == "n" {
			record.State = "a"
			recordsByURL[url] = record
		}
	}

	records := make([]ThreadRecord, 0, len(recordsByURL))
	for _, record := range recordsByURL {
		records = append(records, record)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM threads WHERE username = ?`, username); err != nil {
		return nil, ClientState{}, fmt.Errorf("clear snapshot: %w", err)
	}

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO threads (username, url, title, dir_name, folder, archived, read_value, now_value, count_value, rt_value, pt_value, modified_sync, updated_at, server_added)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return nil, ClientState{}, fmt.Errorf("prepare insert thread: %w", err)
	}
	defer stmt.Close()

	for _, record := range records {
		recordUpdatedAt := record.UpdatedAt
		if recordUpdatedAt == "" {
			recordUpdatedAt = now
		}
		if _, err := stmt.ExecContext(ctx, username, record.URL, record.Title, record.Dir, record.Folder, boolToInt64(record.Archived), record.Read, record.Now, record.Count, record.RT, record.PT, record.Sync, recordUpdatedAt, boolToInt64(record.ServerAdded)); err != nil {
			return nil, ClientState{}, fmt.Errorf("insert thread: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM deleted_threads WHERE username = ?`, username); err != nil {
		return nil, ClientState{}, fmt.Errorf("clear deleted threads: %w", err)
	}

	deletedStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO deleted_threads (username, url, deleted_sync, updated_at, title, dir_name, folder, archived, read_value, now_value, count_value)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return nil, ClientState{}, fmt.Errorf("prepare insert deleted thread: %w", err)
	}
	defer deletedStmt.Close()

	for _, record := range deletedByURL {
		recUpdatedAt := record.UpdatedAt
		if recUpdatedAt == "" {
			recUpdatedAt = now
		}
		if _, err := deletedStmt.ExecContext(ctx, username, record.URL, record.Sync, recUpdatedAt, record.Title, record.Dir, record.Folder, boolToInt64(record.Archived), record.Read, record.Now, record.Count); err != nil {
			return nil, ClientState{}, fmt.Errorf("insert deleted thread: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, ClientState{}, fmt.Errorf("commit tx: %w", err)
	}

	sort.Slice(records, func(i int, j int) bool {
		if records[i].Dir == records[j].Dir {
			return records[i].URL < records[j].URL
		}
		return records[i].Dir < records[j].Dir
	})

	return records, clientState, nil
}

func loadOrCreateClient(ctx context.Context, tx *sql.Tx, username string, requestedClientID int64, requestedSyncNumber int64, clientName, clientVer, osStr string, dailyLimit int64, now time.Time) (ClientState, error) {
	var current clientRow
	row := tx.QueryRowContext(ctx, `
		SELECT client_id, sync_number, sync_day, sync_count
		FROM clients
		WHERE username = ?
	`, username)
	switch err := row.Scan(&current.ClientID, &current.SyncNumber, &current.SyncDay, &current.SyncCount); err {
	case nil:
	case sql.ErrNoRows:
		current.ClientID = requestedClientID
		if current.ClientID <= 0 {
			if clientName != "" || clientVer != "" || osStr != "" {
				current.ClientID = deriveClientID(username, clientName, clientVer, osStr)
			} else {
				generatedID, genErr := randomPositiveInt64()
				if genErr != nil {
					return ClientState{}, fmt.Errorf("generate client_id: %w", genErr)
				}
				current.ClientID = generatedID
			}
		}
	default:
		return ClientState{}, fmt.Errorf("load client: %w", err)
	}

	if requestedClientID > 0 {
		current.ClientID = requestedClientID
	}
	current.AccountType = "無料アカウント"

	today := now.In(time.Local).Format(time.DateOnly)
	if current.SyncDay != today {
		current.SyncDay = today
		current.SyncCount = 0
	}
	if dailyLimit >= 0 {
		if current.SyncCount >= dailyLimit {
			current.Remain = 0
			return ClientState{ClientID: current.ClientID, SyncNumber: current.SyncNumber, Remain: current.Remain}, ErrSyncLimitExceeded
		}
		current.SyncCount++
		current.Remain = dailyLimit - current.SyncCount
	} else {
		current.Remain = -1
	}

	if requestedSyncNumber < 0 || requestedSyncNumber == math.MaxInt64 {
		return ClientState{}, ErrInvalidSyncNumber
	}
	baseSync := maxInt64(current.SyncNumber, requestedSyncNumber)
	if baseSync == math.MaxInt64 {
		return ClientState{}, ErrInvalidSyncNumber
	}
	current.SyncNumber = baseSync + 1

	_, err := tx.ExecContext(ctx, `
		INSERT INTO clients (username, client_id, sync_number, sync_day, sync_count, last_sync_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(username) DO UPDATE SET
			client_id = excluded.client_id,
			sync_number = excluded.sync_number,
			sync_day = excluded.sync_day,
			sync_count = excluded.sync_count,
			last_sync_at = excluded.last_sync_at
	`, username, current.ClientID, current.SyncNumber, current.SyncDay, current.SyncCount, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return ClientState{}, fmt.Errorf("upsert client: %w", err)
	}

	return current.ClientState, nil
}

func (s *Store) GetClientInfo(ctx context.Context, username string) (ClientInfo, error) {
	var info ClientInfo
	err := retryOnLockedErr(ctx, func() error {
		return s.db.QueryRowContext(ctx, `
			SELECT client_id, sync_number, sync_day, sync_count, last_sync_at
			FROM clients
			WHERE username = ?
		`, username).Scan(&info.ClientID, &info.SyncNumber, &info.SyncDay, &info.SyncCount, &info.LastSyncAt)
	})
	if err != nil {
		if err == sql.ErrNoRows {
			return info, nil
		}
		return info, fmt.Errorf("query client info: %w", err)
	}
	return info, nil
}

func (s *Store) GetRecentSyncLogs(ctx context.Context, username string, limit int) ([]SyncLog, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT client_name, client_version, os, sync_number, created_at
			FROM sync_logs
			WHERE username = ?
			ORDER BY created_at DESC
			LIMIT ?
		`, username, limit)
	})
	if err != nil {
		return nil, fmt.Errorf("query sync logs: %w", err)
	}
	defer rows.Close()

	var logs []SyncLog
	for rows.Next() {
		var log SyncLog
		if err := rows.Scan(&log.ClientName, &log.ClientVersion, &log.OS, &log.SyncNumber, &log.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan sync log: %w", err)
		}
		logs = append(logs, log)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sync logs: %w", err)
	}
	return logs, nil
}

// SaveExtraGroups はクライアントのお気に入りではない thread_groups の
// 生 XML を保存する (例: ChMate の category="label" グループ)。
func (s *Store) SaveExtraGroups(ctx context.Context, username, xmlText string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	err := retryOnLockedErr(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO account_extra_groups (username, xml) VALUES (?, ?)
			ON CONFLICT(username) DO UPDATE SET xml = excluded.xml
		`, username, xmlText)
		return err
	})
	if err != nil {
		return fmt.Errorf("save extra groups: %w", err)
	}
	return nil
}

// LoadExtraGroups はユーザー向けに保存されたお気に入りではない
// thread_groups XML を返す。一度も受け取っていない場合は "" を返す。
func (s *Store) LoadExtraGroups(ctx context.Context, username string) (string, error) {
	var xmlText string
	err := retryOnLockedErr(ctx, func() error {
		return s.db.QueryRowContext(ctx, `
			SELECT xml FROM account_extra_groups WHERE username = ?
		`, username).Scan(&xmlText)
	})
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("load extra groups: %w", err)
	}
	return xmlText, nil
}

func splitIDs(raw string) []string {
	parts := strings.Split(raw, ",")
	ids := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			ids = append(ids, part)
		}
	}
	return ids
}

func normalizeDirName(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "★"
	}
	return dir
}

func deriveClientID(username, clientName, clientVer, osStr string) int64 {
	h := sha256.New()
	for _, part := range []string{username, clientName, clientVer, osStr} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte("\x00"))
	}
	sum := h.Sum(nil)
	value := int64(binary.BigEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
	if value == 0 {
		return 1
	}
	return value
}

func randomPositiveInt64() (int64, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0, err
	}
	value := int64(binary.BigEndian.Uint64(buf[:]) & 0x7fffffffffffffff)
	if value == 0 {
		return 1, nil
	}
	return value, nil
}

func maxInt64(a int64, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func mergeThreadRecord(prev ThreadRecord, current ThreadRecord) ThreadRecord {
	merged := current
	merged.Read = maxInt64(current.Read, prev.Read)
	merged.Now = maxInt64(current.Now, prev.Now)
	merged.Count = maxInt64(current.Count, prev.Count)
	if merged.Title == "" {
		merged.Title = prev.Title
	}
	if merged.Dir == "" {
		merged.Dir = prev.Dir
	}
	// rt/pt は素通しである。それらを省略したリクエストは、前に保存された
	// 値を消す代わりに保持する。
	if merged.RT == nil {
		merged.RT = prev.RT
	}
	if merged.PT == nil {
		merged.PT = prev.PT
	}
	return merged
}

func int64PtrEqual(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func threadPayloadChanged(left ThreadRecord, right ThreadRecord) bool {
	return left.Title != right.Title ||
		left.Dir != right.Dir ||
		left.Read != right.Read ||
		left.Now != right.Now ||
		left.Count != right.Count ||
		!int64PtrEqual(left.RT, right.RT) ||
		!int64PtrEqual(left.PT, right.PT)
}

func threadProgressChanged(left ThreadRecord, right ThreadRecord) bool {
	return left.Read != right.Read ||
		left.Now != right.Now ||
		left.Count != right.Count
}

func normalizeComparableRecord(record ThreadRecord) ThreadRecord {
	record.Dir = normalizeDirName(record.Dir)
	return record
}
