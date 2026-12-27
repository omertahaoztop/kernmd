package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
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
	ConfigPath    string          `yaml:"-"`
	VaultPath     string          `yaml:"vault_path"`
	StateDir      string          `yaml:"state_dir"`
	ListenAddr    string          `yaml:"listen_addr"`
	LocalMode     bool            `yaml:"local_mode"`
	ReadToken     string              `yaml:"read_token"`
	WriteToken    string              `yaml:"write_token"`
	IngestToken   string              `yaml:"ingest_token"`
	Embedding     EmbeddingConfig     `yaml:"embedding"`
	SensitiveDirs []string            `yaml:"sensitive_dirs"`
	Synonyms      map[string][]string `yaml:"synonyms,omitempty"`
	WikiSchema    bool                `yaml:"wiki_schema"`
	StaleDays     int                 `yaml:"stale_days"`
	GitAutoSync   time.Duration       `yaml:"git_auto_sync"`
}

type DiscoveredVault struct {
	VaultPath  string
	StateDir   string
	ConfigPath string
}

type vaultRegistryEntry struct {
	VaultPath string `json:"vault_path"`
	StateDir  string `json:"state_dir"`
}

type vaultRegistryFile struct {
	Vaults []vaultRegistryEntry `json:"vaults"`
}

type resolvedSource struct {
	configPath       string
	isGlobalFallback bool
	discoveredVault  string
	discoveredState  string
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
	// MaxBusyPercent caps the share of wall time spent embedding pending chunks by pausing
	// between groups (e.g. 70 keeps a local GPU ~30% idle). 0 or >= 100 disables throttling.
	MaxBusyPercent int `yaml:"max_busy_percent"`
}

type Overrides struct {
	VaultPath  string
	StateDir   string
	ListenAddr string
	LocalMode  bool
	ReadToken   string
	WriteToken  string
	IngestToken string
}

type envTracking struct {
	embedProviderSet bool
	embedBaseURLSet  bool
	embedIsLocalSet  bool
}

func defaultDataRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".local", "share", "kernmd"), nil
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

	dataRoot, err := defaultDataRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(dataRoot, hash12), nil
}

func DefaultGlobalConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "kernmd", "config.yaml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".config", "kernmd", "config.yaml"), nil
}

func DiscoverVaults() ([]DiscoveredVault, error) {
	dataRoot, err := defaultDataRoot()
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	var out []DiscoveredVault

	addIfConfig := func(vaultPath, stateDir string) {
		stateDir = strings.TrimSpace(stateDir)
		if stateDir == "" {
			return
		}
		cfgPath := filepath.Join(stateDir, "config.yaml")
		ok, statErr := regularFileExists(cfgPath)
		if statErr != nil || !ok {
			return
		}
		key := cfgPath
		if canon, cErr := canonicalPath(cfgPath); cErr == nil {
			key = canon
		}
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		out = append(out, DiscoveredVault{
			VaultPath:  strings.TrimSpace(vaultPath),
			StateDir:   stateDir,
			ConfigPath: cfgPath,
		})
	}

	for _, entry := range readVaultRegistry(dataRoot) {
		addIfConfig(entry.VaultPath, entry.StateDir)
	}

	entries, err := os.ReadDir(dataRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read data dir %q: %w", dataRoot, err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		addIfConfig("", filepath.Join(dataRoot, entry.Name()))
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].ConfigPath < out[j].ConfigPath
	})
	return out, nil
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

	src, err := resolveConfigSource(configPath, overrides)
	if err != nil {
		return Config{}, err
	}

	if src.configPath != "" {
		data, err := os.ReadFile(src.configPath)
		if err != nil {
			return Config{}, fmt.Errorf("read config %q: %w", src.configPath, err)
		}
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse config %q: %w", src.configPath, err)
		}
		if cfg.SensitiveDirs == nil {
			cfg.SensitiveDirs = slices.Clone(defaultSensitiveDirs)
		}
		cfg.ConfigPath = src.configPath
	}

	if src.isGlobalFallback {
		// Prevent a global config's vault/state binding from leaking into a different vault or state dir.
		explicitVault := firstNonEmpty(overrides.VaultPath, os.Getenv("KERNMD_VAULT_PATH"))
		explicitState := firstNonEmpty(overrides.StateDir, os.Getenv("KERNMD_STATE_DIR"))
		if explicitVault != "" && explicitState == "" && cfg.VaultPath != "" && !sameCanonicalPath(cfg.VaultPath, explicitVault) {
			cfg.StateDir = ""
		}
		if explicitState != "" && explicitVault == "" && cfg.StateDir != "" && !sameCanonicalPath(cfg.StateDir, explicitState) {
			cfg.VaultPath = ""
		}
	}

	if cfg.VaultPath == "" && src.discoveredVault != "" {
		cfg.VaultPath = src.discoveredVault
	}
	if cfg.StateDir == "" && src.discoveredState != "" {
		cfg.StateDir = src.discoveredState
	}

	envState, err := applyEnv(&cfg)
	if err != nil {
		return Config{}, err
	}

	applyOverrides(&cfg, overrides)

	cfg.Embedding.Provider = strings.ToLower(strings.TrimSpace(cfg.Embedding.Provider))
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
	if v, ok := os.LookupEnv("KERNMD_INGEST_TOKEN"); ok {
		cfg.IngestToken = v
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
	if v, ok := os.LookupEnv("KERNMD_EMBED_MAX_BUSY_PERCENT"); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return tracked, fmt.Errorf("invalid KERNMD_EMBED_MAX_BUSY_PERCENT %q: %w", v, err)
		}
		cfg.Embedding.MaxBusyPercent = n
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
	if o.IngestToken != "" {
		cfg.IngestToken = o.IngestToken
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
	if isSameOrSubpath(absVault, absState) {
		return fmt.Errorf("state dir %q must be outside vault path %q", stateDir, vaultPath)
	}
	return nil
}

func resolveConfigSource(configPath string, overrides Overrides) (resolvedSource, error) {
	if explicit := strings.TrimSpace(configPath); explicit != "" {
		return resolvedSource{configPath: explicit}, nil
	}
	if envCfg := strings.TrimSpace(os.Getenv("KERNMD_CONFIG")); envCfg != "" {
		return resolvedSource{configPath: envCfg}, nil
	}

	explicitState := firstNonEmpty(overrides.StateDir, os.Getenv("KERNMD_STATE_DIR"))
	explicitVault := firstNonEmpty(overrides.VaultPath, os.Getenv("KERNMD_VAULT_PATH"))

	if explicitState != "" {
		candidate := filepath.Join(explicitState, "config.yaml")
		if ok, err := regularFileExists(candidate); err == nil && ok {
			return resolvedSource{configPath: candidate}, nil
		}
		return globalConfigFallback()
	}

	if explicitVault != "" {
		if dataRoot, err := defaultDataRoot(); err == nil {
			if entry, ok := lookupRegistryExact(dataRoot, explicitVault); ok && entry.StateDir != "" {
				candidate := filepath.Join(entry.StateDir, "config.yaml")
				if exists, statErr := regularFileExists(candidate); statErr == nil && exists {
					return resolvedSource{configPath: candidate, discoveredState: entry.StateDir}, nil
				}
			}
		}
		if sd, err := DefaultStateDir(explicitVault); err == nil {
			candidate := filepath.Join(sd, "config.yaml")
			if exists, statErr := regularFileExists(candidate); statErr == nil && exists {
				return resolvedSource{configPath: candidate, discoveredState: sd}, nil
			}
		}
		return globalConfigFallback()
	}

	if cwd, err := os.Getwd(); err == nil && strings.TrimSpace(cwd) != "" {
		if src, ok := lookupVaultForCWD(cwd); ok {
			return src, nil
		}
	}

	if vaults, err := DiscoverVaults(); err == nil && len(vaults) == 1 {
		v := vaults[0]
		return resolvedSource{
			configPath:      v.ConfigPath,
			discoveredVault: v.VaultPath,
			discoveredState: v.StateDir,
		}, nil
	}

	return globalConfigFallback()
}

func globalConfigFallback() (resolvedSource, error) {
	globalPath, err := DefaultGlobalConfigPath()
	if err != nil {
		return resolvedSource{}, nil
	}
	if ok, statErr := regularFileExists(globalPath); statErr == nil && ok {
		return resolvedSource{configPath: globalPath, isGlobalFallback: true}, nil
	}
	return resolvedSource{}, nil
}

func lookupVaultForCWD(cwd string) (resolvedSource, bool) {
	dataRoot, err := defaultDataRoot()
	if err != nil {
		return resolvedSource{}, false
	}

	if entry, ok := lookupRegistryPrefix(dataRoot, cwd); ok {
		candidate := filepath.Join(entry.StateDir, "config.yaml")
		if exists, statErr := regularFileExists(candidate); statErr == nil && exists {
			return resolvedSource{
				configPath:      candidate,
				discoveredVault: entry.VaultPath,
				discoveredState: entry.StateDir,
			}, true
		}
		return resolvedSource{
			discoveredVault: entry.VaultPath,
			discoveredState: entry.StateDir,
		}, true
	}

	cur, err := canonicalPath(cwd)
	if err != nil {
		return resolvedSource{}, false
	}
	for {
		if sd, sdErr := DefaultStateDir(cur); sdErr == nil {
			candidate := filepath.Join(sd, "config.yaml")
			if exists, statErr := regularFileExists(candidate); statErr == nil && exists {
				return resolvedSource{
					configPath:      candidate,
					discoveredVault: cur,
					discoveredState: sd,
				}, true
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return resolvedSource{}, false
}

func readVaultRegistry(dataRoot string) []vaultRegistryEntry {
	data, err := os.ReadFile(filepath.Join(dataRoot, "registry.json"))
	if err != nil || len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	var reg vaultRegistryFile
	if err := json.Unmarshal(data, &reg); err != nil {
		return nil
	}
	return reg.Vaults
}

func lookupRegistryExact(dataRoot, vaultPath string) (vaultRegistryEntry, bool) {
	canonVault, err := canonicalPath(vaultPath)
	if err != nil {
		return vaultRegistryEntry{}, false
	}
	for _, entry := range readVaultRegistry(dataRoot) {
		if strings.TrimSpace(entry.VaultPath) == "" || strings.TrimSpace(entry.StateDir) == "" {
			continue
		}
		entryCanon, cErr := canonicalPath(entry.VaultPath)
		if cErr == nil && entryCanon == canonVault {
			return entry, true
		}
	}
	return vaultRegistryEntry{}, false
}

func lookupRegistryPrefix(dataRoot, cwd string) (vaultRegistryEntry, bool) {
	canonCwd, err := canonicalPath(cwd)
	if err != nil {
		return vaultRegistryEntry{}, false
	}
	var best vaultRegistryEntry
	bestLen := -1
	for _, entry := range readVaultRegistry(dataRoot) {
		if strings.TrimSpace(entry.VaultPath) == "" || strings.TrimSpace(entry.StateDir) == "" {
			continue
		}
		canonVault, cErr := canonicalPath(entry.VaultPath)
		if cErr != nil || !isSameOrSubpath(canonVault, canonCwd) {
			continue
		}
		if len(canonVault) > bestLen {
			bestLen = len(canonVault)
			best = entry
			best.VaultPath = canonVault
		}
	}
	if bestLen < 0 {
		return vaultRegistryEntry{}, false
	}
	return best, true
}

func regularFileExists(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return !info.IsDir(), nil
}

func isSameOrSubpath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func sameCanonicalPath(a, b string) bool {
	ca, err := canonicalPath(a)
	if err != nil {
		return false
	}
	cb, err := canonicalPath(b)
	if err != nil {
		return false
	}
	return ca == cb
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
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
