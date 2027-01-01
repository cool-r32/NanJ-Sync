package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// WithdrawTokenTTL はセルフ退会確認トークンの有効期限。
	WithdrawTokenTTL = 30 * time.Minute
	// WithdrawResendInterval は同一ユーザーへの退会確認メール再送制限間隔。
	WithdrawResendInterval = 60 * time.Second
)

var (
	// ErrWithdrawRateLimited は同一ユーザーへの 60 秒以内の再発行制限エラー。
	ErrWithdrawRateLimited = errors.New("withdraw token rate limited")
	// ErrWithdrawTokenInvalid はトークンが無効・期限切れ・使用済みのエラー。
	ErrWithdrawTokenInvalid = errors.New("withdraw token invalid or expired")
)

// WithdrawToken は withdraw_tokens テーブルの 1 行分。
// トークン平文・ハッシュ自体は外へ出さない。
type WithdrawToken struct {
	ID        int64
	Username  string
	Email     string
	ExpiresAt time.Time
	CreatedAt time.Time
	UsedAt    *time.Time
}

func hashWithdrawToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func generateWithdrawToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate withdraw token: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// IssueWithdrawToken はセルフ退会確認用の 32 バイト乱数トークンを発行し、
// SHA-256 ハッシュのみを withdraw_tokens へ保存する。
// 同一ユーザーで 60 秒以内に発行済みなら ErrWithdrawRateLimited を返す。
func (s *Store) IssueWithdrawToken(ctx context.Context, username, email string) (string, int64, error) {
	if username == "" {
		return "", 0, ErrUserNotFound
	}
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return "", 0, err
	}
	rawToken, err := generateWithdrawToken()
	if err != nil {
		return "", 0, err
	}
	tokenHash := hashWithdrawToken(rawToken)
	now := nowFunc().UTC()
	expiresAt := now.Add(WithdrawTokenTTL).Format(time.RFC3339Nano)
	createdAt := now.Format(time.RFC3339Nano)
	invalidatedAt := now.Add(-time.Second).Format(time.RFC3339Nano)

	id, err := withWriteTxResult(s, ctx, func(tx *sql.Tx) (int64, error) {
		var lastCreatedRaw string
		err := tx.QueryRowContext(ctx, `
			SELECT created_at FROM withdraw_tokens
			WHERE username = ?
			ORDER BY id DESC LIMIT 1
		`, username).Scan(&lastCreatedRaw)
		if err == nil {
			if lastCreated, perr := time.Parse(time.RFC3339Nano, lastCreatedRaw); perr == nil {
				if now.Sub(lastCreated) < WithdrawResendInterval {
					return 0, ErrWithdrawRateLimited
				}
			}
		} else if err != sql.ErrNoRows {
			return 0, fmt.Errorf("check withdraw token rate limit: %w", err)
		}

		// 再発行時は同一ユーザーの未使用トークンを失効させる。
		if _, err := tx.ExecContext(ctx, `
			UPDATE withdraw_tokens SET expires_at = ?
			WHERE username = ? AND used_at IS NULL
		`, invalidatedAt, username); err != nil {
			return 0, fmt.Errorf("invalidate previous withdraw tokens: %w", err)
		}

		res, err := tx.ExecContext(ctx, `
			INSERT INTO withdraw_tokens (username, email, token_hash, expires_at, created_at)
			VALUES (?, ?, ?, ?, ?)
		`, username, normEmail, tokenHash, expiresAt, createdAt)
		if err != nil {
			return 0, fmt.Errorf("insert withdraw token: %w", err)
		}
		tokenID, err := res.LastInsertId()
		if err != nil {
			return 0, fmt.Errorf("last insert id for withdraw token: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return 0, fmt.Errorf("commit withdraw token: %w", err)
		}
		return tokenID, nil
	})
	if err != nil {
		return "", 0, err
	}
	return rawToken, id, nil
}

// InvalidateWithdrawToken は指定した未使用トークンを失効させる（メール送信失敗時用）。
func (s *Store) InvalidateWithdrawToken(ctx context.Context, tokenID int64) error {
	invalidatedAt := nowFunc().UTC().Add(-time.Second).Format(time.RFC3339Nano)
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			UPDATE withdraw_tokens SET expires_at = ?
			WHERE id = ? AND used_at IS NULL
		`, invalidatedAt, tokenID); err != nil {
			return fmt.Errorf("invalidate withdraw token: %w", err)
		}
		return tx.Commit()
	})
}

func scanWithdrawToken(row *sql.Row) (WithdrawToken, error) {
	var rec WithdrawToken
	var expiresRaw, createdRaw string
	var usedRaw sql.NullString
	if err := row.Scan(
		&rec.ID,
		&rec.Username,
		&rec.Email,
		&expiresRaw,
		&createdRaw,
		&usedRaw,
	); err != nil {
		return WithdrawToken{}, err
	}
	var err error
	if rec.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiresRaw); err != nil {
		return WithdrawToken{}, fmt.Errorf("parse withdraw expires_at: %w", err)
	}
	if rec.CreatedAt, err = time.Parse(time.RFC3339Nano, createdRaw); err != nil {
		return WithdrawToken{}, fmt.Errorf("parse withdraw created_at: %w", err)
	}
	if usedRaw.Valid {
		t, err := time.Parse(time.RFC3339Nano, usedRaw.String)
		if err != nil {
			return WithdrawToken{}, fmt.Errorf("parse withdraw used_at: %w", err)
		}
		rec.UsedAt = &t
	}
	return rec, nil
}

// LookupActiveWithdrawToken は平文トークンを SHA-256 で照合し、未使用かつ期限内なら返す。
func (s *Store) LookupActiveWithdrawToken(ctx context.Context, rawToken string) (WithdrawToken, bool, error) {
	trimmed := strings.TrimSpace(rawToken)
	if len(trimmed) != 64 {
		return WithdrawToken{}, false, nil
	}
	tokenHash := hashWithdrawToken(trimmed)
	rec, err := retryOnLocked(ctx, func() (WithdrawToken, error) {
		row := s.db.QueryRowContext(ctx, `
			SELECT id, username, email, expires_at, created_at, used_at
			FROM withdraw_tokens
			WHERE token_hash = ?
		`, tokenHash)
		return scanWithdrawToken(row)
	})
	if err == sql.ErrNoRows {
		return WithdrawToken{}, false, nil
	}
	if err != nil {
		return WithdrawToken{}, false, fmt.Errorf("lookup withdraw token: %w", err)
	}
	if rec.UsedAt != nil || !nowFunc().UTC().Before(rec.ExpiresAt) {
		return WithdrawToken{}, false, nil
	}
	return rec, true, nil
}

// WithdrawUser はセルフ退会を単一のユーザー DB トランザクションで確定する。
// 管理者削除 (DeleteUser) と異なり、日次読み込み DB・日次書き込み DB の履歴ログには
// 一切触れず保持する。退会済みユーザー名は withdrawn_users へ記録し再取得を防ぐ。
func (s *Store) WithdrawUser(ctx context.Context, tokenID int64, username string) error {
	now := nowFunc().UTC()
	nowRaw := now.Format(time.RFC3339Nano)

	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `
			SELECT id, username, email, expires_at, created_at, used_at
			FROM withdraw_tokens
			WHERE id = ?
		`, tokenID)
		rec, err := scanWithdrawToken(row)
		if err == sql.ErrNoRows {
			return ErrWithdrawTokenInvalid
		}
		if err != nil {
			return fmt.Errorf("load withdraw token: %w", err)
		}
		if rec.Username != username || rec.UsedAt != nil || !now.Before(rec.ExpiresAt) {
			return ErrWithdrawTokenInvalid
		}

		var email sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE username = ?`, username).Scan(&email); err == sql.ErrNoRows {
			return ErrUserNotFound
		} else if err != nil {
			return fmt.Errorf("load user email for withdraw: %w", err)
		}
		if !email.Valid || rec.Email != email.String {
			return ErrWithdrawTokenInvalid
		}

		for _, table := range perUserTables {
			if _, err := tx.ExecContext(ctx,
				fmt.Sprintf(`DELETE FROM %s WHERE username = ?`, table), username); err != nil {
				return fmt.Errorf("withdraw delete %s: %w", table, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM email_codes WHERE username = ? OR (email = ? AND ? != '')
		`, username, email.String, email.String); err != nil {
			return fmt.Errorf("withdraw delete email_codes: %w", err)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE username = ?`, username)
		if err != nil {
			return fmt.Errorf("withdraw delete user: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("withdraw delete user rows: %w", err)
		}
		if affected == 0 {
			return ErrUserNotFound
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO withdrawn_users (username, collision_key, withdrawn_at)
			VALUES (?, ?, ?)
		`, username, UsernameCollisionKey(username), nowRaw); err != nil {
			return fmt.Errorf("record withdrawn user: %w", err)
		}
		// 日次読み込み DB・日次書き込み DB の履歴ログは保持するため
		// s.readPool.purgeUser / s.postPool.purgeUser は絶対に呼ばない。
		return tx.Commit()
	})
	if err != nil {
		return err
	}
	s.invalidateAuthCache(username)
	return nil
}
