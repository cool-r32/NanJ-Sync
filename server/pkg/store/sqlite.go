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
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/romtenma/monasync/pkg/syncxml"
)

type Store struct {
	db *sql.DB
	// writeMu は DB への書き込みを直列化する mutex や (C1)。
	// 書き込みメソッドは choke point の 1 箇所だけでこれを取るで。
	// ラッパー側・内部ヘルパーでは絶対に取らへん（二重ロックは
	// デッドロックになるからな）。読み取りは対象外や。
	// retryOnLocked は残しとる — 直列化の保険や。
	writeMu sync.Mutex

	// authCache は検証済み DB ユーザー資格の短命キャッシュや。
	// 同一ユーザーが /thumb 等を並列読み込みしたときに毎回 19MiB の
	// Argon2id を走らせんようにするで。パスワード変更・権限変更・
	// ユーザー削除/作成時に即時無効化するんや。
	authCacheMu  sync.Mutex
	authCache    map[string]authCacheEntry
	authCacheGen uint64
}

var (
	ErrSyncLimitExceeded = errors.New("sync exhausted")
	ErrInvalidSyncNumber = errors.New("invalid sync_number")
)

const maxSyncLogsPerUser = 200

var nowFunc = time.Now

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

type ThreadRecord struct {
	URL   string
	Title string
	Dir   string
	// Folder は WebUI だけの仕分けフォルダや (WishList 24)。
	// ChMate のグループとは連動せえへん。空文字は「未分類」や。
	// 同期は threads を全消しして入れ直す方式やから、同期で
	// 消えへんよう ReplaceSnapshot が既存の値を引き継ぐで。
	Folder string
	// Archived は DAT落ちしとるスレに付く印や (スレ一覧の表示
	// フィルタ用)。スレを開いたときか新着チェックのときに、
	// 現行 DAT が無くて過去ログ倉庫 (oyster) から取れたら立つか、
	// 総数が 1000 に届いたら立つで。1000件いったスレはもう
	// 書き込めへんから、DAT落ちと同じ死んだスレ扱いや。
	// 一度も開いてもチェックしてもないスレは false (不明) やから、
	// 一覧では表示される。同期はこの値を送ってこへんから、
	// Folder と同じく ReplaceSnapshot が既存の値を引き継ぐで。
	Archived bool
	Read     int64
	Now      int64
	Count    int64
	// RT/PT はクライアントのリクエストからの素通し値や: nil は
	// クライアントが一度も送ってへんっちゅう意味で、応答も
	// そいつらをでっち上げたらあかんのや。
	RT        *int64
	PT        *int64
	UpdatedAt string
	State     string
	Sync      int64
	// ServerAdded はサーバー自身がお気に入りに入れたスレに印を
	// 付けるもんや (板ページから追加したか、ゴミ箱から復元した
	// もんで、まだどのクライアントも送り返してへんやつや)。立っとる
	// 間は、削除解釈が同期リクエストにそのスレがおらんことを削除と
	// 扱ったらあかんのや — クライアントは見たことあらへんもんを
	// 削除できんのやで。フラグはクライアントのリクエストが初めて
	// そのスレをタイトル付きで運んできたときに消えるんや (採用の
	// 証拠や); タイトルなしの送信では消えへんのや。
	// 内部の帳簿付けだけや: 同期応答に現れることは決してあらへん。
	ServerAdded bool
}

// Unread はこのスレの投稿のうち何件まだ読まれてへんかを返すんや:
// Count - Read や、ゼロでクランプしとるで。Count はクライアントが
// 把握しとる総数や ("把握しているレス数")、一方 Now は現在の
// 読書位置を追っとるし ChMate データでは単に Read を映すだけや —
// せやから積み残しは Read と Count の間に住んどるんや、Read と Now の
// 間やあらへん。カウンタは独立したソース (ChMate 同期、ビューアの
// 書き戻し) から最大値でマージされるから、Count が正当に Read より
// 下に座ることもあるんや; それは "nothing unread" っちゅう意味や、
// 負の積み残しやあらへんのやで。
func (r ThreadRecord) Unread() int64 {
	if r.Count <= r.Read {
		return 0
	}
	return r.Count - r.Read
}

// IsDead はスレが DAT落ち扱いかどうかや: 過去ログ倉庫 (oyster)
// から取れた印 (Archived) が立っとるか、件数 (Count) が 1000
// に届いとるか。1000件いったスレはもう書き込めへんから、
// DAT落ちと同じ死んだスレ扱いや — したらばには過去ログ倉庫が
// あらへんから、こっちの条件だけがしたらばの DAT落ち判定に
// なるで。Archived の印がまだ付いとらんスレでも、Count が
// 1000 なら一覧ではすぐ DAT落ち扱いになるで。
func (r ThreadRecord) IsDead() bool {
	return r.Archived || r.Count >= 1000
}

type DeleteThreadResult struct {
	Deleted bool
	Sync    int64
}

type DeletedThreadRecord struct {
	URL       string
	Sync      int64
	Title     string
	Dir       string
	Folder    string
	Archived  bool
	Read      int64
	Now       int64
	Count     int64
	UpdatedAt string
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

func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}

	dsn := dbPath
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	if !strings.Contains(dsn, "busy_timeout") {
		dsn += sep + "_pragma=busy_timeout(10000)"
		sep = "&"
	}
	if !strings.Contains(dsn, "journal_mode") {
		dsn += sep + "_pragma=journal_mode(WAL)"
		sep = "&"
	}
	if !strings.Contains(dsn, "synchronous") {
		dsn += sep + "_pragma=synchronous(NORMAL)"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// 単一接続＋WAL でプロセス内の同時書き込み SQLITE_BUSY を根絶するで。
	db.SetMaxOpenConns(1)

	store := &Store{db: db}
	if err := store.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}

	return store, nil
}

func (s *Store) Close() error {
	return s.db.Close()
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
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	// dirByID はリクエストだけから作る純粋な計算やから、tx の外で
	// 作っとくで。tx 内の読み取り結果には依存せえへん。
	// 入れ子 <dir> や <th id="..."/> 子要素も再帰的に回収するで。
	dirByID := make(map[string]string, len(req.Entities.Threads))
	collectDirIDs(req.ThreadGroup.Dirs, "", dirByID)

	type snapshotOut struct {
		records []ThreadRecord
		state   ClientState
	}
	out, err := retryOnLocked(ctx, func() (snapshotOut, error) {
		records, state, txErr := s.replaceSnapshotTx(ctx, username, req, dailyLimit, dirByID)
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

func (s *Store) replaceSnapshotTx(ctx context.Context, username string, req syncxml.Request, dailyLimit int64, dirByID map[string]string) ([]ThreadRecord, ClientState, error) {
	if req.SyncNumber < 0 || req.SyncNumber == math.MaxInt64 {
		return nil, ClientState{}, ErrInvalidSyncNumber
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, ClientState{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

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

	// 削除解釈はオプトインや (設定 deletion_sync_enabled、
	// デフォルトは OFF や) ガード付きやねん、ChMate は差分を送るからや:
	// おらんことが "deleted on this device" を意味するのはリクエストが
	// 本物のスナップショットのときだけや — sync_number > 0 かつ
	// 実際に受理されたお気に入りスレが最低1件あることや。さらに複数端末運用で
	// 古い sync_number の端末が他端末で後から追加・更新されたスレを誤削除
	// せんよう、record.Sync <= requestSyncNumber のスレだけを削除解釈するで。
	deletionEnabled, err := loadDeletionSyncEnabled(ctx, tx, username)
	if err != nil {
		return nil, ClientState{}, err
	}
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
		serverAdded := int64(0)
		if record.ServerAdded {
			serverAdded = 1
		}
		archived := int64(0)
		if record.Archived {
			archived = 1
		}
		if _, err := stmt.ExecContext(ctx, username, record.URL, record.Title, record.Dir, record.Folder, archived, record.Read, record.Now, record.Count, record.RT, record.PT, record.Sync, recordUpdatedAt, serverAdded); err != nil {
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
		archived := int64(0)
		if record.Archived {
			archived = 1
		}
		if _, err := deletedStmt.ExecContext(ctx, username, record.URL, record.Sync, recUpdatedAt, record.Title, record.Dir, record.Folder, archived, record.Read, record.Now, record.Count); err != nil {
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

func (s *Store) HealthCheck(ctx context.Context) error {
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.PingContext(ctx)
	})
	return err
}

func (s *Store) ListThreads(ctx context.Context, username string) ([]ThreadRecord, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT url, title, dir_name, folder, archived, read_value, now_value, count_value, modified_sync, updated_at, server_added
			FROM threads
			WHERE username = ?
			ORDER BY updated_at DESC, url
		`, username)
	})
	if err != nil {
		return nil, fmt.Errorf("query threads: %w", err)
	}
	defer rows.Close()

	threads := make([]ThreadRecord, 0)
	for rows.Next() {
		var record ThreadRecord
		var serverAdded int64
		var archived int64
		if err := rows.Scan(&record.URL, &record.Title, &record.Dir, &record.Folder, &archived, &record.Read, &record.Now, &record.Count, &record.Sync, &record.UpdatedAt, &serverAdded); err != nil {
			return nil, fmt.Errorf("scan thread: %w", err)
		}
		record.Archived = archived != 0
		record.ServerAdded = serverAdded != 0
		threads = append(threads, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate threads: %w", err)
	}

	return threads, nil
}

func (s *Store) GetClientInfo(ctx context.Context, username string) (ClientInfo, error) {
	var info ClientInfo
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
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

// HistoryRetention はユーザーごとの履歴の保持件数や (WishList 18)。
// 読み込み履歴も書き込み履歴も、この件数を超えた古い分は捨てるで
const HistoryRetention = 200

// HistoryEntry は履歴の1行や: スレの URL とタイトル、書き込み
// 履歴だけ抜粋を持つ。At は RFC3339Nano の文字列や (他の時刻列と
// 同じ形や)
type HistoryEntry struct {
	URL     string
	Title   string
	Excerpt string
	At      string
}

// RecordRead は読み込み履歴に1件入れるやつや (WishList 18)。
// スレごとに1行だけ持って、見直したら最終閲覧時刻で上書きする
// (スレごとの重複排除や)。そのあと保持件数を超えた古い行は捨てるで
func (s *Store) RecordRead(ctx context.Context, username, threadURL, title string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)
	if _, err := retryOnLocked(ctx, func() (sql.Result, error) {
		return s.db.ExecContext(ctx, `
			INSERT INTO read_history (username, url, title, viewed_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(username, url) DO UPDATE SET
				title = excluded.title,
				viewed_at = excluded.viewed_at
		`, username, threadURL, title, nowStr)
	}); err != nil {
		return fmt.Errorf("record read history: %w", err)
	}
	return s.pruneHistory(ctx, username, "read_history", "url", "viewed_at DESC, url ASC")
}

// RecordPost は書き込み履歴に1件入れるやつや (WishList 18)。
// 投稿ごとに1行で、抜粋は本文の先頭だけや。そのあと保持件数を
// 超えた古い行は捨てるで
func (s *Store) RecordPost(ctx context.Context, username, threadURL, title, excerpt string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)
	if _, err := retryOnLocked(ctx, func() (sql.Result, error) {
		return s.db.ExecContext(ctx, `
			INSERT INTO post_history (username, url, title, excerpt, posted_at)
			VALUES (?, ?, ?, ?, ?)
		`, username, threadURL, title, excerpt, nowStr)
	}); err != nil {
		return fmt.Errorf("record post history: %w", err)
	}
	return s.pruneHistory(ctx, username, "post_history", "id", "id DESC")
}

// pruneHistory は履歴テーブルから保持件数を超えた古い行を捨てる
// やつや。table/key/order はこのファイルの RecordRead/RecordPost
// から渡す固定文字列だけや — 外部入力は絶対入らへん
func (s *Store) pruneHistory(ctx context.Context, username, table, key, order string) error {
	query := fmt.Sprintf(`
		DELETE FROM %s
		WHERE username = ? AND %s NOT IN (
			SELECT %s FROM %s
			WHERE username = ?
			ORDER BY %s
			LIMIT %d
		)
	`, table, key, key, table, order, HistoryRetention)
	if _, err := retryOnLocked(ctx, func() (sql.Result, error) {
		return s.db.ExecContext(ctx, query, username, username)
	}); err != nil {
		return fmt.Errorf("prune %s: %w", table, err)
	}
	return nil
}

// ListReadHistory は読み込み履歴を新しい順に返すやつや
// (WishList 18)。limit/offset はページング用や
func (s *Store) ListReadHistory(ctx context.Context, username string, limit, offset int) ([]HistoryEntry, error) {
	return s.listHistory(ctx, `
		SELECT url, title, '' AS excerpt, viewed_at
		FROM read_history
		WHERE username = ?
		ORDER BY viewed_at DESC, url ASC
		LIMIT ? OFFSET ?
	`, username, limit, offset)
}

// ListPostHistory は書き込み履歴を新しい順に返すやつや
// (WishList 18)。limit/offset はページング用や
func (s *Store) ListPostHistory(ctx context.Context, username string, limit, offset int) ([]HistoryEntry, error) {
	return s.listHistory(ctx, `
		SELECT url, title, excerpt, posted_at
		FROM post_history
		WHERE username = ?
		ORDER BY posted_at DESC, id DESC
		LIMIT ? OFFSET ?
	`, username, limit, offset)
}

func (s *Store) listHistory(ctx context.Context, query, username string, limit, offset int) ([]HistoryEntry, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, query, username, limit, offset)
	})
	if err != nil {
		return nil, fmt.Errorf("query history: %w", err)
	}
	defer rows.Close()

	entries := []HistoryEntry{}
	for rows.Next() {
		var entry HistoryEntry
		if err := rows.Scan(&entry.URL, &entry.Title, &entry.Excerpt, &entry.At); err != nil {
			return nil, fmt.Errorf("scan history: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate history: %w", err)
	}
	return entries, nil
}

// CountReadHistory は読み込み履歴の件数を返すやつや (ページ数用や)
func (s *Store) CountReadHistory(ctx context.Context, username string) (int, error) {
	return s.countHistory(ctx, "read_history", username)
}

// CountPostHistory は書き込み履歴の件数を返すやつや (ページ数用や)
func (s *Store) CountPostHistory(ctx context.Context, username string) (int, error) {
	return s.countHistory(ctx, "post_history", username)
}

func (s *Store) countHistory(ctx context.Context, table, username string) (int, error) {
	var count int
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE username = ?`, table), username).Scan(&count)
	})
	if err != nil {
		return 0, fmt.Errorf("count %s: %w", table, err)
	}
	return count, nil
}

// UpdateThread はスレの read/now/count を与えられた値に設定するんや、
// そのままやで。管理者の Edit フォームがこれを使うんや: 明示的な手動編集は
// カウンタを正当に下げることもあるんや。
func (s *Store) UpdateThread(ctx context.Context, username string, threadURL string, read, now, count int64) (bool, error) {
	return s.updateThread(ctx, username, threadURL, read, now, count, false)
}

// UpdateThreadProgress はビューア向けの変種や: 各カウンタは
// 最大値でマージされるから、古いかもしれん DAT から報告された進捗が
// カウンタを後ろへ動かすことは決してあらへんのや (読み位置の巻き戻しに
// 対する計画の必須ガードやで)。
func (s *Store) UpdateThreadProgress(ctx context.Context, username string, threadURL string, read, now, count int64) (bool, error) {
	return s.updateThread(ctx, username, threadURL, read, now, count, true)
}

// SetThreadArchived はスレの DAT落ち印を付ける・外すんや (スレ一覧の
// 表示フィルタ用)。スレを開いたときか新着チェックのときに、現行 DAT
// が無くて過去ログ倉庫から取れたら true、現行 DAT が取れたら false
// を呼ぶで。取得に失敗したとき (Stale) は呼ばへん — 不明なまま残す。
// 値が変わったときは modified_sync も進めて、直後に古い端末が同期しても
// 削除解釈ガードが効くようにするで。
func (s *Store) SetThreadArchived(ctx context.Context, username string, threadURL string, archived bool) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	threadURL = strings.TrimSpace(threadURL)
	if threadURL == "" {
		return nil
	}
	value := int64(0)
	if archived {
		value = 1
	}
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.setThreadArchivedTx(ctx, username, threadURL, value)
	})
	if err != nil {
		return fmt.Errorf("set thread archived: %w", err)
	}
	return nil
}

func (s *Store) setThreadArchivedTx(ctx context.Context, username, threadURL string, value int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var currentArchived int64
	err = tx.QueryRowContext(ctx, `SELECT archived FROM threads WHERE username = ? AND url = ?`, username, threadURL).Scan(&currentArchived)
	if err == sql.ErrNoRows {
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	if currentArchived == value {
		return tx.Commit()
	}

	var currentSync sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT sync_number FROM clients WHERE username = ?`, username).Scan(&currentSync); err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("load client sync: %w", err)
	}
	nextSync := currentSync.Int64 + 1
	if _, err := tx.ExecContext(ctx, `
		UPDATE threads
		SET archived = ?, modified_sync = ?
		WHERE username = ? AND url = ?
	`, value, nextSync, username, threadURL); err != nil {
		return err
	}
	if currentSync.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clients
			SET sync_number = ?
			WHERE username = ?
		`, nextSync, username); err != nil {
			return fmt.Errorf("update client sync: %w", err)
		}
	}
	return tx.Commit()
}

func (s *Store) updateThread(ctx context.Context, username string, threadURL string, read, now, count int64, maxOnly bool) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	threadURL = strings.TrimSpace(threadURL)
	if threadURL == "" {
		return false, nil
	}
	return retryOnLocked(ctx, func() (bool, error) {
		return s.updateThreadTx(ctx, username, threadURL, read, now, count, maxOnly)
	})
}

func (s *Store) updateThreadTx(ctx context.Context, username string, threadURL string, read, now, count int64, maxOnly bool) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var currentSync sql.NullInt64
	row := tx.QueryRowContext(ctx, `SELECT sync_number FROM clients WHERE username = ?`, username)
	if err := row.Scan(&currentSync); err != nil && err != sql.ErrNoRows {
		return false, fmt.Errorf("load client sync: %w", err)
	}

	var currentRead int64
	var currentNow int64
	var currentCount int64
	threadRow := tx.QueryRowContext(ctx, `
		SELECT read_value, now_value, count_value
		FROM threads
		WHERE username = ? AND url = ?
	`, username, threadURL)
	if err := threadRow.Scan(&currentRead, &currentNow, &currentCount); err != nil {
		if err == sql.ErrNoRows {
			return false, tx.Commit()
		}
		return false, fmt.Errorf("load thread counters: %w", err)
	}

	if maxOnly {
		read = maxInt64(read, currentRead)
		now = maxInt64(now, currentNow)
		count = maxInt64(count, currentCount)
	}

	if currentRead == read && currentNow == now && currentCount == count {
		return true, tx.Commit()
	}

	nextSync := currentSync.Int64 + 1
	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)

	result, err := tx.ExecContext(ctx, `
		UPDATE threads
		SET read_value = ?, now_value = ?, count_value = ?, modified_sync = ?, updated_at = ?
		WHERE username = ? AND url = ?
	`, read, now, count, nextSync, nowStr, username, threadURL)
	if err != nil {
		return false, fmt.Errorf("update thread: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("thread rows affected: %w", err)
	}
	if affected == 0 {
		return false, tx.Commit()
	}

	if currentSync.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clients
			SET sync_number = ?, last_sync_at = ?
			WHERE username = ?
		`, nextSync, nowStr, username); err != nil {
			return false, fmt.Errorf("update client sync: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit tx: %w", err)
	}

	return true, nil
}

func (s *Store) DeleteThread(ctx context.Context, username string, url string) (DeleteThreadResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	url = strings.TrimSpace(url)
	if url == "" {
		return DeleteThreadResult{}, nil
	}
	return retryOnLocked(ctx, func() (DeleteThreadResult, error) {
		return s.deleteThreadTx(ctx, username, url)
	})
}

func (s *Store) deleteThreadTx(ctx context.Context, username string, url string) (DeleteThreadResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return DeleteThreadResult{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var currentSync sql.NullInt64
	row := tx.QueryRowContext(ctx, `SELECT sync_number FROM clients WHERE username = ?`, username)
	if err := row.Scan(&currentSync); err != nil && err != sql.ErrNoRows {
		return DeleteThreadResult{}, fmt.Errorf("load client sync: %w", err)
	}

	// スレのデータのコピーを墓石に残しとくんや、ほしたらゴミ箱
	// UI がそいつを表示できるし RestoreThread が元に戻せるんやで。
	var trashed DeletedThreadRecord
	var archivedInt int64
	trashed.URL = url
	threadRow := tx.QueryRowContext(ctx, `
		SELECT title, dir_name, folder, archived, read_value, now_value, count_value
		FROM threads
		WHERE username = ? AND url = ?
	`, username, url)
	if err := threadRow.Scan(&trashed.Title, &trashed.Dir, &trashed.Folder, &archivedInt, &trashed.Read, &trashed.Now, &trashed.Count); err != nil && err != sql.ErrNoRows {
		return DeleteThreadResult{}, fmt.Errorf("load thread for tombstone: %w", err)
	}
	trashed.Archived = archivedInt != 0

	deleteResult, err := tx.ExecContext(ctx, `DELETE FROM threads WHERE username = ? AND url = ?`, username, url)
	if err != nil {
		return DeleteThreadResult{}, fmt.Errorf("delete thread: %w", err)
	}

	affected, err := deleteResult.RowsAffected()
	if err != nil {
		return DeleteThreadResult{}, fmt.Errorf("thread rows affected: %w", err)
	}
	if affected == 0 {
		return DeleteThreadResult{}, tx.Commit()
	}

	nextSync := currentSync.Int64 + 1
	now := nowFunc().UTC().Format(time.RFC3339Nano)

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO deleted_threads (username, url, deleted_sync, updated_at, title, dir_name, folder, archived, read_value, now_value, count_value)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(username, url) DO UPDATE SET
			deleted_sync = excluded.deleted_sync,
			updated_at = excluded.updated_at,
			title = excluded.title,
			dir_name = excluded.dir_name,
			folder = excluded.folder,
			archived = excluded.archived,
			read_value = excluded.read_value,
			now_value = excluded.now_value,
			count_value = excluded.count_value
	`, username, url, nextSync, now, trashed.Title, trashed.Dir, trashed.Folder, archivedInt, trashed.Read, trashed.Now, trashed.Count); err != nil {
		return DeleteThreadResult{}, fmt.Errorf("upsert deleted thread: %w", err)
	}

	if currentSync.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clients
			SET sync_number = ?, last_sync_at = ?
			WHERE username = ?
		`, nextSync, now, username); err != nil {
			return DeleteThreadResult{}, fmt.Errorf("update client sync: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return DeleteThreadResult{}, fmt.Errorf("commit tx: %w", err)
	}

	return DeleteThreadResult{Deleted: true, Sync: nextSync}, nil
}

func (s *Store) migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS clients (
			username TEXT PRIMARY KEY,
			client_id INTEGER NOT NULL,
			sync_number INTEGER NOT NULL,
			sync_day TEXT NOT NULL DEFAULT '',
			sync_count INTEGER NOT NULL DEFAULT 0,
			last_sync_at TEXT NOT NULL
		);

		CREATE TABLE IF NOT EXISTS threads (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			title TEXT NOT NULL,
			dir_name TEXT NOT NULL,
			read_value INTEGER NOT NULL,
			now_value INTEGER NOT NULL,
			count_value INTEGER NOT NULL,
			modified_sync INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (username, url)
		);

		CREATE TABLE IF NOT EXISTS deleted_threads (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			deleted_sync INTEGER NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (username, url)
		);

		CREATE TABLE IF NOT EXISTS account_extra_groups (
			username TEXT PRIMARY KEY,
			xml TEXT NOT NULL
		);

		CREATE TABLE IF NOT EXISTS sync_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			client_name TEXT NOT NULL,
			client_version TEXT NOT NULL,
			os TEXT NOT NULL,
			sync_number INTEGER NOT NULL,
			created_at TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS sync_logs_user_created
			ON sync_logs (username, created_at DESC);

		CREATE TABLE IF NOT EXISTS settings (
			username TEXT NOT NULL,
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			PRIMARY KEY (username, key)
		);

		CREATE TABLE IF NOT EXISTS users (
			username TEXT PRIMARY KEY,
			password_hash BLOB NOT NULL,
			salt BLOB NOT NULL,
			is_admin INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL
	);

		-- 履歴 (WishList 18): 読み込み履歴はスレごとに1行だけ
		-- (見直したら最終閲覧時刻で上書き)、書き込み履歴は
		-- 投稿ごとに1行や。どっちもユーザー別で、保持件数を
		-- 超えた古い分は Record 時に捨てるで
		CREATE TABLE IF NOT EXISTS read_history (
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			title TEXT NOT NULL,
			viewed_at TEXT NOT NULL,
			PRIMARY KEY (username, url)
		);

		CREATE TABLE IF NOT EXISTS post_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			url TEXT NOT NULL,
			title TEXT NOT NULL,
			excerpt TEXT NOT NULL,
			posted_at TEXT NOT NULL
		);

		-- NGルール (WishList 22): ユーザー別の NG ワード / ID / ネームや。
		-- kind は 'word' | 'id' | 'name'、value は判定する値や。
		-- 同じ (username, kind, value) は1行だけ (重複登録は無視するで)。
		CREATE TABLE IF NOT EXISTS ng_rules (
			username TEXT NOT NULL,
			kind TEXT NOT NULL,
			value TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (username, kind, value)
		);
	`)
	if err != nil {
		return fmt.Errorf("migrate sqlite: %w", err)
	}

	if err := ensureColumn(ctx, s.db, "clients", "sync_day", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, s.db, "clients", "sync_count", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, s.db, "threads", "modified_sync", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// rt_value/pt_value はクライアントの rt/pt 属性をそのまま抱えとるんや。
	// わざわざ Nullable にしとるで: NULL は "never sent" っちゅう意味や。
	// ensureColumn はまず PRAGMA table_info を確認するから、既存の
	// データベースは ALTER TABLE 経由で列を手に入れるし、新しいやつは
	// 重複の影響を受けへんのや。
	if err := ensureColumn(ctx, s.db, "threads", "rt_value", "INTEGER"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, s.db, "threads", "pt_value", "INTEGER"); err != nil {
		return err
	}
	// server_added はサーバー自身が登録したスレ向けの保護フラグや
	// (板ページからの追加とゴミ箱からの復元や): 立っとる間は、削除同期が
	// クライアントのリクエストにそのスレがおらんことを削除と解釈したら
	// あかんのや。既存の行はデフォルト 0 (無防備) や、フラグが存在する前に
	// 全部のスレが振る舞っとったのと一緒やで。
	if err := ensureColumn(ctx, s.db, "threads", "server_added", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// folder は WebUI だけの仕分けフォルダや (WishList 24)。
	// 既存の行はデフォルト '' (未分類) になるから移行は要らへん。
	if err := ensureColumn(ctx, s.db, "threads", "folder", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	// archived は DAT落ちの印や (スレ一覧の表示フィルタ用)。
	// 既存の行はデフォルト 0 (DAT落ちやない・不明) になるから
	// 移行は要らへん。
	if err := ensureColumn(ctx, s.db, "threads", "archived", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// ゴミ箱 (deleted_threads) はスレのデータのコピーを保持しとるんや、
	// ほしたら管理 UI が何が消されたか表示できるし復元で元に
	// 戻せるんやで。これらの列が存在する前に書かれた墓石はデフォルト
	// (空のタイトル、ゼロのカウンタ) で読み戻されて、復元はできんのや —
	// 復元の元になるもんが何もあらへんのやからな。
	if err := ensureColumn(ctx, s.db, "deleted_threads", "title", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, s.db, "deleted_threads", "dir_name", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, s.db, "deleted_threads", "read_value", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, s.db, "deleted_threads", "now_value", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, s.db, "deleted_threads", "count_value", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, s.db, "deleted_threads", "folder", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := ensureColumn(ctx, s.db, "deleted_threads", "archived", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	// WishList 06: 設定はユーザー別や。複数ユーザー対応前の
	// settings は (key, value) で全体に1つしか無かったから、
	// 旧形式を検出したら settings_legacy へ退避して新しい
	// (username, key, value) を作るんや。退避した行の割り当て先は
	// ここでは決められへん (現在のユーザーは環境変数側におるからな):
	// BootstrapLegacyAdmin が最初の管理者へ割り当てて後片付けするで。
	// 冪等や: 新形式やったら何もせえへん。
	if err := s.migrateSettingsToPerUser(ctx); err != nil {
		return err
	}
	return nil
}

// migrateSettingsToPerUser は旧形式 settings (key 主キー) を
// settings_legacy へ退避して新形式を作るやつや。既に新形式
// やったら何もせえへん。settings_legacy が既にある場合
// (退避後に割り当て前に落ちた等) はそいつを残して新形式の
// 存在だけ保証するで。
func (s *Store) migrateSettingsToPerUser(ctx context.Context) error {
	hasUsername, err := tableHasColumn(ctx, s.db, "settings", "username")
	if err != nil {
		return err
	}
	if hasUsername {
		return nil
	}
	legacyExists, err := tableExists(ctx, s.db, "settings_legacy")
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin settings migration: %w", err)
	}
	defer tx.Rollback()
	if legacyExists {
		// 退避済みレガシーと旧形式が両方ある異常系や: 旧形式の
		// 行をレガシーへ寄せて (先勝ち) から旧形式を落とすで。
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO settings_legacy (key, value) SELECT key, value FROM settings`); err != nil {
			return fmt.Errorf("merge legacy settings: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE settings`); err != nil {
			return fmt.Errorf("drop old settings: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE settings RENAME TO settings_legacy`); err != nil {
			return fmt.Errorf("rename old settings: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE settings (
			username TEXT NOT NULL,
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			PRIMARY KEY (username, key)
		)`); err != nil {
		return fmt.Errorf("create per-user settings: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit settings migration: %w", err)
	}
	return nil
}

func tableExists(ctx context.Context, db *sql.DB, table string) (bool, error) {
	var name string
	err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check table %s: %w", table, err)
	}
	return true, nil
}

func tableHasColumn(ctx context.Context, db *sql.DB, table string, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return false, fmt.Errorf("query table info for %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name string
		var columnType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return false, fmt.Errorf("scan table info for %s: %w", table, err)
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate table info for %s: %w", table, err)
	}
	return false, nil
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

func loadExistingThreads(ctx context.Context, tx *sql.Tx, username string) (map[string]ThreadRecord, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT url, title, dir_name, folder, archived, read_value, now_value, count_value, rt_value, pt_value, modified_sync, updated_at, server_added
		FROM threads
		WHERE username = ?
	`, username)
	if err != nil {
		return nil, fmt.Errorf("query threads: %w", err)
	}
	defer rows.Close()

	result := map[string]ThreadRecord{}
	for rows.Next() {
		var record ThreadRecord
		var rt, pt sql.NullInt64
		var serverAdded int64
		var archived int64
		if err := rows.Scan(&record.URL, &record.Title, &record.Dir, &record.Folder, &archived, &record.Read, &record.Now, &record.Count, &rt, &pt, &record.Sync, &record.UpdatedAt, &serverAdded); err != nil {
			return nil, fmt.Errorf("scan thread: %w", err)
		}
		record.Archived = archived != 0
		record.ServerAdded = serverAdded != 0
		if rt.Valid {
			value := rt.Int64
			record.RT = &value
		}
		if pt.Valid {
			value := pt.Int64
			record.PT = &value
		}
		result[record.URL] = record
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate threads: %w", err)
	}
	return result, nil
}

func loadDeletedThreads(ctx context.Context, tx *sql.Tx, username string) (map[string]DeletedThreadRecord, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT url, deleted_sync, title, dir_name, folder, archived, read_value, now_value, count_value, updated_at
		FROM deleted_threads
		WHERE username = ?
	`, username)
	if err != nil {
		return nil, fmt.Errorf("query deleted threads: %w", err)
	}
	defer rows.Close()

	result := map[string]DeletedThreadRecord{}
	for rows.Next() {
		var record DeletedThreadRecord
		var archivedInt int64
		if err := rows.Scan(&record.URL, &record.Sync, &record.Title, &record.Dir, &record.Folder, &archivedInt, &record.Read, &record.Now, &record.Count, &record.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan deleted thread: %w", err)
		}
		record.Archived = archivedInt != 0
		result[record.URL] = record
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate deleted threads: %w", err)
	}
	return result, nil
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

func ensureColumn(ctx context.Context, db *sql.DB, table string, column string, definition string) error {
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return fmt.Errorf("query table info for %s: %w", table, err)
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var name string
		var columnType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return fmt.Errorf("scan table info for %s: %w", table, err)
		}
		if strings.EqualFold(name, column) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate table info for %s: %w", table, err)
	}

	if _, err := db.ExecContext(ctx, fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, definition)); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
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

func isDatabaseLockedError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "SQLITE_BUSY")
}

func retryOnLocked[T any](ctx context.Context, op func() (T, error)) (T, error) {
	for i := 0; i < 15; i++ {
		res, err := op()
		if err == nil || !isDatabaseLockedError(err) {
			return res, err
		}
		select {
		case <-ctx.Done():
			var zero T
			return zero, fmt.Errorf("context canceled during retry: %w", ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
	return op()
}

// SettingDeletionSyncEnabled は Phase 4 削除同期向けの設定キーや。
// あらへんか、"1" 以外の値やったら OFF っちゅう意味やで。
const SettingDeletionSyncEnabled = "deletion_sync_enabled"

func loadDeletionSyncEnabled(ctx context.Context, tx *sql.Tx, username string) (bool, error) {
	var value string
	err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE username = ? AND key = ?`, username, SettingDeletionSyncEnabled).Scan(&value)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load setting: %w", err)
	}
	return value == "1", nil
}

// GetSetting は設定値と、そいつが存在するかどうかを返すんや。
func (s *Store) GetSetting(ctx context.Context, username string, key string) (string, bool, error) {
	var value string
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE username = ? AND key = ?`, username, key).Scan(&value)
	})
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get setting: %w", err)
	}
	return value, true, nil
}

// SetSetting は設定値を保存するんや。
func (s *Store) SetSetting(ctx context.Context, username string, key, value string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, func() error {
			_, err := s.db.ExecContext(ctx, `
				INSERT INTO settings (username, key, value) VALUES (?, ?, ?)
				ON CONFLICT(username, key) DO UPDATE SET value = excluded.value
			`, username, key, value)
			return err
		}()
	})
	if err != nil {
		return fmt.Errorf("set setting: %w", err)
	}
	return nil
}

// DeletionSyncEnabled は Phase 4 削除同期設定を報告するんや。
func (s *Store) DeletionSyncEnabled(ctx context.Context, username string) (bool, error) {
	value, found, err := s.GetSetting(ctx, username, SettingDeletionSyncEnabled)
	if err != nil {
		return false, err
	}
	return found && value == "1", nil
}

// SetDeletionSyncEnabled は Phase 4 削除同期設定を保存するんや。
func (s *Store) SetDeletionSyncEnabled(ctx context.Context, username string, enabled bool) error {
	value := "0"
	if enabled {
		value = "1"
	}
	return s.SetSetting(ctx, username, SettingDeletionSyncEnabled, value)
}

// SettingDefaultViewMode は WebUI のデフォルトスレッド表示モード
// 向けの設定キーや: "tree" はツリー表示をデフォルトにして、
// "normal" (かあらへんか、その他の値や) は時系列表示を保持するんや。
// これはユーザーごとの設定やねん (WishList 06) — スレごとの表示の記憶は
// わざわざ作っとらんのやで。
const SettingDefaultViewMode = "default_view_mode"

// DefaultViewTree はツリー表示が WebUI のデフォルトスレッド表示
// かどうかを報告するんや。デフォルト (設定が保存されてへん場合) は
// false や: ユーザーがオプトインするまではスレは通常表示で開くんやで。
func (s *Store) DefaultViewTree(ctx context.Context, username string) (bool, error) {
	value, found, err := s.GetSetting(ctx, username, SettingDefaultViewMode)
	if err != nil {
		return false, err
	}
	return found && value == "tree", nil
}

// SetDefaultViewTree はデフォルトスレッド表示設定を保存するんや。
func (s *Store) SetDefaultViewTree(ctx context.Context, username string, tree bool) error {
	value := "normal"
	if tree {
		value = "tree"
	}
	return s.SetSetting(ctx, username, SettingDefaultViewMode, value)
}

// SettingFontSizePercent は WebUI のフォントサイズ向けの設定キーや、
// ブラウザのデフォルトルートフォントサイズに対する割合やねん:
// 100 はページが設計されたサイズで、設定はそこから全部の画面を
// 縮小するんや。表示モードと同じでこれはユーザーごとの設定やねん (WishList 06) —
// ページごとや画面ごとのフォントサイズはわざわざ作っとらんのやで。
const SettingFontSizePercent = "font_size_percent"

// フォントサイズの境界や: 現在のサイズは 100% で、
// 設定は 50% まで届くんやで。
const (
	FontSizeDefaultPercent = 100
	FontSizeMinPercent     = 50
	FontSizeMaxPercent     = 100
)

// ClampFontSizePercent はフォントサイズの割合をサポート範囲に
// 収めるんや。
func ClampFontSizePercent(percent int) int {
	if percent < FontSizeMinPercent {
		return FontSizeMinPercent
	}
	if percent > FontSizeMaxPercent {
		return FontSizeMaxPercent
	}
	return percent
}

// FontSizePercent は WebUI のフォントサイズ設定を報告するんや。
// デフォルト (設定が保存されてへんか、保存された値が解析できん
// 場合) は 100 や — ページが設計されたサイズやねん。サポート範囲の
// 外の保存された数値はその範囲へクランプされるから、壊れた値が
// UI を使えんようにすることは決してあらへんのやで。
func (s *Store) FontSizePercent(ctx context.Context, username string) (int, error) {
	value, found, err := s.GetSetting(ctx, username, SettingFontSizePercent)
	if err != nil {
		return FontSizeDefaultPercent, err
	}
	if !found {
		return FontSizeDefaultPercent, nil
	}
	percent, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return FontSizeDefaultPercent, nil
	}
	return ClampFontSizePercent(percent), nil
}

// SetFontSizePercent はフォントサイズ設定を保存するんや、サポート
// 範囲へクランプしてな。
func (s *Store) SetFontSizePercent(ctx context.Context, username string, percent int) error {
	return s.SetSetting(ctx, username, SettingFontSizePercent, strconv.Itoa(ClampFontSizePercent(percent)))
}

// SettingTheme は WebUI のテーマ向けの設定キーや、
// light / dark / auto / hai のいずれかやねん: フォントサイズと
// 同じでユーザーごとの設定や (WishList 06) — ページごとの
// テーマはわざわざ作っとらんのやで。
const SettingTheme = "theme"

// テーマの値や: light が今の見た目、dark がダーク、
// auto は端末の設定 (prefers-color-scheme) に合わせるんや。
// hai は 2005 年の旧サイト風の見た目 (灰色の背景に
// オレンジのアクセント、Tahoma) で、色もフォントも
// 一緒に変わるテーマだけの決まりや。文字の大きさは
// フォントサイズ設定に従うで (75% で 12px 相当)。
const (
	ThemeLight   = "light"
	ThemeDark    = "dark"
	ThemeAuto    = "auto"
	ThemeHai     = "hai"
	ThemeDefault = ThemeLight
)

// NormalizeTheme はテーマ値を light/dark/auto/hai のいずれかへ
// 正規化するんや。知らん値は light に倒すで。
func NormalizeTheme(value string) string {
	switch strings.TrimSpace(value) {
	case ThemeDark:
		return ThemeDark
	case ThemeAuto:
		return ThemeAuto
	case ThemeHai:
		return ThemeHai
	default:
		return ThemeLight
	}
}

// Theme は WebUI のテーマ設定を報告するんや。デフォルト
// (設定が保存されてへんか、保存された値が知らんもんの場合)
// は light や — 今の見た目やねん。
func (s *Store) Theme(ctx context.Context, username string) (string, error) {
	value, found, err := s.GetSetting(ctx, username, SettingTheme)
	if err != nil {
		return ThemeDefault, err
	}
	if !found {
		return ThemeDefault, nil
	}
	return NormalizeTheme(value), nil
}

// SetTheme はテーマ設定を保存するんや、不明な値は light へ
// 正規化してな。
func (s *Store) SetTheme(ctx context.Context, username string, theme string) error {
	return s.SetSetting(ctx, username, SettingTheme, NormalizeTheme(theme))
}

// SettingThumbEnabled / SettingThumbMosaic は画像サムネイル
// 表示向けの設定キーや (WishList 13): ChMate の「サムネイル・
// 画像」「セーフモード」と同型で、表示 ON/OFF とモザイク
// ON/OFF を別々に持つんや。どっちもユーザーごとの設定や
// (WishList 06) — スレごと・ページごとの記憶は作らへんで。
// 既定は両方 ON や: サムネイルは出すけどモザイクで伏せて、
// クリックで鮮明化する安全側の形やで。"0" のときだけ OFF で、
// あらへんかその他の値は既定の ON として扱うんや。
const (
	SettingThumbEnabled = "thumb_enabled"
	SettingThumbMosaic  = "thumb_mosaic"
)

// ThumbEnabled は画像サムネイル表示が有効かどうかを報告する
// んや。既定 (未保存) は true やで。
func (s *Store) ThumbEnabled(ctx context.Context, username string) (bool, error) {
	value, found, err := s.GetSetting(ctx, username, SettingThumbEnabled)
	if err != nil {
		return true, err
	}
	return !found || value != "0", nil
}

// SetThumbEnabled は画像サムネイル表示設定を保存するんや。
func (s *Store) SetThumbEnabled(ctx context.Context, username string, enabled bool) error {
	value := "0"
	if enabled {
		value = "1"
	}
	return s.SetSetting(ctx, username, SettingThumbEnabled, value)
}

// ThumbMosaic はサムネイルをモザイク (ぼかし) で伏せるかどうかを
// 報告するんや。既定 (未保存) は true や — グロ画像対策の
// 安全側やで。
func (s *Store) ThumbMosaic(ctx context.Context, username string) (bool, error) {
	value, found, err := s.GetSetting(ctx, username, SettingThumbMosaic)
	if err != nil {
		return true, err
	}
	return !found || value != "0", nil
}

// SetThumbMosaic はモザイク設定を保存するんや。
func (s *Store) SetThumbMosaic(ctx context.Context, username string, enabled bool) error {
	value := "0"
	if enabled {
		value = "1"
	}
	return s.SetSetting(ctx, username, SettingThumbMosaic, value)
}

// SettingCheckFreshOnOpen はスレを開いたときに新着チェック (差分取得)
// をするかどうかの設定キーや。ユーザーごとの設定や — ページごとの
// 記憶は作らへんで。既定は OFF や: 新着チェックは新着チェックボタン
// だけがやるんや。ON やと今まで通り、開くときに差分だけ取りに行って
// 総数を更新するで。
const SettingCheckFreshOnOpen = "check_fresh_on_open"

// CheckFreshOnOpen はスレを開いたときに新着チェックをするかどうかを
// 報告するんや。既定 (未保存) は false やで。
func (s *Store) CheckFreshOnOpen(ctx context.Context, username string) (bool, error) {
	value, found, err := s.GetSetting(ctx, username, SettingCheckFreshOnOpen)
	if err != nil {
		return false, err
	}
	return found && value == "1", nil
}

// SetCheckFreshOnOpen はスレを開いたときの新着チェック設定を保存するんや。
func (s *Store) SetCheckFreshOnOpen(ctx context.Context, username string, enabled bool) error {
	value := "0"
	if enabled {
		value = "1"
	}
	return s.SetSetting(ctx, username, SettingCheckFreshOnOpen, value)
}

// SettingShowArchivedThreads は DAT落ちスレをスレ一覧に表示するかどうかの
// 設定キーや。ユーザーごとの設定や — スレごとの設定は作らへんで。
// 既定 (未保存) は true (表示する = 今まで通り) やで。
const SettingShowArchivedThreads = "show_archived_threads"

// ShowArchivedThreads は DAT落ちスレをスレ一覧に表示するかどうかを
// 報告するんや。既定 (未保存) は true やで。
func (s *Store) ShowArchivedThreads(ctx context.Context, username string) (bool, error) {
	value, found, err := s.GetSetting(ctx, username, SettingShowArchivedThreads)
	if err != nil {
		return true, err
	}
	return !found || value == "1", nil
}

// SetShowArchivedThreads は DAT落ちスレの表示設定を保存するんや。
func (s *Store) SetShowArchivedThreads(ctx context.Context, username string, show bool) error {
	value := "0"
	if show {
		value = "1"
	}
	return s.SetSetting(ctx, username, SettingShowArchivedThreads, value)
}

// SettingNGChainAboon は連鎖あぼーん (WishList 22) の設定キーや。
// 親レスが NG のとき、その子孫レスも一緒に隠すかどうかや。
// ユーザーごとの設定や — スレごとの設定は作らへんで。既定は OFF
// (連鎖せえへん = 子は残る) やで。
const SettingNGChainAboon = "ng_chain_aboon"

// NGChainAboon は連鎖あぼーんをするかどうかを報告するんや。
// 既定 (未保存) は false やで。
func (s *Store) NGChainAboon(ctx context.Context, username string) (bool, error) {
	value, found, err := s.GetSetting(ctx, username, SettingNGChainAboon)
	if err != nil {
		return false, err
	}
	return found && value == "1", nil
}

// SetNGChainAboon は連鎖あぼーん設定を保存するんや。
func (s *Store) SetNGChainAboon(ctx context.Context, username string, enabled bool) error {
	value := "0"
	if enabled {
		value = "1"
	}
	return s.SetSetting(ctx, username, SettingNGChainAboon, value)
}

// NGRuleKindWord / NGRuleKindID / NGRuleKindName / NGRuleKindWatchoi は NGルールの種類や
// (WishList 22、ワッチョイは WishList 25 で追加): ワード (本文に部分一致)、ID (完全一致)、
// ネーム (名前を完全一致)、ワッチョイ (日付欄のワッチョイと完全一致) やで。
const (
	NGRuleKindWord    = "word"
	NGRuleKindID      = "id"
	NGRuleKindName    = "name"
	NGRuleKindWatchoi = "watchoi"
)

// MaxNGRules は1ユーザーあたりの NGルールの上限や (WishList 22)。
// 履歴の保持件数 (200件) に揃えたで。
const MaxNGRules = 200

// NGRule は NGルール1件や。
type NGRule struct {
	Kind      string
	Value     string
	CreatedAt string
}

// ListNGRules はユーザーの NGルールを種類・値の順で返すんや。
func (s *Store) ListNGRules(ctx context.Context, username string) ([]NGRule, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT kind, value, created_at FROM ng_rules
			WHERE username = ? ORDER BY kind, value
		`, username)
	})
	if err != nil {
		return nil, fmt.Errorf("list ng rules: %w", err)
	}
	defer rows.Close()
	rules := make([]NGRule, 0)
	for rows.Next() {
		var r NGRule
		if err := rows.Scan(&r.Kind, &r.Value, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("list ng rules: %w", err)
		}
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list ng rules: %w", err)
	}
	return rules, nil
}

// AddNGRule は NGルールを1件追加するんや。種類が知らんもんや値が
// 空やったら断るで。上限 (MaxNGRules) を超えとったら断るで。
// 同じルールが既にある場合は何もせえへん (成功扱いや)。
func (s *Store) AddNGRule(ctx context.Context, username, kind, value string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	switch kind {
	case NGRuleKindWord, NGRuleKindID, NGRuleKindName, NGRuleKindWatchoi:
	default:
		return fmt.Errorf("unknown ng rule kind %q", kind)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("ng rule value is empty")
	}
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		var count int
		if err := s.db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM ng_rules WHERE username = ?
		`, username).Scan(&count); err != nil {
			return struct{}{}, fmt.Errorf("add ng rule: %w", err)
		}
		if count >= MaxNGRules {
			return struct{}{}, fmt.Errorf("ng rule limit reached (%d)", MaxNGRules)
		}
		now := nowFunc().UTC().Format(time.RFC3339Nano)
		if _, err := s.db.ExecContext(ctx, `
			INSERT OR IGNORE INTO ng_rules (username, kind, value, created_at)
			VALUES (?, ?, ?, ?)
		`, username, kind, value, now); err != nil {
			return struct{}{}, fmt.Errorf("add ng rule: %w", err)
		}
		return struct{}{}, nil
	})
	return err
}

// DeleteNGRule は NGルールを1件消すんや。無いルールを消しても
// 成功扱いや (何も起こらへん)。
func (s *Store) DeleteNGRule(ctx context.Context, username, kind, value string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		_, err := s.db.ExecContext(ctx, `
			DELETE FROM ng_rules WHERE username = ? AND kind = ? AND value = ?
		`, username, kind, value)
		return struct{}{}, err
	})
	if err != nil {
		return fmt.Errorf("delete ng rule: %w", err)
	}
	return nil
}

// normalizeFolderName はフォルダ名を整えるやつや: 前後の空白を
// 取るだけや。空文字は「未分類」の意味やから、そのまま返すで。
// 長さの上限は設けへん (Plan.md に指定なし)。
func normalizeFolderName(folder string) string {
	return strings.TrimSpace(folder)
}

// ListFolders はそのユーザーのフォルダ一覧を返すやつや
// (WishList 24)。threads の folder 値から集計するで:
// 空文字 (未分類) は一覧に入れへん。名前順や。
func (s *Store) ListFolders(ctx context.Context, username string) ([]string, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT DISTINCT folder
			FROM threads
			WHERE username = ? AND folder <> ''
			ORDER BY folder
		`, username)
	})
	if err != nil {
		return nil, fmt.Errorf("query folders: %w", err)
	}
	defer rows.Close()

	folders := make([]string, 0)
	for rows.Next() {
		var folder string
		if err := rows.Scan(&folder); err != nil {
			return nil, fmt.Errorf("scan folder: %w", err)
		}
		folders = append(folders, folder)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate folders: %w", err)
	}
	return folders, nil
}

// MoveThreadToFolder はスレ1件を指定フォルダへ移すやつや
// (WishList 24)。folder が空文字なら未分類に戻すで。
// そのスレが無ければ false を返すで。値が変わったときは
// modified_sync も進めて古い端末同期からの誤削除を防ぐんや。
func (s *Store) MoveThreadToFolder(ctx context.Context, username, url, folder string) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	url = strings.TrimSpace(url)
	if url == "" {
		return false, nil
	}
	folder = normalizeFolderName(folder)
	moved, err := retryOnLocked(ctx, func() (bool, error) {
		return s.moveThreadToFolderTx(ctx, username, url, folder)
	})
	if err != nil {
		return false, fmt.Errorf("move thread to folder: %w", err)
	}
	return moved, nil
}

func (s *Store) moveThreadToFolderTx(ctx context.Context, username, url, folder string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var currentFolder string
	err = tx.QueryRowContext(ctx, `SELECT folder FROM threads WHERE username = ? AND url = ?`, username, url).Scan(&currentFolder)
	if err == sql.ErrNoRows {
		return false, tx.Commit()
	}
	if err != nil {
		return false, err
	}
	if currentFolder == folder {
		return true, tx.Commit()
	}

	var currentSync sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT sync_number FROM clients WHERE username = ?`, username).Scan(&currentSync); err != nil && err != sql.ErrNoRows {
		return false, fmt.Errorf("load client sync: %w", err)
	}
	nextSync := currentSync.Int64 + 1
	if _, err := tx.ExecContext(ctx, `
		UPDATE threads
		SET folder = ?, modified_sync = ?
		WHERE username = ? AND url = ?
	`, folder, nextSync, username, url); err != nil {
		return false, err
	}
	if currentSync.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clients
			SET sync_number = ?
			WHERE username = ?
		`, nextSync, username); err != nil {
			return false, fmt.Errorf("update client sync: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// DeleteFolder はフォルダを消すやつや (WishList 24)。その
// フォルダのスレは消さへん — 全部未分類に戻すだけや。
// 戻したスレの件数を返すで。空文字 (未分類) は消せへん。
func (s *Store) DeleteFolder(ctx context.Context, username, folder string) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	folder = normalizeFolderName(folder)
	if folder == "" {
		return 0, nil
	}
	affected, err := retryOnLocked(ctx, func() (int64, error) {
		return s.deleteFolderTx(ctx, username, folder)
	})
	if err != nil {
		return 0, fmt.Errorf("delete folder: %w", err)
	}
	return affected, nil
}

func (s *Store) deleteFolderTx(ctx context.Context, username, folder string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var currentSync sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT sync_number FROM clients WHERE username = ?`, username).Scan(&currentSync); err != nil && err != sql.ErrNoRows {
		return 0, fmt.Errorf("load client sync: %w", err)
	}
	nextSync := currentSync.Int64 + 1
	result, err := tx.ExecContext(ctx, `
		UPDATE threads
		SET folder = '', modified_sync = ?
		WHERE username = ? AND folder = ?
	`, nextSync, username, folder)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete folder rows affected: %w", err)
	}
	if affected > 0 && currentSync.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clients
			SET sync_number = ?
			WHERE username = ?
		`, nextSync, username); err != nil {
			return 0, fmt.Errorf("update client sync: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return affected, nil
}

// SettingBBSMenuURL は板移動の解決が参照する BBS メニューの
// 場所向けの設定キーや (WishList 04)。
// 保存された値は設定フォームからの生テキストや; ""
// (かあらへん場合) は組み込みデフォルトっちゅう意味やねん。有効性は
// 消費側の関心事や (dat.ValidMenuURL を見えや): 使えん値は
// デフォルトへフォールバックせなあかんのや、解決を壊したらあかん。
// SettingBBSMenuURLs (WishList 10) に取って代わられとるで; リストより
// 前のストア向けの移行元として残しとるんや。
const SettingBBSMenuURL = "bbsmenu_url"

// BBSMenuURL は保存された BBS メニュー URL を返すんや、何も
// 保存されてへんかったら "" や (消費側はそのとき自分のデフォルトを使うんやで)。
func (s *Store) BBSMenuURL(ctx context.Context, username string) (string, error) {
	value, found, err := s.GetSetting(ctx, username, SettingBBSMenuURL)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	return strings.TrimSpace(value), nil
}

// SetBBSMenuURL は BBS メニュー URL 設定を保存するんや。値は
// トリムされるけどそれ以外は入力されたまま保存されるんや; "" は
// 設定をデフォルトへ戻して消すんやで。
func (s *Store) SetBBSMenuURL(ctx context.Context, username string, raw string) error {
	return s.SetSetting(ctx, username, SettingBBSMenuURL, strings.TrimSpace(raw))
}

// SettingBBSMenuURLs は BBS メニュー URL リスト向けの設定キーや
// (WishList 10): 最大五つのメニューの場所で、一つの改行結合値として
// 保存されるからリストは原子的に書かれて読まれるんや、スロット順でな。
// これは WishList 04 の単一 URL の SettingBBSMenuURL に取って代わるんや;
// 保存された値は設定フォームからの生テキストや (1行に1 URL、空の
// スロットには空行や)、有効性は消費側の関心事やねん
// (dat.ConfiguredMenuURLs を見えや): 使えんエントリはあっちで
// スキップされるんや、ここではあらへん、せやから悪い行が保存を
// 壊すことも周りのエントリを隠すこともできんのやで。
const SettingBBSMenuURLs = "bbsmenu_urls"

// BBSMenuURLs は保存された BBS メニュー URL リストを生の
// 改行結合形式で返すんや、何も保存されてへんかったら "" や。
//
// 移行や (WishList 10): リストより前のストアは SettingBBSMenuURL の
// 下に WishList 04 の単一 URL しかあらへんのや; その値はリストの
// 内容として報告されるんや — 消費側が行を分割したらスロット 1 に
// なるんや — せやから既存のカスタムメニューは決して失われへんのやで。
// リストキーが存在したら (空で保存されとってもや、SetSetting はそれを
// 存在する行として記録するんや)、そいつが完全に勝つんや:
// レガシー値はリストを消しても復活せえへんのや。
func (s *Store) BBSMenuURLs(ctx context.Context, username string) (string, error) {
	value, found, err := s.GetSetting(ctx, username, SettingBBSMenuURLs)
	if err != nil {
		return "", err
	}
	if found {
		return value, nil
	}
	legacy, found, err := s.GetSetting(ctx, username, SettingBBSMenuURL)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	return strings.TrimSpace(legacy), nil
}

// SetBBSMenuURLs は BBS メニュー URL リストを保存するんや。値は
// 入力されたままの改行結合スロットテキストや (各行は呼び出し側で
// トリムされとるで); "" — か全部空行や — は設定をデフォルト
// メニューへ戻して消すんやで。
func (s *Store) SetBBSMenuURLs(ctx context.Context, username string, raw string) error {
	return s.SetSetting(ctx, username, SettingBBSMenuURLs, strings.TrimSpace(raw))
}

// GetThread は保存されたスレを一つ返すんや、か found=false やで。
func (s *Store) GetThread(ctx context.Context, username, threadURL string) (ThreadRecord, bool, error) {
	var record ThreadRecord
	var serverAdded int64
	var archived int64
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT url, title, dir_name, folder, archived, read_value, now_value, count_value, modified_sync, updated_at, server_added
			FROM threads
			WHERE username = ? AND url = ?
		`, username, threadURL).Scan(&record.URL, &record.Title, &record.Dir, &record.Folder, &archived, &record.Read, &record.Now, &record.Count, &record.Sync, &record.UpdatedAt, &serverAdded)
	})
	record.Archived = archived != 0
	record.ServerAdded = serverAdded != 0
	if err == sql.ErrNoRows {
		return ThreadRecord{}, false, nil
	}
	if err != nil {
		return ThreadRecord{}, false, fmt.Errorf("get thread: %w", err)
	}
	return record, true, nil
}

// ListTrashedThreads は管理 UI 向けにゴミ箱の中身 (墓石) を返すんや、
// 新しいもんから順やで。
func (s *Store) ListTrashedThreads(ctx context.Context, username string) ([]DeletedThreadRecord, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT url, deleted_sync, title, dir_name, folder, archived, read_value, now_value, count_value, updated_at
			FROM deleted_threads
			WHERE username = ?
			ORDER BY updated_at DESC, url
		`, username)
	})
	if err != nil {
		return nil, fmt.Errorf("query trashed threads: %w", err)
	}
	defer rows.Close()

	records := make([]DeletedThreadRecord, 0)
	for rows.Next() {
		var record DeletedThreadRecord
		var archivedInt int64
		if err := rows.Scan(&record.URL, &record.Sync, &record.Title, &record.Dir, &record.Folder, &archivedInt, &record.Read, &record.Now, &record.Count, &record.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan trashed thread: %w", err)
		}
		record.Archived = archivedInt != 0
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate trashed threads: %w", err)
	}
	return records, nil
}

// RestoreThread はゴミ箱行きのスレをお気に入りへ戻すんや。復元された
// レコードの modified_sync はクライアントの現在の sync_number を超えて
// 進められるんや (UpdateThread が使うのと同じ手や)、ほしたら次の同期は
// そいつを新規/変更レコードとしてデバイスへ返すんやで。そのレコードには
// ServerAdded のフラグも立つんや: 復元の直後はどのクライアントもそのスレを
// 保持しとらんのやから、フラグがなかったら次の通常同期がそいつがおらん
// ことを削除解釈して、どのデバイスも受け取る前にまたゴミ箱行きにしてまうんや。
// 保存されたタイトルのあらへん墓石 (ゴミ箱がスレデータを保持する前に
// 書かれたやつや) は復元できんで found=false を報告するんや。
func (s *Store) RestoreThread(ctx context.Context, username, threadURL string) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	threadURL = strings.TrimSpace(threadURL)
	if threadURL == "" {
		return false, nil
	}
	return retryOnLocked(ctx, func() (bool, error) {
		return s.restoreThreadTx(ctx, username, threadURL)
	})
}

func (s *Store) restoreThreadTx(ctx context.Context, username, threadURL string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var trashed DeletedThreadRecord
	var archivedInt int64
	err = tx.QueryRowContext(ctx, `
		SELECT url, deleted_sync, title, dir_name, folder, archived, read_value, now_value, count_value
		FROM deleted_threads
		WHERE username = ? AND url = ?
	`, username, threadURL).Scan(&trashed.URL, &trashed.Sync, &trashed.Title, &trashed.Dir, &trashed.Folder, &archivedInt, &trashed.Read, &trashed.Now, &trashed.Count)
	if err == sql.ErrNoRows {
		return false, tx.Commit()
	}
	if err != nil {
		return false, fmt.Errorf("load trashed thread: %w", err)
	}
	if trashed.Title == "" {
		return false, tx.Commit()
	}

	var currentSync sql.NullInt64
	row := tx.QueryRowContext(ctx, `SELECT sync_number FROM clients WHERE username = ?`, username)
	if err := row.Scan(&currentSync); err != nil && err != sql.ErrNoRows {
		return false, fmt.Errorf("load client sync: %w", err)
	}

	nextSync := currentSync.Int64 + 1
	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)
	dir := trashed.Dir
	if strings.TrimSpace(dir) == "" {
		dir = "★"
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO threads (username, url, title, dir_name, folder, archived, read_value, now_value, count_value, rt_value, pt_value, modified_sync, updated_at, server_added)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, ?, 1)
		ON CONFLICT(username, url) DO UPDATE SET
			title = excluded.title,
			dir_name = excluded.dir_name,
			folder = excluded.folder,
			archived = excluded.archived,
			read_value = excluded.read_value,
			now_value = excluded.now_value,
			count_value = excluded.count_value,
			modified_sync = excluded.modified_sync,
			updated_at = excluded.updated_at,
			server_added = excluded.server_added
	`, username, trashed.URL, trashed.Title, dir, trashed.Folder, archivedInt, trashed.Read, trashed.Now, trashed.Count, nextSync, nowStr); err != nil {
		return false, fmt.Errorf("restore thread: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM deleted_threads WHERE username = ? AND url = ?`, username, threadURL); err != nil {
		return false, fmt.Errorf("clear tombstone: %w", err)
	}

	if currentSync.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clients
			SET sync_number = ?, last_sync_at = ?
			WHERE username = ?
		`, nextSync, nowStr, username); err != nil {
			return false, fmt.Errorf("update client sync: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit tx: %w", err)
	}
	return true, nil
}

// AddThread はサーバー自身の発意で真新しいお気に入りを登録するんや —
// 板ページの追加アクションやねん。RestoreThread のパターンに従うんや:
// modified_sync はクライアントの現在の sync_number を超えて進められて
// (クライアントの sync_number も一緒に進むんや)、ほしたら次の同期応答は
// そのスレを state "a" でペイロード付きで運ぶし、その URL の墓石は
// 何でも消えるんや。そのレコードには ServerAdded のフラグが立つから、
// 削除同期がクライアントの採用前にそいつをゴミ箱行きにすることはできんのや
// (ReplaceSnapshot を見えや)。
//
// 初期カウンタは read=0、now=0 で count は与えられたままや (板の
// 現在の投稿数や)、せやから未読数 (count − read) は最初から
// 正しいんやで。rt/pt は NULL のままや: どのクライアントも一度も
// 送ってへんのや。既に登録済みの URL を追加するのは no-op で
// added=false を報告するんや。
func (s *Store) AddThread(ctx context.Context, username string, threadURL string, title string, dir string, count int64) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	threadURL = strings.TrimSpace(threadURL)
	title = strings.TrimSpace(title)
	if threadURL == "" || title == "" {
		return false, nil
	}
	if count < 0 {
		count = 0
	}
	dir = normalizeDirName(dir)
	return retryOnLocked(ctx, func() (bool, error) {
		return s.addThreadTx(ctx, username, threadURL, title, dir, count)
	})
}

func (s *Store) addThreadTx(ctx context.Context, username string, threadURL string, title string, dir string, count int64) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	var exists int
	err = tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM threads WHERE username = ? AND url = ?
	`, username, threadURL).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check existing thread: %w", err)
	}
	if exists > 0 {
		return false, tx.Commit()
	}

	var currentSync sql.NullInt64
	row := tx.QueryRowContext(ctx, `SELECT sync_number FROM clients WHERE username = ?`, username)
	if err := row.Scan(&currentSync); err != nil && err != sql.ErrNoRows {
		return false, fmt.Errorf("load client sync: %w", err)
	}

	nextSync := currentSync.Int64 + 1
	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO threads (username, url, title, dir_name, read_value, now_value, count_value, rt_value, pt_value, modified_sync, updated_at, server_added)
		VALUES (?, ?, ?, ?, 0, 0, ?, NULL, NULL, ?, ?, 1)
	`, username, threadURL, title, dir, count, nextSync, nowStr); err != nil {
		return false, fmt.Errorf("add thread: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM deleted_threads WHERE username = ? AND url = ?`, username, threadURL); err != nil {
		return false, fmt.Errorf("clear tombstone: %w", err)
	}

	if currentSync.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clients
			SET sync_number = ?, last_sync_at = ?
			WHERE username = ?
		`, nextSync, nowStr, username); err != nil {
			return false, fmt.Errorf("update client sync: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit tx: %w", err)
	}
	return true, nil
}

// PurgeTrashedThread は墓石を永久に取り除くんや。
func (s *Store) PurgeTrashedThread(ctx context.Context, username, threadURL string) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	threadURL = strings.TrimSpace(threadURL)
	if threadURL == "" {
		return false, nil
	}
	result, err := retryOnLocked(ctx, func() (sql.Result, error) {
		return s.db.ExecContext(ctx, `DELETE FROM deleted_threads WHERE username = ? AND url = ?`, username, threadURL)
	})
	if err != nil {
		return false, fmt.Errorf("purge trashed thread: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("purge rows affected: %w", err)
	}
	return affected > 0, nil
}

// SaveExtraGroups はクライアントのお気に入りやない thread_groups の
// 生 XML を保存するんや (例: ChMate の category="label" グループや)、
// ほしたら同期応答でそいつらをエコーバックできるんやで。そういうグループ
// 経由でお気に入りを整理しとるクライアントは、サーバーが黙ってグループを
// 落としたらそいつらを失うてまうんや。
func (s *Store) SaveExtraGroups(ctx context.Context, username, xmlText string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO account_extra_groups (username, xml) VALUES (?, ?)
			ON CONFLICT(username) DO UPDATE SET xml = excluded.xml
		`, username, xmlText)
		return struct{}{}, err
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
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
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
