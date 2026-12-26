package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"
)

// SessionTTL は WebUI セッションの絶対有効期限（30日・延長なし）や。
const SessionTTL = 30 * 24 * time.Hour

// Session は sessions テーブルの有効な 1 行分や。
type Session struct {
	Username  string
	CreatedAt time.Time
	ExpiresAt time.Time
}

func hashSessionToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// CreateSession はトークンの SHA-256 ハッシュだけを sessions テーブルへ保存するで。
// 同一ユーザーの複数セッション（複数端末）を許可する。
func (s *Store) CreateSession(ctx context.Context, rawToken, username string, ttl time.Duration) error {
	if rawToken == "" {
		return fmt.Errorf("session token is required")
	}
	if username == "" {
		return fmt.Errorf("session username is required")
	}
	if ttl <= 0 {
		return fmt.Errorf("session ttl must be positive")
	}
	now := nowFunc().UTC()
	expiresAt := now.Add(ttl)
	tokenHash := hashSessionToken(rawToken)

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	err := retryOnLockedErr(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO sessions (token_hash, username, created_at, expires_at)
			VALUES (?, ?, ?, ?)
		`, tokenHash, username, now.Format(time.RFC3339Nano), expiresAt.Format(time.RFC3339Nano))
		return err
	})
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// GetSession はトークンに対応する有効なセッションを返すで。
// 期限切れまたは時刻形式が不正な行はアクセス時に削除し、found=false を返す。
// 有効期限は絶対期限のため、取得しても延長しない。
func (s *Store) GetSession(ctx context.Context, rawToken string) (Session, bool, error) {
	if rawToken == "" {
		return Session{}, false, nil
	}
	tokenHash := hashSessionToken(rawToken)

	var username, createdRaw, expiresRaw string
	_, err := retryOnLocked(ctx, func() (struct{}, error) {
		return struct{}{}, s.db.QueryRowContext(ctx, `
			SELECT username, created_at, expires_at FROM sessions WHERE token_hash = ?
		`, tokenHash).Scan(&username, &createdRaw, &expiresRaw)
	})
	if err == sql.ErrNoRows {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, fmt.Errorf("get session: %w", err)
	}

	createdAt, cerr := time.Parse(time.RFC3339Nano, createdRaw)
	expiresAt, eerr := time.Parse(time.RFC3339Nano, expiresRaw)
	if cerr != nil || eerr != nil || !nowFunc().UTC().Before(expiresAt) {
		_ = s.deleteSessionByHash(ctx, tokenHash)
		return Session{}, false, nil
	}
	return Session{
		Username:  username,
		CreatedAt: createdAt,
		ExpiresAt: expiresAt,
	}, true, nil
}

// DeleteSession は指定トークンのセッション行を 1 件削除するで。
func (s *Store) DeleteSession(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	return s.deleteSessionByHash(ctx, hashSessionToken(rawToken))
}

func (s *Store) deleteSessionByHash(ctx context.Context, tokenHash string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	err := retryOnLockedErr(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return err
	})
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// DeleteSessionsByUser は指定ユーザーの全セッションを削除するで。
func (s *Store) DeleteSessionsByUser(ctx context.Context, username string) error {
	if username == "" {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	err := retryOnLockedErr(ctx, func() error {
		_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE username = ?`, username)
		return err
	})
	if err != nil {
		return fmt.Errorf("delete sessions for user: %w", err)
	}
	return nil
}
