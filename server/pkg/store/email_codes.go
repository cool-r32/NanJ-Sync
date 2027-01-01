package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	EmailCodePurposeSignup = "signup"
	EmailCodePurposeReset  = "reset"
	EmailCodePurposeChange = "change"

	EmailCodeTTL            = 30 * time.Minute
	EmailCodeVerifiedTTL    = 10 * time.Minute
	EmailCodeResendInterval = 60 * time.Second
	EmailCodeMaxAttempts    = 5
)

var (
	// ErrCodeRateLimited は同一メールアドレスへの 60 秒以内の再発行制限エラー。
	ErrCodeRateLimited = errors.New("email code rate limited")
	// ErrCodeInvalid は入力されたコードが一致しないときのエラー。
	ErrCodeInvalid = errors.New("email code invalid")
	// ErrCodeExpired はコードの期限切れ・試行上限超過・無効化済み・使用済みのエラー。
	ErrCodeExpired = errors.New("email code expired or invalidated")
)

// EmailCode は email_codes テーブルの 1 行分。
// コードの平文・ハッシュ自体は外へ出さない。
type EmailCode struct {
	ID         int64
	Email      string
	Username   string
	Purpose    string
	IP         string
	ExpiresAt  time.Time
	Attempts   int
	CreatedAt  time.Time
	VerifiedAt *time.Time
	UsedAt     *time.Time
}

func validEmailCodePurpose(purpose string) bool {
	switch purpose {
	case EmailCodePurposeSignup, EmailCodePurposeReset, EmailCodePurposeChange:
		return true
	default:
		return false
	}
}

func hashEmailCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func generateSixDigitCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("generate email code: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// IssueEmailCode は 6 桁の確認コードを発行して SHA-256 ハッシュを保存する。
// 同一メールアドレス・同一用途で 60 秒以内に発行済みなら ErrCodeRateLimited を返す。
// 再発行時は同一メール・同一用途の未使用コードを無効化してから新しい行を作る。
func (s *Store) IssueEmailCode(ctx context.Context, email, username, purpose, ip string) (string, error) {
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return "", err
	}
	if !validEmailCodePurpose(purpose) {
		return "", fmt.Errorf("invalid email code purpose: %q", purpose)
	}
	rawCode, err := generateSixDigitCode()
	if err != nil {
		return "", err
	}
	codeHash := hashEmailCode(rawCode)
	now := nowFunc().UTC()
	expiresAt := now.Add(EmailCodeTTL)
	invalidatedAt := now.Add(-time.Second).Format(time.RFC3339Nano)
	userVal := sql.NullString{String: username, Valid: username != ""}

	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		var lastCreatedRaw string
		err := tx.QueryRowContext(ctx, `
			SELECT created_at FROM email_codes
			WHERE email = ? AND purpose = ?
			ORDER BY id DESC LIMIT 1
		`, normEmail, purpose).Scan(&lastCreatedRaw)
		if err == nil {
			if lastCreated, perr := time.Parse(time.RFC3339Nano, lastCreatedRaw); perr == nil {
				if now.Sub(lastCreated) < EmailCodeResendInterval {
					return ErrCodeRateLimited
				}
			}
		} else if err != sql.ErrNoRows {
			return fmt.Errorf("check email code rate limit: %w", err)
		}

		// 再発行時は同一メール・同一用途の未使用コードを無効化する。
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_codes SET expires_at = ?
			WHERE email = ? AND purpose = ? AND used_at IS NULL
		`, invalidatedAt, normEmail, purpose); err != nil {
			return fmt.Errorf("invalidate previous email codes: %w", err)
		}
		// メールアドレス変更は同一ユーザーの別アドレス宛て未完了コードも無効化して
		// 最新の変更請求だけを有効に保つ。
		if purpose == EmailCodePurposeChange && username != "" {
			if _, err := tx.ExecContext(ctx, `
				UPDATE email_codes SET expires_at = ?
				WHERE username = ? AND purpose = ? AND used_at IS NULL
			`, invalidatedAt, username, purpose); err != nil {
				return fmt.Errorf("invalidate previous user change codes: %w", err)
			}
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO email_codes (email, username, code_hash, purpose, ip, expires_at, attempts, created_at)
			VALUES (?, ?, ?, ?, ?, ?, 0, ?)
		`, normEmail, userVal, codeHash, purpose, ip, expiresAt.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("insert email code: %w", err)
		}
		return tx.Commit()
	})
	if err != nil {
		return "", err
	}
	return rawCode, nil
}

// VerifyEmailCode は最新コードと照合し、試行回数を数えて 5 回で無効化する。
// 一致したら verified_at を記録して該当行を返す。
func (s *Store) VerifyEmailCode(ctx context.Context, email, purpose, code string) (EmailCode, error) {
	return s.verifyEmailCode(ctx, "", email, purpose, code)
}

// VerifyEmailCodeForUser は指定ユーザーに紐づく最新コード（change 用途など）と照合する。
func (s *Store) VerifyEmailCodeForUser(ctx context.Context, username, email, purpose, code string) (EmailCode, error) {
	return s.verifyEmailCode(ctx, username, email, purpose, code)
}

func (s *Store) verifyEmailCode(ctx context.Context, username, email, purpose, code string) (EmailCode, error) {
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return EmailCode{}, ErrCodeExpired
	}
	if !validEmailCodePurpose(purpose) {
		return EmailCode{}, ErrCodeExpired
	}
	trimmedCode := strings.TrimSpace(code)
	presentedHash := hashEmailCode(trimmedCode)
	now := nowFunc().UTC()

	return withWriteTxResult(s, ctx, func(tx *sql.Tx) (EmailCode, error) {
		var row *sql.Row
		if username != "" {
			row = tx.QueryRowContext(ctx, `
				SELECT id, email, username, code_hash, purpose, ip, expires_at, attempts, created_at, verified_at, used_at
				FROM email_codes
				WHERE email = ? AND purpose = ? AND username = ?
				ORDER BY id DESC LIMIT 1
			`, normEmail, purpose, username)
		} else {
			row = tx.QueryRowContext(ctx, `
				SELECT id, email, username, code_hash, purpose, ip, expires_at, attempts, created_at, verified_at, used_at
				FROM email_codes
				WHERE email = ? AND purpose = ?
				ORDER BY id DESC LIMIT 1
			`, normEmail, purpose)
		}
		rec, storedHash, err := scanEmailCodeWithHash(row)
		if err == sql.ErrNoRows {
			return EmailCode{}, ErrCodeExpired
		}
		if err != nil {
			return EmailCode{}, fmt.Errorf("load email code: %w", err)
		}
		if rec.UsedAt != nil || rec.Attempts >= EmailCodeMaxAttempts || !now.Before(rec.ExpiresAt) {
			return EmailCode{}, ErrCodeExpired
		}
		if subtle.ConstantTimeCompare([]byte(storedHash), []byte(presentedHash)) != 1 {
			if _, err := tx.ExecContext(ctx, `
				UPDATE email_codes SET attempts = attempts + 1 WHERE id = ?
			`, rec.ID); err != nil {
				return EmailCode{}, fmt.Errorf("increment email code attempts: %w", err)
			}
			if err := tx.Commit(); err != nil {
				return EmailCode{}, fmt.Errorf("commit email code attempt: %w", err)
			}
			return EmailCode{}, ErrCodeInvalid
		}
		verifiedRaw := now.Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_codes SET verified_at = ? WHERE id = ?
		`, verifiedRaw, rec.ID); err != nil {
			return EmailCode{}, fmt.Errorf("mark email code verified: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return EmailCode{}, fmt.Errorf("commit email code verify: %w", err)
		}
		v := now
		rec.VerifiedAt = &v
		return rec, nil
	})
}

// ConsumeEmailCode は指定コードに used_at を打って再利用不可にする。
func (s *Store) ConsumeEmailCode(ctx context.Context, id int64) error {
	nowRaw := nowFunc().UTC().Format(time.RFC3339Nano)
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			UPDATE email_codes SET used_at = ? WHERE id = ? AND used_at IS NULL
		`, nowRaw, id)
		if err != nil {
			return fmt.Errorf("consume email code: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("consume email code rows: %w", err)
		}
		if affected == 0 {
			return ErrCodeExpired
		}
		return tx.Commit()
	})
}

// LatestActiveSignupCodeByIP は指定 IP に紐づく最新の有効な（期限内・未使用・試行上限未満）
// signup コード行を返す（GET /signup/verify 用）。
func (s *Store) LatestActiveSignupCodeByIP(ctx context.Context, ip string) (EmailCode, bool, error) {
	if ip == "" {
		return EmailCode{}, false, nil
	}
	now := nowFunc().UTC()
	rec, err := retryOnLocked(ctx, func() (EmailCode, error) {
		row := s.db.QueryRowContext(ctx, `
			SELECT id, email, username, code_hash, purpose, ip, expires_at, attempts, created_at, verified_at, used_at
			FROM email_codes
			WHERE purpose = ? AND ip = ? AND used_at IS NULL
			ORDER BY id DESC LIMIT 1
		`, EmailCodePurposeSignup, ip)
		c, _, err := scanEmailCodeWithHash(row)
		return c, err
	})
	if err == sql.ErrNoRows {
		return EmailCode{}, false, nil
	}
	if err != nil {
		return EmailCode{}, false, fmt.Errorf("latest signup code by ip: %w", err)
	}
	if rec.UsedAt != nil || rec.Attempts >= EmailCodeMaxAttempts || !now.Before(rec.ExpiresAt) {
		return EmailCode{}, false, nil
	}
	return rec, true, nil
}

// LatestVerifiedSignupCode は verified_at から 10 分以内で未使用、かつ email/username/ip が
// 一致する最新の signup コード行を返す（POST /signup/password 用）。
func (s *Store) LatestVerifiedSignupCode(ctx context.Context, email, username, ip string) (EmailCode, bool, error) {
	normEmail, err := NormalizeEmail(email)
	if err != nil || username == "" || ip == "" {
		return EmailCode{}, false, nil
	}
	now := nowFunc().UTC()
	rec, err := retryOnLocked(ctx, func() (EmailCode, error) {
		row := s.db.QueryRowContext(ctx, `
			SELECT id, email, username, code_hash, purpose, ip, expires_at, attempts, created_at, verified_at, used_at
			FROM email_codes
			WHERE purpose = ? AND email = ? AND username = ? AND ip = ?
			  AND verified_at IS NOT NULL AND used_at IS NULL
			ORDER BY id DESC LIMIT 1
		`, EmailCodePurposeSignup, normEmail, username, ip)
		c, _, err := scanEmailCodeWithHash(row)
		return c, err
	})
	if err == sql.ErrNoRows {
		return EmailCode{}, false, nil
	}
	if err != nil {
		return EmailCode{}, false, fmt.Errorf("latest verified signup code: %w", err)
	}
	if rec.UsedAt != nil || rec.VerifiedAt == nil || rec.Attempts >= EmailCodeMaxAttempts {
		return EmailCode{}, false, nil
	}
	if !now.Before(rec.VerifiedAt.Add(EmailCodeVerifiedTTL)) {
		return EmailCode{}, false, nil
	}
	return rec, true, nil
}

// LatestActiveEmailChangeCode はログイン中ユーザーに紐づく最新の有効な（期限内・未使用）
// メールアドレス変更コード行を返す（設定画面での入力欄表示判定用）。
func (s *Store) LatestActiveEmailChangeCode(ctx context.Context, username string) (EmailCode, bool, error) {
	if username == "" {
		return EmailCode{}, false, nil
	}
	now := nowFunc().UTC()
	rec, err := retryOnLocked(ctx, func() (EmailCode, error) {
		row := s.db.QueryRowContext(ctx, `
			SELECT id, email, username, code_hash, purpose, ip, expires_at, attempts, created_at, verified_at, used_at
			FROM email_codes
			WHERE purpose = ? AND username = ? AND used_at IS NULL
			ORDER BY id DESC LIMIT 1
		`, EmailCodePurposeChange, username)
		c, _, err := scanEmailCodeWithHash(row)
		return c, err
	})
	if err == sql.ErrNoRows {
		return EmailCode{}, false, nil
	}
	if err != nil {
		return EmailCode{}, false, fmt.Errorf("latest email change code: %w", err)
	}
	if rec.UsedAt != nil || rec.Attempts >= EmailCodeMaxAttempts || !now.Before(rec.ExpiresAt) {
		return EmailCode{}, false, nil
	}
	return rec, true, nil
}

// CompleteSignup は検証済み招待コードの使用済み化とメールアドレス付き一般ユーザーの
// 作成を同一トランザクションで原子的に実行する。
func (s *Store) CompleteSignup(ctx context.Context, codeID int64, username, password, email, ip string) error {
	return s.CompleteSignupWithLimit(ctx, codeID, username, password, email, ip, 0, nil)
}

// CompleteSignupWithLimit は登録ユーザー上限を同一トランザクション内で検査しつつ
// サインアップを完了する。maxUsers <= 0 のときは上限検査を行わない。
func (s *Store) CompleteSignupWithLimit(ctx context.Context, codeID int64, username, password, email, ip string, maxUsers int, isEnvCollision func(string) bool) error {
	if !ValidUsername(username) {
		return ErrInvalidUsername
	}
	if password == "" {
		return fmt.Errorf("password is required")
	}
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	salt, err := newSalt()
	if err != nil {
		return err
	}
	hash, err := hashPasswordCtx(ctx, password, salt)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	now := nowFunc().UTC()
	nowRaw := now.Format(time.RFC3339Nano)

	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `
			SELECT id, email, username, code_hash, purpose, ip, expires_at, attempts, created_at, verified_at, used_at
			FROM email_codes WHERE id = ?
		`, codeID)
		rec, _, err := scanEmailCodeWithHash(row)
		if err == sql.ErrNoRows {
			return ErrCodeExpired
		}
		if err != nil {
			return fmt.Errorf("load signup code: %w", err)
		}
		if rec.Purpose != EmailCodePurposeSignup || rec.Email != normEmail || rec.Username != username || rec.IP != ip ||
			rec.UsedAt != nil || rec.VerifiedAt == nil || rec.Attempts >= EmailCodeMaxAttempts ||
			!now.Before(rec.VerifiedAt.Add(EmailCodeVerifiedTTL)) {
			return ErrCodeExpired
		}
		if err := s.createUserRowTx(ctx, tx, username, hash, salt, 0, sql.NullString{String: normEmail, Valid: true}, true, maxUsers, isEnvCollision); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE email_codes SET used_at = ? WHERE id = ? AND used_at IS NULL
		`, nowRaw, codeID)
		if err != nil {
			return fmt.Errorf("consume signup code: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("consume signup code rows: %w", err)
		}
		if affected == 0 {
			return ErrCodeExpired
		}
		return tx.Commit()
	})
	if err != nil {
		if errors.Is(err, ErrUserExists) || errors.Is(err, ErrUsernameCollision) ||
			errors.Is(err, ErrUsernameWithdrawn) || errors.Is(err, ErrUserLimitReached) ||
			errors.Is(err, ErrEmailExists) || errors.Is(err, ErrCodeExpired) {
			return err
		}
		if isUniqueConstraintError(err) {
			return ErrUserExists
		}
		return fmt.Errorf("complete signup: %w", err)
	}
	s.invalidateAuthCache(username)
	return nil
}

// CompletePasswordReset は検証済み再設定コードの使用済み化・パスワード更新・
// 全セッション破棄を同一トランザクションで原子的に実行する。
func (s *Store) CompletePasswordReset(ctx context.Context, codeID int64, username, password string) error {
	if password == "" {
		return fmt.Errorf("password is required")
	}
	salt, err := newSalt()
	if err != nil {
		return err
	}
	hash, err := hashPasswordCtx(ctx, password, salt)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	nowRaw := nowFunc().UTC().Format(time.RFC3339Nano)

	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE email_codes SET used_at = ?
			WHERE id = ? AND purpose = ? AND verified_at IS NOT NULL AND used_at IS NULL
		`, nowRaw, codeID, EmailCodePurposeReset)
		if err != nil {
			return fmt.Errorf("consume reset code: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("consume reset code rows: %w", err)
		}
		if affected == 0 {
			return ErrCodeExpired
		}
		uRes, err := tx.ExecContext(ctx, `
			UPDATE users SET password_hash = ?, salt = ? WHERE username = ?
		`, hash, salt, username)
		if err != nil {
			return fmt.Errorf("update user password: %w", err)
		}
		uAffected, err := uRes.RowsAffected()
		if err != nil {
			return fmt.Errorf("update user password rows: %w", err)
		}
		if uAffected == 0 {
			return ErrUserNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE username = ?`, username); err != nil {
			return fmt.Errorf("revoke user sessions: %w", err)
		}
		return tx.Commit()
	})
	if err != nil {
		return err
	}
	s.invalidateAuthCache(username)
	return nil
}

// CompleteEmailChange は検証済み変更コードの使用済み化と users.email の書き換えを
// 同一トランザクションで原子的に実行する（セッションは維持する）。
func (s *Store) CompleteEmailChange(ctx context.Context, codeID int64, username, email string) error {
	normEmail, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	nowRaw := nowFunc().UTC().Format(time.RFC3339Nano)

	err = s.withWriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE email_codes SET used_at = ?
			WHERE id = ? AND purpose = ? AND username = ? AND email = ?
			  AND verified_at IS NOT NULL AND used_at IS NULL
		`, nowRaw, codeID, EmailCodePurposeChange, username, normEmail)
		if err != nil {
			return fmt.Errorf("consume change code: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("consume change code rows: %w", err)
		}
		if affected == 0 {
			return ErrCodeExpired
		}
		if err := s.setUserEmailTx(ctx, tx, username, normEmail); err != nil {
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		return err
	}
	s.invalidateAuthCache(username)
	return nil
}

func scanEmailCodeWithHash(row *sql.Row) (EmailCode, string, error) {
	var rec EmailCode
	var username sql.NullString
	var codeHash string
	var expiresRaw, createdRaw string
	var verifiedRaw, usedRaw sql.NullString
	if err := row.Scan(
		&rec.ID,
		&rec.Email,
		&username,
		&codeHash,
		&rec.Purpose,
		&rec.IP,
		&expiresRaw,
		&rec.Attempts,
		&createdRaw,
		&verifiedRaw,
		&usedRaw,
	); err != nil {
		return EmailCode{}, "", err
	}
	rec.Username = username.String
	var err error
	if rec.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiresRaw); err != nil {
		return EmailCode{}, "", fmt.Errorf("parse expires_at: %w", err)
	}
	if rec.CreatedAt, err = time.Parse(time.RFC3339Nano, createdRaw); err != nil {
		return EmailCode{}, "", fmt.Errorf("parse created_at: %w", err)
	}
	if verifiedRaw.Valid {
		t, err := time.Parse(time.RFC3339Nano, verifiedRaw.String)
		if err != nil {
			return EmailCode{}, "", fmt.Errorf("parse verified_at: %w", err)
		}
		rec.VerifiedAt = &t
	}
	if usedRaw.Valid {
		t, err := time.Parse(time.RFC3339Nano, usedRaw.String)
		if err != nil {
			return EmailCode{}, "", fmt.Errorf("parse used_at: %w", err)
		}
		rec.UsedAt = &t
	}
	return rec, codeHash, nil
}
