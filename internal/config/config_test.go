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
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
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

func TestAutoDiscoverPerVaultConfig(t *testing.T) {
	clearKernmdEnv(t)

	vaultDir := filepath.Join(t.TempDir(), "kernmd-vault")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatalf("mkdir vault: %v", err)
	}
	sd, err := DefaultStateDir(vaultDir)
	if err != nil {
		t.Fatalf("DefaultStateDir: %v", err)
	}
	if err := os.MkdirAll(sd, 0o755); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	perVaultCfgPath := filepath.Join(sd, "config.yaml")
	perVaultYAML := "vault_path: " + vaultDir + "\n" +
		"state_dir: " + sd + "\n" +
		"embedding:\n" +
		"  provider: ollama\n" +
		"  model: bge-m3\n" +
		"  is_local: true\n"
	if err := os.WriteFile(perVaultCfgPath, []byte(perVaultYAML), 0o600); err != nil {
		t.Fatalf("write per-vault config: %v", err)
	}

	t.Run("via_vault_override", func(t *testing.T) {
		cfg, err := Load("", Overrides{VaultPath: vaultDir})
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if cfg.ConfigPath != perVaultCfgPath {
			t.Fatalf("ConfigPath = %q, want %q", cfg.ConfigPath, perVaultCfgPath)
		}
		if cfg.Embedding.Provider != "ollama" || cfg.Embedding.Model != "bge-m3" || !cfg.Embedding.IsLocal {
			t.Fatalf("unexpected embedding config: %+v", cfg.Embedding)
		}
	})

	t.Run("via_env_vault_path", func(t *testing.T) {
		t.Setenv("KERNMD_VAULT_PATH", vaultDir)
		cfg, err := Load("", Overrides{})
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if cfg.ConfigPath != perVaultCfgPath || cfg.Embedding.Provider != "ollama" || cfg.Embedding.Model != "bge-m3" {
			t.Fatalf("unexpected config: %+v", cfg)
		}
	})

	t.Run("via_symlinked_vault_path", func(t *testing.T) {
		linkPath := filepath.Join(t.TempDir(), "vault-link")
		if err := os.Symlink(vaultDir, linkPath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		cfg, err := Load("", Overrides{VaultPath: linkPath})
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if cfg.ConfigPath != perVaultCfgPath || cfg.Embedding.Provider != "ollama" {
			t.Fatalf("unexpected config for symlinked vault: %+v", cfg)
		}
	})

	t.Run("via_explicit_state_dir", func(t *testing.T) {
		customState := filepath.Join(t.TempDir(), "custom-state")
		if err := os.MkdirAll(customState, 0o755); err != nil {
			t.Fatalf("mkdir custom state: %v", err)
		}
		customCfg := filepath.Join(customState, "config.yaml")
		if err := os.WriteFile(customCfg, []byte("vault_path: "+vaultDir+"\nembedding:\n  provider: openai\n  model: text-embedding-3-small\n"), 0o600); err != nil {
			t.Fatalf("write custom state config: %v", err)
		}
		cfg, err := Load("", Overrides{StateDir: customState})
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if cfg.ConfigPath != customCfg || cfg.VaultPath != vaultDir || cfg.Embedding.Provider != "openai" {
			t.Fatalf("unexpected config from state-dir: %+v", cfg)
		}
	})

	t.Run("via_registry_custom_state_dir", func(t *testing.T) {
		regVault := filepath.Join(t.TempDir(), "registered-vault")
		regState := filepath.Join(t.TempDir(), "registered-state")
		if err := os.MkdirAll(regVault, 0o755); err != nil {
			t.Fatalf("mkdir regVault: %v", err)
		}
		if err := os.MkdirAll(regState, 0o755); err != nil {
			t.Fatalf("mkdir regState: %v", err)
		}
		regCfgPath := filepath.Join(regState, "config.yaml")
		if err := os.WriteFile(regCfgPath, []byte("vault_path: "+regVault+"\nstate_dir: "+regState+"\nembedding:\n  provider: ollama\n  model: nomic-embed-text\n"), 0o600); err != nil {
			t.Fatalf("write reg config: %v", err)
		}
		dataRoot, err := defaultDataRoot()
		if err != nil {
			t.Fatalf("defaultDataRoot: %v", err)
		}
		regJSON := `{"vaults":[{"vault_path":` + `"` + filepath.ToSlash(regVault) + `"` + `,"state_dir":` + `"` + filepath.ToSlash(regState) + `"` + `}]}`
		if err := os.WriteFile(filepath.Join(dataRoot, "registry.json"), []byte(regJSON), 0o600); err != nil {
			t.Fatalf("write registry.json: %v", err)
		}

		cfg, err := Load("", Overrides{VaultPath: regVault})
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if cfg.ConfigPath != regCfgPath || cfg.StateDir != regState || cfg.Embedding.Model != "nomic-embed-text" {
			t.Fatalf("unexpected registry-resolved config: %+v", cfg)
		}
	})
}

func TestConfigPrecedenceOrder(t *testing.T) {
	clearKernmdEnv(t)

	xdgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdgDir)

	vaultA := filepath.Join(t.TempDir(), "vault-a")
	vaultB := filepath.Join(t.TempDir(), "vault-b")
	stateA, err := DefaultStateDir(vaultA)
	if err != nil {
		t.Fatalf("DefaultStateDir(vaultA): %v", err)
	}
	if err := os.MkdirAll(vaultA, 0o755); err != nil {
		t.Fatalf("mkdir vaultA: %v", err)
	}
	if err := os.MkdirAll(vaultB, 0o755); err != nil {
		t.Fatalf("mkdir vaultB: %v", err)
	}
	if err := os.MkdirAll(stateA, 0o755); err != nil {
		t.Fatalf("mkdir stateA: %v", err)
	}

	globalPath, err := DefaultGlobalConfigPath()
	if err != nil {
		t.Fatalf("DefaultGlobalConfigPath: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatalf("mkdir global config dir: %v", err)
	}
	if err := os.WriteFile(globalPath, []byte("vault_path: "+vaultA+"\nstate_dir: "+stateA+"\nembedding:\n  provider: ollama\n  model: global-model\n"), 0o600); err != nil {
		t.Fatalf("write global config: %v", err)
	}

	perVaultPath := filepath.Join(stateA, "config.yaml")
	if err := os.WriteFile(perVaultPath, []byte("vault_path: "+vaultA+"\nstate_dir: "+stateA+"\nembedding:\n  provider: ollama\n  model: per-vault-model\n"), 0o600); err != nil {
		t.Fatalf("write per-vault config: %v", err)
	}

	envCfgPath := filepath.Join(t.TempDir(), "env-config.yaml")
	if err := os.WriteFile(envCfgPath, []byte("vault_path: "+vaultA+"\nembedding:\n  provider: ollama\n  model: env-config-model\n"), 0o600); err != nil {
		t.Fatalf("write env config: %v", err)
	}

	explicitCfgPath := filepath.Join(t.TempDir(), "explicit-config.yaml")
	if err := os.WriteFile(explicitCfgPath, []byte("vault_path: "+vaultA+"\nembedding:\n  provider: ollama\n  model: explicit-config-model\n"), 0o600); err != nil {
		t.Fatalf("write explicit config: %v", err)
	}

	t.Run("explicit_beats_all", func(t *testing.T) {
		t.Setenv("KERNMD_CONFIG", envCfgPath)
		cfg, err := Load(explicitCfgPath, Overrides{VaultPath: vaultA})
		if err != nil {
			t.Fatalf("Load(explicit): %v", err)
		}
		if cfg.ConfigPath != explicitCfgPath || cfg.Embedding.Model != "explicit-config-model" {
			t.Fatalf("explicit --config did not win: %+v", cfg)
		}
	})

	t.Run("env_config_beats_per_vault_and_global", func(t *testing.T) {
		t.Setenv("KERNMD_CONFIG", envCfgPath)
		cfg, err := Load("", Overrides{VaultPath: vaultA})
		if err != nil {
			t.Fatalf("Load(KERNMD_CONFIG): %v", err)
		}
		if cfg.ConfigPath != envCfgPath || cfg.Embedding.Model != "env-config-model" {
			t.Fatalf("KERNMD_CONFIG did not win: %+v", cfg)
		}
	})

	t.Run("per_vault_beats_global_and_env_overrides_yaml", func(t *testing.T) {
		cfg, err := Load("", Overrides{VaultPath: vaultA})
		if err != nil {
			t.Fatalf("Load(per-vault): %v", err)
		}
		if cfg.ConfigPath != perVaultPath || cfg.Embedding.Model != "per-vault-model" {
			t.Fatalf("per-vault config did not beat global: %+v", cfg)
		}

		t.Setenv("KERNMD_EMBED_MODEL", "runtime-env-model")
		cfg, err = Load("", Overrides{VaultPath: vaultA})
		if err != nil {
			t.Fatalf("Load(per-vault+env): %v", err)
		}
		if cfg.Embedding.Model != "runtime-env-model" {
			t.Fatalf("KERNMD_EMBED_MODEL did not override per-vault YAML: %+v", cfg.Embedding)
		}
	})

	t.Run("global_fallback_does_not_leak_state_dir", func(t *testing.T) {
		cfg, err := Load("", Overrides{VaultPath: vaultB})
		if err != nil {
			t.Fatalf("Load(global fallback): %v", err)
		}
		if cfg.ConfigPath != globalPath || cfg.Embedding.Model != "global-model" {
			t.Fatalf("global fallback failed: %+v", cfg)
		}
		wantStateB, err := DefaultStateDir(vaultB)
		if err != nil {
			t.Fatalf("DefaultStateDir(vaultB): %v", err)
		}
		if cfg.StateDir != wantStateB {
			t.Fatalf("StateDir = %q, want %q (must not inherit vaultA state_dir %q)", cfg.StateDir, wantStateB, stateA)
		}
	})
}

func TestConfigErrorBehavior(t *testing.T) {
	clearKernmdEnv(t)

	missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	if _, err := Load(missing, Overrides{}); err == nil {
		t.Fatal("expected error for missing explicit --config")
	}

	t.Setenv("KERNMD_CONFIG", missing)
	if _, err := Load("", Overrides{}); err == nil {
		t.Fatal("expected error for missing KERNMD_CONFIG")
	}
	t.Setenv("KERNMD_CONFIG", "")

	vaultDir := filepath.Join(t.TempDir(), "corrupt-vault")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatalf("mkdir vault: %v", err)
	}
	cfg, err := Load("", Overrides{VaultPath: vaultDir})
	if err != nil {
		t.Fatalf("expected missing auto-discovered config to succeed, got %v", err)
	}
	if cfg.ConfigPath != "" || cfg.Embedding.Provider != "none" {
		t.Fatalf("unexpected defaults config: %+v", cfg)
	}

	sd, err := DefaultStateDir(vaultDir)
	if err != nil {
		t.Fatalf("DefaultStateDir: %v", err)
	}
	if err := os.MkdirAll(sd, 0o755); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sd, "config.yaml"), []byte("embedding: [invalid"), 0o600); err != nil {
		t.Fatalf("write invalid yaml: %v", err)
	}
	if _, err := Load("", Overrides{VaultPath: vaultDir}); err == nil {
		t.Fatal("expected parse error for invalid auto-discovered config.yaml")
	}
}

func TestSingleVaultAndCWDAutoDiscovery(t *testing.T) {
	clearKernmdEnv(t)

	outsideDir := t.TempDir()
	t.Chdir(outsideDir)

	vault1 := filepath.Join(t.TempDir(), "vault-one")
	if err := os.MkdirAll(vault1, 0o755); err != nil {
		t.Fatalf("mkdir vault1: %v", err)
	}
	sd1, err := DefaultStateDir(vault1)
	if err != nil {
		t.Fatalf("DefaultStateDir(vault1): %v", err)
	}
	if err := os.MkdirAll(sd1, 0o755); err != nil {
		t.Fatalf("mkdir sd1: %v", err)
	}
	cfg1Path := filepath.Join(sd1, "config.yaml")
	if err := os.WriteFile(cfg1Path, []byte("vault_path: "+vault1+"\nstate_dir: "+sd1+"\nembedding:\n  provider: ollama\n  model: bge-m3\n"), 0o600); err != nil {
		t.Fatalf("write cfg1: %v", err)
	}

	cfg, err := Load("", Overrides{})
	if err != nil {
		t.Fatalf("Load(single vault): %v", err)
	}
	if cfg.ConfigPath != cfg1Path || cfg.VaultPath != vault1 || cfg.Embedding.Model != "bge-m3" {
		t.Fatalf("unexpected single-vault config: %+v", cfg)
	}

	vault2 := filepath.Join(t.TempDir(), "vault-two")
	vault2Sub := filepath.Join(vault2, "wiki", "nested")
	if err := os.MkdirAll(vault2Sub, 0o755); err != nil {
		t.Fatalf("mkdir vault2Sub: %v", err)
	}
	sd2, err := DefaultStateDir(vault2)
	if err != nil {
		t.Fatalf("DefaultStateDir(vault2): %v", err)
	}
	if err := os.MkdirAll(sd2, 0o755); err != nil {
		t.Fatalf("mkdir sd2: %v", err)
	}
	cfg2Path := filepath.Join(sd2, "config.yaml")
	if err := os.WriteFile(cfg2Path, []byte("vault_path: "+vault2+"\nstate_dir: "+sd2+"\nembedding:\n  provider: ollama\n  model: second-model\n"), 0o600); err != nil {
		t.Fatalf("write cfg2: %v", err)
	}

	vaults, err := DiscoverVaults()
	if err != nil {
		t.Fatalf("DiscoverVaults: %v", err)
	}
	if len(vaults) != 2 {
		t.Fatalf("len(DiscoverVaults) = %d, want 2", len(vaults))
	}

	ambiguousCfg, err := Load("", Overrides{})
	if err != nil {
		t.Fatalf("Load(ambiguous): %v", err)
	}
	if ambiguousCfg.VaultPath != "" || ambiguousCfg.ConfigPath != "" {
		t.Fatalf("expected empty vault/config when ambiguous, got %+v", ambiguousCfg)
	}

	t.Chdir(vault2Sub)
	cwdCfg, err := Load("", Overrides{})
	if err != nil {
		t.Fatalf("Load(cwd inside vault2): %v", err)
	}
	if cwdCfg.ConfigPath != cfg2Path || cwdCfg.VaultPath != vault2 || cwdCfg.Embedding.Model != "second-model" {
		t.Fatalf("unexpected CWD-resolved config: %+v", cwdCfg)
	}
}
