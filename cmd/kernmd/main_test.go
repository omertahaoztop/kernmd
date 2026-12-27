package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/omertahaoztop/kernmd/internal/clients"
	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/doctor"
	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/hooks"
	"github.com/omertahaoztop/kernmd/internal/inbox"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/tasks"
)

func TestCLIEndToEndWorkflow(t *testing.T) {
	base := t.TempDir()
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")

	if err := os.MkdirAll(filepath.Join(vaultDir, "wiki"), 0o755); err != nil {
		t.Fatalf("mkdir wiki: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(vaultDir, "notes"), 0o755); err != nil {
		t.Fatalf("mkdir notes: %v", err)
	}

	alphaContent := strings.Join([]string{
		"---",
		"id: alpha-node",
		"kind: service",
		"title: Alpha Service",
		"status: active",
		"tags: [core]",
		"---",
		"",
		"# Alpha Service",
		"",
		"Handles primary authentication and token rotation.",
	}, "\n") + "\n"
	betaContent := strings.Join([]string{
		"---",
		"title: Beta Note",
		"tags: [ops]",
		"---",
		"",
		"# Beta Note",
		"",
		"See [[alpha-node]] for primary authentication.",
	}, "\n") + "\n"

	if err := os.WriteFile(filepath.Join(vaultDir, "wiki", "alpha-node.md"), []byte(alphaContent), 0o644); err != nil {
		t.Fatalf("write alpha-node.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "notes", "beta.md"), []byte(betaContent), 0o644); err != nil {
		t.Fatalf("write beta.md: %v", err)
	}

	ctx := context.Background()

	// 1. init
	var out, errOut bytes.Buffer
	code := run(ctx, []string{"init", vaultDir, "--state-dir", stateDir}, &out, &errOut)
	if code != 0 {
		t.Fatalf("init failed (code=%d): %s", code, errOut.String())
	}
	if _, err := os.Stat(filepath.Join(stateDir, "config.yaml")); err != nil {
		t.Fatalf("expected config.yaml in state dir: %v", err)
	}
	if !strings.Contains(out.String(), "Config written: "+filepath.Join(stateDir, "config.yaml")) {
		t.Fatalf("init output missing config written path: %s", out.String())
	}
	if strings.Contains(out.String(), "Next: kernmd serve --config ") {
		t.Fatalf("init output should not require --config in Next hint: %s", out.String())
	}
	if _, err := os.Stat(filepath.Join(stateDir, "index.sqlite")); err != nil {
		t.Fatalf("expected index.sqlite in state dir: %v", err)
	}

	// 2. sync after adding a new note
	gammaContent := "---\ntitle: Gamma Guide\n---\n\nTurkish search test: şifre çözümü.\n"
	if err := os.WriteFile(filepath.Join(vaultDir, "notes", "gamma.md"), []byte(gammaContent), 0o644); err != nil {
		t.Fatalf("write gamma.md: %v", err)
	}
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"sync", "--vault", vaultDir, "--state-dir", stateDir, "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("sync failed (code=%d): %s", code, errOut.String())
	}
	var syncStats index.SyncStats
	if err := json.Unmarshal(out.Bytes(), &syncStats); err != nil {
		t.Fatalf("decode sync json: %v\nraw: %s", err, out.String())
	}
	if syncStats.Added != 1 || syncStats.Skipped != 2 {
		t.Fatalf("unexpected sync stats: %+v", syncStats)
	}

	// 3. search --json (with flags after positional query)
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"search", "rotation", "--vault", vaultDir, "--state-dir", stateDir, "--mode", "text", "--lines", "2", "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("search failed (code=%d): %s", code, errOut.String())
	}
	var searchResp struct {
		Hits  []search.Hit `json:"hits"`
		Count int          `json:"count"`
	}
	if err := json.Unmarshal(out.Bytes(), &searchResp); err != nil {
		t.Fatalf("decode search json: %v\nraw: %s", err, out.String())
	}
	if searchResp.Count != 1 || len(searchResp.Hits) != 1 || searchResp.Hits[0].Path != "wiki/alpha-node.md" {
		t.Fatalf("unexpected search response: %+v", searchResp)
	}
	if len(searchResp.Hits[0].Matches) == 0 {
		t.Fatalf("expected line matches with --lines 2")
	}

	// 4. doctor --json
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"doctor", "--vault", vaultDir, "--state-dir", stateDir, "--wiki-schema", "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("doctor failed (code=%d): %s", code, errOut.String())
	}
	var docReport doctor.Report
	if err := json.Unmarshal(out.Bytes(), &docReport); err != nil {
		t.Fatalf("decode doctor json: %v\nraw: %s", err, out.String())
	}
	if docReport.NoteCount != 3 || docReport.WikiCount != 1 || docReport.LinkCount != 1 {
		t.Fatalf("unexpected doctor counts: %+v", docReport)
	}
	if len(docReport.Errors) != 0 {
		t.Fatalf("unexpected doctor errors: %+v", docReport.Errors)
	}

	// 5. benchmark
	goldenPath := filepath.Join(base, "golden.json")
	golden := []doctor.BenchmarkQuestion{
		{ID: 1, Type: "K", Query: "token rotation", ExpectedPath: "wiki/alpha-node.md"},
		{ID: 2, Type: "S", Query: "cozumu", ExpectedPath: "notes/gamma.md"},
	}
	goldenRaw, err := json.Marshal(golden)
	if err != nil {
		t.Fatalf("marshal golden: %v", err)
	}
	if err := os.WriteFile(goldenPath, goldenRaw, 0o644); err != nil {
		t.Fatalf("write golden.json: %v", err)
	}
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"benchmark", goldenPath, "--vault", vaultDir, "--state-dir", stateDir, "--mode", "text", "--top-k", "5", "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("benchmark failed (code=%d): %s", code, errOut.String())
	}
	var benchRes doctor.BenchmarkResult
	if err := json.Unmarshal(out.Bytes(), &benchRes); err != nil {
		t.Fatalf("decode benchmark json: %v\nraw: %s", err, out.String())
	}
	if benchRes.KHit != 1 || benchRes.SHit != 1 || benchRes.TotalHit != 2 {
		t.Fatalf("unexpected benchmark result: %+v", benchRes)
	}

	// 6. serve --local on ephemeral port
	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()

	readyCh := make(chan string, 1)
	serveErrCh := make(chan error, 1)
	go func() {
		var sOut, sErr bytes.Buffer
		serveErrCh <- runServeWithReady(serveCtx, []string{
			"--local",
			"--vault", vaultDir,
			"--state-dir", stateDir,
			"--listen", "127.0.0.1:0",
		}, &sOut, &sErr, func(addr string) {
			readyCh <- addr
		})
	}()

	var baseURL string
	select {
	case addr := <-readyCh:
		baseURL = "http://" + addr
	case err := <-serveErrCh:
		t.Fatalf("serve exited prematurely: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for serve readiness")
	}

	client := &http.Client{Timeout: 5 * time.Second}

	// Health
	healthResp, healthBody := mustGet(t, client, baseURL+"/api/v1/health")
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/health = %d: %s", healthResp.StatusCode, healthBody)
	}
	var healthJSON struct {
		Status    string `json:"status"`
		Mode      string `json:"mode"`
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(healthBody, &healthJSON); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if healthJSON.Status != "ok" || healthJSON.Mode != "local" || healthJSON.CSRFToken == "" {
		t.Fatalf("unexpected health payload: %+v", healthJSON)
	}

	// Tree
	treeResp, treeBody := mustGet(t, client, baseURL+"/api/v1/tree")
	if treeResp.StatusCode != http.StatusOK || !strings.Contains(string(treeBody), "alpha-node.md") {
		t.Fatalf("GET /api/v1/tree = %d: %s", treeResp.StatusCode, treeBody)
	}

	// Search
	srResp, srBody := mustGet(t, client, baseURL+"/api/v1/search?q=alpha&mode=text")
	if srResp.StatusCode != http.StatusOK || !strings.Contains(string(srBody), "wiki/alpha-node.md") {
		t.Fatalf("GET /api/v1/search = %d: %s", srResp.StatusCode, srBody)
	}

	// Graph
	grResp, grBody := mustGet(t, client, baseURL+"/api/v1/graph")
	if grResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/graph = %d: %s", grResp.StatusCode, grBody)
	}
	var graphPayload graph.GraphPayload
	if err := json.Unmarshal(grBody, &graphPayload); err != nil {
		t.Fatalf("decode graph: %v", err)
	}
	if len(graphPayload.Edges) != 1 {
		t.Fatalf("expected 1 graph edge, got %+v", graphPayload.Edges)
	}

	// Triage
	trResp, trBody := mustGet(t, client, baseURL+"/api/v1/triage")
	if trResp.StatusCode != http.StatusOK || !strings.Contains(string(trBody), `"note_count":3`) {
		t.Fatalf("GET /api/v1/triage = %d: %s", trResp.StatusCode, trBody)
	}

	// Web UI HTML
	uiResp, uiBody := mustGet(t, client, baseURL+"/")
	if uiResp.StatusCode != http.StatusOK || !strings.Contains(string(uiBody), `<div id="root"></div>`) {
		t.Fatalf("GET / = %d: %s", uiResp.StatusCode, uiBody)
	}

	// MCP initialize + km_search over /mcp
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-test", Version: "0.1.0"}, nil)
	cs, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   baseURL + "/mcp",
		HTTPClient: client,
	}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	toolRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "km_search",
		Arguments: map[string]any{
			"query": "rotation",
			"mode":  "text",
		},
	})
	_ = cs.Close()
	if err != nil {
		t.Fatalf("MCP km_search: %v", err)
	}
	if toolRes.IsError || len(toolRes.Content) == 0 {
		t.Fatalf("unexpected MCP km_search result: %+v", toolRes)
	}

	// Live watcher: write a new note and verify it becomes searchable.
	deltaContent := "---\ntitle: Watcher Delta\n---\n\nUnique watcher token xyz987.\n"
	if err := os.WriteFile(filepath.Join(vaultDir, "notes", "delta.md"), []byte(deltaContent), 0o644); err != nil {
		t.Fatalf("write delta.md: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	foundDelta := false
	for time.Now().Before(deadline) {
		resp, body := mustGet(t, client, baseURL+"/api/v1/search?q=xyz987&mode=text")
		if resp.StatusCode == http.StatusOK && strings.Contains(string(body), "notes/delta.md") {
			foundDelta = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !foundDelta {
		t.Fatal("watcher did not index notes/delta.md in time")
	}

	// Live watcher: directory rename prunes stale paths via full Sync.
	oldDir := filepath.Join(vaultDir, "notes", "moving-dir")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatalf("mkdir moving-dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "moved.md"), []byte("---\ntitle: Moving\n---\n\nUnique movedtoken555.\n"), 0o644); err != nil {
		t.Fatalf("write moved.md: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	foundOld := false
	for time.Now().Before(deadline) {
		resp, body := mustGet(t, client, baseURL+"/api/v1/search?q=movedtoken555&mode=text")
		if resp.StatusCode == http.StatusOK && strings.Contains(string(body), "notes/moving-dir/moved.md") {
			foundOld = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !foundOld {
		t.Fatal("watcher did not index notes/moving-dir/moved.md in time")
	}

	newDir := filepath.Join(vaultDir, "notes", "renamed-dir")
	if err := os.Rename(oldDir, newDir); err != nil {
		t.Fatalf("rename dir: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	prunedAndMoved := false
	for time.Now().Before(deadline) {
		resp, body := mustGet(t, client, baseURL+"/api/v1/search?q=movedtoken555&mode=text")
		s := string(body)
		if resp.StatusCode == http.StatusOK && !strings.Contains(s, "notes/moving-dir/moved.md") && strings.Contains(s, "notes/renamed-dir/moved.md") {
			prunedAndMoved = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !prunedAndMoved {
		t.Fatal("watcher did not prune old dir path and index renamed dir path in time")
	}

	// Graceful shutdown
	client.CloseIdleConnections()
	cancelServe()
	select {
	case err := <-serveErrCh:
		if err != nil {
			t.Fatalf("serve shutdown returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for serve shutdown")
	}
}

func TestServeLocalRejectsNonLoopback(t *testing.T) {
	base := t.TempDir()
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatalf("mkdir vault: %v", err)
	}

	for _, addr := range []string{"0.0.0.0:7474", ":7474", "192.168.1.10:7474"} {
		var out, errOut bytes.Buffer
		code := run(context.Background(), []string{
			"serve", "--local", "--vault", vaultDir, "--state-dir", stateDir, "--listen", addr,
		}, &out, &errOut)
		if code == 0 {
			t.Fatalf("expected non-zero exit for non-loopback listen %q", addr)
		}
	}
}

func TestServeOfflineEmbedderNonFatal(t *testing.T) {
	// Bind and immediately close an ephemeral port so the embedding endpoint refuses connections.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	base := t.TempDir()
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatalf("mkdir vault: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "initial.md"), []byte("---\ntitle: Init\n---\nInitial\n"), 0o644); err != nil {
		t.Fatalf("write initial.md: %v", err)
	}

	t.Setenv("KERNMD_EMBED_PROVIDER", "openai")
	t.Setenv("KERNMD_EMBED_BASE_URL", "http://"+closedAddr+"/v1")
	t.Setenv("KERNMD_EMBED_API_KEY", "test-key")
	t.Setenv("KERNMD_EMBED_MODEL", "text-embedding-3-small")

	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()

	readyCh := make(chan string, 1)
	serveErrCh := make(chan error, 1)
	go func() {
		var sOut, sErr bytes.Buffer
		serveErrCh <- runServeWithReady(serveCtx, []string{
			"--local",
			"--vault", vaultDir,
			"--state-dir", stateDir,
			"--listen", "127.0.0.1:0",
		}, &sOut, &sErr, func(addr string) {
			readyCh <- addr
		})
	}()

	var baseURL string
	select {
	case addr := <-readyCh:
		baseURL = "http://" + addr
	case err := <-serveErrCh:
		t.Fatalf("serve exited prematurely: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for serve readiness")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	_, healthBody := mustGet(t, client, baseURL+"/api/v1/health")
	var healthJSON struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(healthBody, &healthJSON); err != nil {
		t.Fatalf("decode health: %v", err)
	}

	// Write via HTTP POST /api/v1/notes.
	postReq, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/notes", strings.NewReader(`{"path":"notes/http-write.md","content":"---\ntitle: HTTP Write\n---\nWorks offline\n"}`))
	if err != nil {
		t.Fatalf("new POST request: %v", err)
	}
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set("Origin", baseURL)
	postReq.Header.Set("X-CSRF-Token", healthJSON.CSRFToken)
	postResp, err := client.Do(postReq)
	if err != nil {
		t.Fatalf("POST /api/v1/notes: %v", err)
	}
	_, _ = io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/notes = %d, want 201", postResp.StatusCode)
	}

	// Write via MCP km_write.
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "offline-embed-test", Version: "0.1.0"}, nil)
	cs, err := mcpClient.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   baseURL + "/mcp",
		HTTPClient: client,
	}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	writeRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "km_write",
		Arguments: map[string]any{
			"path":    "notes/mcp-write.md",
			"content": "---\ntitle: MCP Write\n---\nWorks offline too\n",
		},
	})
	_ = cs.Close()
	if err != nil || writeRes.IsError {
		t.Fatalf("MCP km_write failed with offline embedder: err=%v res=%+v", err, writeRes)
	}

	cancelServe()
	if err := <-serveErrCh; err != nil {
		t.Fatalf("serve shutdown error: %v", err)
	}
}

func TestRunVersionAndUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"--version"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), version) {
		t.Fatalf("--version = (%d, %q, %q)", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"--help"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "Usage:") || !strings.Contains(out.String(), "Re-sync vault and rebuild embeddings (--embeddings)") {
		t.Fatalf("--help = (%d, %q, %q)", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run(context.Background(), []string{"nonexistent"}, &out, &errOut); code != 2 {
		t.Fatalf("unknown subcommand exit code = %d, want 2", code)
	}
}

func TestCLIGraphExportCheckpointAndInitDemo(t *testing.T) {
	base := t.TempDir()
	demoVault := filepath.Join(base, "demo-vault")
	demoState := filepath.Join(base, "demo-state")

	ctx := context.Background()
	var out, errOut bytes.Buffer

	// 1. init --demo
	code := run(ctx, []string{"init", demoVault, "--demo", "--state-dir", demoState, "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("init --demo failed (code=%d): %s", code, errOut.String())
	}
	for _, dir := range []string{"wiki", "tasks", "raw", "decisions"} {
		info, err := os.Stat(filepath.Join(demoVault, dir))
		if err != nil || !info.IsDir() {
			t.Fatalf("expected demo directory %s: err=%v", dir, err)
		}
	}

	// 2. doctor --wiki-schema --freshness --json
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"doctor", "--vault", demoVault, "--state-dir", demoState, "--wiki-schema", "--freshness", "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("doctor --freshness failed (code=%d): %s", code, errOut.String())
	}
	var docRep doctor.Report
	if err := json.Unmarshal(out.Bytes(), &docRep); err != nil {
		t.Fatalf("decode doctor report: %v\n%s", err, out.String())
	}
	if len(docRep.Errors) != 0 {
		t.Fatalf("expected zero errors in demo vault, got %+v", docRep.Errors)
	}
	if len(docRep.UntriagedRaw) == 0 {
		t.Fatalf("expected untriaged raw item in demo vault, got %+v", docRep)
	}

	// 3. graph export --format graphml and csv
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"graph", "export", "--format", "graphml", "--include-orphans", "--vault", demoVault, "--state-dir", demoState}, &out, &errOut)
	if code != 0 {
		t.Fatalf("graph export graphml failed (code=%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "<graphml") || !strings.Contains(out.String(), "wiki/homelab.md") {
		t.Fatalf("unexpected graphml output: %s", out.String())
	}

	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"graph", "export", "--format", "csv", "--folder", "wiki", "--include-orphans", "--vault", demoVault, "--state-dir", demoState}, &out, &errOut)
	if code != 0 {
		t.Fatalf("graph export csv failed (code=%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "record_type,source,target") || !strings.Contains(out.String(), "wiki/homelab.md") {
		t.Fatalf("unexpected csv output: %s", out.String())
	}

	// 4. checkpoint create, list, restore on a git-initialized vault
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", demoVault}, args...)...)
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(b))
		}
		return strings.TrimSpace(string(b))
	}
	if _, err := exec.LookPath("git"); err == nil {
		runGit("init")
		runGit("config", "user.email", "test@example.com")
		runGit("config", "user.name", "Test")
		runGit("add", "-A")
		runGit("commit", "-m", "initial demo commit")
		headBefore := runGit("rev-parse", "HEAD")

		out.Reset()
		errOut.Reset()
		code = run(ctx, []string{"checkpoint", "create", "--label", "before-edit", "--vault", demoVault, "--state-dir", demoState, "--json"}, &out, &errOut)
		if code != 0 {
			t.Fatalf("checkpoint create failed (code=%d): %s", code, errOut.String())
		}
		var cp struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(out.Bytes(), &cp); err != nil || cp.ID == "" {
			t.Fatalf("decode checkpoint create: err=%v out=%s", err, out.String())
		}

		// Mutate and add a file
		if err := os.WriteFile(filepath.Join(demoVault, "tasks", "temp-added.md"), []byte("---\ntitle: Temp\n---\nTemp\n"), 0o644); err != nil {
			t.Fatalf("write temp-added: %v", err)
		}

		out.Reset()
		errOut.Reset()
		code = run(ctx, []string{"checkpoint", "list", "--vault", demoVault, "--state-dir", demoState, "--json"}, &out, &errOut)
		if code != 0 {
			t.Fatalf("checkpoint list failed (code=%d): %s", code, errOut.String())
		}
		if !strings.Contains(out.String(), cp.ID) {
			t.Fatalf("checkpoint list missing %s: %s", cp.ID, out.String())
		}

		out.Reset()
		errOut.Reset()
		code = run(ctx, []string{"checkpoint", "restore", cp.ID, "--vault", demoVault, "--state-dir", demoState}, &out, &errOut)
		if code != 0 {
			t.Fatalf("checkpoint restore failed (code=%d): %s", code, errOut.String())
		}

		if _, err := os.Stat(filepath.Join(demoVault, "tasks", "temp-added.md")); !os.IsNotExist(err) {
			t.Fatalf("expected temp-added.md to be removed after restore, stat err=%v", err)
		}
		if headAfter := runGit("rev-parse", "HEAD"); headAfter != headBefore {
			t.Fatalf("HEAD changed after checkpoint restore: %s != %s", headAfter, headBefore)
		}
	}
}

func mustGet(t *testing.T, client *http.Client, url string) (*http.Response, []byte) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s body: %v", url, err)
	}
	return resp, body
}

func TestPhase2EndToEndWorkflow(t *testing.T) {
	base := t.TempDir()
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")

	ctx := context.Background()
	var initOut, initErr bytes.Buffer
	if code := run(ctx, []string{"init", vaultDir, "--demo", "--state-dir", stateDir, "--json"}, &initOut, &initErr); code != 0 {
		t.Fatalf("init --demo failed (code=%d): %s", code, initErr.String())
	}

	hasGit := false
	headBefore := ""
	if _, err := exec.LookPath("git"); err == nil {
		hasGit = true
		runGit := func(args ...string) string {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-C", vaultDir}, args...)...)
			b, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(b))
			}
			return strings.TrimSpace(string(b))
		}
		runGit("init")
		runGit("config", "user.email", "e2e@example.com")
		runGit("config", "user.name", "E2E")
		runGit("add", "-A")
		runGit("commit", "-m", "initial demo")
		headBefore = runGit("rev-parse", "HEAD")
	}

	serveCtx, cancelServe := context.WithCancel(ctx)
	defer cancelServe()

	readyCh := make(chan string, 1)
	serveErrCh := make(chan error, 1)
	go func() {
		var sOut, sErr bytes.Buffer
		serveErrCh <- runServeWithReady(serveCtx, []string{
			"--local",
			"--vault", vaultDir,
			"--state-dir", stateDir,
			"--listen", "127.0.0.1:0",
		}, &sOut, &sErr, func(addr string) {
			readyCh <- addr
		})
	}()

	var baseURL string
	select {
	case addr := <-readyCh:
		baseURL = "http://" + addr
	case err := <-serveErrCh:
		t.Fatalf("serve exited prematurely: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for serve readiness")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	_, healthBody := mustGet(t, client, baseURL+"/api/v1/health")
	var healthJSON struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(healthBody, &healthJSON); err != nil || healthJSON.CSRFToken == "" {
		t.Fatalf("decode health: err=%v body=%s", err, healthBody)
	}

	doJSON := func(method, targetURL string, payload any, extraHeaders map[string]string) (*http.Response, []byte) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		req, err := http.NewRequest(method, targetURL, bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("new request %s %s: %v", method, targetURL, err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", baseURL)
		req.Header.Set("X-CSRF-Token", healthJSON.CSRFToken)
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, targetURL, err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		return resp, b
	}

	// 1. POST /api/v1/tasks -> GET /api/v1/tasks -> PATCH /api/v1/tasks/...
	createTaskResp, createTaskBody := doJSON(http.MethodPost, baseURL+"/api/v1/tasks", map[string]any{
		"title":    "Phase2 E2E Task",
		"priority": "high",
		"due_at":   "2026-12-20",
	}, nil)
	if createTaskResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/tasks = %d: %s", createTaskResp.StatusCode, createTaskBody)
	}
	var createdTask tasks.Task
	if err := json.Unmarshal(createTaskBody, &createdTask); err != nil {
		t.Fatalf("decode created task: %v", err)
	}

	listTaskResp, listTaskBody := mustGet(t, client, baseURL+"/api/v1/tasks")
	if listTaskResp.StatusCode != http.StatusOK || !strings.Contains(string(listTaskBody), createdTask.Path) {
		t.Fatalf("GET /api/v1/tasks = %d: %s", listTaskResp.StatusCode, listTaskBody)
	}

	patchTaskResp, patchTaskBody := doJSON(http.MethodPatch, baseURL+"/api/v1/tasks/"+createdTask.Path, map[string]any{
		"status": "active",
	}, map[string]string{
		"If-Match": `"` + createdTask.Checksum + `"`,
	})
	if patchTaskResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /api/v1/tasks = %d: %s", patchTaskResp.StatusCode, patchTaskBody)
	}

	// 2. MCP /mcp: km_task_list, km_inbox_add, and km_checkpoint
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "p2-e2e", Version: "0.1.0"}, nil)
	cs, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   baseURL + "/mcp",
		HTTPClient: client,
	}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}

	taskListRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "km_task_list",
		Arguments: map[string]any{"status": "active"},
	})
	if err != nil || taskListRes.IsError {
		t.Fatalf("km_task_list: err=%v res=%+v", err, taskListRes)
	}
	if txt := taskListRes.Content[0].(*mcp.TextContent).Text; !strings.Contains(txt, createdTask.Path) {
		t.Fatalf("km_task_list missing patched task %q: %s", createdTask.Path, txt)
	}

	inboxAddRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "km_inbox_add",
		Arguments: map[string]any{
			"mode":    "note",
			"title":   "MCP Captured Note",
			"content": "Untrusted capture via MCP",
		},
	})
	if err != nil || inboxAddRes.IsError {
		t.Fatalf("km_inbox_add: err=%v res=%+v", err, inboxAddRes)
	}

	if hasGit {
		cpCreateRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name: "km_checkpoint",
			Arguments: map[string]any{
				"action": "create",
				"label":  "e2e-before",
			},
		})
		if err != nil || cpCreateRes.IsError {
			t.Fatalf("km_checkpoint create: err=%v res=%+v", err, cpCreateRes)
		}
		var cpOut struct {
			Checkpoint *inbox.CheckpointInfo `json:"checkpoint"`
		}
		if err := json.Unmarshal([]byte(cpCreateRes.Content[0].(*mcp.TextContent).Text), &cpOut); err != nil || cpOut.Checkpoint == nil {
			t.Fatalf("decode km_checkpoint create: %v", err)
		}

		tempEphemeral := filepath.Join(vaultDir, "wiki", "ephemeral-e2e.md")
		if err := os.WriteFile(tempEphemeral, []byte("---\nid: eph\nkind: host\ntitle: Eph\nstatus: active\n---\n"), 0o644); err != nil {
			t.Fatalf("write ephemeral: %v", err)
		}

		cpRestoreRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name: "km_checkpoint",
			Arguments: map[string]any{
				"action": "restore",
				"id":     cpOut.Checkpoint.ID,
			},
		})
		if err != nil || cpRestoreRes.IsError {
			t.Fatalf("km_checkpoint restore: err=%v res=%+v", err, cpRestoreRes)
		}
		if _, statErr := os.Stat(tempEphemeral); !os.IsNotExist(statErr) {
			t.Fatalf("expected ephemeral-e2e.md removed after restore, stat=%v", statErr)
		}
		outHead, err := exec.Command("git", "-C", vaultDir, "rev-parse", "HEAD").Output()
		if err != nil || strings.TrimSpace(string(outHead)) != headBefore {
			t.Fatalf("HEAD changed after km_checkpoint restore: got %q, want %q (err=%v)", strings.TrimSpace(string(outHead)), headBefore, err)
		}
	}
	_ = cs.Close()

	// 3. POST /api/v1/inbox note + multipart upload + GET /api/v1/raw-assets/... security headers
	inboxNoteResp, inboxNoteBody := doJSON(http.MethodPost, baseURL+"/api/v1/inbox", map[string]any{
		"mode":    "note",
		"title":   "REST Raw Note",
		"content": "Captured over REST",
	}, nil)
	if inboxNoteResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/inbox note = %d: %s", inboxNoteResp.StatusCode, inboxNoteBody)
	}

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "topology.svg")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`)); err != nil {
		t.Fatalf("write svg: %v", err)
	}
	_ = mw.WriteField("notes", "E2E SVG upload")
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	upReq, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/inbox", &mpBuf)
	if err != nil {
		t.Fatalf("new upload req: %v", err)
	}
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Origin", baseURL)
	upReq.Header.Set("X-CSRF-Token", healthJSON.CSRFToken)
	upResp, err := client.Do(upReq)
	if err != nil {
		t.Fatalf("POST /api/v1/inbox multipart: %v", err)
	}
	upBody, _ := io.ReadAll(upResp.Body)
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/inbox upload = %d: %s", upResp.StatusCode, upBody)
	}
	var upItem inbox.Item
	if err := json.Unmarshal(upBody, &upItem); err != nil || upItem.AssetPath == "" {
		t.Fatalf("decode upload item: err=%v body=%s", err, upBody)
	}

	assetName := filepath.Base(upItem.AssetPath)
	assetResp, assetBody := mustGet(t, client, baseURL+"/api/v1/raw-assets/"+assetName)
	if assetResp.StatusCode != http.StatusOK || !strings.Contains(string(assetBody), "<svg") {
		t.Fatalf("GET /api/v1/raw-assets/%s = %d: %s", assetName, assetResp.StatusCode, assetBody)
	}
	if got := assetResp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := assetResp.Header.Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("Content-Security-Policy = %q, want default-src 'none'; sandbox", got)
	}

	// 4. GET /api/v1/graph/export?format=graphml and SPA HTML routes /tasks, /inbox
	expResp, expBody := mustGet(t, client, baseURL+"/api/v1/graph/export?format=graphml&include_orphans=true")
	if expResp.StatusCode != http.StatusOK || !strings.Contains(string(expBody), "<graphml") {
		t.Fatalf("GET /api/v1/graph/export = %d: %s", expResp.StatusCode, expBody)
	}
	if ct := expResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/graphml+xml") {
		t.Fatalf("graph export Content-Type = %q", ct)
	}

	for _, spaRoute := range []string{"/tasks", "/inbox"} {
		spaResp, spaBody := mustGet(t, client, baseURL+spaRoute)
		if spaResp.StatusCode != http.StatusOK || !strings.Contains(string(spaBody), `<div id="root"></div>`) {
			t.Fatalf("GET %s = %d: %s", spaRoute, spaResp.StatusCode, spaBody)
		}
	}

	client.CloseIdleConnections()
	cancelServe()
	select {
	case err := <-serveErrCh:
		if err != nil {
			t.Fatalf("serve shutdown error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for serve shutdown")
	}
}

func TestCLIClientsInstallStatusUninstallAndHooks(t *testing.T) {
	base := t.TempDir()
	homeDir := filepath.Join(base, "home")
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")

	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(vaultDir, "wiki"), 0o755); err != nil {
		t.Fatalf("mkdir wiki: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(vaultDir, "kasa"), 0o755); err != nil {
		t.Fatalf("mkdir kasa: %v", err)
	}

	wikiNote := "---\nid: service-a\nkind: service\ntitle: Service A\nstatus: active\n---\n# Service A\n\nPublic architecture overview.\n"
	privNote := "---\ntitle: Private Key Note\nvisibility: private\n---\n\nPRIVATE_SECRET_DO_NOT_LEAK\n"
	if err := os.WriteFile(filepath.Join(vaultDir, "wiki", "service-a.md"), []byte(wikiNote), 0o644); err != nil {
		t.Fatalf("write wiki note: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "kasa", "secret.md"), []byte(privNote), 0o644); err != nil {
		t.Fatalf("write private note: %v", err)
	}

	expectedVaultFiles := []string{
		"kasa",
		"kasa/secret.md",
		"wiki",
		"wiki/service-a.md",
	}
	assertVaultContents := func(stage string) {
		t.Helper()
		var got []string
		err := filepath.WalkDir(vaultDir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == vaultDir {
				return nil
			}
			rel, _ := filepath.Rel(vaultDir, path)
			got = append(got, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			t.Fatalf("%s: walk vaultDir: %v", stage, err)
		}
		if len(got) != len(expectedVaultFiles) {
			t.Fatalf("%s: vault contents changed! got=%v want=%v", stage, got, expectedVaultFiles)
		}
		for i := range got {
			if got[i] != expectedVaultFiles[i] {
				t.Fatalf("%s: vault contents mismatch at %d: got=%v want=%v", stage, i, got, expectedVaultFiles)
			}
		}
	}

	ctx := context.Background()
	var out, errOut bytes.Buffer

	// Index the vault into external stateDir first.
	if code := run(ctx, []string{"init", vaultDir, "--state-dir", stateDir}, &out, &errOut); code != 0 {
		t.Fatalf("init failed (%d): %s", code, errOut.String())
	}
	assertVaultContents("after init")

	// 1. Dry-run install must not create files in homeDir or vaultDir.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"clients", "install", "claude", "--vault", vaultDir, "--state-dir", stateDir, "--home", homeDir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("clients install dry-run failed (%d): %s", code, errOut.String())
	}
	var dryPlan clients.PlanResult
	if err := json.Unmarshal(out.Bytes(), &dryPlan); err != nil {
		t.Fatalf("decode dry-run plan: %v\nraw: %s", err, out.String())
	}
	if dryPlan.Applied || dryPlan.Status != "preview" {
		t.Fatalf("unexpected dry-run plan: %+v", dryPlan)
	}
	claudeCfg := filepath.Join(homeDir, ".claude", "settings.json")
	if _, err := os.Stat(claudeCfg); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write %s (err=%v)", claudeCfg, err)
	}
	regPath := hooks.DefaultRegistryPath(homeDir)
	if _, err := os.Stat(regPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write %s (err=%v)", regPath, err)
	}
	assertVaultContents("after dry-run")

	// 2. Apply install writes config, skills, and external registry, never inside vaultDir.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"clients", "install", "claude", "--vault", vaultDir, "--state-dir", stateDir, "--home", homeDir, "--apply", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("clients install --apply failed (%d): %s", code, errOut.String())
	}
	var applyPlan clients.PlanResult
	if err := json.Unmarshal(out.Bytes(), &applyPlan); err != nil {
		t.Fatalf("decode apply plan: %v\nraw: %s", err, out.String())
	}
	if !applyPlan.Applied || applyPlan.Status != "present" {
		t.Fatalf("unexpected apply plan: %+v", applyPlan)
	}
	if _, err := os.Stat(claudeCfg); err != nil {
		t.Fatalf("expected claude config at %s: %v", claudeCfg, err)
	}
	if _, err := os.Stat(regPath); err != nil {
		t.Fatalf("expected registry at %s: %v", regPath, err)
	}
	assertVaultContents("after install --apply")

	// 3. clients status claude --json reports present.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"clients", "status", "claude", "--vault", vaultDir, "--state-dir", stateDir, "--home", homeDir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("clients status failed (%d): %s", code, errOut.String())
	}
	var statusPlan clients.PlanResult
	if err := json.Unmarshal(out.Bytes(), &statusPlan); err != nil {
		t.Fatalf("decode status plan: %v\nraw: %s", err, out.String())
	}
	if statusPlan.Status != "present" {
		t.Fatalf("expected status present, got %+v", statusPlan)
	}

	// 4. hook session-start (using --home -> DefaultRegistryPath(homeDir)) omits private note and wraps reference_data.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"hook", "session-start", "--client", "claude", "--cwd", vaultDir, "--home", homeDir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("hook session-start failed (%d): %s", code, errOut.String())
	}
	var ssOut hooks.SessionStartOutput
	if err := json.Unmarshal(out.Bytes(), &ssOut); err != nil {
		t.Fatalf("decode session-start json: %v\nraw: %s", err, out.String())
	}
	if !strings.Contains(ssOut.Context, `<kernmd_context nonce="`) ||
		!strings.Contains(ssOut.Context, `type="reference_data">`) ||
		!strings.Contains(ssOut.Context, "wiki/service-a.md") ||
		strings.Contains(ssOut.Context, "kasa/secret.md") ||
		strings.Contains(ssOut.Context, "PRIVATE_SECRET_DO_NOT_LEAK") {
		t.Fatalf("unexpected session-start context:\n%s", ssOut.Context)
	}

	// 5. hook pre-tool-use via piped stdin JSON nudges toward km_search (including agy SearchPath).
	out.Reset()
	errOut.Reset()
	prePayload := `{"client":"claude","session_id":"cli-sess-1","cwd":` + mustJSONQuote(t, vaultDir) + `,"tool_name":"Grep"}`
	if code := runWithIO(ctx, []string{"hook", "pre-tool-use", "--home", homeDir, "--json"}, strings.NewReader(prePayload), &out, &errOut); code != 0 {
		t.Fatalf("hook pre-tool-use failed (%d): %s", code, errOut.String())
	}
	var preOut struct {
		Nudged            bool   `json:"nudged"`
		AdditionalContext string `json:"additionalContext"`
	}
	if err := json.Unmarshal(out.Bytes(), &preOut); err != nil {
		t.Fatalf("decode pre-tool-use json: %v\nraw: %s", err, out.String())
	}
	if !preOut.Nudged || !strings.Contains(preOut.AdditionalContext, "km_search") {
		t.Fatalf("unexpected pre-tool-use output: %+v", preOut)
	}

	out.Reset()
	errOut.Reset()
	agyPayload := `{"client":"agy","session_id":"cli-sess-agy","cwd":` + mustJSONQuote(t, vaultDir) + `,"tool_name":"grep_search","tool_input":{"SearchPath":"wiki"}}`
	if code := runWithIO(ctx, []string{"hook", "pre-tool-use", "--home", homeDir, "--json"}, strings.NewReader(agyPayload), &out, &errOut); code != 0 {
		t.Fatalf("hook pre-tool-use agy failed (%d): %s", code, errOut.String())
	}
	var agyOut struct {
		Nudged            bool   `json:"nudged"`
		AdditionalContext string `json:"additionalContext"`
	}
	if err := json.Unmarshal(out.Bytes(), &agyOut); err != nil {
		t.Fatalf("decode agy pre-tool-use json: %v\nraw: %s", err, out.String())
	}
	if !agyOut.Nudged || !strings.Contains(agyOut.AdditionalContext, "km_search") {
		t.Fatalf("unexpected agy pre-tool-use output: %+v", agyOut)
	}

	// 6. KERNMD_SKIP=1 exits silently with zero output.
	t.Setenv("KERNMD_SKIP", "1")
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"hook", "session-start", "--client", "claude", "--cwd", vaultDir, "--home", homeDir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("hook session-start with KERNMD_SKIP=1 failed (%d): %s", code, errOut.String())
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("expected silent output with KERNMD_SKIP=1, got out=%q err=%q", out.String(), errOut.String())
	}
	t.Setenv("KERNMD_SKIP", "")

	// 7. hook stop records privacy-safe receipt without note content.
	out.Reset()
	errOut.Reset()
	stopPayload := `{"client":"claude","session_id":"cli-sess-1","cwd":` + mustJSONQuote(t, vaultDir) + `,"paths":["wiki/service-a.md","kasa/secret.md"]}`
	if code := runWithIO(ctx, []string{"hook", "stop", "--home", homeDir, "--json"}, strings.NewReader(stopPayload), &out, &errOut); code != 0 {
		t.Fatalf("hook stop failed (%d): %s", code, errOut.String())
	}
	var stopOut struct {
		Receipts []hooks.ReceiptEntry `json:"receipts"`
		Count    int                  `json:"count"`
	}
	if err := json.Unmarshal(out.Bytes(), &stopOut); err != nil {
		t.Fatalf("decode stop json: %v\nraw: %s", err, out.String())
	}
	if stopOut.Count != 2 {
		t.Fatalf("expected 2 stop receipts, got %+v", stopOut)
	}

	// 8. receipts --json returns recorded receipts without leaking body text.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"receipts", "--vault", vaultDir, "--home", homeDir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("receipts --json failed (%d): %s", code, errOut.String())
	}
	if strings.Contains(out.String(), "PRIVATE_SECRET_DO_NOT_LEAK") || strings.Contains(out.String(), "Public architecture overview") {
		t.Fatalf("receipts leaked note body:\n%s", out.String())
	}
	var receiptsOut struct {
		Receipts []hooks.ReceiptEntry `json:"receipts"`
		Count    int                  `json:"count"`
	}
	if err := json.Unmarshal(out.Bytes(), &receiptsOut); err != nil {
		t.Fatalf("decode receipts json: %v\nraw: %s", err, out.String())
	}
	if receiptsOut.Count != 2 {
		t.Fatalf("expected 2 listed receipts, got %+v", receiptsOut)
	}

	// 9. clients install --json emits structured conflict PlanResult before exiting non-zero.
	conflictHome := t.TempDir()
	conflictCfg := filepath.Join(conflictHome, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(conflictCfg), 0o755); err != nil {
		t.Fatalf("mkdir conflict dir: %v", err)
	}
	if err := os.WriteFile(conflictCfg, []byte(`{"mcpServers":{"kernmd":{"command":"custom"}}}`), 0o644); err != nil {
		t.Fatalf("write conflict config: %v", err)
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"clients", "install", "claude", "--home", conflictHome, "--json"}, &out, &errOut); code == 0 {
		t.Fatalf("expected non-zero exit code on unmanaged conflict")
	}
	var conflictPlan clients.PlanResult
	if err := json.Unmarshal(out.Bytes(), &conflictPlan); err != nil {
		t.Fatalf("expected conflict PlanResult JSON on stdout, got %q (err=%v)", out.String(), err)
	}
	if conflictPlan.Status != "conflict" {
		t.Fatalf("expected conflict status, got %+v", conflictPlan)
	}

	// 10. clients uninstall claude --apply cleans up managed entries and keeps vault untouched.
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"clients", "uninstall", "claude", "--vault", vaultDir, "--home", homeDir, "--apply", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("clients uninstall failed (%d): %s", code, errOut.String())
	}
	var unPlan clients.PlanResult
	if err := json.Unmarshal(out.Bytes(), &unPlan); err != nil {
		t.Fatalf("decode uninstall plan: %v\nraw: %s", err, out.String())
	}
	if !unPlan.Applied || unPlan.Status != "uninstalled" {
		t.Fatalf("unexpected uninstall plan: %+v", unPlan)
	}
	if _, err := os.Stat(claudeCfg); !os.IsNotExist(err) {
		t.Fatalf("expected claude config removed after uninstall, stat err=%v", err)
	}

	assertVaultContents("after uninstall --apply")
}

func mustJSONQuote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("json marshal %q: %v", s, err)
	}
	return string(b)
}

func clearCLIKernmdEnv(t *testing.T) {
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

func TestPerVaultConfigAutoDiscoveryWithoutConfigFlag(t *testing.T) {
	clearCLIKernmdEnv(t)
	t.Chdir(t.TempDir())

	var embedCalls atomic.Int32
	fakeOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/embed" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Model != "bge-m3" {
			http.Error(w, "unexpected model: "+req.Model, http.StatusBadRequest)
			return
		}
		embedCalls.Add(1)
		vecs := make([][]float32, len(req.Input))
		for i, text := range req.Input {
			lower := strings.ToLower(text)
			if strings.Contains(lower, "proxmox") || strings.Contains(lower, "hypervisor") {
				vecs[i] = []float32{1, 0, 0, 0}
			} else {
				vecs[i] = []float32{0, 1, 0, 0}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vecs})
	}))
	defer fakeOllama.Close()

	vaultDir := filepath.Join(t.TempDir(), "kernmd-vault")
	if err := os.MkdirAll(filepath.Join(vaultDir, "wiki"), 0o755); err != nil {
		t.Fatalf("mkdir wiki: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(vaultDir, "notes"), 0o755); err != nil {
		t.Fatalf("mkdir notes: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "wiki", "proxmox.md"), []byte("---\nid: proxmox\nkind: host\ntitle: Proxmox Cluster\nstatus: active\n---\n\nHypervisor nodes running ZFS storage.\n"), 0o644); err != nil {
		t.Fatalf("write proxmox.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "notes", "backup.md"), []byte("---\ntitle: Backup Checklist\n---\n\nNightly offsite snapshot retention schedule.\n"), 0o644); err != nil {
		t.Fatalf("write backup.md: %v", err)
	}

	ctx := context.Background()
	var out, errOut bytes.Buffer

	if code := run(ctx, []string{"init", vaultDir}, &out, &errOut); code != 0 {
		t.Fatalf("init failed (%d): %s", code, errOut.String())
	}
	stateDir, err := config.DefaultStateDir(vaultDir)
	if err != nil {
		t.Fatalf("DefaultStateDir: %v", err)
	}
	cfgPath := filepath.Join(stateDir, "config.yaml")
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("expected config.yaml at %s: %v", cfgPath, err)
	}
	if !strings.Contains(out.String(), "Next: kernmd serve --local --vault ") || strings.Contains(out.String(), "--config ") {
		t.Fatalf("unexpected init Next hint:\n%s", out.String())
	}

	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.yaml: %v", err)
	}
	updatedCfg := strings.Replace(string(rawCfg),
		"embedding:\n    provider: none\n    base_url: \"\"\n    api_key: \"\"\n    model: \"\"\n    dimensions: 0\n    batch_size: 32\n    concurrency: 4\n    is_local: false",
		"embedding:\n    provider: ollama\n    base_url: "+fakeOllama.URL+"\n    api_key: \"\"\n    model: bge-m3\n    dimensions: 4\n    batch_size: 32\n    concurrency: 4\n    is_local: true",
		1,
	)
	if updatedCfg == string(rawCfg) {
		t.Fatalf("failed to update embedding block in config.yaml:\n%s", string(rawCfg))
	}
	if err := os.WriteFile(cfgPath, []byte(updatedCfg), 0o600); err != nil {
		t.Fatalf("write updated config.yaml: %v", err)
	}

	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"reindex", "--embeddings", "--vault", vaultDir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("reindex --embeddings failed without --config (%d): %s", code, errOut.String())
	}
	if embedCalls.Load() == 0 {
		t.Fatal("expected reindex --embeddings to call Ollama embedder")
	}

	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"doctor", "--vault", vaultDir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("doctor failed without --config (%d): %s", code, errOut.String())
	}
	var docRep doctor.Report
	if err := json.Unmarshal(out.Bytes(), &docRep); err != nil {
		t.Fatalf("decode doctor json: %v\n%s", err, out.String())
	}
	if docRep.EmbeddingStatus != "ok" {
		t.Fatalf("doctor embedding_status = %q, want %q", docRep.EmbeddingStatus, "ok")
	}

	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"search", "hypervisor", "--vault", vaultDir, "--mode", "semantic", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("semantic search failed without --config (%d): %s", code, errOut.String())
	}
	var searchResp struct {
		Hits  []search.Hit `json:"hits"`
		Count int          `json:"count"`
	}
	if err := json.Unmarshal(out.Bytes(), &searchResp); err != nil {
		t.Fatalf("decode search json: %v\n%s", err, out.String())
	}
	if searchResp.Count == 0 || searchResp.Hits[0].Path != "wiki/proxmox.md" {
		t.Fatalf("unexpected semantic search hits: %+v", searchResp)
	}

	serveCtx, cancelServe := context.WithCancel(ctx)
	defer cancelServe()
	readyCh := make(chan string, 1)
	serveErrCh := make(chan error, 1)
	go func() {
		var sOut, sErr bytes.Buffer
		serveErrCh <- runServeWithReady(serveCtx, []string{
			"--vault", vaultDir,
			"--listen", "127.0.0.1:0",
		}, &sOut, &sErr, func(addr string) {
			readyCh <- addr
		})
	}()

	var baseURL string
	select {
	case addr := <-readyCh:
		baseURL = "http://" + addr
	case err := <-serveErrCh:
		t.Fatalf("serve exited prematurely: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for serve readiness")
	}

	httpClient := &http.Client{Timeout: 5 * time.Second}
	triageResp, triageBody := mustGet(t, httpClient, baseURL+"/api/v1/triage")
	if triageResp.StatusCode != http.StatusOK || !strings.Contains(string(triageBody), `"embedding_status":"ok"`) {
		t.Fatalf("GET /api/v1/triage = %d: %s", triageResp.StatusCode, triageBody)
	}
	semResp, semBody := mustGet(t, httpClient, baseURL+"/api/v1/search?q=hypervisor&mode=semantic")
	if semResp.StatusCode != http.StatusOK || !strings.Contains(string(semBody), "wiki/proxmox.md") {
		t.Fatalf("GET /api/v1/search semantic = %d: %s", semResp.StatusCode, semBody)
	}

	cancelServe()
	if err := <-serveErrCh; err != nil {
		t.Fatalf("serve shutdown error: %v", err)
	}

	mcpCtx, cancelMCP := context.WithCancel(ctx)
	defer cancelMCP()
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	mcpErrCh := make(chan error, 1)
	go func() {
		var mErr bytes.Buffer
		mcpErrCh <- runMCPWithTransport(mcpCtx, []string{"--vault", vaultDir}, &mErr, serverTransport)
	}()

	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "config-fix-test", Version: "0.1.0"}, nil)
	cs, err := mcpClient.Connect(mcpCtx, clientTransport, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	mcpTriage, err := cs.CallTool(mcpCtx, &mcp.CallToolParams{Name: "km_triage", Arguments: map[string]any{}})
	if err != nil || mcpTriage.IsError {
		t.Fatalf("km_triage failed: err=%v res=%+v", err, mcpTriage)
	}
	if txt := mcpTriage.Content[0].(*mcp.TextContent).Text; !strings.Contains(txt, `"embedding_status": "ok"`) && !strings.Contains(txt, `"embedding_status":"ok"`) {
		t.Fatalf("MCP km_triage did not see active embeddings: %s", txt)
	}
	mcpSearch, err := cs.CallTool(mcpCtx, &mcp.CallToolParams{
		Name:      "km_search",
		Arguments: map[string]any{"query": "hypervisor", "mode": "semantic"},
	})
	if err != nil || mcpSearch.IsError {
		t.Fatalf("km_search semantic failed: err=%v res=%+v", err, mcpSearch)
	}
	if txt := mcpSearch.Content[0].(*mcp.TextContent).Text; !strings.Contains(txt, "wiki/proxmox.md") {
		t.Fatalf("MCP km_search semantic missing proxmox note: %s", txt)
	}
	_ = cs.Close()
	cancelMCP()
	if err := <-mcpErrCh; err != nil {
		t.Fatalf("mcp shutdown error: %v", err)
	}

	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"doctor", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("zero-flag single-vault doctor failed (%d): %s", code, errOut.String())
	}
	docRep = doctor.Report{}
	if err := json.Unmarshal(out.Bytes(), &docRep); err != nil {
		t.Fatalf("decode zero-flag doctor json: %v\n%s", err, out.String())
	}
	if docRep.EmbeddingStatus != "ok" {
		t.Fatalf("zero-flag doctor embedding_status = %q, want %q", docRep.EmbeddingStatus, "ok")
	}

	overrideCfg := filepath.Join(t.TempDir(), "override.yaml")
	if err := os.WriteFile(overrideCfg, []byte("vault_path: "+vaultDir+"\nembedding:\n  provider: none\n"), 0o600); err != nil {
		t.Fatalf("write override config: %v", err)
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"doctor", "--config", overrideCfg, "--vault", vaultDir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("doctor --config failed (%d): %s", code, errOut.String())
	}
	docRep = doctor.Report{}
	if err := json.Unmarshal(out.Bytes(), &docRep); err != nil {
		t.Fatalf("decode override doctor json: %v\n%s", err, out.String())
	}
	if docRep.EmbeddingStatus != "disabled" {
		t.Fatalf("--config override embedding_status = %q, want %q", docRep.EmbeddingStatus, "disabled")
	}

	t.Run("env_config_override", func(t *testing.T) {
		t.Setenv("KERNMD_CONFIG", overrideCfg)
		var envOut, envErr bytes.Buffer
		if code := run(ctx, []string{"doctor", "--vault", vaultDir, "--json"}, &envOut, &envErr); code != 0 {
			t.Fatalf("doctor with KERNMD_CONFIG failed (%d): %s", code, envErr.String())
		}
		var envDoc doctor.Report
		if err := json.Unmarshal(envOut.Bytes(), &envDoc); err != nil {
			t.Fatalf("decode KERNMD_CONFIG doctor json: %v\n%s", err, envOut.String())
		}
		if envDoc.EmbeddingStatus != "disabled" {
			t.Fatalf("KERNMD_CONFIG override embedding_status = %q, want %q", envDoc.EmbeddingStatus, "disabled")
		}
	})

	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"doctor", "--config", filepath.Join(t.TempDir(), "missing.yaml"), "--vault", vaultDir}, &out, &errOut); code == 0 {
		t.Fatal("expected non-zero exit when explicit --config does not exist")
	}

	srv2Ctx, cancelSrv2 := context.WithCancel(ctx)
	defer cancelSrv2()
	readyCh2 := make(chan string, 1)
	serveErrCh2 := make(chan error, 1)
	go func() {
		var sOut, sErr bytes.Buffer
		serveErrCh2 <- runServeWithReady(srv2Ctx, []string{
			"--vault", vaultDir,
			"--local=false",
			"--listen", ":0",
		}, &sOut, &sErr, func(addr string) {
			readyCh2 <- addr
		})
	}()
	select {
	case <-readyCh2:
	case err := <-serveErrCh2:
		t.Fatalf("serve --local=false exited prematurely: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for serve --local=false readiness")
	}
	cancelSrv2()
	if err := <-serveErrCh2; err != nil {
		t.Fatalf("serve --local=false shutdown error: %v", err)
	}

	vault2Dir := filepath.Join(t.TempDir(), "second-vault")
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"init", vault2Dir}, &out, &errOut); code != 0 {
		t.Fatalf("init second vault failed (%d): %s", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run(ctx, []string{"doctor"}, &out, &errOut); code == 0 {
		t.Fatal("expected non-zero exit for ambiguous multi-vault doctor without --vault")
	}
	if !strings.Contains(errOut.String(), "multiple initialized vaults found") {
		t.Fatalf("expected multiple-vault hint, got: %s", errOut.String())
	}
}
