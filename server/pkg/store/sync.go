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
// マージして、マージ後の保存済みスナップショット全部を返すんや。
//
// フォークの意味論や (上流 MonaSync から変えとるで): 上流はリクエストを
// 完全なスナップショットとして扱うて、そこにおらん保存済みスレを全部
// 消しとったんや。けど ChMate は差分スタイルのクライアントやねん —
// 変更なし同期は空のお気に入りグループを送ってくるんや — せやから
// "absent from the request" が "deleted" を意味したら絶対あかんのや。
// このフォークはせやからマージだけしかせえへんのや:
//
//   - リクエストにおるスレはアップサートされるんや (read/now/count は
//     最大値でマージや)。その URL の墓石はアップサートをブロックせえへん:
//     バックアップから復元されたクライアントは、管理者の削除が墓石に
//     したスレを正当に再送信するんやし、そいつらを拒否したらその
//     クライアントを消し飛ばしてまうんや。DeleteThread は帳簿付けの
//     ために今も墓石を記録するけど、もう削除をクライアントへ伝播せえへん。
//   - リクエストにおらんスレはそのまま保持されて、返されるレコードに
//     含まれるんや (クライアントの sync_number の後に変わっとったら
//     state "a"、そうやなかったら "n" や)。
//
// トレードオフや: あるデバイスで消されたお気に入りは他では消えへんし、
// 戻ってくることもあるんや。保存データの安全が削除伝播より優先やで。
//
// 削除同期 (Phase 4) は厳しいガードの下でだけこれを緩めるんや: 管理者
// 設定 deletion_sync_enabled が ON でなあかんし (デフォルトは OFF や)、
// リクエストの sync_number は非ゼロでなあかんし、リクエストはお気に入り
// スレを最低一つ運んできてなあかんのや。そのとき — そのときに限るんや —
// リクエストにおらん保存済みスレは、保持される代わりにゴミ箱へ移されるんや
// (deleted_threads や、復元のためにデータは保持しとるで)。設定が
// OFF やったら上記のコードパスは変わらへんのや。
//
// ガードが成立しとっても例外が一つ適用されるんや: ServerAdded のフラグが
// 立ったスレ (サーバー自身がお気に入りに入れたもんや — 板ページからの
// 追加かゴミ箱からの復元や — まだどのクライアントも送り返してへん
// やつや) は決して削除解釈されへんのや。クライアントはそのスレが
// 存在すること自体まだ知らんのやから、そいつがおらんことに削除の
// 意図はあらへんねん; 解釈したらクライアントが受け取る前にそのスレを
// ゴミ箱行きにしてまうんや。フラグはそのスレがタイトル付きでリクエストに
// 初めて現れたときに消えて、それ以降は他のどのスレとも同じように
// 解釈されるんやで。
func (s *Store) ReplaceSnapshot(ctx context.Context, username string, req syncxml.Request, dailyLimit int64) ([]ThreadRecord, ClientState, error) {
	if req.SyncNumber < 0 || req.SyncNumber == math.MaxInt64 {
		return nil, ClientState{}, ErrInvalidSyncNumber
	}
	// dirByID はリクエストだけから作る純粋な計算やから、tx の外で作っとくで。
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
			// 同一リクエスト内に同じ URL が重複しとる場合は、先のエントリの進捗と
			// サーバー由来の属性を落とさんようマージするで。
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
			// folder はクライアントが送ってこへん WebUI だけの値や。
			// merge は current (folder は空) を土台にするから、
			// ここで既存の値を引き継がへんと、同期の全消し＋
			// 入れ直しでフォルダが消えてしまうで。
			record.Folder = prev.Folder
			// archived も同じく WebUI だけの値や: クライアントは
			// 送ってこへんから、ここで引き継がへんと同期のたびに
			// 消えてしまうで。
			record.Archived = prev.Archived
			serverChanged := prev.Sync > requestSyncNumber
			if serverChanged {
				// サーバー側にクライアント未見の変更があるときは、WebUI 等で
				// 変えた星 (Dir) をクライアントの古い値で上書きさせへん。
				// サーバー値を正として後ろの recordChanged / State="u" 判定へ渡し、
				// 応答の新しい Dir グループで端末へ押し戻すで。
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
			// 新しいスレか、墓石がまだファイルに残っとるスレや。
			record.Dir = normalizeDirName(record.Dir)
			record.UpdatedAt = now
		}

		if record.Title == "" {
			continue
		}
		// 受理したスレについてのみ墓石を消すで (空タイトルで弾かれた
		// エントリが墓石を消してまわんようにや)。
		delete(deletedByURL, record.URL)

		// クライアントがこのスレをタイトル付きで送ってきたんやから、そいつは
		// これを保持しとるんや: サーバー追加の保護は役目を終えて
		// 消えるんやで。タイトルなしの送信は採用の証拠やあらへん —
		// 上のマージは空のタイトルを保存済みレコードから埋めるんやから、
		// 数えるのは生のリクエストタイトルやねん — その場合は
		// 保護は残るんや。(クライアントが初めて送るスレについては
		// フラグは一度も立っとらんかったんやから、これは no-op やで。)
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
	// 削除解釈はオプトインや (設定 deletion_sync_enabled、
	// デフォルトは OFF や) ガード付きやねん、ChMate は差分を送るからや:
	// おらんことが "deleted on this device" を意味するのはリクエストが
	// 本物のスナップショットのときだけや — sync_number > 0 かつ
	// 実際に受理されたお気に入りスレが最低1件あることや。さらに複数端末運用で
	// 古い sync_number の端末が他端末で後から追加・更新されたスレを誤削除
	// せんよう、record.Sync <= requestSyncNumber のスレだけを削除解釈するで。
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
	// 応答を適用するんや。"n" と印されたエンティティは title/read/now/
	// count のペイロードを運ばへんのや (buildResponse を見えや)、せやから
	// 再構築スタイルのクライアントはそいつを再構築できずに落としてまうんや —
	// このサーバー相手の完全な往復で、全部のスレが保存されて返されとったのに
	// ChMate のお気に入りが消し飛んだんや (2026-12-03 に実験で確認済みや)。
	// ペイロードなしのエンティティは決して返したらあかん: 全部のレコードを
	// "a" として報告するんや (マージが既にそう決めとる場合は "u" や)、
	// ほしたらペイロードは常についてくるんやで。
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

// SaveExtraGroups はクライアントのお気に入りやない thread_groups の
// 生 XML を保存するんや (例: ChMate の category="label" グループや)。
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

// LoadExtraGroups はユーザー向けに保存されたお気に入りやない
// thread_groups XML を返すんや、一度も受け取ってへんかったら "" やで。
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
	// rt/pt は素通しや: そいつらを省略したリクエストは、前に保存された
	// 値を消す代わりに保持するんやで。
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
