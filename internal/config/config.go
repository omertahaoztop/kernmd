package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	defaultListenAddr       = ":7474"
	defaultLocalListenAddr  = "127.0.0.1:7474"
	defaultEmbedBatchSize   = 32
	defaultEmbedConcurrency = 4
	defaultStaleDays        = 90
)

var defaultSensitiveDirs = []string{
	"kasa",
	"sifre",
	"secrets",
	"credentials",
	"private",
	"finans",
	"vault-secrets",
}

type Config struct {
	VaultPath     string          `yaml:"vault_path"`
	StateDir      string          `yaml:"state_dir"`
	ListenAddr    string          `yaml:"listen_addr"`
	LocalMode     bool            `yaml:"local_mode"`
	ReadToken     string          `yaml:"read_token"`
	WriteToken    string          `yaml:"write_token"`
	Embedding     EmbeddingConfig `yaml:"embedding"`
	SensitiveDirs []string        `yaml:"sensitive_dirs"`
	WikiSchema    bool            `yaml:"wiki_schema"`
	StaleDays     int             `yaml:"stale_days"`
	GitAutoSync   time.Duration   `yaml:"git_auto_sync"`
}

type EmbeddingConfig struct {
	Provider    string `yaml:"provider"`
	BaseURL     string `yaml:"base_url"`
	APIKey      string `yaml:"api_key"`
	Model       string `yaml:"model"`
	Dimensions  int    `yaml:"dimensions"`
	BatchSize   int    `yaml:"batch_size"`
	Concurrency int    `yaml:"concurrency"`
	IsLocal     bool   `yaml:"is_local"`
}

type Overrides struct {
	VaultPath  string
	StateDir   string
	ListenAddr string
	LocalMode  bool
	ReadToken  string
	WriteToken string
}

type envTracking struct {
	embedProviderSet bool
	embedBaseURLSet  bool
	embedIsLocalSet  bool
}

func DefaultStateDir(vaultPath string) (string, error) {
	if strings.TrimSpace(vaultPath) == "" {
		return "", errors.New("vault path is empty")
	}
	resolved, err := canonicalPath(vaultPath)
	if err != nil {
		return "", fmt.Errorf("resolve vault path: %w", err)
	}
	sum := sha256.Sum256([]byte(resolved))
	hash12 := hex.EncodeToString(sum[:])[:12]

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".local", "share", "kernmd", hash12), nil
}

func Load(configPath string, overrides Overrides) (Config, error) {
	cfg := Config{
		Embedding: EmbeddingConfig{
			Provider:    "none",
			BatchSize:   defaultEmbedBatchSize,
			Concurrency: defaultEmbedConcurrency,
		},
		SensitiveDirs: slices.Clone(defaultSensitiveDirs),
		StaleDays:     defaultStaleDays,
	}

	if configPath != "" {
		data, err := os.ReadFile(configPath)
		if err != nil {
			return Config{}, fmt.Errorf("read config %q: %w", configPath, err)
		}
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse config %q: %w", configPath, err)
		}
		if cfg.SensitiveDirs == nil {
			cfg.SensitiveDirs = slices.Clone(defaultSensitiveDirs)
		}
	}

	envState, err := applyEnv(&cfg)
	if err != nil {
		return Config{}, err
	}

	applyOverrides(&cfg, overrides)

	if cfg.Embedding.Provider == "" {
		cfg.Embedding.Provider = "none"
	}
	switch cfg.Embedding.Provider {
	case "none", "openai", "ollama":
	default:
		return Config{}, fmt.Errorf("unsupported embedding provider %q", cfg.Embedding.Provider)
	}

	if cfg.Embedding.Dimensions < 0 {
		return Config{}, fmt.Errorf("embedding dimensions must be non-negative, got %d", cfg.Embedding.Dimensions)
	}
	if cfg.GitAutoSync < 0 {
		return Config{}, fmt.Errorf("git_auto_sync must be non-negative, got %s", cfg.GitAutoSync)
	}

	if cfg.Embedding.BatchSize <= 0 {
		cfg.Embedding.BatchSize = defaultEmbedBatchSize
	}
	if cfg.Embedding.Concurrency <= 0 {
		cfg.Embedding.Concurrency = defaultEmbedConcurrency
	}
	if cfg.StaleDays <= 0 {
		cfg.StaleDays = defaultStaleDays
	}

	if cfg.ListenAddr == "" {
		if cfg.LocalMode {
			cfg.ListenAddr = defaultLocalListenAddr
		} else {
			cfg.ListenAddr = defaultListenAddr
		}
	}

	if envState.embedIsLocalSet {
		// Explicit KERNMD_EMBED_IS_LOCAL overrides YAML and URL-based derivation.
	} else if envState.embedProviderSet || envState.embedBaseURLSet {
		cfg.Embedding.IsLocal = deriveIsLocal(cfg.Embedding.Provider, cfg.Embedding.BaseURL)
	} else if deriveIsLocal(cfg.Embedding.Provider, cfg.Embedding.BaseURL) {
		cfg.Embedding.IsLocal = true
	}

	if cfg.VaultPath != "" {
		if cfg.StateDir == "" {
			sd, err := DefaultStateDir(cfg.VaultPath)
			if err != nil {
				return Config{}, err
			}
			cfg.StateDir = sd
		}
		if err := ensureStateOutsideVault(cfg.VaultPath, cfg.StateDir); err != nil {
			return Config{}, err
		}
	}

	return cfg, nil
}

func applyEnv(cfg *Config) (envTracking, error) {
	var tracked envTracking

	if v, ok := os.LookupEnv("KERNMD_VAULT_PATH"); ok {
		cfg.VaultPath = v
	}
	if v, ok := os.LookupEnv("KERNMD_STATE_DIR"); ok {
		cfg.StateDir = v
	}
	if v, ok := os.LookupEnv("KERNMD_LISTEN_ADDR"); ok {
		cfg.ListenAddr = v
	}
	if v, ok := os.LookupEnv("KERNMD_LOCAL_MODE"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return tracked, fmt.Errorf("invalid KERNMD_LOCAL_MODE %q: %w", v, err)
		}
		cfg.LocalMode = b
	}
	if v, ok := os.LookupEnv("KERNMD_READ_TOKEN"); ok {
		cfg.ReadToken = v
	}
	if v, ok := os.LookupEnv("KERNMD_WRITE_TOKEN"); ok {
		cfg.WriteToken = v
	}
	if v, ok := os.LookupEnv("KERNMD_EMBED_PROVIDER"); ok {
		cfg.Embedding.Provider = v
		tracked.embedProviderSet = true
	}
	if v, ok := os.LookupEnv("KERNMD_EMBED_BASE_URL"); ok {
		cfg.Embedding.BaseURL = v
		tracked.embedBaseURLSet = true
	}
	if v, ok := os.LookupEnv("KERNMD_EMBED_API_KEY"); ok {
		cfg.Embedding.APIKey = v
	}
	if v, ok := os.LookupEnv("KERNMD_EMBED_MODEL"); ok {
		cfg.Embedding.Model = v
	}
	if v, ok := os.LookupEnv("KERNMD_EMBED_DIMENSIONS"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return tracked, fmt.Errorf("invalid KERNMD_EMBED_DIMENSIONS %q: %w", v, err)
		}
		cfg.Embedding.Dimensions = n
	}
	if v, ok := os.LookupEnv("KERNMD_EMBED_BATCH_SIZE"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return tracked, fmt.Errorf("invalid KERNMD_EMBED_BATCH_SIZE %q: %w", v, err)
		}
		cfg.Embedding.BatchSize = n
	}
	if v, ok := os.LookupEnv("KERNMD_EMBED_CONCURRENCY"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return tracked, fmt.Errorf("invalid KERNMD_EMBED_CONCURRENCY %q: %w", v, err)
		}
		cfg.Embedding.Concurrency = n
	}
	if v, ok := os.LookupEnv("KERNMD_EMBED_IS_LOCAL"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return tracked, fmt.Errorf("invalid KERNMD_EMBED_IS_LOCAL %q: %w", v, err)
		}
		cfg.Embedding.IsLocal = b
		tracked.embedIsLocalSet = true
	}
	if v, ok := os.LookupEnv("KERNMD_SENSITIVE_DIRS"); ok {
		dirs := []string{}
		for part := range strings.SplitSeq(v, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				dirs = append(dirs, trimmed)
			}
		}
		cfg.SensitiveDirs = dirs
	}
	if v, ok := os.LookupEnv("KERNMD_WIKI_SCHEMA"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return tracked, fmt.Errorf("invalid KERNMD_WIKI_SCHEMA %q: %w", v, err)
		}
		cfg.WikiSchema = b
	}
	if v, ok := os.LookupEnv("KERNMD_STALE_DAYS"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return tracked, fmt.Errorf("invalid KERNMD_STALE_DAYS %q: %w", v, err)
		}
		cfg.StaleDays = n
	}
	if v, ok := os.LookupEnv("KERNMD_GIT_AUTO_SYNC"); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return tracked, fmt.Errorf("invalid KERNMD_GIT_AUTO_SYNC %q: %w", v, err)
		}
		cfg.GitAutoSync = d
	}
	return tracked, nil
}

func applyOverrides(cfg *Config, o Overrides) {
	if o.VaultPath != "" {
		cfg.VaultPath = o.VaultPath
	}
	if o.StateDir != "" {
		cfg.StateDir = o.StateDir
	}
	if o.ListenAddr != "" {
		cfg.ListenAddr = o.ListenAddr
	}
	if o.LocalMode {
		cfg.LocalMode = true
	}
	if o.ReadToken != "" {
		cfg.ReadToken = o.ReadToken
	}
	if o.WriteToken != "" {
		cfg.WriteToken = o.WriteToken
	}
}

func deriveIsLocal(provider, baseURL string) bool {
	if isLocalBaseURL(baseURL) {
		return true
	}
	return provider == "ollama" && strings.TrimSpace(baseURL) == ""
}

func isLocalBaseURL(rawURL string) bool {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return false
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "http://" + rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
}

func ensureStateOutsideVault(vaultPath, stateDir string) error {
	absVault, err := canonicalPath(vaultPath)
	if err != nil {
		return fmt.Errorf("resolve vault path: %w", err)
	}
	absState, err := canonicalPath(stateDir)
	if err != nil {
		return fmt.Errorf("resolve state dir: %w", err)
	}
	rel, err := filepath.Rel(absVault, absState)
	if err != nil {
		return fmt.Errorf("compare vault and state paths: %w", err)
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return fmt.Errorf("state dir %q must be outside vault path %q", stateDir, vaultPath)
	}
	return nil
}

func canonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// Resolve symlinks on the deepest existing ancestor when leaf directories do not exist yet.
	cur := abs
	var suffix []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				r = filepath.Join(r, suffix[i])
			}
			return r, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
}
