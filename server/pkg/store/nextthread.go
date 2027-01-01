package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
)

// NextThreadRetryWindow は次スレが見つからなかった場合に一括新着チェックで再探索を続ける期間。
const NextThreadRetryWindow = 14 * 24 * time.Hour

// ThreadNextLink は thread_next_links テーブルの 1 行。
type ThreadNextLink struct {
	SourceURL      string
	NextURL        string
	Resolved       bool
	AutoAdded      bool
	FirstCheckedAt string
	LastCheckedAt  string
}

// ShouldSearch はこの元スレに対して次スレ探索を実行すべきかどうかを返す。
// 既に解決済みなら常に false。forceRetry=true（単一スレ新着チェック）は未解決なら常に true。
// 一括新着チェック（forceRetry=false）では初回探索から NextThreadRetryWindow 以内のみ true。
func (l ThreadNextLink) ShouldSearch(now time.Time, forceRetry bool) bool {
	if l.Resolved {
		return false
	}
	if forceRetry || l.FirstCheckedAt == "" {
		return true
	}
	first, err := time.Parse(time.RFC3339Nano, l.FirstCheckedAt)
	if err != nil {
		return true
	}
	return now.Sub(first) <= NextThreadRetryWindow
}

// AutoNextOutcome は RegisterAutoNextThread の結果種別。
type AutoNextOutcome int

const (
	AutoNextSkipped AutoNextOutcome = iota
	AutoNextAdded
	AutoNextAlreadyFavorite
	AutoNextAlreadyTrashed
)

// AutoNextResult は次スレ自動登録の結果。
type AutoNextResult struct {
	Outcome     AutoNextOutcome
	NextURL     string
	ThreadTitle string
}

// ListThreadNextLinks は指定ユーザーの thread_next_links を source_url キーのマップで返す。
func (s *Store) ListThreadNextLinks(ctx context.Context, username string) (map[string]ThreadNextLink, error) {
	rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
		return s.db.QueryContext(ctx, `
			SELECT source_url, next_url, resolved, auto_added, first_checked_at, last_checked_at
			FROM thread_next_links
			WHERE username = ?
		`, username)
	})
	if err != nil {
		return nil, fmt.Errorf("query thread_next_links: %w", err)
	}
	defer rows.Close()

	out := make(map[string]ThreadNextLink)
	for rows.Next() {
		var l ThreadNextLink
		var resolved, autoAdded int64
		if err := rows.Scan(&l.SourceURL, &l.NextURL, &resolved, &autoAdded, &l.FirstCheckedAt, &l.LastCheckedAt); err != nil {
			return nil, fmt.Errorf("scan thread_next_link: %w", err)
		}
		l.Resolved = resolved != 0
		l.AutoAdded = autoAdded != 0
		out[l.SourceURL] = l
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate thread_next_links: %w", err)
	}
	return out, nil
}

// RecordNextThreadMiss は探索したが見つからなかった記録を保存する。
// 既に resolved=1 の行は上書きせず、first_checked_at は初回値を保持する。
func (s *Store) RecordNextThreadMiss(ctx context.Context, username, sourceURL string) error {
	sourceURL = strings.TrimSpace(sourceURL)
	if sourceURL == "" {
		return nil
	}
	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO thread_next_links (username, source_url, next_url, resolved, auto_added, first_checked_at, last_checked_at)
			VALUES (?, ?, '', 0, 0, ?, ?)
			ON CONFLICT(username, source_url) DO UPDATE SET
				last_checked_at = excluded.last_checked_at
			WHERE thread_next_links.resolved = 0
		`, username, sourceURL, nowStr, nowStr); err != nil {
			return fmt.Errorf("record next thread miss: %w", err)
		}
		return tx.Commit()
	})
}

func upsertResolvedNextLinkTx(ctx context.Context, tx *sql.Tx, username, sourceURL, nextURL string, autoAdded bool, nowStr string) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO thread_next_links (username, source_url, next_url, resolved, auto_added, first_checked_at, last_checked_at)
		VALUES (?, ?, ?, 1, ?, ?, ?)
		ON CONFLICT(username, source_url) DO UPDATE SET
			next_url = excluded.next_url,
			resolved = 1,
			auto_added = excluded.auto_added,
			last_checked_at = excluded.last_checked_at
	`, username, sourceURL, nextURL, boolToInt64(autoAdded), nowStr, nowStr)
	if err != nil {
		return fmt.Errorf("upsert resolved next link: %w", err)
	}
	return nil
}

func findThreadURLByCanonicalTx(ctx context.Context, tx *sql.Tx, table, username, targetURL string) (string, bool, error) {
	var exact string
	err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT url FROM %s WHERE username = ? AND url = ?`, table), username, targetURL).Scan(&exact)
	if err == nil {
		return exact, true, nil
	}
	if err != sql.ErrNoRows {
		return "", false, fmt.Errorf("check %s url: %w", table, err)
	}

	targetIdent := dat.CanonicalThreadIdentity(targetURL)
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT url FROM %s WHERE username = ?`, table), username)
	if err != nil {
		return "", false, fmt.Errorf("scan %s urls: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return "", false, fmt.Errorf("scan %s row: %w", table, err)
		}
		if dat.CanonicalThreadIdentity(u) == targetIdent {
			return u, true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", false, fmt.Errorf("iterate %s rows: %w", table, err)
	}
	return "", false, nil
}

// RegisterAutoNextThread は次スレを原子的に自動登録する。
//   - 元スレの星ランク（Dir）とフォルダ（Folder）を引き継ぐ。
//   - 既に threads にある場合は何も変更せず resolved=1, auto_added=0 を記録する。
//   - 既に deleted_threads（ゴミ箱）にある場合は絶対に復活させず resolved=1, auto_added=0 を記録する。
//   - 新規の場合は server_added=1, modified_sync=nextSync で追加し、clients.sync_number を進める。
func (s *Store) RegisterAutoNextThread(ctx context.Context, username, sourceURL, nextURL, title string, count int64) (AutoNextResult, error) {
	sourceURL = strings.TrimSpace(sourceURL)
	nextURL = strings.TrimSpace(nextURL)
	title = strings.TrimSpace(title)
	if sourceURL == "" || nextURL == "" || title == "" {
		return AutoNextResult{Outcome: AutoNextSkipped}, nil
	}
	if count < 0 {
		count = 0
	}
	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (AutoNextResult, error) {
		return s.registerAutoNextThreadTx(ctx, tx, username, sourceURL, nextURL, title, count)
	})
}

func (s *Store) registerAutoNextThreadTx(ctx context.Context, tx *sql.Tx, username, sourceURL, nextURL, title string, count int64) (AutoNextResult, error) {
	var srcDir, srcFolder string
	err := tx.QueryRowContext(ctx, `
		SELECT dir_name, folder FROM threads WHERE username = ? AND url = ?
	`, username, sourceURL).Scan(&srcDir, &srcFolder)
	if err == sql.ErrNoRows {
		return AutoNextResult{Outcome: AutoNextSkipped}, tx.Commit()
	}
	if err != nil {
		return AutoNextResult{}, fmt.Errorf("load source thread: %w", err)
	}

	var alreadyResolved int64
	var existingNext string
	err = tx.QueryRowContext(ctx, `
		SELECT resolved, next_url FROM thread_next_links WHERE username = ? AND source_url = ?
	`, username, sourceURL).Scan(&alreadyResolved, &existingNext)
	if err == nil && alreadyResolved != 0 {
		return AutoNextResult{Outcome: AutoNextSkipped, NextURL: existingNext}, tx.Commit()
	}
	if err != nil && err != sql.ErrNoRows {
		return AutoNextResult{}, fmt.Errorf("check existing next link: %w", err)
	}

	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)

	// 既にお気に入りにある場合（5ch ドメイン揺れを含む）。
	if favURL, found, err := findThreadURLByCanonicalTx(ctx, tx, "threads", username, nextURL); err != nil {
		return AutoNextResult{}, err
	} else if found {
		if err := upsertResolvedNextLinkTx(ctx, tx, username, sourceURL, favURL, false, nowStr); err != nil {
			return AutoNextResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return AutoNextResult{}, fmt.Errorf("commit tx: %w", err)
		}
		return AutoNextResult{Outcome: AutoNextAlreadyFavorite, NextURL: favURL, ThreadTitle: title}, nil
	}

	// ゴミ箱にあるスレは絶対に自動復活させず、解決済みとして記録する。
	if trashURL, found, err := findThreadURLByCanonicalTx(ctx, tx, "deleted_threads", username, nextURL); err != nil {
		return AutoNextResult{}, err
	} else if found {
		if err := upsertResolvedNextLinkTx(ctx, tx, username, sourceURL, trashURL, false, nowStr); err != nil {
			return AutoNextResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return AutoNextResult{}, fmt.Errorf("commit tx: %w", err)
		}
		return AutoNextResult{Outcome: AutoNextAlreadyTrashed, NextURL: trashURL, ThreadTitle: title}, nil
	}

	currentSync, err := loadClientSync(ctx, tx, username)
	if err != nil {
		return AutoNextResult{}, err
	}
	nextSync := currentSync.Int64 + 1
	archived := boolToInt64(count >= 1000)
	dir := normalizeDirName(srcDir)

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO threads (
			username, url, title, dir_name, folder, archived,
			read_value, now_value, count_value, rt_value, pt_value,
			modified_sync, updated_at, server_added
		) VALUES (?, ?, ?, ?, ?, ?, 0, 0, ?, NULL, NULL, ?, ?, 1)
	`, username, nextURL, title, dir, srcFolder, archived, count, nextSync, nowStr); err != nil {
		return AutoNextResult{}, fmt.Errorf("insert auto next thread: %w", err)
	}
	if err := upsertResolvedNextLinkTx(ctx, tx, username, sourceURL, nextURL, true, nowStr); err != nil {
		return AutoNextResult{}, err
	}
	if err := bumpClientSync(ctx, tx, username, currentSync, nextSync, nowStr); err != nil {
		return AutoNextResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return AutoNextResult{}, fmt.Errorf("commit tx: %w", err)
	}
	return AutoNextResult{Outcome: AutoNextAdded, NextURL: nextURL, ThreadTitle: title}, nil
}
