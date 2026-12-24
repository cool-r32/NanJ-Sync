package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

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

// AddNGRule は NGルールを1件追加するんや。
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
	return retryOnLockedErr(ctx, func() error {
		var count int
		if err := s.db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM ng_rules WHERE username = ?
		`, username).Scan(&count); err != nil {
			return fmt.Errorf("add ng rule: %w", err)
		}
		if count >= MaxNGRules {
			return fmt.Errorf("ng rule limit reached (%d)", MaxNGRules)
		}
		now := nowFunc().UTC().Format(time.RFC3339Nano)
		if _, err := s.db.ExecContext(ctx, `
			INSERT OR IGNORE INTO ng_rules (username, kind, value, created_at)
			VALUES (?, ?, ?, ?)
		`, username, kind, value, now); err != nil {
			return fmt.Errorf("add ng rule: %w", err)
		}
		return nil
	})
}

// DeleteNGRule は NGルールを1件消すんや。無いルールを消しても成功扱いや。
func (s *Store) DeleteNGRule(ctx context.Context, username, kind, value string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	err := retryOnLockedErr(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `
			DELETE FROM ng_rules WHERE username = ? AND kind = ? AND value = ?
		`, username, kind, value)
		return err
	})
	if err != nil {
		return fmt.Errorf("delete ng rule: %w", err)
	}
	return nil
}
