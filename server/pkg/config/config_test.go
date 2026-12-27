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

func TestLoadEnvAdminPairsAndWarnings(t *testing.T) {
	t.Run("numbered pairs stop at gap", func(t *testing.T) {
		t.Setenv("MONASYNC_USER", "super")
		t.Setenv("MONASYNC_PASSWORD", "super-pw")
		t.Setenv("MONASYNC_ADMIN1_USER", "mgr1")
		t.Setenv("MONASYNC_ADMIN1_PASSWORD", "mgr1-pw")
		t.Setenv("MONASYNC_ADMIN2_USER", "")
		t.Setenv("MONASYNC_ADMIN2_PASSWORD", "")
		t.Setenv("MONASYNC_ADMIN3_USER", "mgr3")
		t.Setenv("MONASYNC_ADMIN3_PASSWORD", "mgr3-pw")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.AllEnvAccounts()) != 2 {
			t.Fatalf("AllEnvAccounts = %+v, want 2 (super + mgr1)", cfg.AllEnvAccounts())
		}
		if !cfg.IsEnvAccount("super") || !cfg.IsEnvAccount("mgr1") || cfg.IsEnvAccount("mgr3") {
			t.Errorf("IsEnvAccount unexpected: super=%v mgr1=%v mgr3=%v",
				cfg.IsEnvAccount("super"), cfg.IsEnvAccount("mgr1"), cfg.IsEnvAccount("mgr3"))
		}
		if acc, ok := cfg.VerifyEnvAccount("mgr1", "mgr1-pw"); !ok || acc.IsSuperAdmin {
			t.Errorf("VerifyEnvAccount(mgr1) = %+v, %v; want valid non-super admin", acc, ok)
		}
		if len(cfg.Warnings) != 0 {
			t.Errorf("unexpected warnings: %v", cfg.Warnings)
		}
	})

	t.Run("half-set pair warns and stops", func(t *testing.T) {
		t.Setenv("MONASYNC_USER", "super")
		t.Setenv("MONASYNC_PASSWORD", "super-pw")
		t.Setenv("MONASYNC_ADMIN1_USER", "halfonly")
		t.Setenv("MONASYNC_ADMIN1_PASSWORD", "")
		t.Setenv("MONASYNC_ADMIN2_USER", "mgr2")
		t.Setenv("MONASYNC_ADMIN2_PASSWORD", "mgr2-pw")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.AllEnvAccounts()) != 1 {
			t.Fatalf("AllEnvAccounts = %+v, want only super", cfg.AllEnvAccounts())
		}
		if len(cfg.Warnings) != 1 {
			t.Fatalf("Warnings = %v, want 1 warning for half-set pair", cfg.Warnings)
		}
	})

	t.Run("invalid username warns and continues scanning", func(t *testing.T) {
		t.Setenv("MONASYNC_USER", "super")
		t.Setenv("MONASYNC_PASSWORD", "super-pw")
		t.Setenv("MONASYNC_ADMIN1_USER", "bad name")
		t.Setenv("MONASYNC_ADMIN1_PASSWORD", "pw1")
		t.Setenv("MONASYNC_ADMIN2_USER", "mgr2")
		t.Setenv("MONASYNC_ADMIN2_PASSWORD", "pw2")
		t.Setenv("MONASYNC_ADMIN3_USER", "")
		t.Setenv("MONASYNC_ADMIN3_PASSWORD", "")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.AllEnvAccounts()) != 2 || !cfg.IsEnvAccount("mgr2") {
			t.Fatalf("AllEnvAccounts = %+v, want super + mgr2", cfg.AllEnvAccounts())
		}
		if len(cfg.Warnings) != 1 {
			t.Fatalf("Warnings = %v, want 1 warning for invalid username", cfg.Warnings)
		}
	})

	t.Run("duplicate env account warns and keeps first", func(t *testing.T) {
		t.Setenv("MONASYNC_USER", "super-1")
		t.Setenv("MONASYNC_PASSWORD", "super-pw")
		t.Setenv("MONASYNC_ADMIN1_USER", "SUPER_1")
		t.Setenv("MONASYNC_ADMIN1_PASSWORD", "dup-pw")
		t.Setenv("MONASYNC_ADMIN2_USER", "mgr2")
		t.Setenv("MONASYNC_ADMIN2_PASSWORD", "mgr2-pw")
		t.Setenv("MONASYNC_ADMIN3_USER", "")
		t.Setenv("MONASYNC_ADMIN3_PASSWORD", "")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.AllEnvAccounts()) != 2 || !cfg.IsEnvAccount("mgr2") {
			t.Fatalf("AllEnvAccounts = %+v, want super-1 + mgr2", cfg.AllEnvAccounts())
		}
		if _, ok := cfg.VerifyEnvAccount("SUPER_1", "dup-pw"); ok {
			t.Errorf("duplicate env account should not be active")
		}
		if len(cfg.Warnings) != 1 {
			t.Fatalf("Warnings = %v, want 1 warning for duplicate env account", cfg.Warnings)
		}
	})
}

func TestReservedUsernames(t *testing.T) {
	t.Setenv("MONASYNC_USER", "owneracct")
	t.Setenv("MONASYNC_PASSWORD", "pass")
	t.Setenv("MONASYNC_RESERVED_USERNAMES", "custom-word, Special_Name , ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(BuiltinReservedUsernames) != 10 {
		t.Fatalf("BuiltinReservedUsernames count = %d, want 10", len(BuiltinReservedUsernames))
	}
	for _, reserved := range []string{
		"admin", "ADMIN", "administrator", "root", "system", "support",
		"official", "nanjsync", "NanjSync", "管理者", "運営", "公式",
		"custom_word", "CUSTOM-WORD", "special-name", "SPECIAL_NAME",
	} {
		if !cfg.IsReservedUsername(reserved) {
			t.Errorf("IsReservedUsername(%q) = false, want true", reserved)
		}
	}
	for _, allowed := range []string{"alice", "admin2", "support1", "custom"} {
		if cfg.IsReservedUsername(allowed) {
			t.Errorf("IsReservedUsername(%q) = true, want false", allowed)
		}
	}
}

func TestLoadSMTPConfig(t *testing.T) {
	t.Run("unset disables SMTP with defaults", func(t *testing.T) {
		t.Setenv("MONASYNC_USER", "super")
		t.Setenv("MONASYNC_PASSWORD", "pass")
		t.Setenv("MONASYNC_SMTP_HOST", "")
		t.Setenv("MONASYNC_SMTP_PORT", "")
		t.Setenv("MONASYNC_SMTP_USER", "")
		t.Setenv("MONASYNC_SMTP_PASSWORD", "")
		t.Setenv("MONASYNC_MAIL_FROM", "")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.SMTPEnabled() {
			t.Fatal("SMTPEnabled() = true, want false")
		}
		if cfg.SMTPHost != "smtp.gmail.com" || cfg.SMTPPort != 587 {
			t.Errorf("defaults = (%q, %d), want (smtp.gmail.com, 587)", cfg.SMTPHost, cfg.SMTPPort)
		}
		if len(cfg.Warnings) != 0 {
			t.Errorf("unexpected warnings: %v", cfg.Warnings)
		}
	})

	t.Run("half-set warns and disables SMTP", func(t *testing.T) {
		t.Setenv("MONASYNC_USER", "super")
		t.Setenv("MONASYNC_PASSWORD", "pass")
		t.Setenv("MONASYNC_SMTP_USER", "noreply@example.com")
		t.Setenv("MONASYNC_SMTP_PASSWORD", "")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.SMTPEnabled() {
			t.Fatal("SMTPEnabled() = true for half-set credentials, want false")
		}
		if len(cfg.Warnings) != 1 {
			t.Fatalf("Warnings = %v, want 1 warning", cfg.Warnings)
		}
	})

	t.Run("full config enables SMTP and defaults MailFrom to SMTPUser", func(t *testing.T) {
		t.Setenv("MONASYNC_USER", "super")
		t.Setenv("MONASYNC_PASSWORD", "pass")
		t.Setenv("MONASYNC_SMTP_HOST", "smtp.example.com")
		t.Setenv("MONASYNC_SMTP_PORT", "2587")
		t.Setenv("MONASYNC_SMTP_USER", "sender@example.com")
		t.Setenv("MONASYNC_SMTP_PASSWORD", "app-pass")
		t.Setenv("MONASYNC_MAIL_FROM", "")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !cfg.SMTPEnabled() {
			t.Fatal("SMTPEnabled() = false, want true")
		}
		if cfg.SMTPHost != "smtp.example.com" || cfg.SMTPPort != 2587 || cfg.MailFrom != "sender@example.com" {
			t.Errorf("SMTP config = (%q, %d, %q)", cfg.SMTPHost, cfg.SMTPPort, cfg.MailFrom)
		}
	})
}
