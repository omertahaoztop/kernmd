package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"

	"github.com/omertahaoztop/kernmd/internal/api"
	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/doctor"
	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/inbox"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/mcpserver"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
	"github.com/omertahaoztop/kernmd/internal/web"
)

const (
	embedDebounceDelay  = 500 * time.Millisecond
	embedBusyRetryDelay = time.Minute
	httpShutdownTimeout = 5 * time.Second
)

type runtimeEnv struct {
	cfg      config.Config
	store    *vault.Store
	db       *index.DB
	syncer   *index.Syncer
	graph    *graph.Service
	embedder search.Embedder
	vec      *search.VectorIndex
	searcher *search.HybridSearcher
}

func (r *runtimeEnv) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	return r.db.Close()
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runWithIO(ctx, args, nil, stdout, stderr)
}

func runWithIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 2
	}

	var err error
	switch args[0] {
	case "--version", "-version", "version":
		_, _ = fmt.Fprintf(stdout, "kernmd %s\n", version)
		return 0
	case "--help", "-h", "help":
		printUsage(stdout)
		return 0
	case "init":
		err = runInit(ctx, args[1:], stdout, stderr)
	case "serve":
		err = runServeWithReady(ctx, args[1:], stdout, stderr, nil)
	case "mcp":
		err = runMCP(ctx, args[1:], stderr)
	case "search":
		err = runSearch(ctx, args[1:], stdout, stderr)
	case "sync":
		err = runSync(ctx, args[1:], stdout, stderr)
	case "reindex":
		err = runReindex(ctx, args[1:], stdout, stderr)
	case "doctor":
		err = runDoctor(ctx, args[1:], stdout, stderr)
	case "benchmark":
		err = runBenchmark(ctx, args[1:], stdout, stderr)
	case "graph":
		err = runGraph(ctx, args[1:], stdout, stderr)
	case "checkpoint":
		err = runCheckpoint(ctx, args[1:], stdout, stderr)
	case "clients":
		err = runClients(args[1:], stdout, stderr)
	case "hook":
		err = runHook(ctx, args[1:], stdin, stdout, stderr)
	case "receipts":
		err = runReceipts(args[1:], stdout, stderr)
	case "link":
		err = runLink(args[1:], stdout, stderr)
	case "unlink":
		err = runUnlink(args[1:], stdout, stderr)
	case "links":
		err = runLinks(args[1:], stdout, stderr)
	case "export":
		err = runExport(ctx, args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown subcommand %q\n", args[0])
		printUsage(stderr)
		return 2
	}

	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: kernmd <command> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  init <vault>         Initialize state outside vault and run initial sync")
	_, _ = fmt.Fprintln(w, "  serve                Start Web UI, REST API, HTTP MCP, and file watcher")
	_, _ = fmt.Fprintln(w, "  mcp                  Run stdio MCP server")
	_, _ = fmt.Fprintln(w, "  search <query>       Search notes across hybrid, text, semantic, title, or permalink")
	_, _ = fmt.Fprintln(w, "  sync                 Incrementally sync vault files into SQLite index")
	_, _ = fmt.Fprintln(w, "  reindex              Re-sync vault and rebuild embeddings (--embeddings)")
	_, _ = fmt.Fprintln(w, "  doctor               Check links, wiki schema, secrets, review dates, and orphans")
	_, _ = fmt.Fprintln(w, "  benchmark <file>     Run precision@K evaluation on golden questions JSON")
	_, _ = fmt.Fprintln(w, "  graph export         Export knowledge graph as GraphML or CSV")
	_, _ = fmt.Fprintln(w, "  export --bundle      Export secret-free, non-private Markdown summary bundle")
	_, _ = fmt.Fprintln(w, "  checkpoint           Create, list, or restore private-ref Git checkpoints")
	_, _ = fmt.Fprintln(w, "  clients              Manage agent client configs, skills, and hook wiring")
	_, _ = fmt.Fprintln(w, "  link [repo]          Link a repo/worktree to a vault project in external registry")
	_, _ = fmt.Fprintln(w, "  unlink [repo]        Remove a project link from external registry")
	_, _ = fmt.Fprintln(w, "  links                List registered project-to-vault links")
	_, _ = fmt.Fprintln(w, "  hook                 Run scoped agent lifecycle hook handlers")
	_, _ = fmt.Fprintln(w, "  receipts             List metadata-only Stop hook activation receipts")
	_, _ = fmt.Fprintln(w, "  version              Print version")
}

func runInit(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath string
		stateDir   string
		vaultFlag  string
		demo       bool
		jsonOut    bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path (must be outside vault)")
	fs.StringVar(&vaultFlag, "vault", "", "Vault directory path")
	fs.BoolVar(&demo, "demo", false, "Seed a demo vault when target directory is empty")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	pos, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	vaultPath := strings.TrimSpace(vaultFlag)
	if vaultPath == "" && len(pos) > 0 {
		vaultPath = strings.TrimSpace(pos[0])
	}
	if vaultPath == "" {
		return errors.New("usage: kernmd init <vault> [--demo] [--state-dir PATH]")
	}

	if err := os.MkdirAll(vaultPath, 0o755); err != nil {
		return fmt.Errorf("create vault dir %q: %w", vaultPath, err)
	}

	if demo {
		if err := seedDemoVault(vaultPath); err != nil {
			return err
		}
	}

	cfg, err := config.Load(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o755); err != nil {
		return fmt.Errorf("create state dir %q: %w", cfg.StateDir, err)
	}

	absVault, err := filepath.Abs(cfg.VaultPath)
	if err == nil {
		if realVault, evalErr := filepath.EvalSymlinks(absVault); evalErr == nil {
			absVault = realVault
		}
		cfg.VaultPath = absVault
	}

	explicitConfig := strings.TrimSpace(configPath) != "" || strings.TrimSpace(os.Getenv("KERNMD_CONFIG")) != ""
	writtenConfig := ""
	if !explicitConfig {
		defaultCfgPath := filepath.Join(cfg.StateDir, "config.yaml")
		if _, statErr := os.Stat(defaultCfgPath); errors.Is(statErr, os.ErrNotExist) {
			initCfg := cfg
			initCfg.LocalMode = true
			if initCfg.ListenAddr == "" || initCfg.ListenAddr == ":7474" {
				initCfg.ListenAddr = "127.0.0.1:7474"
			}
			rawYAML, mErr := yaml.Marshal(initCfg)
			if mErr != nil {
				return fmt.Errorf("marshal initial config: %w", mErr)
			}
			if wErr := os.WriteFile(defaultCfgPath, rawYAML, 0o600); wErr != nil {
				return fmt.Errorf("write config %q: %w", defaultCfgPath, wErr)
			}
			writtenConfig = defaultCfgPath
		}
	}

	effectiveConfig := writtenConfig
	if effectiveConfig == "" {
		effectiveConfig = cfg.ConfigPath
	}

	store, err := vault.NewStore(cfg.VaultPath, cfg.SensitiveDirs)
	if err != nil {
		return err
	}
	db, err := index.Open(cfg.StateDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	syncer := index.NewSyncer(store, db)
	stats, err := syncer.Sync(ctx)
	if err != nil {
		return err
	}

	if jsonOut {
		return writePrettyJSON(stdout, struct {
			VaultPath  string          `json:"vault_path"`
			StateDir   string          `json:"state_dir"`
			ConfigPath string          `json:"config_path,omitempty"`
			DemoSeeded bool            `json:"demo_seeded,omitempty"`
			Sync       index.SyncStats `json:"sync"`
		}{
			VaultPath:  cfg.VaultPath,
			StateDir:   cfg.StateDir,
			ConfigPath: effectiveConfig,
			DemoSeeded: demo,
			Sync:       stats,
		})
	}

	_, _ = fmt.Fprintf(stdout, "Initialized kernmd vault: %s\n", cfg.VaultPath)
	_, _ = fmt.Fprintf(stdout, "State directory: %s\n", cfg.StateDir)
	if writtenConfig != "" {
		_, _ = fmt.Fprintf(stdout, "Config written: %s\n", writtenConfig)
	} else if effectiveConfig != "" {
		_, _ = fmt.Fprintf(stdout, "Config: %s\n", effectiveConfig)
	}
	_, _ = fmt.Fprintf(stdout, "Initial sync: added=%d updated=%d skipped=%d errors=%d\n",
		stats.Added, stats.Updated, stats.Skipped, stats.Errors)
	switch {
	case strings.TrimSpace(configPath) != "":
		if strings.TrimSpace(stateDir) != "" {
			_, _ = fmt.Fprintf(stdout, "Next: kernmd serve --config %q --local --vault %q --state-dir %q\n", configPath, cfg.VaultPath, cfg.StateDir)
		} else {
			_, _ = fmt.Fprintf(stdout, "Next: kernmd serve --config %q --local --vault %q\n", configPath, cfg.VaultPath)
		}
	case strings.TrimSpace(stateDir) != "":
		_, _ = fmt.Fprintf(stdout, "Next: kernmd serve --local --vault %q --state-dir %q\n", cfg.VaultPath, cfg.StateDir)
	default:
		_, _ = fmt.Fprintf(stdout, "Next: kernmd serve --local --vault %q\n", cfg.VaultPath)
	}
	return nil
}

func runServeWithReady(ctx context.Context, args []string, stdout, stderr io.Writer, onReady func(addr string)) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath  string
		vaultPath   string
		stateDir    string
		listenAddr  string
		localMode   bool
		gitAutoSync time.Duration
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.StringVar(&listenAddr, "listen", "", "HTTP listen address")
	fs.BoolVar(&localMode, "local", false, "Run in local loopback mode without Bearer tokens")
	fs.DurationVar(&gitAutoSync, "git-auto-sync", 0, "Optional git auto-sync interval (e.g. 5m)")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	explicit := visitedFlags(fs)
	overrides := config.Overrides{
		VaultPath:  vaultPath,
		StateDir:   stateDir,
		ListenAddr: listenAddr,
		LocalMode:  localMode,
	}
	cfg, err := loadCommandConfig(configPath, overrides)
	if err != nil {
		return err
	}
	if explicit["local"] {
		cfg.LocalMode = localMode
	}
	if explicit["git-auto-sync"] {
		cfg.GitAutoSync = gitAutoSync
	}
	if cfg.LocalMode && !isLoopbackListenAddr(cfg.ListenAddr) {
		return fmt.Errorf("--local requires a loopback listen address (127.0.0.1, ::1, or localhost), got %q", cfg.ListenAddr)
	}
	if !cfg.LocalMode && cfg.ReadToken == "" && cfg.WriteToken == "" {
		slog.Warn("running in server mode with no read_token or write_token configured; API and MCP endpoints will reject requests")
	}

	env, err := openRuntimeEnv(ctx, cfg, true)
	if err != nil {
		return err
	}
	defer func() { _ = env.Close() }()

	debouncer := newEmbedDebouncer(ctx, env.vec, embedDebounceDelay, embedBusyRetryDelay)
	defer debouncer.Close()

	// Embedding runs asynchronously in background so writes never fail or block if the provider is offline.
	env.syncer.OnPostSync(func(context.Context) error {
		debouncer.Trigger()
		return nil
	})

	stats, err := env.syncer.Sync(ctx)
	if err != nil {
		return fmt.Errorf("initial sync: %w", err)
	}
	slog.Info("initial vault sync complete",
		"added", stats.Added,
		"updated", stats.Updated,
		"deleted", stats.Deleted,
		"skipped", stats.Skipped,
		"errors", stats.Errors,
	)

	docOpts := doctor.Options{
		StaleDays:       cfg.StaleDays,
		CheckWikiSchema: cfg.WikiSchema,
	}
	hub := api.NewHub()
	mcpSvc := mcpserver.New(mcpserver.Deps{
		Store:         env.store,
		DB:            env.db,
		Syncer:        env.syncer,
		Searcher:      env.searcher,
		Graph:         env.graph,
		Vec:           env.vec,
		DoctorOptions: docOpts,
		ServerVersion: version,
	})
	handler := api.NewServer(api.Deps{
		Config:        cfg,
		Store:         env.store,
		DB:            env.db,
		Syncer:        env.syncer,
		Searcher:      env.searcher,
		Graph:         env.graph,
		Vec:           env.vec,
		MCP:           mcpSvc,
		Hub:           hub,
		DoctorOptions: docOpts,
		WebHandler:    web.Handler(),
	})

	watcher, err := index.Start(ctx, env.store.Root(), func(paths []string) {
		if slices.Contains(paths, "") {
			if _, syncErr := env.syncer.Sync(ctx); syncErr != nil && ctx.Err() == nil {
				slog.Warn("watcher full sync failed", "error", syncErr)
			}
			debouncer.Trigger()
			return
		}
		for _, p := range paths {
			if ctx.Err() != nil {
				return
			}
			if _, syncErr := env.syncer.SyncPath(ctx, p); syncErr != nil && ctx.Err() == nil {
				slog.Warn("watcher sync failed", "path", p, "error", syncErr)
			}
		}
		debouncer.Trigger()
	})
	if err != nil {
		return fmt.Errorf("start vault watcher: %w", err)
	}
	defer func() { _ = watcher.Close() }()

	var gitSyncer *api.GitAutoSyncer
	if cfg.GitAutoSync > 0 {
		gitSyncer = api.NewGitAutoSyncer()
		gitSyncer.Start(ctx, env.store.Root(), cfg.GitAutoSync, env.store.WriteLocker(), func(msg string) {
			slog.Warn(msg)
		})
	}
	defer func() {
		if gitSyncer != nil {
			gitSyncer.Wait()
		}
	}()

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen %q: %w", cfg.ListenAddr, err)
	}

	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// Cancel request contexts (including open SSE streams) immediately on shutdown.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	srvErrCh := make(chan error, 1)
	go func() {
		err := httpSrv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			srvErrCh <- nil
			return
		}
		srvErrCh <- err
	}()

	boundAddr := ln.Addr().String()
	_, _ = fmt.Fprintf(stdout, "kernmd serving %s on http://%s (mode=%s)\n",
		env.store.Root(), boundAddr, map[bool]string{true: "local", false: "server"}[cfg.LocalMode])
	if onReady != nil {
		onReady(boundAddr)
	}

	select {
	case serveErr := <-srvErrCh:
		return serveErr
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			_ = httpSrv.Close()
			<-srvErrCh
			if !errors.Is(err, context.Canceled) {
				return fmt.Errorf("http server shutdown: %w", err)
			}
			return nil
		}
		return <-srvErrCh
	}
}

func runMCP(ctx context.Context, args []string, stderr io.Writer) error {
	return runMCPWithTransport(ctx, args, stderr, nil)
}

func runMCPWithTransport(ctx context.Context, args []string, stderr io.Writer, transport mcp.Transport) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath string
		vaultPath  string
		stateDir   string
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	env, err := openRuntimeEnv(ctx, cfg, true)
	if err != nil {
		return err
	}
	defer func() { _ = env.Close() }()

	debouncer := newEmbedDebouncer(ctx, env.vec, embedDebounceDelay, embedBusyRetryDelay)
	defer debouncer.Close()

	env.syncer.OnPostSync(func(context.Context) error {
		debouncer.Trigger()
		return nil
	})

	if _, err := env.syncer.Sync(ctx); err != nil {
		return fmt.Errorf("initial sync: %w", err)
	}

	svc := mcpserver.New(mcpserver.Deps{
		Store:    env.store,
		DB:       env.db,
		Syncer:   env.syncer,
		Searcher: env.searcher,
		Graph:    env.graph,
		Vec:      env.vec,
		DoctorOptions: doctor.Options{
			StaleDays:       cfg.StaleDays,
			CheckWikiSchema: cfg.WikiSchema,
		},
		ServerVersion: version,
	})

	var runErr error
	if transport != nil {
		runErr = svc.ServerForScope(mcpserver.ScopeReadWrite).Run(ctx, transport)
	} else {
		runErr = svc.RunStdio(ctx)
	}
	if runErr != nil && !errors.Is(runErr, context.Canceled) && ctx.Err() == nil {
		return runErr
	}
	return nil
}

func runSearch(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath        string
		vaultPath         string
		stateDir          string
		mode              string
		lines             int
		jsonOut           bool
		audience          string
		kind              string
		status            string
		project           string
		pathPrefix        string
		tagsRaw           string
		since             string
		includeSuperseded bool
		includeUntrusted  bool
		compact           bool
		page              int
		pageSize          int
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.StringVar(&mode, "mode", "hybrid", "Search mode: hybrid, text, semantic, title, or permalink")
	fs.IntVar(&lines, "lines", 0, "Matching lines per hit")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")
	fs.StringVar(&audience, "audience", "internal", "Audience: internal, public, or private")
	fs.StringVar(&kind, "kind", "", "Filter by note kind")
	fs.StringVar(&status, "status", "", "Filter by note status")
	fs.StringVar(&project, "project", "", "Filter by project")
	fs.StringVar(&pathPrefix, "path-prefix", "", "Filter by path prefix")
	fs.StringVar(&tagsRaw, "tags", "", "Comma-separated required tags")
	fs.StringVar(&since, "since", "", "Updated since YYYY-MM-DD, RFC3339, or duration (e.g. 7d)")
	fs.BoolVar(&includeSuperseded, "include-superseded", false, "Include superseded notes")
	fs.BoolVar(&includeUntrusted, "include-untrusted", false, "Include untrusted notes")
	fs.BoolVar(&compact, "compact", false, "Omit snippets and line matches")
	fs.IntVar(&page, "page", 1, "Result page number")
	fs.IntVar(&pageSize, "page-size", 20, "Results per page")

	pos, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	normMode := strings.ToLower(strings.TrimSpace(mode))
	loadVec := normMode == "" || normMode == "hybrid" || normMode == "semantic"
	env, err := openRuntimeEnv(ctx, cfg, loadVec)
	if err != nil {
		return err
	}
	defer func() { _ = env.Close() }()

	var excluded map[string]bool
	if !includeSuperseded {
		excluded, _, err = env.graph.SupersededPathsForAudience(audience)
		if err != nil {
			return err
		}
	}

	var tags []string
	for part := range strings.SplitSeq(tagsRaw, ",") {
		if t := strings.TrimSpace(part); t != "" {
			tags = append(tags, t)
		}
	}

	q := search.Query{
		Text:              strings.Join(pos, " "),
		Mode:              normMode,
		PathPrefix:        pathPrefix,
		Kind:              kind,
		Status:            status,
		Project:           project,
		Audience:          audience,
		Since:             since,
		Tags:              tags,
		IncludeSuperseded: includeSuperseded,
		IncludeUntrusted:  includeUntrusted,
		Compact:           compact,
		Lines:             lines,
		Page:              page,
		PageSize:          pageSize,
	}

	hits, err := env.searcher.Search(ctx, q, excluded)
	if err != nil {
		return err
	}
	if hits == nil {
		hits = []search.Hit{}
	}

	if jsonOut {
		return writePrettyJSON(stdout, struct {
			Hits  []search.Hit `json:"hits"`
			Count int          `json:"count"`
		}{
			Hits:  hits,
			Count: len(hits),
		})
	}

	if len(hits) == 0 {
		_, _ = fmt.Fprintln(stdout, "No results.")
		return nil
	}
	for i, h := range hits {
		_, _ = fmt.Fprintf(stdout, "%d. %s (score=%.4f)", i+1, h.Path, h.Score)
		if h.Title != "" {
			_, _ = fmt.Fprintf(stdout, " — %s", h.Title)
		}
		_, _ = fmt.Fprintln(stdout)
		if h.Snippet != "" {
			_, _ = fmt.Fprintf(stdout, "   %s\n", strings.ReplaceAll(h.Snippet, "\n", " "))
		}
		for _, m := range h.Matches {
			_, _ = fmt.Fprintf(stdout, "   L%d: %s\n", m.Line, m.Text)
		}
	}
	return nil
}

func runSync(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath string
		vaultPath  string
		stateDir   string
		jsonOut    bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	env, err := openRuntimeEnv(ctx, cfg, false)
	if err != nil {
		return err
	}
	defer func() { _ = env.Close() }()

	start := time.Now()
	stats, err := env.syncer.Sync(ctx)
	if err != nil {
		return err
	}

	var embedded, skippedPrivate int
	var embedWarning string
	if env.vec != nil && env.vec.Embedder() != nil {
		var embedErr error
		embedded, skippedPrivate, embedErr = env.vec.EmbedPending(ctx)
		if embedErr != nil {
			embedWarning = embedErr.Error()
		}
	}
	elapsed := time.Since(start)

	if jsonOut {
		return writePrettyJSON(stdout, struct {
			index.SyncStats
			Embedded       int    `json:"embedded,omitempty"`
			SkippedPrivate int    `json:"skipped_private,omitempty"`
			EmbedWarning   string `json:"embed_warning,omitempty"`
			DurationMs     int64  `json:"duration_ms"`
		}{
			SyncStats:      stats,
			Embedded:       embedded,
			SkippedPrivate: skippedPrivate,
			EmbedWarning:   embedWarning,
			DurationMs:     elapsed.Milliseconds(),
		})
	}

	_, _ = fmt.Fprintf(stdout, "Synced %s in %s: added=%d updated=%d deleted=%d skipped=%d errors=%d\n",
		env.store.Root(), elapsed.Round(time.Millisecond),
		stats.Added, stats.Updated, stats.Deleted, stats.Skipped, stats.Errors)
	if env.vec != nil && env.vec.Embedder() != nil {
		_, _ = fmt.Fprintf(stdout, "Embeddings: embedded=%d skipped_private=%d\n", embedded, skippedPrivate)
		if embedWarning != "" {
			_, _ = fmt.Fprintf(stderr, "warning: embedding failed: %s\n", embedWarning)
		}
	}
	return nil
}

func runReindex(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("reindex", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath string
		vaultPath  string
		stateDir   string
		embeddings bool
		jsonOut    bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.BoolVar(&embeddings, "embeddings", false, "Clear and regenerate all chunk embeddings")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	env, err := openRuntimeEnv(ctx, cfg, false)
	if err != nil {
		return err
	}
	defer func() { _ = env.Close() }()

	start := time.Now()
	stats, err := env.syncer.Sync(ctx)
	if err != nil {
		return err
	}

	if embeddings {
		if err := env.vec.ReindexAll(ctx); err != nil {
			return err
		}
	}
	elapsed := time.Since(start)

	if jsonOut {
		return writePrettyJSON(stdout, struct {
			Sync       index.SyncStats `json:"sync"`
			Embeddings bool            `json:"embeddings"`
			DurationMs int64           `json:"duration_ms"`
		}{
			Sync:       stats,
			Embeddings: embeddings,
			DurationMs: elapsed.Milliseconds(),
		})
	}

	_, _ = fmt.Fprintf(stdout, "Reindexed %s in %s: added=%d updated=%d deleted=%d skipped=%d errors=%d embeddings=%t\n",
		env.store.Root(), elapsed.Round(time.Millisecond),
		stats.Added, stats.Updated, stats.Deleted, stats.Skipped, stats.Errors, embeddings)
	return nil
}

func runDoctor(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath string
		vaultPath  string
		stateDir   string
		staleDays  int
		wikiSchema bool
		freshness  bool
		jsonOut    bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.IntVar(&staleDays, "stale-days", 0, "Git staleness threshold in days (0 disables)")
	fs.BoolVar(&wikiSchema, "wiki-schema", false, "Validate required wiki frontmatter fields")
	fs.BoolVar(&freshness, "freshness", false, "Flag undated volatile numeric status statements")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	explicit := visitedFlags(fs)
	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	env, err := openRuntimeEnv(ctx, cfg, cfg.Embedding.Provider != "" && cfg.Embedding.Provider != "none")
	if err != nil {
		return err
	}
	defer func() { _ = env.Close() }()

	opts := doctor.Options{
		StaleDays:       cfg.StaleDays,
		CheckWikiSchema: cfg.WikiSchema,
		CheckFreshness:  freshness,
	}
	if explicit["stale-days"] {
		opts.StaleDays = staleDays
	}
	if explicit["wiki-schema"] {
		opts.CheckWikiSchema = wikiSchema
	}

	report, err := doctor.Run(ctx, env.store, env.db, env.graph, env.vec, opts)
	if err != nil {
		return err
	}

	if jsonOut {
		return writePrettyJSON(stdout, report)
	}

	_, _ = fmt.Fprintf(stdout, "Notes: %d | Wiki pages: %d | Links: %d | Embeddings: %s\n",
		report.NoteCount, report.WikiCount, report.LinkCount, report.EmbeddingStatus)
	_, _ = fmt.Fprintf(stdout, "Stubs: %d | Orphan rate: %.1f%% | Untriaged raw: %d | Low confidence: %d\n",
		report.StubCount, report.OrphanRate, len(report.UntriagedRaw), len(report.LowConfidence))
	_, _ = fmt.Fprintf(stdout, "Errors (%d):\n", len(report.Errors))
	for _, iss := range report.Errors {
		printIssue(stdout, iss)
	}
	_, _ = fmt.Fprintf(stdout, "Warnings (%d):\n", len(report.Warnings))
	for _, iss := range report.Warnings {
		printIssue(stdout, iss)
	}
	_, _ = fmt.Fprintf(stdout, "Orphans (%d):\n", len(report.Orphans))
	for _, p := range report.Orphans {
		_, _ = fmt.Fprintf(stdout, "  %s\n", p)
	}
	if len(report.UntriagedRaw) > 0 {
		_, _ = fmt.Fprintf(stdout, "Untriaged raw (%d):\n", len(report.UntriagedRaw))
		for _, p := range report.UntriagedRaw {
			_, _ = fmt.Fprintf(stdout, "  %s\n", p)
		}
	}
	if len(report.LowConfidence) > 0 {
		_, _ = fmt.Fprintf(stdout, "Low confidence (%d):\n", len(report.LowConfidence))
		for _, iss := range report.LowConfidence {
			printIssue(stdout, iss)
		}
	}
	return nil
}

func runBenchmark(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("benchmark", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath string
		vaultPath  string
		stateDir   string
		mode       string
		topK       int
		jsonOut    bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.StringVar(&mode, "mode", "hybrid", "Search mode: hybrid, text, or semantic")
	fs.IntVar(&topK, "top-k", 5, "Top-K cutoff for precision@K")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	pos, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || strings.TrimSpace(pos[0]) == "" {
		return errors.New("usage: kernmd benchmark <questions.json> [--mode hybrid|text|semantic] [--top-k 5]")
	}

	questions, err := loadBenchmarkQuestions(pos[0])
	if err != nil {
		return err
	}

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	normMode := strings.ToLower(strings.TrimSpace(mode))
	loadVec := normMode == "" || normMode == "hybrid" || normMode == "semantic"
	env, err := openRuntimeEnv(ctx, cfg, loadVec)
	if err != nil {
		return err
	}
	defer func() { _ = env.Close() }()

	res, err := doctor.RunBenchmark(ctx, env.searcher, env.graph, questions, normMode, topK)
	if err != nil {
		return err
	}

	if jsonOut {
		return writePrettyJSON(stdout, res)
	}

	_, _ = fmt.Fprintf(stdout, "Benchmark (%s @%d): K=%d/%d S=%d/%d Total=%d/%d\n",
		normMode, topK, res.KHit, res.KTotal, res.SHit, res.STotal, res.TotalHit, res.Total)
	if len(res.Missed) > 0 {
		_, _ = fmt.Fprintf(stdout, "Missed (%d):\n", len(res.Missed))
		for _, q := range res.Missed {
			_, _ = fmt.Fprintf(stdout, "  [%d] (%s) %q -> expected: %s\n", q.ID, q.Type, q.Query, q.ExpectedPath)
		}
	}
	return nil
}

func loadCommandConfig(configPath string, overrides config.Overrides) (config.Config, error) {
	cfg, err := config.Load(configPath, overrides)
	if err != nil {
		return config.Config{}, err
	}
	if strings.TrimSpace(cfg.VaultPath) == "" {
		if vaults, listErr := config.DiscoverVaults(); listErr == nil && len(vaults) > 1 {
			return config.Config{}, fmt.Errorf("multiple initialized vaults found (%d); pass --vault, --config, or set KERNMD_VAULT_PATH", len(vaults))
		}
		return config.Config{}, errors.New("vault path is required (pass --vault, --config, or set KERNMD_VAULT_PATH)")
	}
	return cfg, nil
}

func openRuntimeEnv(ctx context.Context, cfg config.Config, loadVec bool) (*runtimeEnv, error) {
	store, err := vault.NewStore(cfg.VaultPath, cfg.SensitiveDirs)
	if err != nil {
		return nil, err
	}
	db, err := index.Open(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	if err := db.CheckVaultRoot(store.Root()); err != nil {
		_ = db.Close()
		return nil, err
	}

	embedder, err := search.NewEmbedder(cfg.Embedding)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	vec, err := search.NewVectorIndex(db, embedder, cfg.Embedding)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if loadVec && embedder != nil {
		if err := vec.Load(ctx); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("load vector index: %w", err)
		}
	}

	searcher := search.NewHybridSearcher(db, store, vec)
	searcher.SetSynonyms(cfg.Synonyms)

	return &runtimeEnv{
		cfg:      cfg,
		store:    store,
		db:       db,
		syncer:   index.NewSyncer(store, db),
		graph:    graph.NewService(db),
		embedder: embedder,
		vec:      vec,
		searcher: searcher,
	}, nil
}

type embedDebouncer struct {
	vec        *search.VectorIndex
	delay      time.Duration
	retryDelay time.Duration
	ctx        context.Context
	cancel     context.CancelFunc
	triggerCh  chan struct{}
	wg         sync.WaitGroup
}

func newEmbedDebouncer(parent context.Context, vec *search.VectorIndex, delay, retryDelay time.Duration) *embedDebouncer {
	ctx, cancel := context.WithCancel(parent)
	d := &embedDebouncer{
		vec:        vec,
		delay:      delay,
		retryDelay: retryDelay,
		ctx:        ctx,
		cancel:     cancel,
		triggerCh:  make(chan struct{}, 1),
	}
	if vec != nil && vec.Embedder() != nil {
		d.wg.Add(1)
		go d.loop()
	}
	return d
}

func (d *embedDebouncer) Trigger() {
	if d == nil || d.vec == nil || d.vec.Embedder() == nil {
		return
	}
	select {
	case d.triggerCh <- struct{}{}:
	default:
	}
}

func (d *embedDebouncer) Close() {
	if d == nil {
		return
	}
	d.cancel()
	d.wg.Wait()
}

func (d *embedDebouncer) loop() {
	defer d.wg.Done()
	// A single retry timer re-runs EmbedPending while another process holds the embedding lease.
	retry := time.NewTimer(0)
	retry.Stop()
	defer retry.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-d.triggerCh:
			retry.Stop()
		case <-retry.C:
		}

		timer := time.NewTimer(d.delay)
		coalescing := true
		for coalescing {
			select {
			case <-d.ctx.Done():
				timer.Stop()
				return
			case <-d.triggerCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(d.delay)
			case <-timer.C:
				coalescing = false
			}
		}

		_, _, err := d.vec.EmbedPending(d.ctx)
		switch {
		case err == nil || d.ctx.Err() != nil:
		case errors.Is(err, search.ErrEmbedBusy):
			// Another process (e.g. kernmd serve) owns the backlog; check again later so nothing stays pending.
			retry.Reset(d.retryDelay)
		default:
			slog.Warn("background embedding failed", "error", err)
		}
	}
}

// parseFlagsInterspersed allows flags to appear before or after positional arguments.
func parseFlagsInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var (
		flagArgs   []string
		positional []string
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
			if strings.Contains(arg, "=") {
				continue
			}
			name := strings.TrimPrefix(strings.TrimPrefix(arg, "--"), "-")
			f := fs.Lookup(name)
			if f == nil {
				continue
			}
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		positional = append(positional, arg)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	return positional, nil
}

func visitedFlags(fs *flag.FlagSet) map[string]bool {
	out := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		out[f.Name] = true
	})
	return out
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func loadBenchmarkQuestions(filePath string) ([]doctor.BenchmarkQuestion, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read benchmark file %q: %w", filePath, err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("benchmark file %q is empty", filePath)
	}

	if trimmed[0] == '{' {
		var wrapper struct {
			Questions []doctor.BenchmarkQuestion `json:"questions"`
		}
		if err := json.Unmarshal(trimmed, &wrapper); err != nil {
			return nil, fmt.Errorf("parse benchmark file %q: %w", filePath, err)
		}
		return wrapper.Questions, nil
	}

	var questions []doctor.BenchmarkQuestion
	if err := json.Unmarshal(trimmed, &questions); err != nil {
		return nil, fmt.Errorf("parse benchmark file %q: %w", filePath, err)
	}
	return questions, nil
}

func writePrettyJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printIssue(w io.Writer, iss doctor.Issue) {
	loc := iss.Path
	if loc != "" && iss.Line > 0 {
		loc = fmt.Sprintf("%s:%d", loc, iss.Line)
	}
	if loc != "" {
		_, _ = fmt.Fprintf(w, "  [%s] %s: %s\n", iss.Category, loc, iss.Message)
		return
	}
	_, _ = fmt.Fprintf(w, "  [%s] %s\n", iss.Category, iss.Message)
}

func runExport(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath   string
		vaultPath    string
		stateDir     string
		bundle       bool
		outPath      string
		project      string
		pathPrefix   string
		maxBytes     int
		includeTasks bool
		dryRun       bool
		jsonOut      bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.BoolVar(&bundle, "bundle", false, "Export clean summary bundle Markdown")
	fs.StringVar(&outPath, "o", "", "Output file path (writes atomically with 0600; defaults to stdout)")
	fs.StringVar(&project, "project", "", "Filter notes by project")
	fs.StringVar(&pathPrefix, "path-prefix", "", "Filter notes by path prefix")
	fs.IntVar(&maxBytes, "max-bytes", doctor.DefaultBundleMaxBytes, "Maximum bundle size in bytes")
	fs.BoolVar(&includeTasks, "include-tasks", true, "Include open non-private tasks summary")
	fs.BoolVar(&dryRun, "dry-run", false, "Report included/skipped notes without writing bundle content")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON summary/result")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if !bundle {
		return errors.New("usage: kernmd export --bundle [-o FILE] [--project NAME] [--path-prefix PREFIX] [--max-bytes N] [--dry-run] [--json]")
	}

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	env, err := openRuntimeEnv(ctx, cfg, false)
	if err != nil {
		return err
	}
	defer func() { _ = env.Close() }()

	res, err := doctor.BuildBundle(ctx, env.store, env.db, env.graph, doctor.BundleOptions{
		Project:      project,
		PathPrefix:   pathPrefix,
		MaxBytes:     maxBytes,
		IncludeTasks: includeTasks,
	})
	if err != nil {
		return err
	}

	if dryRun {
		res.Markdown = ""
		if jsonOut {
			return writePrettyJSON(stdout, res)
		}
		_, _ = fmt.Fprintf(stdout, "included: %d | skipped: %d | bytes: %d | truncated: %v\n",
			len(res.Included), len(res.Skipped), res.TotalBytes, res.Truncated)
		for _, sk := range res.Skipped {
			_, _ = fmt.Fprintf(stdout, "  skip [%s] %s\n", sk.Reason, sk.Path)
		}
		return nil
	}

	if jsonOut {
		return writePrettyJSON(stdout, res)
	}
	if strings.TrimSpace(outPath) == "" {
		_, err = io.WriteString(stdout, res.Markdown)
		return err
	}
	dir := filepath.Dir(outPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".kernmd-bundle-*")
	if err != nil {
		return fmt.Errorf("create temp bundle: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(res.Markdown); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpName, outPath); err != nil {
		return err
	}
	cleanup = false
	_, _ = fmt.Fprintf(stderr, "wrote %s (%d bytes, %d included, %d skipped)\n",
		outPath, res.TotalBytes, len(res.Included), len(res.Skipped))
	return nil
}

func runGraph(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: kernmd graph export --format graphml|csv [--folder ...] [--kind ...] [--tag ...] [--include-orphans]")
	}
	switch args[0] {
	case "export":
		return runGraphExport(ctx, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown graph subcommand %q (expected export)", args[0])
	}
}

func runGraphExport(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("graph export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath     string
		vaultPath      string
		stateDir       string
		format         string
		folder         string
		kind           string
		tag            string
		audience       string
		includeOrphans bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.StringVar(&format, "format", "graphml", "Export format: graphml or csv")
	fs.StringVar(&folder, "folder", "", "Filter by folder prefix")
	fs.StringVar(&kind, "kind", "", "Filter by note kind")
	fs.StringVar(&tag, "tag", "", "Filter by tag")
	fs.StringVar(&audience, "audience", "internal", "Audience: internal, public, or private")
	fs.BoolVar(&includeOrphans, "include-orphans", false, "Include orphan nodes in export")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	normFormat := strings.ToLower(strings.TrimSpace(format))
	switch normFormat {
	case "graphml", "csv":
	default:
		return fmt.Errorf("unsupported graph export format %q (expected graphml or csv)", format)
	}

	normAudience := strings.ToLower(strings.TrimSpace(audience))
	switch normAudience {
	case "", "internal", "public", "private":
		if normAudience == "" {
			normAudience = "internal"
		}
	default:
		return fmt.Errorf("invalid audience %q (expected internal, public, or private)", audience)
	}

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	env, err := openRuntimeEnv(ctx, cfg, false)
	if err != nil {
		return err
	}
	defer func() { _ = env.Close() }()

	filter := graph.FolderKindTagFilter{
		Folder:         folder,
		Kind:           kind,
		Tag:            tag,
		IncludeOrphans: includeOrphans,
	}

	if normFormat == "csv" {
		return graph.ExportCSV(env.graph, filter, normAudience, stdout)
	}
	return graph.ExportGraphML(env.graph, filter, normAudience, stdout)
}

func runCheckpoint(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: kernmd checkpoint <create|list|restore> [flags]")
	}
	switch args[0] {
	case "create":
		return runCheckpointCreate(ctx, args[1:], stdout, stderr)
	case "list":
		return runCheckpointList(ctx, args[1:], stdout, stderr)
	case "restore":
		return runCheckpointRestore(ctx, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown checkpoint subcommand %q (expected create, list, or restore)", args[0])
	}
}

func runCheckpointCreate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("checkpoint create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath string
		vaultPath  string
		stateDir   string
		label      string
		jsonOut    bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.StringVar(&label, "label", "", "Checkpoint label")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	store, err := vault.NewStore(cfg.VaultPath, cfg.SensitiveDirs)
	if err != nil {
		return err
	}

	info, err := inbox.CreateCheckpoint(ctx, store.Root(), label, store.WriteLocker())
	if err != nil {
		return err
	}
	if jsonOut {
		return writePrettyJSON(stdout, info)
	}
	_, _ = fmt.Fprintf(stdout, "Created checkpoint %s (ref=%s, label=%q)\n", info.ID, info.BeforeRef, info.Label)
	return nil
}

func runCheckpointList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("checkpoint list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath string
		vaultPath  string
		stateDir   string
		jsonOut    bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	if _, err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	list, err := inbox.ListCheckpoints(ctx, cfg.VaultPath)
	if err != nil {
		return err
	}
	if list == nil {
		list = []inbox.CheckpointInfo{}
	}
	if jsonOut {
		return writePrettyJSON(stdout, struct {
			Checkpoints []inbox.CheckpointInfo `json:"checkpoints"`
			Count       int                    `json:"count"`
		}{
			Checkpoints: list,
			Count:       len(list),
		})
	}
	if len(list) == 0 {
		_, _ = fmt.Fprintln(stdout, "No checkpoints.")
		return nil
	}
	for _, cp := range list {
		_, _ = fmt.Fprintf(stdout, "%s\t%s\t%s\n", cp.ID, time.Unix(cp.CreatedAt, 0).UTC().Format(time.RFC3339), cp.Label)
	}
	return nil
}

func runCheckpointRestore(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("checkpoint restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath string
		vaultPath  string
		stateDir   string
		jsonOut    bool
	)
	fs.StringVar(&configPath, "config", "", "Path to YAML config file")
	fs.StringVar(&vaultPath, "vault", "", "Vault directory path")
	fs.StringVar(&stateDir, "state-dir", "", "State directory path")
	fs.BoolVar(&jsonOut, "json", false, "Output JSON")

	pos, err := parseFlagsInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || strings.TrimSpace(pos[0]) == "" {
		return errors.New("usage: kernmd checkpoint restore <id> [--vault PATH]")
	}
	id := strings.TrimSpace(pos[0])

	cfg, err := loadCommandConfig(configPath, config.Overrides{
		VaultPath: vaultPath,
		StateDir:  stateDir,
	})
	if err != nil {
		return err
	}

	store, err := vault.NewStore(cfg.VaultPath, cfg.SensitiveDirs)
	if err != nil {
		return err
	}

	if err := inbox.RestoreCheckpoint(ctx, store.Root(), id, store.WriteLocker()); err != nil {
		return err
	}

	if cfg.StateDir != "" {
		if _, statErr := os.Stat(filepath.Join(cfg.StateDir, "index.sqlite")); statErr == nil {
			if env, openErr := openRuntimeEnv(ctx, cfg, false); openErr == nil {
				_, _ = env.syncer.Sync(ctx)
				_ = env.Close()
			}
		}
	}

	if jsonOut {
		return writePrettyJSON(stdout, struct {
			Restored string `json:"restored"`
		}{Restored: id})
	}
	_, _ = fmt.Fprintf(stdout, "Restored checkpoint %s\n", id)
	return nil
}

func seedDemoVault(vaultPath string) error {
	entries, err := os.ReadDir(vaultPath)
	if err != nil {
		return fmt.Errorf("read vault dir %q: %w", vaultPath, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("cannot seed demo vault: directory %q is not empty", vaultPath)
	}

	demoFiles := map[string]string{
		"wiki/README.md": `---
title: Demo Wiki Index
---
# Homelab Knowledge Base

- [[homelab]]
- [[pve1]]
`,
		"wiki/homelab.md": `---
id: homelab
kind: cluster
title: Homelab Cluster
status: active
tags: [infra, proxmox]
---
# Homelab Cluster

Primary three-node lab cluster hosted on [[pve1]].
`,
		"wiki/pve1.md": `---
id: pve1
kind: host
title: Proxmox Node 1
status: active
tags: [proxmox, zfs]
sources:
  - raw/2026-12-01-zfs-notes.md
---
# Proxmox Node 1

Hypervisor node in [[homelab]] running mirrored NVMe storage.
`,
		"tasks/setup-backups.md": `---
kind: task
title: Configure PBS Offsite Sync
status: active
priority: high
project: homelab
due_at: 2026-12-20
tags: [backup]
---
Schedule nightly Proxmox Backup Server verification for [[pve1]].
`,
		"tasks/review-alerts.md": `---
kind: task
title: Review Alert Routing
status: inbox
priority: medium
project: homelab
tags: [monitoring]
---
Verify notification routes for [[homelab]] alerts.
`,
		"raw/2026-12-01-zfs-notes.md": `---
title: ZFS Pool Layout Notes
trust: untrusted
tags: [zfs]
---
Collected notes on NVMe mirror ashift=12 tuning and ARC limits.
`,
		"raw/2026-12-02-uncompiled-clip.md": `---
title: Uncompiled Storage Article
trust: untrusted
tags: [storage]
---
Incoming reference clipping awaiting synthesis into a wiki page.
`,
		"decisions/2026-12-01-use-zfs-mirror.md": `---
id: dec-zfs-mirror
title: Use ZFS Mirror for Boot Pool
status: active
tags: [zfs, decision]
---
# Decision: Use ZFS Mirror for Boot Pool

Use mirrored NVMe drives on [[pve1]] for predictable rebuilds.
`,
	}

	for rel, content := range demoFiles {
		full := filepath.Join(vaultPath, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return fmt.Errorf("create demo dir for %s: %w", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return fmt.Errorf("write demo file %s: %w", rel, err)
		}
	}
	return nil
}
