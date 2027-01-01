package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/romtenma/monasync/pkg/config"
)

func TestBuildPosterFactoryEnvOnlyCredentialsAndJar(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		User:           "adminuser",
		Password:       "pass",
		PostCookiePath: filepath.Join(dir, "post_cookies.json"),
		EnvAccounts: []config.EnvAccount{
			{Username: "adminuser", Password: "pass", IsSuperAdmin: true},
		},
	}
	t.Setenv("UPLIFT_SID_ALICE", "SECRET_SID")
	t.Setenv("DONGURI_ACORN_ALICE", "SECRET_ACORN")
	t.Setenv("UPLIFT_SID_ADMINUSER", "ADMIN_SID")
	t.Setenv("DONGURI_ACORN_ADMINUSER", "ADMIN_ACORN")

	factory := buildPosterFactory(cfg)

	aliceSvc, err := factory("alice")
	if err != nil {
		t.Fatalf("factory(alice): %v", err)
	}
	if aliceSvc.UpliftEnabled() || aliceSvc.DonguriEnabled() {
		t.Errorf("DB user alice unexpectedly loaded .env credentials")
	}
	if aliceSvc.Jar != nil {
		t.Errorf("DB user alice must not get a persistent jar")
	}
	if _, err := os.Stat(cfg.PostCookiePathFor("alice")); !os.IsNotExist(err) {
		t.Errorf("DB user alice unexpectedly created cookie jar file")
	}

	adminSvc, err := factory("adminuser")
	if err != nil {
		t.Fatalf("factory(adminuser): %v", err)
	}
	if !adminSvc.UpliftEnabled() || !adminSvc.DonguriEnabled() {
		t.Errorf(".env account adminuser did not load .env credentials")
	}
	if adminSvc.Jar == nil {
		t.Errorf(".env account adminuser expected persistent jar")
	}
}
