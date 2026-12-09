package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func clearKernmdEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(k, "KERNMD_") {
			continue
		}
		orig, had := os.LookupEnv(k)
		if err := os.Unsetenv(k); err != nil {
			t.Fatalf("unsetenv %s: %v", k, err)
		}
		t.Cleanup(func() {
			if had {
				_ = os.Setenv(k, orig)
			} else {
				_ = os.Unsetenv(k)
			}
		})
	}
}

func TestLoadDefaultsAndEnvOverride(t *testing.T) {
	clearKernmdEnv(t)

	vaultDir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "kernmd.yaml")
	yamlContent := `vault_path: ` + vaultDir + `
embedding:
  provider: ollama
  model: nomic-embed-text
`
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("KERNMD_EMBED_MODEL", "mxbai-embed-large")

	cfg, err := Load(cfgPath, Overrides{})
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.Embedding.BatchSize != 32 {
		t.Fatalf("Embedding.BatchSize = %d, want 32", cfg.Embedding.BatchSize)
	}
	if cfg.Embedding.Concurrency != 4 {
		t.Fatalf("Embedding.Concurrency = %d, want 4", cfg.Embedding.Concurrency)
	}
	if cfg.StaleDays != 90 {
		t.Fatalf("StaleDays = %d, want 90", cfg.StaleDays)
	}
	if cfg.Embedding.Model != "mxbai-embed-large" {
		t.Fatalf("Embedding.Model = %q, want %q", cfg.Embedding.Model, "mxbai-embed-large")
	}
	if !cfg.Embedding.IsLocal {
		t.Fatalf("Embedding.IsLocal = false, want true for ollama provider")
	}

	wantSensitive := []string{"kasa", "sifre", "secrets", "credentials", "private", "finans", "vault-secrets"}
	if !slices.Equal(cfg.SensitiveDirs, wantSensitive) {
		t.Fatalf("SensitiveDirs = %v, want %v", cfg.SensitiveDirs, wantSensitive)
	}

	rel, err := filepath.Rel(vaultDir, cfg.StateDir)
	if err != nil {
		t.Fatalf("filepath.Rel: %v", err)
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		t.Fatalf("StateDir %q is inside VaultPath %q", cfg.StateDir, vaultDir)
	}

	defaultCfg, err := Load("", Overrides{VaultPath: vaultDir})
	if err != nil {
		t.Fatalf("Load defaults returned error: %v", err)
	}
	if defaultCfg.Embedding.Provider != "none" {
		t.Fatalf("default Embedding.Provider = %q, want %q", defaultCfg.Embedding.Provider, "none")
	}
	if !slices.Equal(defaultCfg.SensitiveDirs, wantSensitive) {
		t.Fatalf("default SensitiveDirs = %v, want %v", defaultCfg.SensitiveDirs, wantSensitive)
	}
}

func TestLoadRejectsStateDirInsideVault(t *testing.T) {
	clearKernmdEnv(t)

	_, err := Load("", Overrides{
		VaultPath: "/tmp/v",
		StateDir:  "/tmp/v/.state",
	})
	if err == nil {
		t.Fatal("Load succeeded with StateDir inside VaultPath, want error")
	}

	_, err = Load("", Overrides{
		VaultPath: "/tmp/v",
		StateDir:  "/tmp/v",
	})
	if err == nil {
		t.Fatal("Load succeeded with StateDir equal to VaultPath, want error")
	}

	vaultDir := t.TempDir()
	insideDir := filepath.Join(vaultDir, "nested")
	if err := os.MkdirAll(insideDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	outsideDir := t.TempDir()
	symlinkState := filepath.Join(outsideDir, "link-to-vault")
	if err := os.Symlink(insideDir, symlinkState); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := Load("", Overrides{
		VaultPath: vaultDir,
		StateDir:  symlinkState,
	}); err == nil {
		t.Fatal("Load succeeded with symlinked StateDir pointing inside VaultPath, want error")
	}
	if _, err := Load("", Overrides{
		VaultPath: vaultDir,
		StateDir:  filepath.Join(symlinkState, "db"),
	}); err == nil {
		t.Fatal("Load succeeded with non-existent StateDir under symlink into VaultPath, want error")
	}

	prefixBase := t.TempDir()
	v1 := filepath.Join(prefixBase, "v")
	v2 := filepath.Join(prefixBase, "v2")
	cfg, err := Load("", Overrides{
		VaultPath: v1,
		StateDir:  v2,
	})
	if err != nil {
		t.Fatalf("Load rejected sibling dir with shared prefix: %v", err)
	}
	if cfg.StateDir != v2 {
		t.Fatalf("StateDir = %q, want %q", cfg.StateDir, v2)
	}
}

func TestLocalModeDefaultsToLoopback(t *testing.T) {
	clearKernmdEnv(t)

	cfg, err := Load("", Overrides{
		VaultPath: t.TempDir(),
		LocalMode: true,
	})
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:7474" {
		t.Fatalf("ListenAddr = %q, want %q", cfg.ListenAddr, "127.0.0.1:7474")
	}
}

func TestIsLocalDerivationAndEnvOverrides(t *testing.T) {
	clearKernmdEnv(t)

	home := t.TempDir()
	t.Setenv("HOME", home)
	vaultDir := t.TempDir()

	sd, err := DefaultStateDir(vaultDir)
	if err != nil {
		t.Fatalf("DefaultStateDir returned error: %v", err)
	}
	expectedPrefix := filepath.Join(home, ".local", "share", "kernmd") + string(filepath.Separator)
	if !strings.HasPrefix(sd, expectedPrefix) {
		t.Fatalf("DefaultStateDir = %q, want prefix %q", sd, expectedPrefix)
	}
	if hashPart := strings.TrimPrefix(sd, expectedPrefix); len(hashPart) != 12 {
		t.Fatalf("DefaultStateDir hash length = %d (%q), want 12", len(hashPart), hashPart)
	}

	localCases := []struct {
		name     string
		provider string
		baseURL  string
		want     bool
	}{
		{"localhost", "openai", "http://localhost:11434", true},
		{"ipv4_loopback", "openai", "http://127.0.0.1:8080/v1", true},
		{"ipv6_loopback", "openai", "http://[::1]:11434/v1", true},
		{"ollama_empty_url", "ollama", "", true},
		{"ollama_local_url", "ollama", "http://127.0.0.1:11434", true},
		{"ollama_remote_url", "ollama", "https://ollama.example.com", false},
		{"openrouter", "openai", "https://openrouter.ai/api/v1", false},
		{"evil_localhost_prefix", "openai", "http://localhost.evil.com", false},
	}

	for _, tc := range localCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KERNMD_EMBED_PROVIDER", tc.provider)
			t.Setenv("KERNMD_EMBED_BASE_URL", tc.baseURL)
			cfg, err := Load("", Overrides{VaultPath: vaultDir})
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.Embedding.IsLocal != tc.want {
				t.Fatalf("IsLocal = %v, want %v (provider=%q baseURL=%q)", cfg.Embedding.IsLocal, tc.want, tc.provider, tc.baseURL)
			}
		})
	}

	t.Run("env_override_clears_stale_yaml_is_local", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "kernmd.yaml")
		yamlContent := `vault_path: ` + vaultDir + `
embedding:
  provider: ollama
  is_local: true
`
		if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}

		t.Setenv("KERNMD_EMBED_PROVIDER", "openai")
		t.Setenv("KERNMD_EMBED_BASE_URL", "https://openrouter.ai/api/v1")
		cfg, err := Load(cfgPath, Overrides{})
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if cfg.Embedding.IsLocal {
			t.Fatal("IsLocal remained true after env override to remote openai URL")
		}
	})

	t.Run("explicit_env_is_local_wins", func(t *testing.T) {
		t.Setenv("KERNMD_EMBED_PROVIDER", "openai")
		t.Setenv("KERNMD_EMBED_BASE_URL", "https://openrouter.ai/api/v1")
		t.Setenv("KERNMD_EMBED_IS_LOCAL", "true")
		cfg, err := Load("", Overrides{VaultPath: vaultDir})
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if !cfg.Embedding.IsLocal {
			t.Fatal("IsLocal = false, want true when KERNMD_EMBED_IS_LOCAL=true")
		}
	})
}

func TestMergePrecedenceAndValidation(t *testing.T) {
	clearKernmdEnv(t)

	base := t.TempDir()
	yamlVault := filepath.Join(base, "yaml-vault")
	envVault := filepath.Join(base, "env-vault")
	overrideVault := filepath.Join(base, "override-vault")
	overrideState := filepath.Join(base, "override-state")

	cfgPath := filepath.Join(t.TempDir(), "kernmd.yaml")
	yamlContent := `vault_path: ` + yamlVault + `
listen_addr: ":8080"
read_token: yaml-read
write_token: yaml-write
stale_days: 30
git_auto_sync: 5m
sensitive_dirs:
  - custom-secret
embedding:
  provider: openai
  model: yaml-model
  dimensions: 1536
  batch_size: 16
`
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("KERNMD_VAULT_PATH", envVault)
	t.Setenv("KERNMD_LISTEN_ADDR", ":9090")
	t.Setenv("KERNMD_READ_TOKEN", "env-read")
	t.Setenv("KERNMD_EMBED_MODEL", "env-model")
	t.Setenv("KERNMD_SENSITIVE_DIRS", " alpha , beta ")

	cfg, err := Load(cfgPath, Overrides{
		VaultPath:  overrideVault,
		StateDir:   overrideState,
		ListenAddr: "127.0.0.1:7777",
	})
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.VaultPath != overrideVault {
		t.Fatalf("VaultPath = %q, want %q", cfg.VaultPath, overrideVault)
	}
	if cfg.StateDir != overrideState {
		t.Fatalf("StateDir = %q, want %q", cfg.StateDir, overrideState)
	}
	if cfg.ListenAddr != "127.0.0.1:7777" {
		t.Fatalf("ListenAddr = %q, want %q", cfg.ListenAddr, "127.0.0.1:7777")
	}
	if cfg.ReadToken != "env-read" {
		t.Fatalf("ReadToken = %q, want %q", cfg.ReadToken, "env-read")
	}
	if cfg.WriteToken != "yaml-write" {
		t.Fatalf("WriteToken = %q, want %q", cfg.WriteToken, "yaml-write")
	}
	if cfg.Embedding.Model != "env-model" {
		t.Fatalf("Embedding.Model = %q, want %q", cfg.Embedding.Model, "env-model")
	}
	if cfg.Embedding.Dimensions != 1536 {
		t.Fatalf("Embedding.Dimensions = %d, want 1536", cfg.Embedding.Dimensions)
	}
	if cfg.Embedding.BatchSize != 16 {
		t.Fatalf("Embedding.BatchSize = %d, want 16", cfg.Embedding.BatchSize)
	}
	if cfg.Embedding.Concurrency != 4 {
		t.Fatalf("Embedding.Concurrency = %d, want 4", cfg.Embedding.Concurrency)
	}
	if cfg.StaleDays != 30 {
		t.Fatalf("StaleDays = %d, want 30", cfg.StaleDays)
	}
	if cfg.GitAutoSync != 5*time.Minute {
		t.Fatalf("GitAutoSync = %v, want 5m", cfg.GitAutoSync)
	}
	if !slices.Equal(cfg.SensitiveDirs, []string{"alpha", "beta"}) {
		t.Fatalf("SensitiveDirs = %v, want [alpha beta]", cfg.SensitiveDirs)
	}

	t.Run("invalid_provider", func(t *testing.T) {
		clearKernmdEnv(t)
		t.Setenv("KERNMD_EMBED_PROVIDER", "bedrock")
		if _, err := Load("", Overrides{}); err == nil {
			t.Fatal("expected error for unsupported provider")
		}
	})

	t.Run("negative_dimensions", func(t *testing.T) {
		clearKernmdEnv(t)
		t.Setenv("KERNMD_EMBED_DIMENSIONS", "-1")
		if _, err := Load("", Overrides{}); err == nil {
			t.Fatal("expected error for negative dimensions")
		}
	})

	t.Run("negative_git_auto_sync", func(t *testing.T) {
		clearKernmdEnv(t)
		t.Setenv("KERNMD_GIT_AUTO_SYNC", "-10s")
		if _, err := Load("", Overrides{}); err == nil {
			t.Fatal("expected error for negative git_auto_sync")
		}
	})

	invalidEnvCases := []struct {
		key string
		val string
	}{
		{"KERNMD_LOCAL_MODE", "not-a-bool"},
		{"KERNMD_EMBED_DIMENSIONS", "not-an-int"},
		{"KERNMD_EMBED_BATCH_SIZE", "not-an-int"},
		{"KERNMD_EMBED_CONCURRENCY", "not-an-int"},
		{"KERNMD_EMBED_IS_LOCAL", "not-a-bool"},
		{"KERNMD_WIKI_SCHEMA", "not-a-bool"},
		{"KERNMD_STALE_DAYS", "not-an-int"},
		{"KERNMD_GIT_AUTO_SYNC", "not-a-duration"},
	}
	for _, tc := range invalidEnvCases {
		t.Run("invalid_env_"+tc.key, func(t *testing.T) {
			clearKernmdEnv(t)
			t.Setenv(tc.key, tc.val)
			if _, err := Load("", Overrides{}); err == nil {
				t.Fatalf("expected error for %s=%q", tc.key, tc.val)
			}
		})
	}
}
