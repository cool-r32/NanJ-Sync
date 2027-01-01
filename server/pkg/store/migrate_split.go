package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"
)

type legacyReadRow struct {
	username string
	url      string
	title    string
	viewedAt string
	viewedNs int64
	seq      int64
}

type legacySyncLogRow struct {
	id            int64
	username      string
	clientName    string
	clientVersion string
	os            string
	syncNumber    int64
	createdAt     string
	createdNs     int64
}

type legacyPostRow struct {
	id       int64
	username string
	url      string
	title    string
	excerpt  string
	postedAt string
	postedNs int64
}

// migrateLegacySplitTables は旧単一 DB に残っている read_history / sync_logs /
// post_history を日次読み込み DB・日次書き込み DB へ移行し、ユーザー DB から削除する。
// 旧テーブルがいずれも存在しなければ何もしない（冪等）。
// DROP TABLE 前に中断しても、read_history の主キー条件と sync_logs / post_history の
// legacy_id 部分一意インデックスにより、再起動時の再実行で重複は発生しない。
func (s *Store) migrateLegacySplitTables(ctx context.Context) error {
	hasRead, err := tableExists(ctx, s.db, "read_history")
	if err != nil {
		return err
	}
	hasSyncLogs, err := tableExists(ctx, s.db, "sync_logs")
	if err != nil {
		return err
	}
	hasPost, err := tableExists(ctx, s.db, "post_history")
	if err != nil {
		return err
	}
	if !hasRead && !hasSyncLogs && !hasPost {
		return nil
	}

	fallbackNow := nowFunc()
	today := dayForTime(fallbackNow)

	if hasRead {
		if err := s.migrateLegacyReadHistory(ctx, fallbackNow, today); err != nil {
			return err
		}
	}
	if hasSyncLogs {
		if err := s.migrateLegacySyncLogs(ctx, fallbackNow, today); err != nil {
			return err
		}
	}
	if hasPost {
		if err := s.migrateLegacyPostHistory(ctx, fallbackNow, today); err != nil {
			return err
		}
	}

	if s.readPool != nil {
		s.readPool.closeAllNonToday(today)
	}
	if s.postPool != nil {
		s.postPool.closeAllNonToday(today)
	}

	// 平文 DB でも削除済みページに旧履歴文字列が残らないよう secure_delete を一時有効化し、
	// DROP TABLE 後に WAL をチェックポイント・切り詰めする。
	return s.dropLegacySplitTables(ctx, hasRead, hasSyncLogs, hasPost)
}

func (s *Store) migrateLegacyReadHistory(ctx context.Context, fallbackNow time.Time, today string) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT username, url, title, viewed_at
		FROM read_history
		ORDER BY viewed_at ASC, url ASC
	`)
	if err != nil {
		return fmt.Errorf("query legacy read_history: %w", err)
	}
	defer rows.Close()

	byDay := make(map[string][]legacyReadRow)
	for rows.Next() {
		var r legacyReadRow
		if err := rows.Scan(&r.username, &r.url, &r.title, &r.viewedAt); err != nil {
			return fmt.Errorf("scan legacy read_history: %w", err)
		}
		parsed, _ := parseTimestampUnixNano(r.viewedAt, fallbackNow)
		day := dayForTime(parsed)
		r.viewedNs = parsed.UnixNano()
		r.seq = s.readSeq.Add(1)
		byDay[day] = append(byDay[day], r)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate legacy read_history: %w", err)
	}

	for _, day := range sortedMapKeys(byDay) {
		dayRows := byDay[day]
		if err := s.readPool.withWriteDB(ctx, day, day == today, func(db *sql.DB) error {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return fmt.Errorf("begin read_history migration tx (%s): %w", day, err)
			}
			defer tx.Rollback()
			stmt, err := tx.PrepareContext(ctx, `
				INSERT INTO read_history (username, url, title, viewed_at, viewed_ns, seq)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(username, url) DO UPDATE SET
					title = excluded.title,
					viewed_at = excluded.viewed_at,
					viewed_ns = excluded.viewed_ns,
					seq = excluded.seq
				WHERE excluded.viewed_ns > read_history.viewed_ns
				   OR (excluded.viewed_ns = read_history.viewed_ns AND excluded.viewed_at >= read_history.viewed_at)
			`)
			if err != nil {
				return fmt.Errorf("prepare read_history migration (%s): %w", day, err)
			}
			defer stmt.Close()
			for _, r := range dayRows {
				if _, err := stmt.ExecContext(ctx, r.username, r.url, r.title, r.viewedAt, r.viewedNs, r.seq); err != nil {
					return fmt.Errorf("insert migrated read_history (%s): %w", day, err)
				}
			}
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("commit read_history migration (%s): %w", day, err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) migrateLegacySyncLogs(ctx context.Context, fallbackNow time.Time, today string) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, username, client_name, client_version, os, sync_number, created_at
		FROM sync_logs
		ORDER BY id ASC
	`)
	if err != nil {
		return fmt.Errorf("query legacy sync_logs: %w", err)
	}
	defer rows.Close()

	byDay := make(map[string][]legacySyncLogRow)
	for rows.Next() {
		var r legacySyncLogRow
		if err := rows.Scan(&r.id, &r.username, &r.clientName, &r.clientVersion, &r.os, &r.syncNumber, &r.createdAt); err != nil {
			return fmt.Errorf("scan legacy sync_logs: %w", err)
		}
		parsed, _ := parseTimestampUnixNano(r.createdAt, fallbackNow)
		day := dayForTime(parsed)
		r.createdNs = parsed.UnixNano()
		byDay[day] = append(byDay[day], r)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate legacy sync_logs: %w", err)
	}

	for _, day := range sortedMapKeys(byDay) {
		dayRows := byDay[day]
		if err := s.readPool.withWriteDB(ctx, day, day == today, func(db *sql.DB) error {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return fmt.Errorf("begin sync_logs migration tx (%s): %w", day, err)
			}
			defer tx.Rollback()
			stmt, err := tx.PrepareContext(ctx, `
				INSERT OR IGNORE INTO sync_logs (username, client_name, client_version, os, sync_number, created_at, created_ns, legacy_id)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			`)
			if err != nil {
				return fmt.Errorf("prepare sync_logs migration (%s): %w", day, err)
			}
			defer stmt.Close()
			for _, r := range dayRows {
				if _, err := stmt.ExecContext(ctx, r.username, r.clientName, r.clientVersion, r.os, r.syncNumber, r.createdAt, r.createdNs, r.id); err != nil {
					return fmt.Errorf("insert migrated sync_logs (%s): %w", day, err)
				}
			}
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("commit sync_logs migration (%s): %w", day, err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) migrateLegacyPostHistory(ctx context.Context, fallbackNow time.Time, today string) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, username, url, title, excerpt, posted_at
		FROM post_history
		ORDER BY id ASC
	`)
	if err != nil {
		return fmt.Errorf("query legacy post_history: %w", err)
	}
	defer rows.Close()

	byDay := make(map[string][]legacyPostRow)
	for rows.Next() {
		var r legacyPostRow
		if err := rows.Scan(&r.id, &r.username, &r.url, &r.title, &r.excerpt, &r.postedAt); err != nil {
			return fmt.Errorf("scan legacy post_history: %w", err)
		}
		parsed, _ := parseTimestampUnixNano(r.postedAt, fallbackNow)
		day := dayForTime(parsed)
		r.postedNs = parsed.UnixNano()
		byDay[day] = append(byDay[day], r)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate legacy post_history: %w", err)
	}

	for _, day := range sortedMapKeys(byDay) {
		dayRows := byDay[day]
		if err := s.postPool.withWriteDB(ctx, day, day == today, func(db *sql.DB) error {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return fmt.Errorf("begin post_history migration tx (%s): %w", day, err)
			}
			defer tx.Rollback()
			stmt, err := tx.PrepareContext(ctx, `
				INSERT OR IGNORE INTO post_history (username, url, title, excerpt, posted_at, posted_ns, legacy_id)
				VALUES (?, ?, ?, ?, ?, ?, ?)
			`)
			if err != nil {
				return fmt.Errorf("prepare post_history migration (%s): %w", day, err)
			}
			defer stmt.Close()
			for _, r := range dayRows {
				if _, err := stmt.ExecContext(ctx, r.username, r.url, r.title, r.excerpt, r.postedAt, r.postedNs, r.id); err != nil {
					return fmt.Errorf("insert migrated post_history (%s): %w", day, err)
				}
			}
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("commit post_history migration (%s): %w", day, err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) dropLegacySplitTables(ctx context.Context, hasRead, hasSyncLogs, hasPost bool) error {
	var prevSecureDelete int
	if err := s.db.QueryRowContext(ctx, `PRAGMA secure_delete`).Scan(&prevSecureDelete); err != nil {
		return fmt.Errorf("read secure_delete pragma: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA secure_delete = ON`); err != nil {
		return fmt.Errorf("enable secure_delete pragma: %w", err)
	}
	defer func() {
		_, _ = s.db.ExecContext(ctx, fmt.Sprintf(`PRAGMA secure_delete = %d`, prevSecureDelete))
	}()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin drop legacy split tables tx: %w", err)
	}
	defer tx.Rollback()

	if hasRead {
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS read_history`); err != nil {
			return fmt.Errorf("drop legacy read_history: %w", err)
		}
	}
	if hasSyncLogs {
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS sync_logs`); err != nil {
			return fmt.Errorf("drop legacy sync_logs: %w", err)
		}
	}
	if hasPost {
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS post_history`); err != nil {
			return fmt.Errorf("drop legacy post_history: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit drop legacy split tables: %w", err)
	}

	if _, err := s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("checkpoint after dropping legacy tables: %w", err)
	}
	return nil
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
