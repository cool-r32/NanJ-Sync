package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// NGRuleKindWord / NGRuleKindID / NGRuleKindName / NGRuleKindWatchoi は NGルールの種類
// (WishList 22、ワッチョイは WishList 25 で追加): ワード (本文に部分一致)、ID (完全一致)、
// ネーム (名前を完全一致)、ワッチョイ (日付欄のワッチョイと完全一致)。
const (
	NGRuleKindWord    = "word"
	NGRuleKindID      = "id"
	NGRuleKindName    = "name"
	NGRuleKindWatchoi = "watchoi"
)

// MaxNGRules は1ユーザーあたりの NGルールの上限 (WishList 22)。
// 履歴の保持件数 (200件) に揃えている。
const MaxNGRules = 200

// NGRule は NGルール1件。
type NGRule struct {
	Kind      string
	Value     string
	CreatedAt string
}

// ListNGRules はユーザーの NGルールを種類・値の順で返す。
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

// MaxNGRuleValueRunes は NG ルール 1 件の値に許容する最大文字数 (rune)。
const MaxNGRuleValueRunes = 200

// hasForbiddenNGControl は NG ルール値・入力行に許可されない制御文字が含まれるか返す。
// 水平タブ (\t) 以外の C0 制御文字 (0x00〜0x1F) と DEL (0x7F) を拒否する。
func hasForbiddenNGControl(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\t') || r == 0x7F {
			return true
		}
	}
	return false
}

func isValidNGRuleKind(kind string) bool {
	switch kind {
	case NGRuleKindWord, NGRuleKindID, NGRuleKindName, NGRuleKindWatchoi:
		return true
	default:
		return false
	}
}

// AddNGRule は NGルールを1件追加する。
// 上限判定より先に既存重複を確認するため、200件登録済みでも同一ルールの再送信は冪等に成功する。
func (s *Store) AddNGRule(ctx context.Context, username, kind, value string) error {
	if !isValidNGRuleKind(kind) {
		return fmt.Errorf("unknown ng rule kind %q", kind)
	}
	if hasForbiddenNGControl(value) {
		return fmt.Errorf("ng rule value contains control character")
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("ng rule value is empty")
	}
	if utf8.RuneCountInString(value) > MaxNGRuleValueRunes {
		return fmt.Errorf("ng rule value exceeds %d characters", MaxNGRuleValueRunes)
	}
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRowContext(ctx, `
			SELECT 1 FROM ng_rules WHERE username = ? AND kind = ? AND value = ?
		`, username, kind, value).Scan(&exists)
		if err == nil {
			return nil
		}
		if err != sql.ErrNoRows {
			return fmt.Errorf("add ng rule: %w", err)
		}
		var count int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM ng_rules WHERE username = ?
		`, username).Scan(&count); err != nil {
			return fmt.Errorf("add ng rule: %w", err)
		}
		if count >= MaxNGRules {
			return fmt.Errorf("ng rule limit reached (%d)", MaxNGRules)
		}
		now := nowFunc().UTC().Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ng_rules (username, kind, value, created_at)
			VALUES (?, ?, ?, ?)
		`, username, kind, value, now); err != nil {
			return fmt.Errorf("add ng rule: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("add ng rule: %w", err)
		}
		return nil
	})
}

// DeleteNGRule は NGルールを1件消す。無いルールを消しても成功扱い。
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
