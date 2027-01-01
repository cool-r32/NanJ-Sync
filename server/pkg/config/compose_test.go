package config

// WishList 06 二周目レビュー指摘1: 本番 compose は .env を
// env_file でまるごと渡す必要がある。environment: への
// 列挙だと接尾辞付き資格 (UPLIFT_EMAIL_<ユーザー名>、将来の
// DONGURI_*_<ユーザー名>) がコンテナに届かないため。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProductionComposePassesEnvFile(t *testing.T) {
	path := filepath.Join("..", "..", "..", "production", "docker-compose.yml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("production compose not present (%v); server-only checkoutや", err)
	}
	body := string(raw)
	if !strings.Contains(body, "env_file:") || !strings.Contains(body, "- .env") {
		t.Fatalf("compose has no env_file .env; suffixed credentials would not reach the container:\n%s", body)
	}
	// 接尾辞なし UPLIFT_* の列挙が残っていると env_file の値と
	// 二重管理になる (environment が優先されて空で上書きする
	// 事故のもと) ため、列挙はないはず。
	for _, name := range []string{"UPLIFT_EMAIL:", "UPLIFT_PASSWORD:", "DONGURI_EMAIL:", "DONGURI_PASSWORD:", "DONGURI_ACORN:", "MONASYNC_USER:", "MONASYNC_PASSWORD:", "MONASYNC_DB_KEY:", "MONASYNC_DB_KEY_FILE:"} {
		if strings.Contains(body, name) {
			t.Errorf("compose still enumerates %s in environment; env_file should carry it", name)
		}
	}
}
