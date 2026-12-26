package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openSessionsTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSessionsCreateGetHashAndMultiDevice(t *testing.T) {
	st := openSessionsTestStore(t)
	ctx := context.Background()

	raw1 := "raw-session-token-1"
	raw2 := "raw-session-token-2"
	if err := st.CreateSession(ctx, raw1, "alice", SessionTTL); err != nil {
		t.Fatalf("CreateSession(1): %v", err)
	}
	if err := st.CreateSession(ctx, raw2, "alice", SessionTTL); err != nil {
		t.Fatalf("CreateSession(2): %v", err)
	}

	// 生トークンではなく SHA-256 ハッシュだけが保存されていること。
	var count int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE token_hash = ?`, raw1).Scan(&count); err != nil {
		t.Fatalf("query raw token: %v", err)
	}
	if count != 0 {
		t.Fatalf("raw token was stored directly in sessions table")
	}
	sum := sha256.Sum256([]byte(raw1))
	wantHash := hex.EncodeToString(sum[:])
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE token_hash = ?`, wantHash).Scan(&count); err != nil {
		t.Fatalf("query hashed token: %v", err)
	}
	if count != 1 {
		t.Fatalf("hashed token count = %d, want 1", count)
	}

	// 同一ユーザーの複数セッションがどちらも有効であること。
	s1, ok, err := st.GetSession(ctx, raw1)
	if err != nil || !ok || s1.Username != "alice" {
		t.Fatalf("GetSession(1) = %+v, %v, %v", s1, ok, err)
	}
	s2, ok, err := st.GetSession(ctx, raw2)
	if err != nil || !ok || s2.Username != "alice" {
		t.Fatalf("GetSession(2) = %+v, %v, %v", s2, ok, err)
	}

	// 未知トークン・空トークンは見つからないこと。
	if _, ok, err := st.GetSession(ctx, "unknown"); err != nil || ok {
		t.Fatalf("GetSession(unknown) = ok:%v err:%v, want false/nil", ok, err)
	}
	if _, ok, err := st.GetSession(ctx, ""); err != nil || ok {
		t.Fatalf("GetSession(empty) = ok:%v err:%v, want false/nil", ok, err)
	}

	// 単体削除は対象トークンだけ消すこと。
	if err := st.DeleteSession(ctx, raw1); err != nil {
		t.Fatalf("DeleteSession(1): %v", err)
	}
	if _, ok, err := st.GetSession(ctx, raw1); err != nil || ok {
		t.Fatalf("deleted session still valid: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.GetSession(ctx, raw2); err != nil || !ok {
		t.Fatalf("other session unexpectedly deleted: ok=%v err=%v", ok, err)
	}
}

func TestSessionsAbsoluteExpiryAndCleanup(t *testing.T) {
	st := openSessionsTestStore(t)
	ctx := context.Background()

	origNow := nowFunc
	t.Cleanup(func() { nowFunc = origNow })

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return base }

	const tok = "expiring-token"
	if err := st.CreateSession(ctx, tok, "alice", SessionTTL); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// 期限直前は有効で、アクセスしても期限が延長されないこと。
	nowFunc = func() time.Time { return base.Add(SessionTTL - time.Second) }
	sess, ok, err := st.GetSession(ctx, tok)
	if err != nil || !ok {
		t.Fatalf("GetSession before expiry = ok:%v err:%v, want true/nil", ok, err)
	}
	wantExpires := base.Add(SessionTTL)
	if !sess.ExpiresAt.Equal(wantExpires) {
		t.Fatalf("ExpiresAt = %v, want %v (must not extend)", sess.ExpiresAt, wantExpires)
	}

	// ちょうど期限到達で無効になり、DB 行も削除されること。
	nowFunc = func() time.Time { return wantExpires }
	if _, ok, err := st.GetSession(ctx, tok); err != nil || ok {
		t.Fatalf("GetSession at expiry = ok:%v err:%v, want false/nil", ok, err)
	}
	var count int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&count); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if count != 0 {
		t.Fatalf("expired session row not deleted: count=%d", count)
	}
}

func TestSessionsDeleteByUserPasswordChangeAndDeleteUser(t *testing.T) {
	st := openSessionsTestStore(t)
	ctx := context.Background()

	if err := st.CreateUser(ctx, "alice", "alice-pw", false); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}
	if err := st.CreateUser(ctx, "bob", "bob-pw", true); err != nil {
		t.Fatalf("CreateUser bob: %v", err)
	}

	// DeleteSessionsByUser は対象ユーザーのみ削除すること。
	if err := st.CreateSession(ctx, "a1", "alice", SessionTTL); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, "a2", "alice", SessionTTL); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, "b1", "bob", SessionTTL); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSessionsByUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteSessionsByUser: %v", err)
	}
	if _, ok, _ := st.GetSession(ctx, "a1"); ok {
		t.Fatal("alice session a1 survived DeleteSessionsByUser")
	}
	if _, ok, _ := st.GetSession(ctx, "a2"); ok {
		t.Fatal("alice session a2 survived DeleteSessionsByUser")
	}
	if _, ok, _ := st.GetSession(ctx, "b1"); !ok {
		t.Fatal("bob session b1 was unexpectedly removed")
	}

	// SetUserPassword は対象ユーザーの全セッションを破棄し、他ユーザーは維持すること。
	if err := st.CreateSession(ctx, "a3", "alice", SessionTTL); err != nil {
		t.Fatal(err)
	}
	if err := st.SetUserPassword(ctx, "alice", "new-pw"); err != nil {
		t.Fatalf("SetUserPassword: %v", err)
	}
	if _, ok, _ := st.GetSession(ctx, "a3"); ok {
		t.Fatal("alice session a3 survived SetUserPassword")
	}
	if _, ok, _ := st.GetSession(ctx, "b1"); !ok {
		t.Fatal("bob session b1 was unexpectedly removed by alice password change")
	}
	if err := st.SetUserPassword(ctx, "ghost", "new-pw"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("SetUserPassword(ghost) = %v, want ErrUserNotFound", err)
	}

	// DeleteUser は対象ユーザーのセッションを削除し、ErrLastAdmin 時は維持すること。
	if err := st.CreateSession(ctx, "a4", "alice", SessionTTL); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteUser(alice): %v", err)
	}
	if _, ok, _ := st.GetSession(ctx, "a4"); ok {
		t.Fatal("alice session a4 survived DeleteUser")
	}
	if err := st.DeleteUser(ctx, "bob"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("DeleteUser(bob) = %v, want ErrLastAdmin", err)
	}
	if _, ok, _ := st.GetSession(ctx, "b1"); !ok {
		t.Fatal("bob session b1 was deleted despite ErrLastAdmin rollback")
	}
}
