package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// HistoryRetention はユーザーごとの履歴の保持件数。
// 読み込み履歴も書き込み履歴も、この件数を超えた古い分は返さず、当日ファイル内でも剪定する。
const HistoryRetention = 200

// HistoryEntry は履歴の 1 行: スレの URL とタイトル、書き込み履歴のみ抜粋を持つ。
// At は RFC3339Nano の UTC 文字列。
type HistoryEntry struct {
	URL        string
	Title      string
	Excerpt    string
	At         string
	PostNumber int
}

// RecordRead は当日の読み込み DB に読み込み履歴を 1 件記録する。
// 同一日・同一スレは 1 行で最終閲覧時刻とタイトルを更新し、日が変われば別行として残る。
func (s *Store) RecordRead(ctx context.Context, username, threadURL, title string) error {
	now := nowFunc()
	day := dayForTime(now)
	nowStr := now.UTC().Format(time.RFC3339Nano)
	nowNs := now.UnixNano()
	seq := s.readSeq.Add(1)

	return s.readPool.withWriteDB(ctx, day, true, func(db *sql.DB) error {
		if _, err := retryOnLocked(ctx, func() (sql.Result, error) {
			return db.ExecContext(ctx, `
				INSERT INTO read_history (username, url, title, viewed_at, viewed_ns, seq)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(username, url) DO UPDATE SET
					title = excluded.title,
					viewed_at = excluded.viewed_at,
					viewed_ns = excluded.viewed_ns,
					seq = excluded.seq
			`, username, threadURL, title, nowStr, nowNs, seq)
		}); err != nil {
			return fmt.Errorf("record read history: %w", err)
		}
		return pruneDailyHistory(ctx, db, username, "read_history", "url", "viewed_ns DESC, seq DESC, url ASC")
	})
}

// RecordPost は当日の書き込み DB に書き込み履歴を 1 件追記する（IP なし互換入口）。
func (s *Store) RecordPost(ctx context.Context, username, threadURL, title, excerpt string) error {
	return s.RecordPostWithIP(ctx, username, threadURL, title, excerpt, "")
}

// RecordPostWithIP は当日の書き込み DB に IP アドレス付きで書き込み履歴を 1 件追記する（レス番号未確定互換入口）。
func (s *Store) RecordPostWithIP(ctx context.Context, username, threadURL, title, excerpt, ip string) error {
	return s.RecordPostWithMeta(ctx, username, threadURL, title, excerpt, ip, 0)
}

// RecordPostWithMeta は当日の書き込み DB に IP アドレスおよび確定済みレス番号付きで書き込み履歴を 1 件追記する。
// postNumber <= 0 はレス番号未確定（過去履歴互換または直後再取得失敗）を意味する。
func (s *Store) RecordPostWithMeta(ctx context.Context, username, threadURL, title, excerpt, ip string, postNumber int) error {
	if postNumber < 0 {
		postNumber = 0
	}
	now := nowFunc()
	day := dayForTime(now)
	nowStr := now.UTC().Format(time.RFC3339Nano)
	nowNs := now.UnixNano()

	return s.postPool.withWriteDB(ctx, day, true, func(db *sql.DB) error {
		if _, err := retryOnLocked(ctx, func() (sql.Result, error) {
			return db.ExecContext(ctx, `
				INSERT INTO post_history (username, url, title, excerpt, ip, post_number, posted_at, posted_ns)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			`, username, threadURL, title, excerpt, ip, postNumber, nowStr, nowNs)
		}); err != nil {
			return fmt.Errorf("record post history: %w", err)
		}
		return pruneDailyHistory(ctx, db, username, "post_history", "id", "posted_ns DESC, id DESC")
	})
}

// pruneDailyHistory は当日ファイル内で保持件数を超えた古い行を捨てる。
// table/key/order はこのファイルから渡す固定文字列のみとする。
func pruneDailyHistory(ctx context.Context, db *sql.DB, username, table, key, order string) error {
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
		return db.ExecContext(ctx, query, username, username)
	}); err != nil {
		return fmt.Errorf("prune %s: %w", table, err)
	}
	return nil
}

// ListReadHistory は日次読み込み DB を新しい日付順に走査して読み込み履歴を返す。
func (s *Store) ListReadHistory(ctx context.Context, username string, limit, offset int) ([]HistoryEntry, error) {
	return listHistoryAcrossDays(ctx, s.readPool, `
		SELECT url, title, '' AS excerpt, viewed_at, 0 AS post_number
		FROM read_history
		WHERE username = ?
		ORDER BY viewed_ns DESC, seq DESC, url ASC
		LIMIT ?
	`, username, limit, offset)
}

// ListPostHistory は日次書き込み DB を新しい日付順に走査して書き込み履歴を返す。
func (s *Store) ListPostHistory(ctx context.Context, username string, limit, offset int) ([]HistoryEntry, error) {
	return listHistoryAcrossDays(ctx, s.postPool, `
		SELECT url, title, excerpt, posted_at, post_number
		FROM post_history
		WHERE username = ?
		ORDER BY posted_ns DESC, id DESC
		LIMIT ?
	`, username, limit, offset)
}

func listHistoryAcrossDays(ctx context.Context, pool *dailyDBPool, query, username string, limit, offset int) ([]HistoryEntry, error) {
	if limit <= 0 || offset >= HistoryRetention {
		return []HistoryEntry{}, nil
	}
	if offset < 0 {
		offset = 0
	}
	need := offset + limit
	if need > HistoryRetention {
		need = HistoryRetention
	}

	days, err := pool.listDaysDesc()
	if err != nil {
		return nil, fmt.Errorf("list %s dbs: %w", pool.kind, err)
	}

	collected := make([]HistoryEntry, 0, need)
	for _, day := range days {
		remain := need - len(collected)
		if remain <= 0 {
			break
		}
		if _, err := pool.withExistingReadDB(ctx, day, func(db *sql.DB) error {
			rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
				return db.QueryContext(ctx, query, username, remain)
			})
			if err != nil {
				return fmt.Errorf("query history (%s): %w", day, err)
			}
			defer rows.Close()
			for rows.Next() {
				var entry HistoryEntry
				if err := rows.Scan(&entry.URL, &entry.Title, &entry.Excerpt, &entry.At, &entry.PostNumber); err != nil {
					return fmt.Errorf("scan history (%s): %w", day, err)
				}
				collected = append(collected, entry)
			}
			if err := rows.Err(); err != nil {
				return fmt.Errorf("iterate history (%s): %w", day, err)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}

	if offset >= len(collected) {
		return []HistoryEntry{}, nil
	}
	end := offset + limit
	if end > len(collected) {
		end = len(collected)
	}
	return collected[offset:end], nil
}

// CountReadHistory は日次読み込み DB 全体の読み込み履歴件数を返す（上限 HistoryRetention）。
func (s *Store) CountReadHistory(ctx context.Context, username string) (int, error) {
	return countHistoryAcrossDays(ctx, s.readPool, "read_history", username)
}

// CountPostHistory は日次書き込み DB 全体の書き込み履歴件数を返す（上限 HistoryRetention）。
func (s *Store) CountPostHistory(ctx context.Context, username string) (int, error) {
	return countHistoryAcrossDays(ctx, s.postPool, "post_history", username)
}

// CountPostHistoryForDay は指定日（YYYY-MM-DD）の書き込み DB における対象ユーザーの件数を返す。
// 該当日の DB ファイルが存在しない場合はファイルを作成せずに 0 を返す。
func (s *Store) CountPostHistoryForDay(ctx context.Context, username, day string) (int, error) {
	total := 0
	if _, err := s.postPool.withExistingReadDB(ctx, day, func(db *sql.DB) error {
		if err := retryOnLockedErr(ctx, func() error {
			return db.QueryRowContext(ctx, `SELECT COUNT(*) FROM post_history WHERE username = ?`, username).Scan(&total)
		}); err != nil {
			return fmt.Errorf("count post_history (%s): %w", day, err)
		}
		return nil
	}); err != nil {
		return 0, err
	}
	return total, nil
}

// CountTodayPostHistory はサーバーローカル時刻の当日分書き込み履歴件数を返す。
func (s *Store) CountTodayPostHistory(ctx context.Context, username string) (int, error) {
	return s.CountPostHistoryForDay(ctx, username, dayForTime(nowFunc()))
}

func countHistoryAcrossDays(ctx context.Context, pool *dailyDBPool, table, username string) (int, error) {
	days, err := pool.listDaysDesc()
	if err != nil {
		return 0, fmt.Errorf("list %s dbs: %w", pool.kind, err)
	}
	query := fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE username = ?`, table)
	total := 0
	for _, day := range days {
		if total >= HistoryRetention {
			return HistoryRetention, nil
		}
		if _, err := pool.withExistingReadDB(ctx, day, func(db *sql.DB) error {
			var count int
			if err := retryOnLockedErr(ctx, func() error {
				return db.QueryRowContext(ctx, query, username).Scan(&count)
			}); err != nil {
				return fmt.Errorf("count %s (%s): %w", table, day, err)
			}
			total += count
			return nil
		}); err != nil {
			return 0, err
		}
	}
	if total > HistoryRetention {
		return HistoryRetention, nil
	}
	return total, nil
}
