package config

import (
	"os"
	"path/filepath"
	"testing"
)

func clearConfigEnv(t *testing.T) {
	t.Helper()
	keys := []string{"APP_ENV", "FLASK_ENV", "FLASK_DEBUG", "SECRET_KEY", "SITE_TITLE", "SITE_DESCRIPTION", "SITE_URL", "FAVICON_URL", "LISTEN_ADDR"}
	old := make(map[string]string)
	set := make(map[string]bool)
	for _, key := range keys {
		old[key], set[key] = os.LookupEnv(key)
		_ = os.Unsetenv(key)
	}
	t.Cleanup(func() {
		for _, key := range keys {
			if set[key] {
				_ = os.Setenv(key, old[key])
			} else {
				_ = os.Unsetenv(key)
			}
		}
	})
}

func TestLoadDotEnvAndProcessEnvironmentOverride(t *testing.T) {
	clearConfigEnv(t)
	root, data := t.TempDir(), t.TempDir()
	contents := "SITE_TITLE=From dotenv\nSITE_DESCRIPTION=Description\nSITE_URL=https://example.test\nFAVICON_URL=https://example.test/icon.png\nAPP_ENV=production\nSECRET_KEY=real-test-secret\nLISTEN_ADDR=127.0.0.1:5001\n"
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("SITE_TITLE", "From process"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(root, data)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Production || cfg.Title != "From process" || cfg.Description != "Description" || cfg.SiteURL != "https://example.test" || cfg.FaviconURL != "https://example.test/icon.png" || cfg.Secret != "real-test-secret" || cfg.ListenAddr != "127.0.0.1:5001" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	t.Setenv("LISTEN_ADDR", ":8080")
	cfg, err = Load(root, data)
	if err != nil || cfg.ListenAddr != ":8080" {
		t.Fatalf("process listen address did not override .env: %q, %v", cfg.ListenAddr, err)
	}
}

func TestProductionRequiresRealSecret(t *testing.T) {
	clearConfigEnv(t)
	root, data := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("FLASK_ENV=production\nSECRET_KEY=your-secret-key-here\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root, data); err == nil {
		t.Fatal("expected production secret validation error")
	}
}

func TestDevelopmentSecretIsPersistent(t *testing.T) {
	clearConfigEnv(t)
	root, data := t.TempDir(), t.TempDir()
	first, err := Load(root, data)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Load(root, data)
	if err != nil {
		t.Fatal(err)
	}
	if first.Secret == "" || first.Secret != second.Secret {
		t.Fatal("development secret was not persisted")
	}
	if first.ListenAddr != DefaultListenAddr {
		t.Fatalf("unexpected default listen address: %q", first.ListenAddr)
	}
}
