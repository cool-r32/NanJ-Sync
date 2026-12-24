package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// HistoryRetention はユーザーごとの履歴の保持件数や (WishList 18)。
// 読み込み履歴も書き込み履歴も、この件数を超えた古い分は捨てるで
const HistoryRetention = 200

// HistoryEntry は履歴の1行や: スレの URL とタイトル、書き込み履歴だけ抜粋を持つ。
// At は RFC3339Nano の文字列や (他の時刻列と同じ形や)
type HistoryEntry struct {
	URL     string
	Title   string
	Excerpt string
	At      string
}

// RecordRead は読み込み履歴に1件入れるやつや (WishList 18)。
// スレごとに1行だけ持って、見直したら最終閲覧時刻で上書きするで。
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
// 投稿ごとに1行で、抜粋は本文の先頭だけや。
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

// pruneHistory は履歴テーブルから保持件数を超えた古い行を捨てるやつや。
// table/key/order はこのファイルの RecordRead/RecordPost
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

// ListReadHistory は読み込み履歴を新しい順に返すやつや (WishList 18)。
func (s *Store) ListReadHistory(ctx context.Context, username string, limit, offset int) ([]HistoryEntry, error) {
	return s.listHistory(ctx, `
		SELECT url, title, '' AS excerpt, viewed_at
		FROM read_history
		WHERE username = ?
		ORDER BY viewed_at DESC, url ASC
		LIMIT ? OFFSET ?
	`, username, limit, offset)
}

// ListPostHistory は書き込み履歴を新しい順に返すやつや (WishList 18)。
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
	err := retryOnLockedErr(ctx, func() error {
		return s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE username = ?`, table), username).Scan(&count)
	})
	if err != nil {
		return 0, fmt.Errorf("count %s: %w", table, err)
	}
	return count, nil
}
