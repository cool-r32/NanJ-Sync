package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

var apiTokenFormatRe = regexp.MustCompile(`^[a-z2-7]{32}$`)

func TestAPIPasswordLifecycleAndPurposeIsolation(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.CreateUserWithEmail(ctx, "alice", "LoginPass!1234", "alice@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail: %v", err)
	}

	// 未発行状態: ログイン・同期 API ともにログイン用パスワードが通る。
	u, found, err := st.GetUser(ctx, "alice")
	if err != nil || !found {
		t.Fatalf("GetUser: found=%v err=%v", found, err)
	}
	if u.HasAPIPassword || u.APIPasswordIssuedAt != "" {
		t.Fatalf("unexpected initial api password meta: %+v", u)
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "alice", "LoginPass!1234"); err != nil || !ok {
		t.Fatalf("VerifyUserPassword (unissued) = %v, %v", ok, err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", "LoginPass!1234"); err != nil || !ok {
		t.Fatalf("VerifyUserAPIPassword (unissued) = %v, %v", ok, err)
	}

	// 発行: 32 文字の小文字 Base32 が返り、DB には平文が保存されない。
	token1, issuedAt1, err := st.IssueUserAPIPassword(ctx, "alice")
	if err != nil {
		t.Fatalf("IssueUserAPIPassword: %v", err)
	}
	if !apiTokenFormatRe.MatchString(token1) {
		t.Fatalf("token1 format invalid: %q", token1)
	}
	if _, err := time.Parse(time.RFC3339Nano, issuedAt1); err != nil {
		t.Fatalf("issuedAt1 invalid RFC3339Nano: %q (%v)", issuedAt1, err)
	}

	var storedHash, storedSalt []byte
	var storedIssuedAt string
	if err := st.db.QueryRowContext(ctx, `
		SELECT api_password_hash, api_password_salt, api_password_issued_at FROM users WHERE username = 'alice'
	`).Scan(&storedHash, &storedSalt, &storedIssuedAt); err != nil {
		t.Fatalf("inspect stored hash: %v", err)
	}
	if len(storedHash) != argonKeyLen || len(storedSalt) != argonSaltLen || storedIssuedAt != issuedAt1 {
		t.Fatalf("unexpected stored lengths: hash=%d salt=%d issuedAt=%q", len(storedHash), len(storedSalt), storedIssuedAt)
	}
	if bytes.Contains(storedHash, []byte(token1)) || bytes.Contains(storedSalt, []byte(token1)) {
		t.Fatalf("plaintext API password leaked into DB columns")
	}

	// 発行後: キャッシュ TTL 内でも即時分離される。
	if u2, ok, err := st.VerifyUserPassword(ctx, "alice", "LoginPass!1234"); err != nil || !ok || !u2.HasAPIPassword {
		t.Fatalf("VerifyUserPassword (issued, login pw) = %v, %v, meta=%+v", ok, err, u2)
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "alice", token1); err != nil || ok {
		t.Fatalf("VerifyUserPassword must reject API password: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", token1); err != nil || !ok {
		t.Fatalf("VerifyUserAPIPassword (issued, token1) = %v, %v", ok, err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", "LoginPass!1234"); err != nil || ok {
		t.Fatalf("VerifyUserAPIPassword must reject login password fallback: ok=%v err=%v", ok, err)
	}

	// 発行済みユーザーに対する IssueUserAPIPasswordIfUnset は既存値を変えず拒否する。
	if _, _, err := st.IssueUserAPIPasswordIfUnset(ctx, "alice"); !errors.Is(err, ErrAPIPasswordAlreadyIssued) {
		t.Fatalf("IssueUserAPIPasswordIfUnset(issued alice) = %v, want ErrAPIPasswordAlreadyIssued", err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", token1); err != nil || !ok {
		t.Fatalf("existing token1 must stay valid after rejected IssueUserAPIPasswordIfUnset")
	}

	// 再発行: 旧トークンはキャッシュ内でも即座に無効化され、新トークンのみ通る。
	token2, _, err := st.IssueUserAPIPassword(ctx, "alice")
	if err != nil {
		t.Fatalf("rotate IssueUserAPIPassword: %v", err)
	}
	if token2 == token1 || !apiTokenFormatRe.MatchString(token2) {
		t.Fatalf("unexpected rotated token: %q", token2)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", token1); err != nil || ok {
		t.Fatalf("old API token must fail immediately after rotate: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", token2); err != nil || !ok {
		t.Fatalf("new API token must succeed after rotate: ok=%v err=%v", ok, err)
	}

	// ログイン用パスワード変更・再設定でも API パスワードは維持される。
	if err := st.CreateSession(ctx, "sess-token-1", "alice", time.Hour); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := st.SetUserPassword(ctx, "alice", "NewLogin!5678"); err != nil {
		t.Fatalf("SetUserPassword: %v", err)
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "alice", "LoginPass!1234"); err != nil || ok {
		t.Fatalf("old login password must fail after SetUserPassword")
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "alice", "NewLogin!5678"); err != nil || !ok {
		t.Fatalf("new login password must succeed after SetUserPassword")
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", token2); err != nil || !ok {
		t.Fatalf("API token must survive SetUserPassword: ok=%v err=%v", ok, err)
	}

	code, err := st.IssueEmailCode(ctx, "alice@example.com", "", EmailCodePurposeReset, "203.0.113.1")
	if err != nil {
		t.Fatalf("IssueEmailCode: %v", err)
	}
	verified, err := st.VerifyEmailCode(ctx, "alice@example.com", EmailCodePurposeReset, code)
	if err != nil {
		t.Fatalf("VerifyEmailCode: %v", err)
	}
	if err := st.CompletePasswordReset(ctx, verified.ID, "alice", "ResetLogin!9012"); err != nil {
		t.Fatalf("CompletePasswordReset: %v", err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", token2); err != nil || !ok {
		t.Fatalf("API token must survive CompletePasswordReset: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.VerifyUserPassword(ctx, "alice", "NewLogin!5678"); err != nil || ok {
		t.Fatalf("previous login password must fail after CompletePasswordReset")
	}

	// 無効化: API パスワードが即座に失効し、ログイン用パスワード共用へ戻る。
	if err := st.RevokeUserAPIPassword(ctx, "alice"); err != nil {
		t.Fatalf("RevokeUserAPIPassword: %v", err)
	}
	u3, found, err := st.GetUser(ctx, "alice")
	if err != nil || !found || u3.HasAPIPassword || u3.APIPasswordIssuedAt != "" {
		t.Fatalf("unexpected meta after revoke: found=%v err=%v u=%+v", found, err, u3)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", token2); err != nil || ok {
		t.Fatalf("revoked API token must fail immediately: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "alice", "ResetLogin!9012"); err != nil || !ok {
		t.Fatalf("login password must work for sync API after revoke: ok=%v err=%v", ok, err)
	}

	// 存在しないユーザーへの操作は ErrUserNotFound。
	if _, _, err := st.IssueUserAPIPassword(ctx, "nobody"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("IssueUserAPIPassword(nobody) = %v, want ErrUserNotFound", err)
	}
	if err := st.RevokeUserAPIPassword(ctx, "nobody"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("RevokeUserAPIPassword(nobody) = %v, want ErrUserNotFound", err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "nobody", "whatever"); err != nil || ok {
		t.Fatalf("VerifyUserAPIPassword(nobody) = %v, %v; want false, nil", ok, err)
	}
}

func TestAPIPasswordRemovedOnDeleteAndWithdrawAndEncryptedDB(t *testing.T) {
	ctx := context.Background()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	st, err := OpenWithKey(filepath.Join(t.TempDir(), "enc.db"), key)
	if err != nil {
		t.Fatalf("OpenWithKey: %v", err)
	}
	defer st.Close()

	// 管理者削除ケース。
	if err := st.CreateUser(ctx, "bob", "BobPass!1234", false); err != nil {
		t.Fatalf("CreateUser bob: %v", err)
	}
	bobTok, _, err := st.IssueUserAPIPassword(ctx, "bob")
	if err != nil {
		t.Fatalf("IssueUserAPIPassword bob: %v", err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "bob", bobTok); err != nil || !ok {
		t.Fatalf("encrypted DB VerifyUserAPIPassword bob = %v, %v", ok, err)
	}
	if err := st.DeleteUser(ctx, "bob"); err != nil {
		t.Fatalf("DeleteUser bob: %v", err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "bob", bobTok); err != nil || ok {
		t.Fatalf("deleted user API token must fail: ok=%v err=%v", ok, err)
	}

	// セルフ退会ケース（履歴ログ保持 + users 行・API パスワード削除）。
	if err := st.CreateUserWithEmail(ctx, "carol", "CarolPass!1234", "carol@example.com"); err != nil {
		t.Fatalf("CreateUserWithEmail carol: %v", err)
	}
	carolTok, _, err := st.IssueUserAPIPassword(ctx, "carol")
	if err != nil {
		t.Fatalf("IssueUserAPIPassword carol: %v", err)
	}
	if err := st.RecordRead(ctx, "carol", "https://example.invalid/t/1/", "スレ1"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}
	rawTok, tokID, err := st.IssueWithdrawToken(ctx, "carol", "carol@example.com")
	if err != nil || rawTok == "" {
		t.Fatalf("IssueWithdrawToken: %v", err)
	}
	if err := st.WithdrawUser(ctx, tokID, "carol"); err != nil {
		t.Fatalf("WithdrawUser: %v", err)
	}
	if _, ok, err := st.VerifyUserAPIPassword(ctx, "carol", carolTok); err != nil || ok {
		t.Fatalf("withdrawn user API token must fail: ok=%v err=%v", ok, err)
	}
	reads, err := st.ListReadHistory(ctx, "carol", 10, 0)
	if err != nil || len(reads) != 1 {
		t.Fatalf("expected read history retained after withdraw, got len=%d err=%v", len(reads), err)
	}
}

func TestAPIPasswordLegacyDBMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	// api_password_* 列が存在しない旧 users スキーマを先に作る。
	st1, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	if err := st1.CreateUser(ctx, "dave", "DavePass!1234", false); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := st1.db.ExecContext(ctx, `
		CREATE TABLE users_old (
			username TEXT PRIMARY KEY,
			password_hash BLOB NOT NULL,
			salt BLOB NOT NULL,
			is_admin INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			email TEXT,
			post_enabled INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO users_old (username, password_hash, salt, is_admin, created_at, email, post_enabled)
		SELECT username, password_hash, salt, is_admin, created_at, email, post_enabled FROM users;
		DROP TABLE users;
		ALTER TABLE users_old RENAME TO users;
	`); err != nil {
		t.Fatalf("simulate legacy users schema: %v", err)
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}

	// 再オープン時に columnMigrations で 3 列が追加され、既存ユーザーは未発行状態になる。
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	defer st2.Close()

	u, found, err := st2.GetUser(ctx, "dave")
	if err != nil || !found {
		t.Fatalf("GetUser dave: found=%v err=%v", found, err)
	}
	if u.HasAPIPassword || u.APIPasswordIssuedAt != "" {
		t.Fatalf("migrated user must be unissued, got %+v", u)
	}
	if _, ok, err := st2.VerifyUserAPIPassword(ctx, "dave", "DavePass!1234"); err != nil || !ok {
		t.Fatalf("migrated unissued user must sync with login password: ok=%v err=%v", ok, err)
	}
}
