package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrInvalidStarRank = errors.New("invalid star rank")

// StarRankToDir は星ランク (0〜5) を ChMate の Dir 文字列に変換するで。
// 範囲外は ErrInvalidStarRank を返すで。
func StarRankToDir(rank int) (string, error) {
	switch rank {
	case 0:
		return "☆", nil
	case 1:
		return "★", nil
	case 2:
		return "★★", nil
	case 3:
		return "★★★", nil
	case 4:
		return "★★★★", nil
	case 5:
		return "★★★★★", nil
	default:
		return "", fmt.Errorf("%w: %d", ErrInvalidStarRank, rank)
	}
}

type ThreadRecord struct {
	URL   string
	Title string
	Dir   string
	// Folder は WebUI だけの仕分けフォルダや (WishList 24)。
	// ChMate のグループとは連動せえへん。空文字は「未分類」や。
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
// Count - Read や、ゼロでクランプしとるで。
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

type rowScanner interface {
	Scan(dest ...any) error
}

func scanThreadRow(sc rowScanner) (ThreadRecord, error) {
	var record ThreadRecord
	var serverAdded int64
	var archived int64
	if err := sc.Scan(
		&record.URL, &record.Title, &record.Dir, &record.Folder, &archived,
		&record.Read, &record.Now, &record.Count, &record.Sync, &record.UpdatedAt, &serverAdded,
	); err != nil {
		return ThreadRecord{}, err
	}
	record.Archived = archived != 0
	record.ServerAdded = serverAdded != 0
	return record, nil
}

func scanDeletedThreadRow(sc rowScanner) (DeletedThreadRecord, error) {
	var record DeletedThreadRecord
	var archivedInt int64
	if err := sc.Scan(
		&record.URL, &record.Sync, &record.Title, &record.Dir, &record.Folder,
		&archivedInt, &record.Read, &record.Now, &record.Count, &record.UpdatedAt,
	); err != nil {
		return DeletedThreadRecord{}, err
	}
	record.Archived = archivedInt != 0
	return record, nil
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
		record, err := scanThreadRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan thread: %w", err)
		}
		threads = append(threads, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate threads: %w", err)
	}

	return threads, nil
}

// GetThread は保存されたスレを一つ返すんや、か found=false やで。
func (s *Store) GetThread(ctx context.Context, username, threadURL string) (ThreadRecord, bool, error) {
	var record ThreadRecord
	err := retryOnLockedErr(ctx, func() error {
		var scanErr error
		record, scanErr = scanThreadRow(s.db.QueryRowContext(ctx, `
			SELECT url, title, dir_name, folder, archived, read_value, now_value, count_value, modified_sync, updated_at, server_added
			FROM threads
			WHERE username = ? AND url = ?
		`, username, threadURL))
		return scanErr
	})
	if err == sql.ErrNoRows {
		return ThreadRecord{}, false, nil
	}
	if err != nil {
		return ThreadRecord{}, false, fmt.Errorf("get thread: %w", err)
	}
	return record, true, nil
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
		record, err := scanDeletedThreadRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan deleted thread: %w", err)
		}
		result[record.URL] = record
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate deleted threads: %w", err)
	}
	return result, nil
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
	threadURL = strings.TrimSpace(threadURL)
	if threadURL == "" {
		return nil
	}
	value := boolToInt64(archived)
	if err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		return s.setThreadArchivedTx(ctx, tx, username, threadURL, value)
	}); err != nil {
		return fmt.Errorf("set thread archived: %w", err)
	}
	return nil
}

func (s *Store) setThreadArchivedTx(ctx context.Context, tx *sql.Tx, username, threadURL string, value int64) error {
	var currentArchived int64
	err := tx.QueryRowContext(ctx, `SELECT archived FROM threads WHERE username = ? AND url = ?`, username, threadURL).Scan(&currentArchived)
	if err == sql.ErrNoRows {
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	if currentArchived == value {
		return tx.Commit()
	}

	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return err
	}
	nextSync := currentSync.Int64 + 1
	if _, err := tx.ExecContext(ctx, `
		UPDATE threads
		SET archived = ?, modified_sync = ?
		WHERE username = ? AND url = ?
	`, value, nextSync, username, threadURL); err != nil {
		return err
	}
	if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, ""); err != nil {
		return err
	}
	return tx.Commit()
}

// SetThreadStar はお気に入りスレの星ランク (0〜5) を更新するで。
// 範囲外のランクは ErrInvalidStarRank を返す。対象スレが無い場合は
// (false, nil) を返す。値が変わったときは modified_sync とクライアントの
// sync_number を進めて次の同期で端末へ伝播させるが、updated_at は
// 進捗時刻のため更新せえへん。
func (s *Store) SetThreadStar(ctx context.Context, username, threadURL string, rank int) (bool, error) {
	dir, err := StarRankToDir(rank)
	if err != nil {
		return false, err
	}
	threadURL = strings.TrimSpace(threadURL)
	if threadURL == "" {
		return false, nil
	}
	updated, err := withWriteTxResult(s, ctx, func(tx *sql.Tx) (bool, error) {
		return s.setThreadStarTx(ctx, tx, username, threadURL, dir)
	})
	if err != nil {
		return false, fmt.Errorf("set thread star: %w", err)
	}
	return updated, nil
}

func (s *Store) setThreadStarTx(ctx context.Context, tx *sql.Tx, username, threadURL, dir string) (bool, error) {
	var currentDir string
	err := tx.QueryRowContext(ctx, `SELECT dir_name FROM threads WHERE username = ? AND url = ?`, username, threadURL).Scan(&currentDir)
	if err == sql.ErrNoRows {
		return false, tx.Commit()
	}
	if err != nil {
		return false, fmt.Errorf("load thread dir: %w", err)
	}
	if currentDir == dir {
		return true, tx.Commit()
	}

	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return false, err
	}
	nextSync := currentSync.Int64 + 1
	if _, err := tx.ExecContext(ctx, `
		UPDATE threads
		SET dir_name = ?, modified_sync = ?
		WHERE username = ? AND url = ?
	`, dir, nextSync, username, threadURL); err != nil {
		return false, fmt.Errorf("update thread dir: %w", err)
	}
	if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, ""); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit tx: %w", err)
	}
	return true, nil
}

func (s *Store) updateThread(ctx context.Context, username string, threadURL string, read, now, count int64, maxOnly bool) (bool, error) {
	threadURL = strings.TrimSpace(threadURL)
	if threadURL == "" {
		return false, nil
	}
	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (bool, error) {
		return s.updateThreadTx(ctx, tx, username, threadURL, read, now, count, maxOnly)
	})
}

func (s *Store) updateThreadTx(ctx context.Context, tx *sql.Tx, username string, threadURL string, read, now, count int64, maxOnly bool) (bool, error) {
	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return false, err
	}

	var currentRead, currentNow, currentCount int64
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

	if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, nowStr); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit tx: %w", err)
	}

	return true, nil
}

func (s *Store) DeleteThread(ctx context.Context, username string, url string) (DeleteThreadResult, error) {
	url = strings.TrimSpace(url)
	if url == "" {
		return DeleteThreadResult{}, nil
	}
	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (DeleteThreadResult, error) {
		return s.deleteThreadTx(ctx, tx, username, url)
	})
}

func (s *Store) deleteThreadTx(ctx context.Context, tx *sql.Tx, username string, url string) (DeleteThreadResult, error) {
	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return DeleteThreadResult{}, err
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

	if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, now); err != nil {
		return DeleteThreadResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return DeleteThreadResult{}, fmt.Errorf("commit tx: %w", err)
	}

	return DeleteThreadResult{Deleted: true, Sync: nextSync}, nil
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
		record, err := scanDeletedThreadRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan trashed thread: %w", err)
		}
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
	threadURL = strings.TrimSpace(threadURL)
	if threadURL == "" {
		return false, nil
	}
	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (bool, error) {
		return s.restoreThreadTx(ctx, tx, username, threadURL)
	})
}

func (s *Store) restoreThreadTx(ctx context.Context, tx *sql.Tx, username, threadURL string) (bool, error) {
	var trashed DeletedThreadRecord
	var archivedInt int64
	err := tx.QueryRowContext(ctx, `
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

	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return false, err
	}

	nextSync := currentSync.Int64 + 1
	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)
	dir := normalizeDirName(trashed.Dir)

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

	if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, nowStr); err != nil {
		return false, err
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
	threadURL = strings.TrimSpace(threadURL)
	title = strings.TrimSpace(title)
	if threadURL == "" || title == "" {
		return false, nil
	}
	if count < 0 {
		count = 0
	}
	dir = normalizeDirName(dir)
	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (bool, error) {
		return s.addThreadTx(ctx, tx, username, threadURL, title, dir, count)
	})
}

func (s *Store) addThreadTx(ctx context.Context, tx *sql.Tx, username string, threadURL string, title string, dir string, count int64) (bool, error) {
	var exists int
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM threads WHERE username = ? AND url = ?
	`, username, threadURL).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check existing thread: %w", err)
	}
	if exists > 0 {
		return false, tx.Commit()
	}

	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return false, err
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

	if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, nowStr); err != nil {
		return false, err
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
