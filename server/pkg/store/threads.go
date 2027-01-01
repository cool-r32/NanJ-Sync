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

// StarRankToDir は星ランク (0〜5) を ChMate の Dir 文字列に変換する。
// 範囲外は ErrInvalidStarRank を返す。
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
	// Folder は WebUI 専用の仕分けフォルダ (WishList 24)。
	// ChMate のグループとは連動しない。空文字は「未分類」。
	Folder string
	// Archived は DAT落ちしているスレに付く印 (スレ一覧の表示
	// フィルタ用)。スレを開いたときか新着チェックのときに、
	// 現行 DAT が無くて過去ログ倉庫 (oyster) から取れたら立つか、
	// 総数が 1000 に届いたら立つ。1000 件に達したスレはもう
	// 書き込めないため、DAT落ちと同じ死んだスレ扱いである。
	// 一度も開いてもチェックしてもいないスレは false (不明) なので、
	// 一覧では表示される。同期はこの値を送ってこないため、
	// Folder と同じく ReplaceSnapshot が既存の値を引き継ぐ。
	Archived bool
	Read     int64
	Now      int64
	Count    int64
	// RT/PT はクライアントのリクエストからの素通し値である。nil は
	// クライアントが一度も送っていないことを意味し、応答も
	// それらをでっち上げてはならない。
	RT        *int64
	PT        *int64
	UpdatedAt string
	State     string
	Sync      int64
	// ServerAdded はサーバー自身がお気に入りに入れたスレに印を
	// 付けるフラグである (板ページから追加したか、ゴミ箱から復元した
	// もので、まだどのクライアントも送り返していないスレ)。立っている
	// 間は、削除解釈が同期リクエストにそのスレがないことを削除と
	// 扱ってはならない — クライアントは見たことのないものを
	// 削除できないためである。フラグはクライアントのリクエストが初めて
	// そのスレをタイトル付きで運んできたときに消える (採用の
	// 証拠)。タイトルなしの送信では消えない。
	// 内部の帳簿付け専用であり、同期応答に現れることはない。
	ServerAdded bool
	// ReplyNumbers は自分の確定済みレスへアンカーしている返信レス番号一覧（昇順）。
	// thread_replies テーブルにのみ保持し、同期 API（ReplaceSnapshot）には現れない。
	ReplyNumbers []int
	// AutoAdded / NextThreadURL は thread_next_links から引く WebUI 表示用の補助値。
	// 同期 API（ReplaceSnapshot）には現れない。
	AutoAdded     bool
	NextThreadURL string
}

// ShowAutoNextBadge は自動追加された次スレが未読（Read == 0）の間だけバッジを出すかを返す。
func (r ThreadRecord) ShowAutoNextBadge() bool {
	return r.AutoAdded && r.Read == 0
}

// UnreadReplyNumbers は既読位置 Read より後ろにある未読の返信レス番号を返す。
func (r ThreadRecord) UnreadReplyNumbers() []int {
	if len(r.ReplyNumbers) == 0 {
		return nil
	}
	var out []int
	for _, n := range r.ReplyNumbers {
		if int64(n) > r.Read {
			out = append(out, n)
		}
	}
	return out
}

// UnreadReplies は既読位置 Read より後ろにある未読の返信件数を返す。
func (r ThreadRecord) UnreadReplies() int {
	count := 0
	for _, n := range r.ReplyNumbers {
		if int64(n) > r.Read {
			count++
		}
	}
	return count
}

// ReadReplyNumbers は既読位置 Read 以下の既読済み返信レス番号を返す。
func (r ThreadRecord) ReadReplyNumbers() []int {
	if len(r.ReplyNumbers) == 0 {
		return nil
	}
	var out []int
	for _, n := range r.ReplyNumbers {
		if int64(n) <= r.Read {
			out = append(out, n)
		}
	}
	return out
}

// HasAnyReplies は既読・未読を問わず検出済みの返信レスが存在するかを返す。
func (r ThreadRecord) HasAnyReplies() bool {
	return len(r.ReplyNumbers) > 0
}

// Unread はこのスレの投稿のうち何件まだ読まれていないかを返す:
// Count - Read をゼロでクランプする。
func (r ThreadRecord) Unread() int64 {
	if r.Count <= r.Read {
		return 0
	}
	return r.Count - r.Read
}

// IsDead はスレが DAT落ち扱いかどうかを返す。過去ログ倉庫 (oyster)
// から取れた印 (Archived) が立っているか、件数 (Count) が 1000
// に届いているかで判定する。1000 件に達したスレはもう書き込めないため、
// DAT落ちと同じ死んだスレ扱いである — したらばには過去ログ倉庫が
// ないため、後者の条件だけがしたらばの DAT落ち判定に
// なる。Archived の印がまだ付いていないスレでも、Count が
// 1000 なら一覧ではすぐ DAT落ち扱いになる。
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
	var replyRes string
	var nextURL string
	var autoAdded int64
	if err := sc.Scan(
		&record.URL, &record.Title, &record.Dir, &record.Folder, &archived,
		&record.Read, &record.Now, &record.Count, &record.Sync, &record.UpdatedAt, &serverAdded, &replyRes, &nextURL, &autoAdded,
	); err != nil {
		return ThreadRecord{}, err
	}
	record.Archived = archived != 0
	record.ServerAdded = serverAdded != 0
	record.ReplyNumbers = parseReplyNumbers(replyRes)
	record.NextThreadURL = nextURL
	record.AutoAdded = autoAdded != 0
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
			SELECT t.url, t.title, t.dir_name, t.folder, t.archived, t.read_value, t.now_value, t.count_value, t.modified_sync, t.updated_at, t.server_added,
			       COALESCE(tr.reply_res, ''),
			       COALESCE(tnl_src.next_url, ''),
			       EXISTS(SELECT 1 FROM thread_next_links tnl_dst WHERE tnl_dst.username = t.username AND tnl_dst.next_url = t.url AND tnl_dst.auto_added = 1)
			FROM threads t
			LEFT JOIN thread_replies tr ON tr.username = t.username AND tr.url = t.url
			LEFT JOIN thread_next_links tnl_src ON tnl_src.username = t.username AND tnl_src.source_url = t.url AND tnl_src.resolved = 1
			WHERE t.username = ?
			ORDER BY t.updated_at DESC, t.url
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

// GetThread は保存されたスレを 1 つ返す。見つからなければ found=false。
func (s *Store) GetThread(ctx context.Context, username, threadURL string) (ThreadRecord, bool, error) {
	var record ThreadRecord
	err := retryOnLockedErr(ctx, func() error {
		var scanErr error
		record, scanErr = scanThreadRow(s.db.QueryRowContext(ctx, `
			SELECT t.url, t.title, t.dir_name, t.folder, t.archived, t.read_value, t.now_value, t.count_value, t.modified_sync, t.updated_at, t.server_added,
			       COALESCE(tr.reply_res, ''),
			       COALESCE(tnl_src.next_url, ''),
			       EXISTS(SELECT 1 FROM thread_next_links tnl_dst WHERE tnl_dst.username = t.username AND tnl_dst.next_url = t.url AND tnl_dst.auto_added = 1)
			FROM threads t
			LEFT JOIN thread_replies tr ON tr.username = t.username AND tr.url = t.url
			LEFT JOIN thread_next_links tnl_src ON tnl_src.username = t.username AND tnl_src.source_url = t.url AND tnl_src.resolved = 1
			WHERE t.username = ? AND t.url = ?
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

// UpdateThread はスレの read/now/count を与えられた値にそのまま
// 設定する。管理者の Edit フォームがこれを使う: 明示的な手動編集は
// カウンタを正当に下げることもある。
func (s *Store) UpdateThread(ctx context.Context, username string, threadURL string, read, now, count int64) (bool, error) {
	return s.updateThread(ctx, username, threadURL, read, now, count, false)
}

// UpdateThreadProgress はビューア向けの変種である。各カウンタは
// 最大値でマージされるため、古い可能性のある DAT から報告された進捗が
// カウンタを後ろへ動かすことはない (読み位置の巻き戻しに
// 対する計画の必須ガード)。
func (s *Store) UpdateThreadProgress(ctx context.Context, username string, threadURL string, read, now, count int64) (bool, error) {
	return s.updateThread(ctx, username, threadURL, read, now, count, true)
}

// SetThreadArchived はスレの DAT落ち印を付ける・外す (スレ一覧の
// 表示フィルタ用)。スレを開いたときか新着チェックのときに、現行 DAT
// が無くて過去ログ倉庫から取れたら true、現行 DAT が取れたら false
// を呼ぶ。取得に失敗したとき (Stale) は呼ばない — 不明なまま残す。
// 値が変わったときは modified_sync も進めて、直後に古い端末が同期しても
// 削除解釈ガードが効くようにする。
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

// SetThreadStar はお気に入りスレの星ランク (0〜5) を更新する。
// 範囲外のランクは ErrInvalidStarRank を返す。対象スレが無い場合は
// (false, nil) を返す。値が変わったときは modified_sync とクライアントの
// sync_number を進めて次の同期で端末へ伝播させるが、updated_at は
// 進捗時刻のため更新しない。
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

	// スレのデータのコピーを墓石に残しておく。これによりゴミ箱
	// UI がそれを表示でき、RestoreThread が元に戻せる。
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

// ListTrashedThreads は管理 UI 向けにゴミ箱の中身 (墓石) を
// 新しい順に返す。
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

// RestoreThread はゴミ箱行きのスレをお気に入りへ戻す。復元された
// レコードの modified_sync はクライアントの現在の sync_number を超えて
// 進められる (UpdateThread と同じ手法)。これにより次の同期は
// それを新規/変更レコードとしてデバイスへ返す。そのレコードには
// ServerAdded のフラグも立つ: 復元の直後はどのクライアントもそのスレを
// 保持していないため、フラグがなければ次の通常同期が不在を
// 削除解釈して、どのデバイスも受け取る前にまたゴミ箱行きにしてしまう。
// 保存されたタイトルのない墓石 (ゴミ箱がスレデータを保持する前に
// 書かれたもの) は復元できないため found=false を報告する。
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

// AddThread はサーバー自身の発意で真新しいお気に入りを登録する —
// 板ページの追加アクションである。RestoreThread のパターンに従い、
// modified_sync はクライアントの現在の sync_number を超えて進められ
// (クライアントの sync_number も一緒に進む)、次の同期応答は
// そのスレを state "a" でペイロード付きで運び、その URL の墓石は
// すべて消える。そのレコードには ServerAdded のフラグが立つため、
// 削除同期がクライアントの採用前にそれをゴミ箱行きにすることはできない
// (ReplaceSnapshot を参照)。
//
// 初期カウンタは read=0、now=0 で count は与えられた値 (板の
// 現在の投稿数) とする。そのため未読数 (count − read) は最初から
// 正しい。rt/pt は NULL のまま: どのクライアントも一度も
// 送っていない。既に登録済みの URL を追加するのは no-op で
// added=false を報告する。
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

// PurgeTrashedThread は墓石を永久に取り除く。
func (s *Store) PurgeTrashedThread(ctx context.Context, username, threadURL string) (bool, error) {
	threadURL = strings.TrimSpace(threadURL)
	if threadURL == "" {
		return false, nil
	}
	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (bool, error) {
		result, err := tx.ExecContext(ctx, `DELETE FROM deleted_threads WHERE username = ? AND url = ?`, username, threadURL)
		if err != nil {
			return false, fmt.Errorf("purge trashed thread: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return false, fmt.Errorf("purge rows affected: %w", err)
		}
		if affected > 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM thread_replies WHERE username = ? AND url = ?`, username, threadURL); err != nil {
				return false, fmt.Errorf("purge thread replies: %w", err)
			}
			if err := deleteThreadPostDefaultByURLTx(ctx, tx, username, threadURL); err != nil {
				return false, err
			}
		}
		if err := tx.Commit(); err != nil {
			return false, fmt.Errorf("commit purge tx: %w", err)
		}
		return affected > 0, nil
	})
}
