package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestUserCapacityLimitAndEnvExclusion(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "limit.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	isEnv := func(u string) bool {
		return UsernameCollisionKey(u) == UsernameCollisionKey("envadmin")
	}

	// .env 管理者と同名の残置行は人数に数えない。
	if err := st.CreateUserWithLimit(ctx, "envadmin", "Str0ng#Pass99", true, MaxRegisteredUsers, isEnv); err != nil {
		t.Fatalf("create envadmin residual: %v", err)
	}

	for i := 1; i <= MaxRegisteredUsers; i++ {
		name := fmt.Sprintf("user%02d", i)
		if err := st.CreateUserWithLimit(ctx, name, "Str0ng#Pass99", false, MaxRegisteredUsers, isEnv); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	count, err := st.CountRegisteredUsers(ctx, isEnv)
	if err != nil {
		t.Fatalf("CountRegisteredUsers: %v", err)
	}
	if count != MaxRegisteredUsers {
		t.Fatalf("count = %d, want %d", count, MaxRegisteredUsers)
	}

	// 11 人目は ErrUserLimitReached。
	if err := st.CreateUserWithLimit(ctx, "user11", "Str0ng#Pass99", false, MaxRegisteredUsers, isEnv); !errors.Is(err, ErrUserLimitReached) {
		t.Fatalf("11th CreateUserWithLimit err = %v, want ErrUserLimitReached", err)
	}

	// 既存ユーザー名・衝突名は満員でも既存エラーを優先する。
	if err := st.CreateUserWithLimit(ctx, "user01", "Str0ng#Pass99", false, MaxRegisteredUsers, isEnv); !errors.Is(err, ErrUserExists) {
		t.Fatalf("duplicate CreateUserWithLimit err = %v, want ErrUserExists", err)
	}
	if err := st.CreateUserWithLimit(ctx, "USER01", "Str0ng#Pass99", false, MaxRegisteredUsers, isEnv); !errors.Is(err, ErrUsernameCollision) {
		t.Fatalf("colliding CreateUserWithLimit err = %v, want ErrUsernameCollision", err)
	}

	// CompleteSignupWithLimit も満員なら ErrUserLimitReached で拒否する。
	code, err := st.IssueEmailCode(ctx, "new@example.invalid", "user11", EmailCodePurposeSignup, "127.0.0.1")
	if err != nil {
		t.Fatalf("IssueEmailCode: %v", err)
	}
	verified, err := st.VerifyEmailCode(ctx, "new@example.invalid", EmailCodePurposeSignup, code)
	if err != nil {
		t.Fatalf("VerifyEmailCode: %v", err)
	}
	if err := st.CompleteSignupWithLimit(ctx, verified.ID, "user11", "Str0ng#Pass99", "new@example.invalid", "127.0.0.1", MaxRegisteredUsers, isEnv); !errors.Is(err, ErrUserLimitReached) {
		t.Fatalf("CompleteSignupWithLimit while full err = %v, want ErrUserLimitReached", err)
	}

	// セルフ退会で 1 枠開く（withdrawn_users は人数に数えない）。
	if err := st.SetUserEmail(ctx, "user01", "u1@example.invalid"); err != nil {
		t.Fatalf("SetUserEmail user01: %v", err)
	}
	_, tokID, err := st.IssueWithdrawToken(ctx, "user01", "u1@example.invalid")
	if err != nil {
		t.Fatalf("IssueWithdrawToken: %v", err)
	}
	if err := st.WithdrawUser(ctx, tokID, "user01"); err != nil {
		t.Fatalf("WithdrawUser: %v", err)
	}
	count, err = st.CountRegisteredUsers(ctx, isEnv)
	if err != nil {
		t.Fatalf("CountRegisteredUsers after withdraw: %v", err)
	}
	if count != MaxRegisteredUsers-1 {
		t.Fatalf("count after withdraw = %d, want %d", count, MaxRegisteredUsers-1)
	}

	// 空き枠ができたので CompleteSignupWithLimit が通る。
	if err := st.CompleteSignupWithLimit(ctx, verified.ID, "user11", "Str0ng#Pass99", "new@example.invalid", "127.0.0.1", MaxRegisteredUsers, isEnv); err != nil {
		t.Fatalf("CompleteSignupWithLimit after slot freed: %v", err)
	}

	// DeleteUser でも枠が開く。
	if err := st.DeleteUser(ctx, "user02"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if err := st.CreateUserWithLimit(ctx, "user12", "Str0ng#Pass99", false, MaxRegisteredUsers, isEnv); err != nil {
		t.Fatalf("CreateUserWithLimit after delete: %v", err)
	}
}

func TestWithdrawTokenSecurityRateLimitAndExpiry(t *testing.T) {
	origNow := nowFunc
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	now := base
	nowFunc = func() time.Time { return now }
	defer func() { nowFunc = origNow }()

	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "token.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.CreateUserWithEmail(ctx, "alice", "Str0ng#Pass99", "alice@example.invalid"); err != nil {
		t.Fatalf("CreateUserWithEmail: %v", err)
	}

	raw1, id1, err := st.IssueWithdrawToken(ctx, "alice", "alice@example.invalid")
	if err != nil {
		t.Fatalf("IssueWithdrawToken 1: %v", err)
	}
	if len(raw1) != 64 {
		t.Fatalf("raw token len = %d, want 64", len(raw1))
	}

	// 平文トークンが DB に保存されていないことを確認する。
	var storedHash string
	if err := st.db.QueryRowContext(ctx, `SELECT token_hash FROM withdraw_tokens WHERE id = ?`, id1).Scan(&storedHash); err != nil {
		t.Fatalf("query token_hash: %v", err)
	}
	if storedHash == raw1 {
		t.Fatalf("raw token must not be stored in DB")
	}

	// 60 秒以内の再発行は制限される。
	now = base.Add(30 * time.Second)
	if _, _, err := st.IssueWithdrawToken(ctx, "alice", "alice@example.invalid"); !errors.Is(err, ErrWithdrawRateLimited) {
		t.Fatalf("resend within 60s err = %v, want ErrWithdrawRateLimited", err)
	}

	// 60 秒経過後の再発行は旧トークンを失効させる。
	now = base.Add(61 * time.Second)
	raw2, id2, err := st.IssueWithdrawToken(ctx, "alice", "alice@example.invalid")
	if err != nil {
		t.Fatalf("IssueWithdrawToken 2: %v", err)
	}
	if _, ok, err := st.LookupActiveWithdrawToken(ctx, raw1); err != nil || ok {
		t.Fatalf("old token should be invalidated: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.LookupActiveWithdrawToken(ctx, raw2); err != nil || !ok {
		t.Fatalf("new token should be active: ok=%v err=%v", ok, err)
	}

	// InvalidateWithdrawToken で即失効する。
	if err := st.InvalidateWithdrawToken(ctx, id2); err != nil {
		t.Fatalf("InvalidateWithdrawToken: %v", err)
	}
	if _, ok, err := st.LookupActiveWithdrawToken(ctx, raw2); err != nil || ok {
		t.Fatalf("invalidated token should not be active: ok=%v err=%v", ok, err)
	}

	// TTL 経過で期限切れになる。
	now = base.Add(3 * time.Minute)
	raw3, id3, err := st.IssueWithdrawToken(ctx, "alice", "alice@example.invalid")
	if err != nil {
		t.Fatalf("IssueWithdrawToken 3: %v", err)
	}
	// メールアドレス変更時は未使用の退会トークンが失効し、変更前トークンでは退会できない。
	if err := st.SetUserEmail(ctx, "alice", "alice-new@example.invalid"); err != nil {
		t.Fatalf("SetUserEmail: %v", err)
	}
	if _, ok, err := st.LookupActiveWithdrawToken(ctx, raw3); err != nil || ok {
		t.Fatalf("withdraw token survived email change: ok=%v err=%v", ok, err)
	}
	if err := st.WithdrawUser(ctx, id3, "alice"); !errors.Is(err, ErrWithdrawTokenInvalid) {
		t.Fatalf("WithdrawUser with pre-email-change token err = %v, want ErrWithdrawTokenInvalid", err)
	}

	now = base.Add(5 * time.Minute)
	raw4, _, err := st.IssueWithdrawToken(ctx, "alice", "alice-new@example.invalid")
	if err != nil {
		t.Fatalf("IssueWithdrawToken 4: %v", err)
	}
	now = base.Add(5*time.Minute + WithdrawTokenTTL + time.Second)
	if _, ok, err := st.LookupActiveWithdrawToken(ctx, raw4); err != nil || ok {
		t.Fatalf("expired token should not be active: ok=%v err=%v", ok, err)
	}
}

func TestWithdrawUserPreservesDailyLogsAndReservesUsername(t *testing.T) {
	origNow := nowFunc
	day1 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	now := day1
	nowFunc = func() time.Time { return now }
	defer func() { nowFunc = origNow }()

	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "withdraw.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.CreateUserWithEmail(ctx, "alice-1", "Str0ng#Pass99", "alice@example.invalid"); err != nil {
		t.Fatalf("CreateUserWithEmail alice-1: %v", err)
	}
	if err := st.CreateUserWithEmail(ctx, "bob", "Str0ng#Pass99", "bob@example.invalid"); err != nil {
		t.Fatalf("CreateUserWithEmail bob: %v", err)
	}
	if err := st.CreateSession(ctx, "alice-sess", "alice-1", SessionTTL); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := st.IssueEmailCode(ctx, "alice@example.invalid", "", EmailCodePurposeReset, "127.0.0.1"); err != nil {
		t.Fatalf("IssueEmailCode reset: %v", err)
	}
	if _, err := st.IssueEmailCode(ctx, "new-alice@example.invalid", "alice-1", EmailCodePurposeChange, "127.0.0.1"); err != nil {
		t.Fatalf("IssueEmailCode change: %v", err)
	}
	if err := st.SetTheme(ctx, "alice-1", "dark"); err != nil {
		t.Fatalf("SetTheme: %v", err)
	}

	// 複数日にわたり読み込み履歴・同期ログ・書き込み履歴を作成する。
	for _, d := range []time.Time{day1, day2} {
		now = d
		if err := st.RecordRead(ctx, "alice-1", "https://example.invalid/t/1/", "スレ1"); err != nil {
			t.Fatalf("RecordRead alice-1 %s: %v", d, err)
		}
		if err := st.RecordPost(ctx, "alice-1", "https://example.invalid/t/1/", "スレ1", "本文"); err != nil {
			t.Fatalf("RecordPost alice-1 %s: %v", d, err)
		}
		if err := st.recordSyncLog(ctx, "alice-1", "ChMate", "1.0", "Android", 1, d); err != nil {
			t.Fatalf("recordSyncLog alice-1 %s: %v", d, err)
		}
		if err := st.RecordRead(ctx, "bob", "https://example.invalid/t/2/", "スレ2"); err != nil {
			t.Fatalf("RecordRead bob %s: %v", d, err)
		}
		if err := st.RecordPost(ctx, "bob", "https://example.invalid/t/2/", "スレ2", "ボブ本文"); err != nil {
			t.Fatalf("RecordPost bob %s: %v", d, err)
		}
		if err := st.recordSyncLog(ctx, "bob", "ChMate", "1.0", "Android", 1, d); err != nil {
			t.Fatalf("recordSyncLog bob %s: %v", d, err)
		}
	}

	rawTok, tokID, err := st.IssueWithdrawToken(ctx, "alice-1", "alice@example.invalid")
	if err != nil {
		t.Fatalf("IssueWithdrawToken: %v", err)
	}
	if err := st.WithdrawUser(ctx, tokID, "bob"); !errors.Is(err, ErrWithdrawTokenInvalid) {
		t.Fatalf("wrong user WithdrawUser err = %v, want ErrWithdrawTokenInvalid", err)
	}
	if err := st.WithdrawUser(ctx, tokID, "alice-1"); err != nil {
		t.Fatalf("WithdrawUser alice-1: %v", err)
	}

	// ユーザー DB の行は消える。
	if _, found, err := st.GetUser(ctx, "alice-1"); err != nil || found {
		t.Fatalf("withdrawn user still in users: found=%v err=%v", found, err)
	}
	if _, ok, err := st.LookupActiveWithdrawToken(ctx, rawTok); err != nil || ok {
		t.Fatalf("withdraw token still active: ok=%v err=%v", ok, err)
	}
	if _, found, err := st.GetSession(ctx, "alice-sess"); err != nil || found {
		t.Fatalf("withdrawn session still exists: found=%v err=%v", found, err)
	}
	for _, tbl := range perUserTables {
		var n int
		if err := st.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE username = ?`, tbl), "alice-1").Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tbl, err)
		}
		if n != 0 {
			t.Errorf("table %s still has %d rows for withdrawn user", tbl, n)
		}
	}
	var codeCount int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_codes WHERE username = 'alice-1' OR email = 'alice@example.invalid'`).Scan(&codeCount); err != nil {
		t.Fatalf("count email_codes: %v", err)
	}
	if codeCount != 0 {
		t.Errorf("email_codes still has %d rows for withdrawn user", codeCount)
	}

	// 退会済みユーザー名と正規化衝突名の再登録は拒否される。
	for _, candidate := range []string{"alice-1", "ALICE_1"} {
		if withdrawn, err := st.IsUsernameWithdrawn(ctx, candidate); err != nil || !withdrawn {
			t.Fatalf("IsUsernameWithdrawn(%q) = (%v, %v), want (true, nil)", candidate, withdrawn, err)
		}
		if err := st.CreateUser(ctx, candidate, "Str0ng#Pass99", false); !errors.Is(err, ErrUsernameWithdrawn) {
			t.Fatalf("CreateUser(%q) err = %v, want ErrUsernameWithdrawn", candidate, err)
		}
	}

	// 日次読み込み DB・日次書き込み DB の全ログは 1 件も削除されない。
	countDaily := func(pool *dailyDBPool, table, user, day string) int {
		t.Helper()
		var n int
		found, err := pool.withExistingReadDB(ctx, day, func(db *sql.DB) error {
			return db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE username = ?`, table), user).Scan(&n)
		})
		if err != nil || !found {
			t.Fatalf("countDaily(%s, %s, %s): found=%v err=%v", table, user, day, found, err)
		}
		return n
	}
	for _, day := range []string{dayForTime(day1), dayForTime(day2)} {
		if n := countDaily(st.readPool, "read_history", "alice-1", day); n != 1 {
			t.Errorf("alice-1 read_history on %s = %d, want 1", day, n)
		}
		if n := countDaily(st.readPool, "sync_logs", "alice-1", day); n != 1 {
			t.Errorf("alice-1 sync_logs on %s = %d, want 1", day, n)
		}
		if n := countDaily(st.postPool, "post_history", "alice-1", day); n != 1 {
			t.Errorf("alice-1 post_history on %s = %d, want 1", day, n)
		}
	}

	// 対照: 管理者削除 (DeleteUser) は日次 DB も削除し、withdrawn_users に書かない。
	if err := st.DeleteUser(ctx, "bob"); err != nil {
		t.Fatalf("DeleteUser bob: %v", err)
	}
	if withdrawn, err := st.IsUsernameWithdrawn(ctx, "bob"); err != nil || withdrawn {
		t.Fatalf("admin-deleted bob should not be in withdrawn_users: (%v, %v)", withdrawn, err)
	}
	for _, day := range []string{dayForTime(day1), dayForTime(day2)} {
		if n := countDaily(st.readPool, "read_history", "bob", day); n != 0 {
			t.Errorf("bob read_history on %s = %d, want 0", day, n)
		}
		if n := countDaily(st.readPool, "sync_logs", "bob", day); n != 0 {
			t.Errorf("bob sync_logs on %s = %d, want 0", day, n)
		}
		if n := countDaily(st.postPool, "post_history", "bob", day); n != 0 {
			t.Errorf("bob post_history on %s = %d, want 0", day, n)
		}
	}
}
