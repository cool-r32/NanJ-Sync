package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/romtenma/monasync/pkg/dat"
)

// MaxReplyLookbackDays は返信検出で過去の日次書き込み DB を横断参照する上限日数。
const MaxReplyLookbackDays = 90

func normalizeReplyNumbers(nums []int) []int {
	if len(nums) == 0 {
		return nil
	}
	seen := make(map[int]bool, len(nums))
	out := make([]int, 0, len(nums))
	for _, n := range nums {
		if n >= 1 && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Ints(out)
	return out
}

func encodeReplyNumbers(nums []int) string {
	norm := normalizeReplyNumbers(nums)
	if len(norm) == 0 {
		return ""
	}
	parts := make([]string, len(norm))
	for i, n := range norm {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}

func parseReplyNumbers(raw string) []int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	nums := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err == nil && n >= 1 {
			nums = append(nums, n)
		}
	}
	return normalizeReplyNumbers(nums)
}

// SetThreadReplies はユーザー DB の thread_replies テーブルに検出済み返信レス番号を保存する。
// 空スライス時は行を削除し（元から無ければ書かない）、値が変わらない場合も書き込みを省く。
func (s *Store) SetThreadReplies(ctx context.Context, username, threadURL string, replyNumbers []int) error {
	threadURL = strings.TrimSpace(threadURL)
	if username == "" || threadURL == "" {
		return nil
	}
	encoded := encodeReplyNumbers(replyNumbers)

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var current string
	err := retryOnLockedErr(ctx, func() error {
		return s.db.QueryRowContext(ctx, `
			SELECT reply_res FROM thread_replies WHERE username = ? AND url = ?
		`, username, threadURL).Scan(&current)
	})
	if err == sql.ErrNoRows {
		if encoded == "" {
			return nil
		}
	} else if err != nil {
		return fmt.Errorf("load thread replies: %w", err)
	} else if current == encoded {
		return nil
	}

	if encoded == "" {
		if _, err := retryOnLocked(ctx, func() (sql.Result, error) {
			return s.db.ExecContext(ctx, `
				DELETE FROM thread_replies WHERE username = ? AND url = ?
			`, username, threadURL)
		}); err != nil {
			return fmt.Errorf("delete thread replies: %w", err)
		}
		return nil
	}

	nowStr := nowFunc().UTC().Format(time.RFC3339Nano)
	if _, err := retryOnLocked(ctx, func() (sql.Result, error) {
		return s.db.ExecContext(ctx, `
			INSERT INTO thread_replies (username, url, reply_res, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(username, url) DO UPDATE SET
				reply_res = excluded.reply_res,
				updated_at = excluded.updated_at
		`, username, threadURL, encoded, nowStr)
	}); err != nil {
		return fmt.Errorf("upsert thread replies: %w", err)
	}
	return nil
}

// replyLookbackMinDay は対象スレ群の作成日と直近 MaxReplyLookbackDays 日から
// 参照すべき最古の日次 DB 日付（YYYY-MM-DD）を算出する。
func replyLookbackMinDay(threadURLs []string) string {
	cutoff := dayForTime(nowFunc().AddDate(0, 0, -MaxReplyLookbackDays))
	if len(threadURLs) == 0 {
		return cutoff
	}
	oldestCreated := ""
	for _, u := range threadURLs {
		sec, ok := dat.ThreadCreatedUnix(u)
		if !ok {
			// 作成日が URL から分からないスレが 1 件でもあれば下限は cutoff のみ。
			return cutoff
		}
		// タイムゾーン差を考慮して前日 (-24h) を下限とする。
		day := dayForTime(time.Unix(sec, 0).Add(-24 * time.Hour))
		if oldestCreated == "" || day < oldestCreated {
			oldestCreated = day
		}
	}
	if oldestCreated > cutoff {
		return oldestCreated
	}
	return cutoff
}

// ListUserThreadPostNumbers は単一スレにおけるユーザーの確定済みレス番号一覧（post_number > 0）を
// 日次書き込み DB から集約して昇順・重複除去で返す。
func (s *Store) ListUserThreadPostNumbers(ctx context.Context, username, threadURL string) ([]int, error) {
	if username == "" || strings.TrimSpace(threadURL) == "" {
		return nil, nil
	}
	byID, err := s.ListUserPostNumbersByThreads(ctx, username, []string{threadURL})
	if err != nil {
		return nil, err
	}
	return byID[dat.CanonicalThreadIdentity(threadURL)], nil
}

// ListUserPostNumbersByThreads は複数スレ分の確定済みレス番号（post_number > 0）を
// 日次書き込み DB の 1 パス走査で集約し、正規化スレ識別キー -> 昇順レス番号一覧 のマップで返す。
func (s *Store) ListUserPostNumbersByThreads(ctx context.Context, username string, threadURLs []string) (map[string][]int, error) {
	if username == "" || len(threadURLs) == 0 {
		return nil, nil
	}
	targets := make(map[string]bool, len(threadURLs))
	for _, u := range threadURLs {
		id := dat.CanonicalThreadIdentity(u)
		if id != "" {
			targets[id] = true
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}

	minDay := replyLookbackMinDay(threadURLs)
	days, err := s.postPool.listDaysDesc()
	if err != nil {
		return nil, fmt.Errorf("list post dbs for replies: %w", err)
	}

	seenByID := make(map[string]map[int]bool)
	for _, day := range days {
		if day < minDay {
			break
		}
		if _, err := s.postPool.withExistingReadDBNoEvict(ctx, day, func(db *sql.DB) error {
			rows, err := retryOnLocked(ctx, func() (*sql.Rows, error) {
				return db.QueryContext(ctx, `
					SELECT url, post_number
					FROM post_history
					WHERE username = ? AND post_number > 0
				`, username)
			})
			if err != nil {
				return fmt.Errorf("query post_numbers (%s): %w", day, err)
			}
			defer rows.Close()
			for rows.Next() {
				var rawURL string
				var num int
				if err := rows.Scan(&rawURL, &num); err != nil {
					return fmt.Errorf("scan post_number (%s): %w", day, err)
				}
				if num < 1 {
					continue
				}
				id := dat.CanonicalThreadIdentity(rawURL)
				if !targets[id] {
					continue
				}
				set := seenByID[id]
				if set == nil {
					set = make(map[int]bool)
					seenByID[id] = set
				}
				set[num] = true
			}
			if err := rows.Err(); err != nil {
				return fmt.Errorf("iterate post_numbers (%s): %w", day, err)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}

	if len(seenByID) == 0 {
		return nil, nil
	}
	result := make(map[string][]int, len(seenByID))
	for id, set := range seenByID {
		nums := make([]int, 0, len(set))
		for n := range set {
			nums = append(nums, n)
		}
		sort.Ints(nums)
		result[id] = nums
	}
	return result, nil
}
