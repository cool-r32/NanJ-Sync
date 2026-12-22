package config

import "testing"

// UPLIFT 設定は環境からだけ読むんや。
// このテスト群は本番 .env が使う変数名を固定しとるし、
// 未設定の UPLIFT 構成が空として読み込まれることも固定しとるで
// (統合は無効っちゅうことや)。

func TestLoadUpliftFromEnv(t *testing.T) {
	t.Setenv("MONASYNC_USER", "user")
	t.Setenv("MONASYNC_PASSWORD", "pass")
	t.Setenv("UPLIFT_EMAIL", "mock-user@example.com")
	t.Setenv("UPLIFT_PASSWORD", "mock-password")
	t.Setenv("UPLIFT_SID", "mock-sid")
	t.Setenv("UPLIFT_LOGIN_URL", "http://127.0.0.1/login")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.UpliftEmail != "mock-user@example.com" {
		t.Errorf("UpliftEmail = %q, want the UPLIFT_EMAIL value", cfg.UpliftEmail)
	}
	if cfg.UpliftPassword != "mock-password" {
		t.Errorf("UpliftPassword = %q, want the UPLIFT_PASSWORD value", cfg.UpliftPassword)
	}
	if cfg.UpliftSID != "mock-sid" {
		t.Errorf("UpliftSID = %q, want the UPLIFT_SID value", cfg.UpliftSID)
	}
	if cfg.UpliftLoginURL != "http://127.0.0.1/login" {
		t.Errorf("UpliftLoginURL = %q, want the UPLIFT_LOGIN_URL value", cfg.UpliftLoginURL)
	}
}

func TestLoadUpliftUnset(t *testing.T) {
	t.Setenv("MONASYNC_USER", "user")
	t.Setenv("MONASYNC_PASSWORD", "pass")
	t.Setenv("UPLIFT_EMAIL", "")
	t.Setenv("UPLIFT_PASSWORD", "")
	t.Setenv("UPLIFT_SID", "")
	t.Setenv("UPLIFT_LOGIN_URL", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.UpliftEmail != "" || cfg.UpliftPassword != "" ||
		cfg.UpliftSID != "" || cfg.UpliftLoginURL != "" {
		t.Errorf("UPLIFT settings = %+v, want all empty when unset", cfg)
	}
}

// WishList 06: UPLIFT 資格はユーザー別の環境変数接尾辞で引くんや。
func TestUpliftForSuffix(t *testing.T) {
	t.Setenv("MONASYNC_USER", "user")
	t.Setenv("MONASYNC_PASSWORD", "pass")
	t.Setenv("UPLIFT_EMAIL", "legacy@example.com")
	t.Setenv("UPLIFT_PASSWORD", "legacy-pass")
	t.Setenv("UPLIFT_SID", "")
	t.Setenv("UPLIFT_LOGIN_URL", "")
	t.Setenv("UPLIFT_EMAIL_ALICE", "alice@example.com")
	t.Setenv("UPLIFT_PASSWORD_ALICE", "alice-pass")
	t.Setenv("UPLIFT_SID_ALICE", "")
	t.Setenv("UPLIFT_LOGIN_URL_ALICE", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// 接尾辞付きが揃っとるユーザーはそっちや。
	if got := cfg.UpliftFor("alice"); got.Email != "alice@example.com" || got.Password != "alice-pass" {
		t.Errorf("UpliftFor(alice) = %+v, want suffixed values", got)
	}
	// 現在のユーザーは接尾辞なしの従来設定へフォールバックや
	// (既存 .env がそのまま動くためや)。
	if got := cfg.UpliftFor("user"); got.Email != "legacy@example.com" {
		t.Errorf("UpliftFor(user) = %+v, want legacy fallback", got)
	}
	// 設定の無いユーザーは空 (UPLIFT 無効) や。他人の資格を
	// 借りたらあかんのや。
	if got := cfg.UpliftFor("bob"); got != (UpliftSettings{}) {
		t.Errorf("UpliftFor(bob) = %+v, want empty", got)
	}
	// 接尾辞は大文字化 + ハイフンをアンダースコアにや。
	if got := EnvSuffix("alice-1_2"); got != "ALICE_1_2" {
		t.Errorf("EnvSuffix = %q, want ALICE_1_2", got)
	}
}

// WishList 06: cookie jar はユーザー別ファイルや。
func TestPostCookiePathFor(t *testing.T) {
	cfg := Config{PostCookiePath: "/data/post_cookies.json"}
	if got := cfg.PostCookiePathFor("alice"); got != "/data/post_cookies_alice.json" {
		t.Errorf("PostCookiePathFor(alice) = %q, want /data/post_cookies_alice.json", got)
	}
}

// WishList 06: MONASYNC_USER の形があかんかったら起動で弾くんや
// (ファイル名・環境変数接尾辞に使うからな)。
func TestLoadRejectsBadUsername(t *testing.T) {
	t.Setenv("MONASYNC_USER", "bad name")
	t.Setenv("MONASYNC_PASSWORD", "pass")
	if _, err := Load(); err == nil {
		t.Fatalf("Load with bad MONASYNC_USER = nil error, want rejection")
	}
}

// WishList 12: どんぐり設定も環境からだけ読むんや。
func TestLoadDonguriFromEnv(t *testing.T) {
	t.Setenv("MONASYNC_USER", "user")
	t.Setenv("MONASYNC_PASSWORD", "pass")
	t.Setenv("DONGURI_EMAIL", "mock-guard@example.com")
	t.Setenv("DONGURI_PASSWORD", "mock-password")
	t.Setenv("DONGURI_ACORN", "mock-acorn")
	t.Setenv("DONGURI_LOGIN_URL", "http://127.0.0.1/login")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DonguriEmail != "mock-guard@example.com" {
		t.Errorf("DonguriEmail = %q, want the DONGURI_EMAIL value", cfg.DonguriEmail)
	}
	if cfg.DonguriPassword != "mock-password" {
		t.Errorf("DonguriPassword = %q, want the DONGURI_PASSWORD value", cfg.DonguriPassword)
	}
	if cfg.DonguriAcorn != "mock-acorn" {
		t.Errorf("DonguriAcorn = %q, want the DONGURI_ACORN value", cfg.DonguriAcorn)
	}
	if cfg.DonguriLoginURL != "http://127.0.0.1/login" {
		t.Errorf("DonguriLoginURL = %q, want the DONGURI_LOGIN_URL value", cfg.DonguriLoginURL)
	}
}

// WishList 12: どんぐり資格はユーザー別の環境変数接尾辞で引くんや。
// 接尾辞なしは現在のユーザー (スーパー管理者) 本人にだけ効くで。
func TestDonguriForSuffix(t *testing.T) {
	t.Setenv("MONASYNC_USER", "user")
	t.Setenv("MONASYNC_PASSWORD", "pass")
	t.Setenv("DONGURI_EMAIL", "legacy@example.com")
	t.Setenv("DONGURI_PASSWORD", "legacy-pass")
	t.Setenv("DONGURI_ACORN", "")
	t.Setenv("DONGURI_LOGIN_URL", "")
	t.Setenv("DONGURI_EMAIL_ALICE", "alice@example.com")
	t.Setenv("DONGURI_PASSWORD_ALICE", "alice-pass")
	t.Setenv("DONGURI_ACORN_ALICE", "")
	t.Setenv("DONGURI_LOGIN_URL_ALICE", "")
	t.Setenv("DONGURI_ACORN_BOB", "bob-manual-acorn")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// 接尾辞付きが揃っとるユーザーはそっちや。
	if got := cfg.DonguriFor("alice"); got.Email != "alice@example.com" || got.Password != "alice-pass" {
		t.Errorf("DonguriFor(alice) = %+v, want suffixed values", got)
	}
	// 手動 acorn だけの接尾辞付きも効くんやで。
	if got := cfg.DonguriFor("bob"); got.Acorn != "bob-manual-acorn" || got.Email != "" {
		t.Errorf("DonguriFor(bob) = %+v, want the manual acorn only", got)
	}
	// 現在のユーザーは接尾辞なしの従来設定へフォールバックや。
	if got := cfg.DonguriFor("user"); got.Email != "legacy@example.com" {
		t.Errorf("DonguriFor(user) = %+v, want legacy fallback", got)
	}
	// 設定の無いユーザーは空 (どんぐり無効) や。他人の資格を
	// 借りたらあかんのや。
	if got := cfg.DonguriFor("carol"); got != (DonguriSettings{}) {
		t.Errorf("DonguriFor(carol) = %+v, want empty", got)
	}
}

func TestLoadLLMFromEnv(t *testing.T) {
	t.Setenv("MONASYNC_USER", "user")
	t.Setenv("MONASYNC_PASSWORD", "pass")
	t.Setenv("LLM_BASE_URL", " http://localhost:8080/v1 ")
	t.Setenv("LLM_API_KEY", " mock-key ")
	t.Setenv("LLM_MODEL", " mock-model ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LLMBaseURL != "http://localhost:8080/v1" {
		t.Errorf("LLMBaseURL = %q, want http://localhost:8080/v1", cfg.LLMBaseURL)
	}
	if cfg.LLMAPIKey != "mock-key" {
		t.Errorf("LLMAPIKey = %q, want mock-key", cfg.LLMAPIKey)
	}
	if cfg.LLMModel != "mock-model" {
		t.Errorf("LLMModel = %q, want mock-model", cfg.LLMModel)
	}
}

func TestLoadLLMUnset(t *testing.T) {
	t.Setenv("MONASYNC_USER", "user")
	t.Setenv("MONASYNC_PASSWORD", "pass")
	t.Setenv("LLM_BASE_URL", "")
	t.Setenv("LLM_API_KEY", "")
	t.Setenv("LLM_MODEL", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LLMBaseURL != "" || cfg.LLMAPIKey != "" || cfg.LLMModel != "" {
		t.Errorf("LLM settings = (%q, %q, %q), want all empty", cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel)
	}
}
