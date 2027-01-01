package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
)

func openEmailCodesTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "email_codes.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestNormalizeEmail(t *testing.T) {
	valid := map[string]string{
		"Alice@Example.COM":       "alice@example.com",
		"  bob+tag@example.org  ": "bob+tag@example.org",
	}
	for in, want := range valid {
		got, err := NormalizeEmail(in)
		if err != nil || got != want {
			t.Errorf("NormalizeEmail(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	invalid := []string{
		"",
		"   ",
		"not-an-email",
		"@example.com",
		"alice@",
		"Alice <alice@example.com>",
		"<alice@example.com>",
		"alice@example.com\r\nBcc: evil@example.com",
		"alice@example.com\n",
		"alice@example.com\r",
		"alice bob@example.com",
	}
	for _, in := range invalid {
		if got, err := NormalizeEmail(in); !errors.Is(err, ErrInvalidEmail) {
			t.Errorf("NormalizeEmail(%q) = (%q, %v), want ErrInvalidEmail", in, got, err)
		}
	}
}

func TestMigrationAddsUsersEmailAndEmailCodes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy_users.db")
	db, err := driver.Open(path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	// users.email 列と email_codes テーブルが無い旧スキーマを模擬する。
	if _, err := db.Exec(`
		CREATE TABLE users (
			username TEXT PRIMARY KEY,
			password_hash BLOB NOT NULL,
			salt BLOB NOT NULL,
			is_admin INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL
		);
		INSERT INTO users (username, password_hash, salt, is_admin, created_at)
		VALUES
			('legacy1', X'01', X'02', 0, '2026-01-01T00:00:00Z'),
			('legacy2', X'01', X'02', 0, '2026-01-01T00:00:00Z');
	`); err != nil {
		t.Fatalf("seed legacy db: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open migrated db: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// 既存ユーザーは email=NULL（空文字）で移行され、複数 NULL が共存できること。
	for _, name := range []string{"legacy1", "legacy2"} {
		u, ok, err := st.GetUser(ctx, name)
		if err != nil || !ok || u.Email != "" {
			t.Fatalf("GetUser(%s) = %+v, %v, %v; want found with empty email", name, u, ok, err)
		}
	}
	var rawEmail sql.NullString
	if err := st.db.QueryRowContext(ctx, `SELECT email FROM users WHERE username = 'legacy1'`).Scan(&rawEmail); err != nil {
		t.Fatalf("scan raw email: %v", err)
	}
	if rawEmail.Valid {
		t.Fatalf("legacy1 email = %+v, want NULL", rawEmail)
	}

	// email_codes テーブルが作られていること。
	exists, err := tableExists(ctx, st.db, "email_codes")
	if err != nil || !exists {
		t.Fatalf("email_codes exists = %v, err = %v; want true", exists, err)
	}
}

func TestUserEmailCRUDAndUniqueness(t *testing.T) {
	st := openEmailCodesTestStore(t)
	ctx := context.Background()

	if err := st.CreateUserWithEmail(ctx, "alice", "alice-pw", "  Alice@Example.COM "); err != nil {
		t.Fatalf("CreateUserWithEmail(alice): %v", err)
	}
	// 大文字小文字違いの同一メールは重複エラーになること。
	if err := st.CreateUserWithEmail(ctx, "bob", "bob-pw", "alice@example.com"); !errors.Is(err, ErrEmailExists) {
		t.Fatalf("CreateUserWithEmail(dup email) = %v, want ErrEmailExists", err)
	}
	if err := st.CreateUserWithEmail(ctx, "bob", "bob-pw", "bob@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail(bob): %v", err)
	}
	// GetUserByEmail は大文字小文字を正規化して引けること。
	u, ok, err := st.GetUserByEmail(ctx, "ALICE@example.com")
	if err != nil || !ok || u.Username != "alice" || u.Email != "alice@example.com" {
		t.Fatalf("GetUserByEmail = %+v, %v, %v", u, ok, err)
	}
	// SetUserEmail は既存セッションを消さず、重複アドレスは拒否すること。
	if err := st.CreateSession(ctx, "sess-alice", "alice", SessionTTL); err != nil {
		t.Fatal(err)
	}
	if err := st.SetUserEmail(ctx, "alice", "bob@example.com"); !errors.Is(err, ErrEmailExists) {
		t.Fatalf("SetUserEmail(dup) = %v, want ErrEmailExists", err)
	}
	if err := st.SetUserEmail(ctx, "alice", "Alice.New@Example.com"); err != nil {
		t.Fatalf("SetUserEmail(new): %v", err)
	}
	if _, ok, _ := st.GetSession(ctx, "sess-alice"); !ok {
		t.Fatal("SetUserEmail revoked existing session")
	}
	if _, ok, _ := st.GetUserByEmail(ctx, "alice@example.com"); ok {
		t.Fatal("old email still resolves to alice")
	}
	u2, ok, err := st.GetUserByEmail(ctx, "alice.new@example.com")
	if err != nil || !ok || u2.Username != "alice" {
		t.Fatalf("GetUserByEmail(new) = %+v, %v, %v", u2, ok, err)
	}
}

func TestEmailCodeIssueVerifyAttemptsExpiryAndReissue(t *testing.T) {
	st := openEmailCodesTestStore(t)
	ctx := context.Background()

	origNow := nowFunc
	t.Cleanup(func() { nowFunc = origNow })
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return base }

	code1, err := st.IssueEmailCode(ctx, "Alice@Example.com", "alice", EmailCodePurposeSignup, "192.0.2.10")
	if err != nil {
		t.Fatalf("IssueEmailCode(1): %v", err)
	}
	if !regexp.MustCompile(`^\d{6}$`).MatchString(code1) {
		t.Fatalf("code1 = %q, want 6 digits", code1)
	}

	// 平文コードではなく SHA-256 ハッシュが保存されていること。
	var storedHash string
	if err := st.db.QueryRowContext(ctx, `SELECT code_hash FROM email_codes ORDER BY id DESC LIMIT 1`).Scan(&storedHash); err != nil {
		t.Fatalf("query code_hash: %v", err)
	}
	sum := sha256.Sum256([]byte(code1))
	if storedHash == code1 || storedHash != hex.EncodeToString(sum[:]) {
		t.Fatalf("storedHash = %q, want sha256 hex", storedHash)
	}

	// 60 秒以内の再発行は ErrCodeRateLimited。
	nowFunc = func() time.Time { return base.Add(59 * time.Second) }
	if _, err := st.IssueEmailCode(ctx, "alice@example.com", "alice", EmailCodePurposeSignup, "192.0.2.10"); !errors.Is(err, ErrCodeRateLimited) {
		t.Fatalf("reissue within 60s = %v, want ErrCodeRateLimited", err)
	}

	// 60 秒経過後の再発行は通り、旧コードは無効化されること。
	nowFunc = func() time.Time { return base.Add(60 * time.Second) }
	code2, err := st.IssueEmailCode(ctx, "alice@example.com", "alice", EmailCodePurposeSignup, "192.0.2.10")
	if err != nil {
		t.Fatalf("IssueEmailCode(2): %v", err)
	}
	if code1 != code2 {
		if _, err := st.VerifyEmailCode(ctx, "alice@example.com", EmailCodePurposeSignup, code1); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("verify old code1 = %v, want ErrCodeInvalid", err)
		}
	}

	// 試行上限 5 回を超過すると正しいコードでも ErrCodeExpired になること。
	nowFunc = func() time.Time { return base.Add(120 * time.Second) }
	code3, err := st.IssueEmailCode(ctx, "alice@example.com", "alice", EmailCodePurposeSignup, "192.0.2.10")
	if err != nil {
		t.Fatalf("IssueEmailCode(3): %v", err)
	}
	wrong := "000000"
	if code3 == wrong {
		wrong = "999999"
	}
	for i := 0; i < EmailCodeMaxAttempts; i++ {
		if _, err := st.VerifyEmailCode(ctx, "alice@example.com", EmailCodePurposeSignup, wrong); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("wrong attempt %d = %v, want ErrCodeInvalid", i+1, err)
		}
	}
	if _, err := st.VerifyEmailCode(ctx, "alice@example.com", EmailCodePurposeSignup, code3); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("verify after 5 failures = %v, want ErrCodeExpired", err)
	}

	// 30 分経過で期限切れになること。
	nowFunc = func() time.Time { return base.Add(180 * time.Second) }
	code4, err := st.IssueEmailCode(ctx, "alice@example.com", "alice", EmailCodePurposeSignup, "192.0.2.10")
	if err != nil {
		t.Fatalf("IssueEmailCode(4): %v", err)
	}
	nowFunc = func() time.Time { return base.Add(180*time.Second + EmailCodeTTL) }
	if _, err := st.VerifyEmailCode(ctx, "alice@example.com", EmailCodePurposeSignup, code4); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("verify at 30m expiry = %v, want ErrCodeExpired", err)
	}
}

func TestCompleteSignupResetAndEmailChange(t *testing.T) {
	st := openEmailCodesTestStore(t)
	ctx := context.Background()

	origNow := nowFunc
	t.Cleanup(func() { nowFunc = origNow })
	base := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return base }

	// 1. サインアップ：発行→IP 検索→照合→10 分以内なら作成成功＋再利用不可。
	code, err := st.IssueEmailCode(ctx, "carol@example.com", "carol", EmailCodePurposeSignup, "203.0.113.5")
	if err != nil {
		t.Fatalf("IssueEmailCode(signup): %v", err)
	}
	if _, ok, err := st.LatestActiveSignupCodeByIP(ctx, "203.0.113.99"); err != nil || ok {
		t.Fatalf("LatestActiveSignupCodeByIP(other IP) = ok:%v err:%v, want false", ok, err)
	}
	active, ok, err := st.LatestActiveSignupCodeByIP(ctx, "203.0.113.5")
	if err != nil || !ok || active.Username != "carol" || active.Email != "carol@example.com" {
		t.Fatalf("LatestActiveSignupCodeByIP = %+v, %v, %v", active, ok, err)
	}
	verified, err := st.VerifyEmailCode(ctx, "carol@example.com", EmailCodePurposeSignup, code)
	if err != nil || verified.VerifiedAt == nil {
		t.Fatalf("VerifyEmailCode(signup) = %+v, %v", verified, err)
	}
	// 10 分経過後は verified 受け渡しが無効になること。
	nowFunc = func() time.Time { return base.Add(EmailCodeVerifiedTTL) }
	if _, ok, err := st.LatestVerifiedSignupCode(ctx, "carol@example.com", "carol", "203.0.113.5"); err != nil || ok {
		t.Fatalf("LatestVerifiedSignupCode(after 10m) = ok:%v err:%v, want false", ok, err)
	}
	if err := st.CompleteSignup(ctx, verified.ID, "carol", "carol-pw", "carol@example.com", "203.0.113.5"); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("CompleteSignup(after 10m) = %v, want ErrCodeExpired", err)
	}
	// IP 不一致も弾かれること。
	nowFunc = func() time.Time { return base.Add(5 * time.Minute) }
	if _, ok, err := st.LatestVerifiedSignupCode(ctx, "carol@example.com", "carol", "203.0.113.99"); err != nil || ok {
		t.Fatalf("LatestVerifiedSignupCode(other IP) = ok:%v err:%v, want false", ok, err)
	}
	if err := st.CompleteSignup(ctx, verified.ID, "carol", "carol-pw", "carol@example.com", "203.0.113.99"); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("CompleteSignup(other IP) = %v, want ErrCodeExpired", err)
	}
	// 正常完了。
	if err := st.CompleteSignup(ctx, verified.ID, "carol", "carol-pw", "carol@example.com", "203.0.113.5"); err != nil {
		t.Fatalf("CompleteSignup: %v", err)
	}
	// 同じコードの再利用は不可。
	if err := st.ConsumeEmailCode(ctx, verified.ID); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("ConsumeEmailCode(already used) = %v, want ErrCodeExpired", err)
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "carol", "carol-pw"); err != nil || !ok {
		t.Fatalf("VerifyUserPassword(carol) = ok:%v err:%v", ok, err)
	}

	// 2. パスワード再設定：パスワード変更＋既存セッション破棄＋コード消費。
	if err := st.CreateSession(ctx, "carol-sess", "carol", SessionTTL); err != nil {
		t.Fatal(err)
	}
	resetCode, err := st.IssueEmailCode(ctx, "carol@example.com", "", EmailCodePurposeReset, "203.0.113.5")
	if err != nil {
		t.Fatalf("IssueEmailCode(reset): %v", err)
	}
	verifiedReset, err := st.VerifyEmailCode(ctx, "carol@example.com", EmailCodePurposeReset, resetCode)
	if err != nil {
		t.Fatalf("VerifyEmailCode(reset): %v", err)
	}
	if err := st.CompletePasswordReset(ctx, verifiedReset.ID, "carol", "carol-new-pw"); err != nil {
		t.Fatalf("CompletePasswordReset: %v", err)
	}
	if _, ok, _ := st.GetSession(ctx, "carol-sess"); ok {
		t.Fatal("carol session survived password reset")
	}
	if _, ok, _ := st.VerifyUserPassword(ctx, "carol", "carol-new-pw"); !ok {
		t.Fatal("carol new password did not take effect")
	}

	// 3. メールアドレス変更：セッション維持＋メールアドレス更新＋コード消費。
	if err := st.CreateSession(ctx, "carol-sess-2", "carol", SessionTTL); err != nil {
		t.Fatal(err)
	}
	changeCode, err := st.IssueEmailCode(ctx, "carol2@example.com", "carol", EmailCodePurposeChange, "203.0.113.5")
	if err != nil {
		t.Fatalf("IssueEmailCode(change): %v", err)
	}
	pending, ok, err := st.LatestActiveEmailChangeCode(ctx, "carol")
	if err != nil || !ok || pending.Email != "carol2@example.com" {
		t.Fatalf("LatestActiveEmailChangeCode = %+v, %v, %v", pending, ok, err)
	}
	// 別ユーザー名では検証できないこと。
	if _, err := st.VerifyEmailCodeForUser(ctx, "other", "carol2@example.com", EmailCodePurposeChange, changeCode); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("VerifyEmailCodeForUser(other) = %v, want ErrCodeExpired", err)
	}
	verifiedChange, err := st.VerifyEmailCodeForUser(ctx, "carol", "carol2@example.com", EmailCodePurposeChange, changeCode)
	if err != nil {
		t.Fatalf("VerifyEmailCodeForUser(carol): %v", err)
	}
	if err := st.CompleteEmailChange(ctx, verifiedChange.ID, "carol", "carol2@example.com"); err != nil {
		t.Fatalf("CompleteEmailChange: %v", err)
	}
	if _, ok, _ := st.GetSession(ctx, "carol-sess-2"); !ok {
		t.Fatal("carol session revoked by email change")
	}
	u, ok, err := st.GetUserByEmail(ctx, "carol2@example.com")
	if err != nil || !ok || u.Username != "carol" {
		t.Fatalf("GetUserByEmail(carol2) = %+v, %v, %v", u, ok, err)
	}
	if _, ok, _ := st.LatestActiveEmailChangeCode(ctx, "carol"); ok {
		t.Fatal("pending email change code still active after completion")
	}
}
