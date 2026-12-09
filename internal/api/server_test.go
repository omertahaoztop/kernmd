package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/doctor"
	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/inbox"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/mcpserver"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/tasks"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

type apiTestEnv struct {
	handler http.Handler
	store   *vault.Store
	db      *index.DB
	syncer  *index.Syncer
	hub     *Hub
	root    string
}

func setupAPITestEnv(t *testing.T, cfg config.Config, files map[string]string) *apiTestEnv {
	t.Helper()

	base := t.TempDir()
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatalf("mkdir vault: %v", err)
	}

	for rel, content := range files {
		full := filepath.Join(vaultDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir parent %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write file %s: %v", rel, err)
		}
	}

	sensitiveDirs := cfg.SensitiveDirs
	if len(sensitiveDirs) == 0 {
		sensitiveDirs = []string{"private"}
	}
	store, err := vault.NewStore(vaultDir, sensitiveDirs)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	syncer := index.NewSyncer(store, db)
	if _, err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}

	g := graph.NewService(db)
	searcher := search.NewHybridSearcher(db, store, nil)
	hub := NewHub()

	cfg.VaultPath = vaultDir
	cfg.StateDir = stateDir

	handler := NewServer(Deps{
		Config:   cfg,
		Store:    store,
		DB:       db,
		Syncer:   syncer,
		Searcher: searcher,
		Graph:    g,
		Hub:      hub,
		MCP: mcpserver.New(mcpserver.Deps{
			Store:    store,
			DB:       db,
			Syncer:   syncer,
			Searcher: searcher,
			Graph:    g,
		}),
	})

	return &apiTestEnv{
		handler: handler,
		store:   store,
		db:      db,
		syncer:  syncer,
		hub:     hub,
		root:    vaultDir,
	}
}

func doReq(t *testing.T, h http.Handler, method, target string, body any, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()

	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
	}

	req := httptest.NewRequest(method, target, reader)
	for k, v := range headers {
		if strings.EqualFold(k, "Host") {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestServerModeBearerAuthAndScopes(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-secret-token",
		WriteToken: "write-secret-token",
	}, map[string]string{
		"notes/a.md": "---\ntitle: Alpha\n---\nAlpha body\n",
	})

	// Unauthenticated /api/v1/health succeeds with minimal payload.
	healthRR := doReq(t, env.handler, http.MethodGet, "/api/v1/health", nil, nil)
	if healthRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health status = %d, want 200", healthRR.Code)
	}
	var healthBody map[string]any
	if err := json.Unmarshal(healthRR.Body.Bytes(), &healthBody); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if healthBody["status"] != "ok" || healthBody["mode"] != "server" {
		t.Fatalf("unexpected health body: %v", healthBody)
	}
	if _, hasCSRF := healthBody["csrf_token"]; hasCSRF {
		t.Fatalf("server mode /api/v1/health must not expose csrf_token")
	}

	// Unauthenticated /api/v1/search and /mcp return 401.
	rr := doReq(t, env.handler, http.MethodGet, "/api/v1/search?q=Alpha", nil, nil)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/v1/search = %d, want 401", rr.Code)
	}

	mcpRR := doReq(t, env.handler, http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json, text/event-stream",
	})
	if mcpRR.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /mcp = %d, want 401", mcpRR.Code)
	}

	// Invalid bearer token returns 401.
	badRR := doReq(t, env.handler, http.MethodGet, "/api/v1/search?q=Alpha", nil, map[string]string{
		"Authorization": "Bearer wrong-token",
	})
	if badRR.Code != http.StatusUnauthorized {
		t.Fatalf("bad bearer GET /api/v1/search = %d, want 401", badRR.Code)
	}

	// Read token gets 200 on GET /api/v1/search and 403 on PUT /api/v1/notes/...
	readHeaders := map[string]string{"Authorization": "Bearer read-secret-token"}
	searchRR := doReq(t, env.handler, http.MethodGet, "/api/v1/search?q=Alpha", nil, readHeaders)
	if searchRR.Code != http.StatusOK {
		t.Fatalf("read bearer GET /api/v1/search = %d, want 200 (%s)", searchRR.Code, searchRR.Body.String())
	}

	getRR := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/notes/a.md", nil, readHeaders)
	if getRR.Code != http.StatusOK {
		t.Fatalf("read bearer GET note = %d, want 200", getRR.Code)
	}
	etag := getRR.Header().Get("ETag")

	putReadRR := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/a.md", map[string]string{
		"content": "---\ntitle: Alpha\n---\nUpdated\n",
	}, map[string]string{
		"Authorization": "Bearer read-secret-token",
		"If-Match":      etag,
	})
	if putReadRR.Code != http.StatusForbidden {
		t.Fatalf("read bearer PUT note = %d, want 403", putReadRR.Code)
	}

	// Write token gets 200 on both GET /api/v1/search and PUT /api/v1/notes/...
	writeHeaders := map[string]string{"Authorization": "Bearer write-secret-token"}
	searchWriteRR := doReq(t, env.handler, http.MethodGet, "/api/v1/search?q=Alpha", nil, writeHeaders)
	if searchWriteRR.Code != http.StatusOK {
		t.Fatalf("write bearer GET /api/v1/search = %d, want 200", searchWriteRR.Code)
	}

	putWriteRR := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/a.md", map[string]string{
		"content": "---\ntitle: Alpha\n---\nUpdated by write token\n",
	}, map[string]string{
		"Authorization": "Bearer write-secret-token",
		"If-Match":      etag,
	})
	if putWriteRR.Code != http.StatusOK {
		t.Fatalf("write bearer PUT note = %d, want 200 (%s)", putWriteRR.Code, putWriteRR.Body.String())
	}

	// Verify /mcp respects read vs readwrite scopes end-to-end.
	ts := httptest.NewServer(env.handler)
	t.Cleanup(ts.Close)

	checkMCPTools := func(token string) []string {
		httpClient := &http.Client{
			Transport: authRoundTripper{base: ts.Client().Transport, token: token},
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "test-mcp", Version: "0.0.1"}, nil)
		cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint:   ts.URL + "/mcp",
			HTTPClient: httpClient,
		}, nil)
		if err != nil {
			t.Fatalf("mcp connect (%s): %v", token, err)
		}
		defer func() { _ = cs.Close() }()
		res, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatalf("ListTools (%s): %v", token, err)
		}
		var names []string
		for _, tool := range res.Tools {
			names = append(names, tool.Name)
		}
		return names
	}

	readTools := checkMCPTools("read-secret-token")
	for _, n := range readTools {
		if n == "km_write" || n == "km_edit" || n == "km_delete" {
			t.Fatalf("read scope /mcp exposed write tool %q: %v", n, readTools)
		}
	}
	writeTools := checkMCPTools("write-secret-token")
	foundWrite := false
	for _, n := range writeTools {
		if n == "km_write" {
			foundWrite = true
		}
	}
	if !foundWrite {
		t.Fatalf("readwrite scope /mcp missing km_write: %v", writeTools)
	}
}

type authRoundTripper struct {
	base  http.RoundTripper
	token string
}

func (a authRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+a.token)
	base := a.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func TestServerModeSessionCookieAndCSRF(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"notes/a.md": "---\ntitle: Note A\n---\nBody\n",
	})

	// Login with invalid token fails 401.
	badLogin := doReq(t, env.handler, http.MethodPost, "/api/v1/auth/login", nil, map[string]string{
		"Authorization": "Bearer nope",
	})
	if badLogin.Code != http.StatusUnauthorized {
		t.Fatalf("bad login status = %d, want 401", badLogin.Code)
	}

	// Login with write token sets HttpOnly; SameSite=Strict cookie and returns CSRF token.
	loginRR := doReq(t, env.handler, http.MethodPost, "/api/v1/auth/login", nil, map[string]string{
		"Authorization": "Bearer write-tok",
	})
	if loginRR.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200 (%s)", loginRR.Code, loginRR.Body.String())
	}
	cookies := loginRR.Result().Cookies()
	var sessCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == sessionCookieName {
			sessCookie = c
		}
	}
	if sessCookie == nil || !sessCookie.HttpOnly || sessCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly SameSite=Strict session cookie, got %+v", sessCookie)
	}

	var loginBody struct {
		Authenticated bool   `json:"authenticated"`
		Scope         string `json:"scope"`
		CSRFToken     string `json:"csrf_token"`
	}
	if err := json.Unmarshal(loginRR.Body.Bytes(), &loginBody); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	if !loginBody.Authenticated || loginBody.Scope != "readwrite" || loginBody.CSRFToken == "" {
		t.Fatalf("unexpected login body: %+v", loginBody)
	}

	// GET note works with cookie only.
	getRR := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/notes/a.md", nil, nil, sessCookie)
	if getRR.Code != http.StatusOK {
		t.Fatalf("cookie GET note = %d, want 200", getRR.Code)
	}
	etag := getRR.Header().Get("ETag")

	// Cookie-authenticated PUT without CSRF token is rejected with 403.
	noCSRFRR := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/a.md", map[string]string{
		"content": "---\ntitle: Note A\n---\nUpdated\n",
	}, map[string]string{"If-Match": etag}, sessCookie)
	if noCSRFRR.Code != http.StatusForbidden {
		t.Fatalf("cookie PUT without CSRF = %d, want 403", noCSRFRR.Code)
	}

	// Cookie-authenticated PUT with CSRF token succeeds.
	okPutRR := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/a.md", map[string]string{
		"content": "---\ntitle: Note A\n---\nUpdated\n",
	}, map[string]string{
		"If-Match":     etag,
		"X-CSRF-Token": loginBody.CSRFToken,
	}, sessCookie)
	if okPutRR.Code != http.StatusOK {
		t.Fatalf("cookie PUT with CSRF = %d, want 200 (%s)", okPutRR.Code, okPutRR.Body.String())
	}

	// Read-scope session cookie can logout but cannot mutate notes.
	readLogin := doReq(t, env.handler, http.MethodPost, "/api/v1/auth/login", map[string]string{"token": "read-tok"}, nil)
	if readLogin.Code != http.StatusOK {
		t.Fatalf("read login = %d, want 200", readLogin.Code)
	}
	var readLoginBody struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(readLogin.Body.Bytes(), &readLoginBody)
	readCookie := readLogin.Result().Cookies()[0]

	readSyncRR := doReq(t, env.handler, http.MethodPost, "/api/v1/sync", nil, map[string]string{
		"X-CSRF-Token": readLoginBody.CSRFToken,
	}, readCookie)
	if readSyncRR.Code != http.StatusForbidden {
		t.Fatalf("read scope POST /api/v1/sync = %d, want 403", readSyncRR.Code)
	}

	logoutRR := doReq(t, env.handler, http.MethodPost, "/api/v1/auth/logout", nil, map[string]string{
		"X-CSRF-Token": readLoginBody.CSRFToken,
	}, readCookie)
	if logoutRR.Code != http.StatusOK {
		t.Fatalf("read scope POST /api/v1/auth/logout = %d, want 200 (%s)", logoutRR.Code, logoutRR.Body.String())
	}

	// Old read cookie must no longer authenticate.
	afterLogoutRR := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/notes/a.md", nil, nil, readCookie)
	if afterLogoutRR.Code != http.StatusUnauthorized {
		t.Fatalf("after logout GET = %d, want 401", afterLogoutRR.Code)
	}
}

func TestLocalModeHostOriginAndCSRF(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode: true,
	}, map[string]string{
		"notes/local.md": "---\ntitle: Local\n---\nInitial\n",
	})

	// Non-loopback Host header returns 403 even on health/session/notes.
	evilHealth := doReq(t, env.handler, http.MethodGet, "http://evil.com/api/v1/health", nil, map[string]string{
		"Host": "evil.com",
	})
	if evilHealth.Code != http.StatusForbidden {
		t.Fatalf("Host: evil.com health = %d, want 403", evilHealth.Code)
	}

	evilNotes := doReq(t, env.handler, http.MethodGet, "http://evil.com/api/v1/notes/notes/local.md", nil, map[string]string{
		"Host": "evil.com",
	})
	if evilNotes.Code != http.StatusForbidden {
		t.Fatalf("Host: evil.com note = %d, want 403", evilNotes.Code)
	}

	// Valid loopback Host gets CSRF token from /api/v1/auth/session.
	sessRR := doReq(t, env.handler, http.MethodGet, "http://127.0.0.1:7474/api/v1/auth/session", nil, map[string]string{
		"Host": "127.0.0.1:7474",
	})
	if sessRR.Code != http.StatusOK {
		t.Fatalf("local /api/v1/auth/session = %d, want 200", sessRR.Code)
	}
	var sessBody struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(sessRR.Body.Bytes(), &sessBody); err != nil || sessBody.CSRFToken == "" {
		t.Fatalf("expected csrf_token in session response, got %s (%v)", sessRR.Body.String(), err)
	}

	getRR := doReq(t, env.handler, http.MethodGet, "http://127.0.0.1:7474/api/v1/notes/notes/local.md", nil, map[string]string{
		"Host": "127.0.0.1:7474",
	})
	if getRR.Code != http.StatusOK {
		t.Fatalf("local GET note = %d, want 200", getRR.Code)
	}
	etag := getRR.Header().Get("ETag")

	// Mutating PUT without Origin/Sec-Fetch-Site returns 403.
	noOrigin := doReq(t, env.handler, http.MethodPut, "http://127.0.0.1:7474/api/v1/notes/notes/local.md", map[string]string{
		"content": "---\ntitle: Local\n---\nChanged\n",
	}, map[string]string{
		"Host":         "127.0.0.1:7474",
		"If-Match":     etag,
		"X-CSRF-Token": sessBody.CSRFToken,
	})
	if noOrigin.Code != http.StatusForbidden {
		t.Fatalf("PUT without Origin = %d, want 403", noOrigin.Code)
	}

	// Mutating PUT with evil Origin returns 403.
	evilOrigin := doReq(t, env.handler, http.MethodPut, "http://127.0.0.1:7474/api/v1/notes/notes/local.md", map[string]string{
		"content": "---\ntitle: Local\n---\nChanged\n",
	}, map[string]string{
		"Host":         "127.0.0.1:7474",
		"Origin":       "http://evil.com",
		"If-Match":     etag,
		"X-CSRF-Token": sessBody.CSRFToken,
	})
	if evilOrigin.Code != http.StatusForbidden {
		t.Fatalf("PUT with evil Origin = %d, want 403", evilOrigin.Code)
	}

	// Mutating PUT without CSRF header returns 403.
	noCSRF := doReq(t, env.handler, http.MethodPut, "http://127.0.0.1:7474/api/v1/notes/notes/local.md", map[string]string{
		"content": "---\ntitle: Local\n---\nChanged\n",
	}, map[string]string{
		"Host":     "127.0.0.1:7474",
		"Origin":   "http://127.0.0.1:7474",
		"If-Match": etag,
	})
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("PUT without CSRF header = %d, want 403", noCSRF.Code)
	}

	// Valid local request returns 200.
	validPut := doReq(t, env.handler, http.MethodPut, "http://127.0.0.1:7474/api/v1/notes/notes/local.md", map[string]string{
		"content": "---\ntitle: Local\n---\nChanged\n",
	}, map[string]string{
		"Host":         "127.0.0.1:7474",
		"Origin":       "http://127.0.0.1:7474",
		"If-Match":     etag,
		"X-CSRF-Token": sessBody.CSRFToken,
	})
	if validPut.Code != http.StatusOK {
		t.Fatalf("valid local PUT = %d, want 200 (%s)", validPut.Code, validPut.Body.String())
	}
}

func TestLocalModeMCPLoopbackAndOriginGuards(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode: true,
	}, map[string]string{
		"notes/local.md": "---\ntitle: Local MCP\n---\nlocal_mcp_needle\n",
	})

	// Non-loopback Host or non-loopback Origin on /mcp returns 403.
	evilHostMCP := doReq(t, env.handler, http.MethodPost, "http://evil.com/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, map[string]string{
		"Host":         "evil.com",
		"Content-Type": "application/json",
	})
	if evilHostMCP.Code != http.StatusForbidden {
		t.Fatalf("Host: evil.com /mcp = %d, want 403", evilHostMCP.Code)
	}

	evilOriginMCP := doReq(t, env.handler, http.MethodPost, "http://127.0.0.1:7474/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, map[string]string{
		"Host":         "127.0.0.1:7474",
		"Origin":       "http://evil.com",
		"Content-Type": "application/json",
	})
	if evilOriginMCP.Code != http.StatusForbidden {
		t.Fatalf("Origin: http://evil.com /mcp = %d, want 403", evilOriginMCP.Code)
	}

	// Browser-originated POST /mcp without CSRF token returns 403.
	browserMCPNoCSRF := doReq(t, env.handler, http.MethodPost, "http://127.0.0.1:7474/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, map[string]string{
		"Host":         "127.0.0.1:7474",
		"Origin":       "http://127.0.0.1:7474",
		"Content-Type": "application/json",
	})
	if browserMCPNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("browser Origin POST /mcp without CSRF = %d, want 403", browserMCPNoCSRF.Code)
	}

	// Non-browser loopback StreamableClientTransport succeeds on initialize + km_search.
	ts := httptest.NewServer(env.handler)
	t.Cleanup(ts.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "local-mcp-client", Version: "0.0.1"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   ts.URL + "/mcp",
		HTTPClient: ts.Client(),
	}, nil)
	if err != nil {
		t.Fatalf("local /mcp Connect failed: %v", err)
	}
	defer func() { _ = cs.Close() }()

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "km_search",
		Arguments: map[string]any{
			"query": "local_mcp_needle",
		},
	})
	if err != nil {
		t.Fatalf("local /mcp km_search failed: %v", err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal km_search result: %v", err)
	}
	if !strings.Contains(string(raw), "notes/local.md") {
		t.Fatalf("expected notes/local.md in km_search result, got %s", string(raw))
	}
}

func TestNotesCRUDETagConflictAndSSE(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"notes/doc.md": "---\ntitle: Doc\n---\nv1\n",
	})

	ts := httptest.NewServer(env.handler)
	t.Cleanup(ts.Close)

	// Open SSE stream to /api/v1/events.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatalf("new SSE req: %v", err)
	}
	sseReq.Header.Set("Authorization", "Bearer write-tok")
	sseResp, err := ts.Client().Do(sseReq)
	if err != nil {
		t.Fatalf("connect /api/v1/events: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("/api/v1/events status = %d, want 200", sseResp.StatusCode)
	}

	eventsCh := make(chan Event, 8)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				var ev Event
				if json.Unmarshal([]byte(payload), &ev) == nil {
					eventsCh <- ev
				}
			}
		}
	}()

	headers := map[string]string{"Authorization": "Bearer write-tok"}

	// GET sets ETag.
	getRR := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/notes/doc.md", nil, headers)
	if getRR.Code != http.StatusOK {
		t.Fatalf("GET note = %d, want 200", getRR.Code)
	}
	etag1 := getRR.Header().Get("ETag")
	if etag1 == "" || !strings.HasPrefix(etag1, `"`) || !strings.HasSuffix(etag1, `"`) {
		t.Fatalf("expected quoted ETag header, got %q", etag1)
	}

	// PUT with stale If-Match returns 409.
	conflictRR := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/doc.md", map[string]string{
		"content": "---\ntitle: Doc\n---\nv2\n",
	}, map[string]string{
		"Authorization": "Bearer write-tok",
		"If-Match":      `"deadbeef"`,
	})
	if conflictRR.Code != http.StatusConflict {
		t.Fatalf("stale If-Match PUT = %d, want 409", conflictRR.Code)
	}

	// Valid PUT returns 200 with new ETag and pushes an SSE event.
	putRR := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/doc.md", map[string]string{
		"content": "---\ntitle: Doc\n---\nv2\n",
	}, map[string]string{
		"Authorization": "Bearer write-tok",
		"If-Match":      etag1,
	})
	if putRR.Code != http.StatusOK {
		t.Fatalf("valid PUT = %d, want 200 (%s)", putRR.Code, putRR.Body.String())
	}
	etag2 := putRR.Header().Get("ETag")
	if etag2 == "" || etag2 == etag1 {
		t.Fatalf("expected new ETag after PUT, got %q (old %q)", etag2, etag1)
	}

	select {
	case ev := <-eventsCh:
		if ev.Path != "notes/doc.md" || ev.Type == "" || ev.TS == 0 {
			t.Fatalf("unexpected SSE event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SSE event on PUT")
	}

	// POST creates a new note (and returns 409 if already exists).
	postRR := doReq(t, env.handler, http.MethodPost, "/api/v1/notes", map[string]string{
		"path":     "wiki/new-node.md",
		"template": "wiki",
		"title":    "New Node",
		"kind":     "host",
	}, headers)
	if postRR.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/notes = %d, want 201 (%s)", postRR.Code, postRR.Body.String())
	}
	newETag := postRR.Header().Get("ETag")
	if newETag == "" {
		t.Fatalf("expected ETag on POST /api/v1/notes")
	}

	dupPostRR := doReq(t, env.handler, http.MethodPost, "/api/v1/notes", map[string]string{
		"path":    "wiki/new-node.md",
		"content": "overwrite",
	}, headers)
	if dupPostRR.Code != http.StatusConflict {
		t.Fatalf("duplicate POST /api/v1/notes = %d, want 409", dupPostRR.Code)
	}

	// DELETE requires matching checksum.
	badDel := doReq(t, env.handler, http.MethodDelete, "/api/v1/notes/wiki/new-node.md", nil, map[string]string{
		"Authorization": "Bearer write-tok",
		"If-Match":      `"wrong"`,
	})
	if badDel.Code != http.StatusConflict {
		t.Fatalf("stale DELETE = %d, want 409", badDel.Code)
	}

	okDel := doReq(t, env.handler, http.MethodDelete, "/api/v1/notes/wiki/new-node.md", nil, map[string]string{
		"Authorization": "Bearer write-tok",
		"If-Match":      newETag,
	})
	if okDel.Code != http.StatusOK {
		t.Fatalf("valid DELETE = %d, want 200 (%s)", okDel.Code, okDel.Body.String())
	}
}

func TestHiddenAndIgnoredFilesRejected(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		WriteToken: "write-tok",
	}, map[string]string{
		".env":            "SECRET=1\n",
		".kernignore":     "archive/\n",
		"archive/old.md":  "---\ntitle: Old\n---\nOld\n",
		"notes/normal.md": "---\ntitle: Normal\n---\nOk\n",
	})

	// Create .git/config inside vault to verify it cannot be accessed.
	if err := os.MkdirAll(filepath.Join(env.root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.root, ".git", "config"), []byte("[core]\n"), 0o644); err != nil {
		t.Fatalf("write .git/config: %v", err)
	}

	headers := map[string]string{"Authorization": "Bearer write-tok"}
	forbiddenPaths := []string{".git/config", ".env", "archive/old.md"}
	for _, p := range forbiddenPaths {
		if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/"+p, nil, headers); rr.Code != http.StatusForbidden {
			t.Fatalf("GET /api/v1/notes/%s = %d, want 403", p, rr.Code)
		}
		if rr := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/"+p, map[string]string{
			"content":           "x",
			"expected_checksum": "abc",
		}, headers); rr.Code != http.StatusForbidden {
			t.Fatalf("PUT /api/v1/notes/%s = %d, want 403", p, rr.Code)
		}
		if rr := doReq(t, env.handler, http.MethodDelete, "/api/v1/notes/"+p, nil, map[string]string{
			"Authorization": "Bearer write-tok",
			"If-Match":      `"abc"`,
		}); rr.Code != http.StatusForbidden {
			t.Fatalf("DELETE /api/v1/notes/%s = %d, want 403", p, rr.Code)
		}
		if rr := doReq(t, env.handler, http.MethodPost, "/api/v1/notes", map[string]string{
			"path":    p,
			"content": "x",
		}, headers); rr.Code != http.StatusForbidden {
			t.Fatalf("POST /api/v1/notes (%s) = %d, want 403", p, rr.Code)
		}
		if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes-history/"+p, nil, headers); rr.Code != http.StatusForbidden {
			t.Fatalf("GET /api/v1/notes-history/%s = %d, want 403", p, rr.Code)
		}
	}
}

func TestPrivateNotesSupersededAndTriageRedaction(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"notes/old.md":     "---\nid: old\ntitle: Old Note\n---\nkeyword_needle\n",
		"notes/new.md":     "---\nid: new\ntitle: New Note\nsupersedes:\n  - old\n---\nkeyword_needle\n",
		"private/diary.md": "---\ntitle: Diary\n---\nprivate_secret_token\n[[missing-priv-target]]\n",
	})

	// Add an unsynced private malformed file that would fail doctor schema check.
	unsyncedPriv := filepath.Join(env.root, "notes", "unsynced-priv.md")
	if err := os.WriteFile(unsyncedPriv, []byte("---\nvisibility: private\n---\n[[missing-unsynced]]\n"), 0o644); err != nil {
		t.Fatalf("write unsynced private note: %v", err)
	}
	unsyncedBroken := filepath.Join(env.root, "notes", "unsynced-broken.md")
	if err := os.WriteFile(unsyncedBroken, []byte("---\ninvalid: [yaml\n---\n"), 0o644); err != nil {
		t.Fatalf("write unsynced malformed note: %v", err)
	}

	readHeaders := map[string]string{"Authorization": "Bearer read-tok"}
	writeHeaders := map[string]string{"Authorization": "Bearer write-tok"}

	// Read scope cannot access private note or audience=private.
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/private/diary.md", nil, readHeaders); rr.Code != http.StatusForbidden {
		t.Fatalf("read GET private note = %d, want 403", rr.Code)
	}
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/search?q=private_secret_token&audience=private", nil, readHeaders); rr.Code != http.StatusForbidden {
		t.Fatalf("read search audience=private = %d, want 403", rr.Code)
	}
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes-history/private/diary.md", nil, readHeaders); rr.Code != http.StatusForbidden {
		t.Fatalf("read history private note = %d, want 403", rr.Code)
	}

	// Write scope CAN access private note and audience=private search.
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/private/diary.md", nil, writeHeaders); rr.Code != http.StatusOK {
		t.Fatalf("write GET private note = %d, want 200", rr.Code)
	}
	privSearch := doReq(t, env.handler, http.MethodGet, "/api/v1/search?q=private_secret_token&audience=private", nil, writeHeaders)
	if privSearch.Code != http.StatusOK || !strings.Contains(privSearch.Body.String(), "private/diary.md") {
		t.Fatalf("write search audience=private = %d (%s)", privSearch.Code, privSearch.Body.String())
	}

	// Superseded filtering uses graph.SupersededPathsForAudience on /api/v1/search.
	supSearch := doReq(t, env.handler, http.MethodGet, "/api/v1/search?q=keyword_needle", nil, readHeaders)
	if supSearch.Code != http.StatusOK {
		t.Fatalf("search = %d", supSearch.Code)
	}
	if strings.Contains(supSearch.Body.String(), "notes/old.md") || !strings.Contains(supSearch.Body.String(), "notes/new.md") {
		t.Fatalf("expected superseded notes/old.md excluded and notes/new.md present, got %s", supSearch.Body.String())
	}

	// Triage redacts private & unsynced-private/unreadable paths for read scope.
	readTriage := doReq(t, env.handler, http.MethodGet, "/api/v1/triage", nil, readHeaders)
	if readTriage.Code != http.StatusOK {
		t.Fatalf("read triage = %d, want 200 (%s)", readTriage.Code, readTriage.Body.String())
	}
	var readReport doctor.Report
	if err := json.Unmarshal(readTriage.Body.Bytes(), &readReport); err != nil {
		t.Fatalf("decode read triage: %v", err)
	}
	for _, iss := range append(readReport.Errors, readReport.Warnings...) {
		if strings.Contains(iss.Path, "private") || strings.Contains(iss.Path, "unsynced") {
			t.Fatalf("read triage leaked private/unreadable path: %+v", iss)
		}
	}
	for _, o := range readReport.Orphans {
		if strings.Contains(o, "private") || strings.Contains(o, "unsynced") {
			t.Fatalf("read triage leaked private orphan: %s", o)
		}
	}

	// Write scope sees full triage report.
	writeTriage := doReq(t, env.handler, http.MethodGet, "/api/v1/triage", nil, writeHeaders)
	if writeTriage.Code != http.StatusOK {
		t.Fatalf("write triage = %d, want 200", writeTriage.Code)
	}
	if !strings.Contains(writeTriage.Body.String(), "private/diary.md") {
		t.Fatalf("expected write triage to include private/diary.md issues, got %s", writeTriage.Body.String())
	}
}

func TestTreeGraphAndSyncEndpoints(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"wiki/host1.md": "---\nid: host1\nkind: host\ntitle: Host 1\nstatus: active\ntags: [prod]\n---\nSee [[host2]]\n",
		"wiki/host2.md": "---\nid: host2\nkind: host\ntitle: Host 2\nstatus: active\n---\nTarget\n",
	})

	readHeaders := map[string]string{"Authorization": "Bearer read-tok"}
	writeHeaders := map[string]string{"Authorization": "Bearer write-tok"}

	treeRR := doReq(t, env.handler, http.MethodGet, "/api/v1/tree", nil, readHeaders)
	if treeRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tree = %d, want 200 (%s)", treeRR.Code, treeRR.Body.String())
	}
	var treeBody TreeResponse
	if err := json.Unmarshal(treeRR.Body.Bytes(), &treeBody); err != nil {
		t.Fatalf("decode tree: %v", err)
	}
	if treeBody.TotalFiles != 2 {
		t.Fatalf("tree total_files = %d, want 2", treeBody.TotalFiles)
	}

	graphRR := doReq(t, env.handler, http.MethodGet, "/api/v1/graph?folder=wiki&kind=host&tag=prod&include_orphans=true", nil, readHeaders)
	if graphRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/graph = %d, want 200 (%s)", graphRR.Code, graphRR.Body.String())
	}
	var graphBody graph.GraphPayload
	if err := json.Unmarshal(graphRR.Body.Bytes(), &graphBody); err != nil {
		t.Fatalf("decode graph: %v", err)
	}
	if len(graphBody.Nodes) != 1 || graphBody.Nodes[0].Path != "wiki/host1.md" {
		t.Fatalf("unexpected graph nodes: %+v", graphBody.Nodes)
	}

	// Add a file on disk and trigger POST /api/v1/sync.
	if err := os.WriteFile(filepath.Join(env.root, "wiki", "host3.md"), []byte("---\nid: host3\nkind: host\ntitle: Host 3\nstatus: active\n---\n"), 0o644); err != nil {
		t.Fatalf("write host3: %v", err)
	}
	syncRR := doReq(t, env.handler, http.MethodPost, "/api/v1/sync", nil, writeHeaders)
	if syncRR.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/sync = %d, want 200 (%s)", syncRR.Code, syncRR.Body.String())
	}
	var syncBody SyncResponse
	if err := json.Unmarshal(syncRR.Body.Bytes(), &syncBody); err != nil {
		t.Fatalf("decode sync: %v", err)
	}
	if syncBody.Added != 1 {
		t.Fatalf("expected added=1 after sync, got %+v", syncBody)
	}
}

func TestGitHistoryOnGitAndNonGitVault(t *testing.T) {
	// 1. Plain non-git folder returns empty list (not 500).
	plainEnv := setupAPITestEnv(t, config.Config{
		LocalMode: true,
	}, map[string]string{
		"notes/plain.md": "---\ntitle: Plain\n---\nBody\n",
	})
	plainRR := doReq(t, plainEnv.handler, http.MethodGet, "http://127.0.0.1:7474/api/v1/notes-history/notes/plain.md", nil, map[string]string{
		"Host": "127.0.0.1:7474",
	})
	if plainRR.Code != http.StatusOK {
		t.Fatalf("non-git history status = %d, want 200 (%s)", plainRR.Code, plainRR.Body.String())
	}
	var plainHist HistoryResponse
	if err := json.Unmarshal(plainRR.Body.Bytes(), &plainHist); err != nil {
		t.Fatalf("decode plain history: %v", err)
	}
	if plainHist.IsGitRepo || len(plainHist.Commits) != 0 {
		t.Fatalf("expected empty non-git history, got %+v", plainHist)
	}

	// 2. Temp git repo returns commit list.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	gitEnv := setupAPITestEnv(t, config.Config{
		LocalMode: true,
	}, map[string]string{
		"notes/tracked.md": "---\ntitle: Tracked\n---\nv1\n",
	})
	runGit(t, gitEnv.root, "init")
	runGit(t, gitEnv.root, "config", "user.name", "Test Author")
	runGit(t, gitEnv.root, "config", "user.email", "test@example.com")
	runGit(t, gitEnv.root, "add", "notes/tracked.md")
	runGit(t, gitEnv.root, "commit", "-m", "initial note")

	if err := os.WriteFile(filepath.Join(gitEnv.root, "notes", "tracked.md"), []byte("---\ntitle: Tracked\n---\nv2\n"), 0o644); err != nil {
		t.Fatalf("update tracked.md: %v", err)
	}
	runGit(t, gitEnv.root, "add", "notes/tracked.md")
	runGit(t, gitEnv.root, "commit", "-m", "second commit")

	gitRR := doReq(t, gitEnv.handler, http.MethodGet, "http://127.0.0.1:7474/api/v1/notes-history/notes/tracked.md", nil, map[string]string{
		"Host": "127.0.0.1:7474",
	})
	if gitRR.Code != http.StatusOK {
		t.Fatalf("git history status = %d, want 200 (%s)", gitRR.Code, gitRR.Body.String())
	}
	var gitHist HistoryResponse
	if err := json.Unmarshal(gitRR.Body.Bytes(), &gitHist); err != nil {
		t.Fatalf("decode git history: %v", err)
	}
	if !gitHist.IsGitRepo || len(gitHist.Commits) != 2 {
		t.Fatalf("expected 2 commits on git repo, got %+v", gitHist)
	}
	if gitHist.Commits[0].Message != "second commit" || gitHist.Commits[1].Message != "initial note" {
		t.Fatalf("unexpected commit order/messages: %+v", gitHist.Commits)
	}
}

func TestGitAutoSyncerConflictAbortAndWarn(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}

	tmp := t.TempDir()
	remoteDir := filepath.Join(tmp, "remote.git")
	peerDir := filepath.Join(tmp, "peer")
	vaultDir := filepath.Join(tmp, "vault")

	runGit(t, tmp, "init", "--bare", remoteDir)
	runGit(t, tmp, "clone", remoteDir, peerDir)
	runGit(t, peerDir, "config", "user.name", "Peer")
	runGit(t, peerDir, "config", "user.email", "peer@example.com")
	if err := os.WriteFile(filepath.Join(peerDir, "note.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatalf("write base note: %v", err)
	}
	runGit(t, peerDir, "add", "note.md")
	runGit(t, peerDir, "commit", "-m", "base")
	runGit(t, peerDir, "push", "-u", "origin", "HEAD")

	runGit(t, tmp, "clone", remoteDir, vaultDir)
	runGit(t, vaultDir, "config", "user.name", "Vault")
	runGit(t, vaultDir, "config", "user.email", "vault@example.com")

	// Peer pushes a conflicting change.
	if err := os.WriteFile(filepath.Join(peerDir, "note.md"), []byte("peer change\n"), 0o644); err != nil {
		t.Fatalf("write peer change: %v", err)
	}
	runGit(t, peerDir, "add", "note.md")
	runGit(t, peerDir, "commit", "-m", "peer change")
	runGit(t, peerDir, "push")

	// Local vault has conflicting uncommitted change.
	if err := os.WriteFile(filepath.Join(vaultDir, "note.md"), []byte("local change\n"), 0o644); err != nil {
		t.Fatalf("write local change: %v", err)
	}

	var mu sync.Mutex
	var warnings []string
	syncer := NewGitAutoSyncer()
	err := syncer.SyncOnce(context.Background(), vaultDir, &mu, func(w string) {
		warnings = append(warnings, w)
	})
	if err == nil {
		t.Fatalf("expected rebase conflict error")
	}
	if len(warnings) == 0 {
		t.Fatalf("expected warning reported via onWarn")
	}

	// Ensure rebase was cleanly aborted (no rebase-merge / rebase-apply left behind).
	if _, statErr := os.Stat(filepath.Join(vaultDir, ".git", "rebase-merge")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("rebase-merge directory still exists after abort")
	}
	if _, statErr := os.Stat(filepath.Join(vaultDir, ".git", "rebase-apply")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("rebase-apply directory still exists after abort")
	}
}

func TestSSEPrivateEventsFilteredFromReadScope(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"notes/public.md": "---\ntitle: Public\n---\nv1\n",
	})

	ts := httptest.NewServer(env.handler)
	t.Cleanup(ts.Close)

	openSSE := func(token string) (<-chan Event, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
		if err != nil {
			t.Fatalf("new sse req: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("connect sse (%s): %v", token, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("sse status (%s) = %d, want 200", token, resp.StatusCode)
		}
		ch := make(chan Event, 16)
		go func() {
			defer close(ch)
			scanner := bufio.NewScanner(resp.Body)
			for scanner.Scan() {
				line := scanner.Text()
				if strings.HasPrefix(line, "data:") {
					payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
					var ev Event
					if json.Unmarshal([]byte(payload), &ev) == nil {
						ch <- ev
					}
				}
			}
		}()
		return ch, func() {
			cancel()
			_ = resp.Body.Close()
		}
	}

	readCh, closeRead := openSSE("read-tok")
	defer closeRead()
	writeCh, closeWrite := openSSE("write-tok")
	defer closeWrite()

	writeHeaders := map[string]string{"Authorization": "Bearer write-tok"}

	// Create, update, and delete a frontmatter-private note and a sensitive-dir note.
	createPriv := doReq(t, env.handler, http.MethodPost, "/api/v1/notes", map[string]string{
		"path":    "notes/fm-private.md",
		"content": "---\ntitle: Secret\nvisibility: private\n---\nv1\n",
	}, writeHeaders)
	if createPriv.Code != http.StatusCreated {
		t.Fatalf("create fm-private = %d (%s)", createPriv.Code, createPriv.Body.String())
	}
	etagFM := createPriv.Header().Get("ETag")

	updPriv := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/fm-private.md", map[string]string{
		"content": "---\ntitle: Secret\nvisibility: private\n---\nv2\n",
	}, map[string]string{
		"Authorization": "Bearer write-tok",
		"If-Match":      etagFM,
	})
	if updPriv.Code != http.StatusOK {
		t.Fatalf("update fm-private = %d", updPriv.Code)
	}
	etagFM2 := updPriv.Header().Get("ETag")

	delPriv := doReq(t, env.handler, http.MethodDelete, "/api/v1/notes/notes/fm-private.md", nil, map[string]string{
		"Authorization": "Bearer write-tok",
		"If-Match":      etagFM2,
	})
	if delPriv.Code != http.StatusOK {
		t.Fatalf("delete fm-private = %d", delPriv.Code)
	}

	createDirPriv := doReq(t, env.handler, http.MethodPost, "/api/v1/notes", map[string]string{
		"path":    "private/vault.md",
		"content": "---\ntitle: Vault\n---\nv1\n",
	}, writeHeaders)
	if createDirPriv.Code != http.StatusCreated {
		t.Fatalf("create private/vault.md = %d", createDirPriv.Code)
	}
	delDirPriv := doReq(t, env.handler, http.MethodDelete, "/api/v1/notes/private/vault.md", nil, map[string]string{
		"Authorization": "Bearer write-tok",
		"If-Match":      createDirPriv.Header().Get("ETag"),
	})
	if delDirPriv.Code != http.StatusOK {
		t.Fatalf("delete private/vault.md = %d", delDirPriv.Code)
	}

	// Trigger a non-private marker event so we know read stream has flushed past all earlier writes.
	pubGet := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/notes/public.md", nil, writeHeaders)
	pubPut := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/public.md", map[string]string{
		"content": "---\ntitle: Public\n---\nv2\n",
	}, map[string]string{
		"Authorization": "Bearer write-tok",
		"If-Match":      pubGet.Header().Get("ETag"),
	})
	if pubPut.Code != http.StatusOK {
		t.Fatalf("update public.md = %d", pubPut.Code)
	}

	// Read stream must only receive the public.md event, never any private event.
	deadline := time.After(3 * time.Second)
	sawPublicOnRead := false
	for !sawPublicOnRead {
		select {
		case ev := <-readCh:
			if strings.Contains(ev.Path, "private") {
				t.Fatalf("read-scope SSE leaked private event: %+v", ev)
			}
			if ev.Path == "notes/public.md" {
				sawPublicOnRead = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for notes/public.md on read SSE stream")
		}
	}

	// Write stream must receive added, updated, and deleted for fm-private.md plus sensitive-dir events.
	seenWrite := make(map[string]bool)
	for len(seenWrite) < 6 {
		select {
		case ev := <-writeCh:
			seenWrite[ev.Type+":"+ev.Path] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for write SSE events; got %v", seenWrite)
		}
	}
	for _, want := range []string{
		"added:notes/fm-private.md",
		"updated:notes/fm-private.md",
		"deleted:notes/fm-private.md",
		"added:private/vault.md",
		"deleted:private/vault.md",
		"updated:notes/public.md",
	} {
		if !seenWrite[want] {
			t.Fatalf("write-scope SSE missing %q (got %v)", want, seenWrite)
		}
	}
}

func TestReadScopeHistoryAndAudienceValidation(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}

	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"notes/pub.md":     "---\ntitle: Pub\n---\nBody\n",
		"notes/priv.md":    "---\ntitle: Secret\nvisibility: private\n---\nSecret body\n",
		"notes/malform.md": "---\nvisibility: private\ninvalid: [yaml\n---\n",
		"notes/deleted.md": "---\ntitle: Del\nvisibility: private\n---\nGone\n",
	})

	runGit(t, env.root, "init")
	runGit(t, env.root, "config", "user.name", "Author")
	runGit(t, env.root, "config", "user.email", "author@example.com")
	runGit(t, env.root, "add", ".")
	runGit(t, env.root, "commit", "-m", "initial")

	// Delete notes/deleted.md on disk while leaving its commit in git history.
	if err := os.Remove(filepath.Join(env.root, "notes", "deleted.md")); err != nil {
		t.Fatalf("remove deleted.md: %v", err)
	}
	runGit(t, env.root, "add", "-A")
	runGit(t, env.root, "commit", "-m", "delete private note")

	readHeaders := map[string]string{"Authorization": "Bearer read-tok"}
	writeHeaders := map[string]string{"Authorization": "Bearer write-tok"}

	// Read scope: present private note -> 403, malformed note -> 403, deleted note -> 404.
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes-history/notes/priv.md", nil, readHeaders); rr.Code != http.StatusForbidden {
		t.Fatalf("read history present private = %d, want 403", rr.Code)
	}
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes-history/notes/malform.md", nil, readHeaders); rr.Code != http.StatusForbidden {
		t.Fatalf("read history malformed = %d, want 403", rr.Code)
	}
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes-history/notes/deleted.md", nil, readHeaders); rr.Code != http.StatusNotFound {
		t.Fatalf("read history deleted = %d, want 404", rr.Code)
	}

	// Write scope still sees deleted and malformed note history.
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes-history/notes/deleted.md", nil, writeHeaders); rr.Code != http.StatusOK {
		t.Fatalf("write history deleted = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes-history/notes/malform.md", nil, writeHeaders); rr.Code != http.StatusOK {
		t.Fatalf("write history malformed = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}

	// Bogus audience returns 400 on GET note and GET history.
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/notes/pub.md?audience=bogus", nil, readHeaders); rr.Code != http.StatusBadRequest {
		t.Fatalf("GET note bogus audience = %d, want 400", rr.Code)
	}
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/notes-history/notes/pub.md?audience=bogus", nil, readHeaders); rr.Code != http.StatusBadRequest {
		t.Fatalf("GET history bogus audience = %d, want 400", rr.Code)
	}
}

func TestTreePrivacyAndChecksumBodyRules(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"notes/pub.md":     "---\ntitle: Pub\n---\nv1\n",
		"notes/priv.md":    "---\ntitle: Priv\nvisibility: private\n---\nsecret\n",
		"private/house.md": "---\ntitle: House\n---\nsecret2\n",
	})

	readHeaders := map[string]string{"Authorization": "Bearer read-tok"}
	writeHeaders := map[string]string{"Authorization": "Bearer write-tok"}

	// Tree excludes private notes and rejects ?audience=private for read scope.
	readTree := doReq(t, env.handler, http.MethodGet, "/api/v1/tree", nil, readHeaders)
	if readTree.Code != http.StatusOK {
		t.Fatalf("read tree = %d, want 200", readTree.Code)
	}
	var treeBody TreeResponse
	if err := json.Unmarshal(readTree.Body.Bytes(), &treeBody); err != nil {
		t.Fatalf("decode read tree: %v", err)
	}
	if treeBody.TotalFiles != 1 || strings.Contains(readTree.Body.String(), "priv") {
		t.Fatalf("read tree leaked private notes: %s", readTree.Body.String())
	}

	privTree := doReq(t, env.handler, http.MethodGet, "/api/v1/tree?audience=private", nil, readHeaders)
	if privTree.Code != http.StatusForbidden {
		t.Fatalf("read tree audience=private = %d, want 403", privTree.Code)
	}

	// Missing checksum on PUT / DELETE returns 400.
	noSumPut := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/pub.md", map[string]string{
		"content": "---\ntitle: Pub\n---\nv2\n",
	}, writeHeaders)
	if noSumPut.Code != http.StatusBadRequest {
		t.Fatalf("PUT without checksum = %d, want 400", noSumPut.Code)
	}

	noSumDel := doReq(t, env.handler, http.MethodDelete, "/api/v1/notes/notes/pub.md", nil, writeHeaders)
	if noSumDel.Code != http.StatusBadRequest {
		t.Fatalf("DELETE without checksum = %d, want 400", noSumDel.Code)
	}

	// PUT with body expected_checksum (no If-Match header) succeeds.
	getRR := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/notes/pub.md", nil, writeHeaders)
	var noteResp NoteResponse
	if err := json.Unmarshal(getRR.Body.Bytes(), &noteResp); err != nil {
		t.Fatalf("decode note: %v", err)
	}
	bodySumPut := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/notes/pub.md", map[string]string{
		"content":           "---\ntitle: Pub\n---\nv2\n",
		"expected_checksum": noteResp.Checksum,
	}, writeHeaders)
	if bodySumPut.Code != http.StatusOK {
		t.Fatalf("PUT with body expected_checksum = %d, want 200 (%s)", bodySumPut.Code, bodySumPut.Body.String())
	}

	// Non-.md paths must be rejected with 400 Bad Request on POST and PUT.
	for _, badPath := range []string{"wiki/foo", "notes/script.sh"} {
		badPost := doReq(t, env.handler, http.MethodPost, "/api/v1/notes", map[string]string{
			"path":    badPath,
			"content": "# Bad\n",
		}, writeHeaders)
		if badPost.Code != http.StatusBadRequest {
			t.Fatalf("POST /api/v1/notes (%s) = %d, want 400 (%s)", badPath, badPost.Code, badPost.Body.String())
		}
		badPut := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/"+badPath, map[string]string{
			"content":           "# Bad\n",
			"expected_checksum": "abc",
		}, writeHeaders)
		if badPut.Code != http.StatusBadRequest {
			t.Fatalf("PUT /api/v1/notes/%s = %d, want 400 (%s)", badPath, badPut.Code, badPut.Body.String())
		}
	}
}

func TestGitAutoSyncerSkipsNestedVaultInParentRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}

	parent := t.TempDir()
	runGit(t, parent, "init")
	runGit(t, parent, "config", "user.name", "Parent")
	runGit(t, parent, "config", "user.email", "parent@example.com")
	if err := os.WriteFile(filepath.Join(parent, "root.txt"), []byte("root\n"), 0o644); err != nil {
		t.Fatalf("write root.txt: %v", err)
	}
	runGit(t, parent, "add", "root.txt")
	runGit(t, parent, "commit", "-m", "parent init")

	nestedVault := filepath.Join(parent, "subvault")
	if err := os.MkdirAll(nestedVault, 0o755); err != nil {
		t.Fatalf("mkdir nested vault: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nestedVault, "note.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write nested note: %v", err)
	}

	var warnings []string
	syncer := NewGitAutoSyncer()
	if err := syncer.SyncOnce(context.Background(), nestedVault, nil, func(w string) {
		warnings = append(warnings, w)
	}); err != nil {
		t.Fatalf("SyncOnce nested vault returned err = %v", err)
	}
	if len(warnings) == 0 {
		t.Fatalf("expected warning when vault is nested inside parent git repo")
	}

	// Ensure parent repo was not committed to.
	cmd := exec.Command("git", "-C", parent, "rev-list", "--count", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("rev-list: %v", err)
	}
	if strings.TrimSpace(string(out)) != "1" {
		t.Fatalf("parent repo commit count = %s, want 1", strings.TrimSpace(string(out)))
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestTasksRESTCRUDConflictAndSSE(t *testing.T) {
	existingRaw := strings.Join([]string{
		"---",
		"kind: task",
		"title: Existing BGP Task",
		"status: inbox",
		"owner: net # keep comment",
		"tags: [net, bgp]",
		"---",
		"",
		"- [ ] verify peer",
		"",
	}, "\n")

	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"tasks/existing.md": existingRaw,
	})

	ts := httptest.NewServer(env.handler)
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatalf("new SSE req: %v", err)
	}
	sseReq.Header.Set("Authorization", "Bearer write-tok")
	sseResp, err := ts.Client().Do(sseReq)
	if err != nil {
		t.Fatalf("connect /api/v1/events: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("/api/v1/events status = %d, want 200", sseResp.StatusCode)
	}

	eventsCh := make(chan Event, 16)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				var ev Event
				if json.Unmarshal([]byte(payload), &ev) == nil {
					eventsCh <- ev
				}
			}
		}
	}()

	readHeaders := map[string]string{"Authorization": "Bearer read-tok"}
	writeHeaders := map[string]string{"Authorization": "Bearer write-tok"}

	// Read scope cannot create or patch tasks.
	forbidPost := doReq(t, env.handler, http.MethodPost, "/api/v1/tasks", map[string]any{
		"title": "Blocked",
	}, readHeaders)
	if forbidPost.Code != http.StatusForbidden {
		t.Fatalf("read POST /api/v1/tasks = %d, want 403", forbidPost.Code)
	}

	// Create overdue task via POST /api/v1/tasks.
	createRR := doReq(t, env.handler, http.MethodPost, "/api/v1/tasks", map[string]any{
		"title":    "Fix BGP Session",
		"priority": "high",
		"due_at":   "2020-01-01",
		"tags":     []string{"net"},
		"body":     "- [ ] check ASN",
	}, writeHeaders)
	if createRR.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/tasks = %d, want 201 (%s)", createRR.Code, createRR.Body.String())
	}
	var created tasks.Task
	if err := json.Unmarshal(createRR.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created task: %v", err)
	}
	if created.Path != "tasks/fix-bgp-session.md" || created.Status != "inbox" || !created.Overdue || created.Checksum == "" {
		t.Fatalf("unexpected created task: %+v", created)
	}

	select {
	case ev := <-eventsCh:
		if ev.Path != created.Path || ev.Type != "added" {
			t.Fatalf("expected added SSE for %s, got %+v", created.Path, ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for added SSE event")
	}

	// GET /api/v1/tasks with read scope returns both tasks.
	listRR := doReq(t, env.handler, http.MethodGet, "/api/v1/tasks", nil, readHeaders)
	if listRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tasks = %d, want 200 (%s)", listRR.Code, listRR.Body.String())
	}
	var listResp struct {
		Tasks []tasks.Task `json:"tasks"`
		Count int          `json:"count"`
	}
	if err := json.Unmarshal(listRR.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode tasks list: %v", err)
	}
	if listResp.Count != 2 || len(listResp.Tasks) != 2 {
		t.Fatalf("tasks list count = %d len=%d, want 2", listResp.Count, len(listResp.Tasks))
	}

	// Fetch existing task checksum via GET note.
	getNoteRR := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/tasks/existing.md", nil, writeHeaders)
	if getNoteRR.Code != http.StatusOK {
		t.Fatalf("GET existing task note = %d", getNoteRR.Code)
	}
	etag1 := getNoteRR.Header().Get("ETag")

	// PATCH status with valid If-Match succeeds and preserves unknown keys/comments/tags/body.
	patchRR := doReq(t, env.handler, http.MethodPatch, "/api/v1/tasks/tasks/existing.md", map[string]any{
		"status": "active",
	}, map[string]string{
		"Authorization": "Bearer write-tok",
		"If-Match":      etag1,
	})
	if patchRR.Code != http.StatusOK {
		t.Fatalf("PATCH /api/v1/tasks/tasks/existing.md = %d, want 200 (%s)", patchRR.Code, patchRR.Body.String())
	}
	var patched tasks.Task
	if err := json.Unmarshal(patchRR.Body.Bytes(), &patched); err != nil {
		t.Fatalf("decode patched task: %v", err)
	}
	if patched.Status != "active" || patched.Checksum == "" {
		t.Fatalf("unexpected patched task: %+v", patched)
	}

	diskBytes, err := os.ReadFile(filepath.Join(env.root, "tasks", "existing.md"))
	if err != nil {
		t.Fatalf("read existing.md: %v", err)
	}
	wantRaw := strings.Replace(existingRaw, "status: inbox", "status: active", 1)
	if string(diskBytes) != wantRaw {
		t.Fatalf("patched task mutated untouched content:\ngot:\n%s\nwant:\n%s", string(diskBytes), wantRaw)
	}

	select {
	case ev := <-eventsCh:
		if ev.Path != "tasks/existing.md" || ev.Type != "updated" {
			t.Fatalf("expected updated SSE for tasks/existing.md, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for updated SSE event")
	}

	// Stale checksum returns 409 Conflict.
	staleRR := doReq(t, env.handler, http.MethodPatch, "/api/v1/tasks/tasks/existing.md", map[string]any{
		"status":            "done",
		"expected_checksum": strings.Trim(etag1, `"`),
	}, writeHeaders)
	if staleRR.Code != http.StatusConflict {
		t.Fatalf("stale PATCH = %d, want 409 (%s)", staleRR.Code, staleRR.Body.String())
	}
}

func TestInboxRESTClipUploadAndAssetHeaders(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}

	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"wiki/base.md": "---\nid: base\nkind: host\ntitle: Base Host\nstatus: active\n---\nInitial\n",
	})

	// Non-git vault returns clean non-500 error for checkpoints.
	nonGitCP := doReq(t, env.handler, http.MethodGet, "/api/v1/checkpoints", nil, map[string]string{
		"Authorization": "Bearer read-tok",
	})
	if nonGitCP.Code != http.StatusBadRequest {
		t.Fatalf("non-git GET /api/v1/checkpoints = %d, want 400", nonGitCP.Code)
	}

	// Initialize git repository in vault root for checkpoint checks.
	runGit(t, env.root, "init")
	runGit(t, env.root, "config", "user.name", "Tester")
	runGit(t, env.root, "config", "user.email", "tester@example.com")
	runGit(t, env.root, "add", ".")
	runGit(t, env.root, "commit", "-m", "initial commit")

	headCmd := exec.Command("git", "-C", env.root, "rev-parse", "HEAD")
	headBeforeBytes, err := headCmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	headBefore := strings.TrimSpace(string(headBeforeBytes))

	readHeaders := map[string]string{"Authorization": "Bearer read-tok"}
	writeHeaders := map[string]string{"Authorization": "Bearer write-tok"}

	// POST /api/v1/inbox JSON note mode.
	noteRR := doReq(t, env.handler, http.MethodPost, "/api/v1/inbox", map[string]any{
		"mode":    "note",
		"title":   "BGP Draft",
		"content": "Capture raw thought",
		"tags":    []string{"net"},
	}, writeHeaders)
	if noteRR.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/inbox note = %d, want 201 (%s)", noteRR.Code, noteRR.Body.String())
	}
	var noteItem inbox.Item
	if err := json.Unmarshal(noteRR.Body.Bytes(), &noteItem); err != nil {
		t.Fatalf("decode note item: %v", err)
	}
	if !strings.HasPrefix(noteItem.Path, "raw/") || noteItem.Trust != "untrusted" {
		t.Fatalf("unexpected inbox note item: %+v", noteItem)
	}

	// POST /api/v1/inbox JSON clip mode rejects SSRF URLs cleanly without 500.
	ssrfRR := doReq(t, env.handler, http.MethodPost, "/api/v1/inbox", map[string]any{
		"mode": "clip",
		"url":  "http://127.0.0.1:8080/secret",
	}, writeHeaders)
	if ssrfRR.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/v1/inbox SSRF clip = %d, want 400 (%s)", ssrfRR.Code, ssrfRR.Body.String())
	}

	// Multipart upload helper.
	uploadFile := func(filename string, payload []byte, notes string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		if _, err := fw.Write(payload); err != nil {
			t.Fatalf("write form file: %v", err)
		}
		if notes != "" {
			_ = mw.WriteField("notes", notes)
		}
		_ = mw.WriteField("tags", "diagram")
		if err := mw.Close(); err != nil {
			t.Fatalf("close multipart: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox", &buf)
		req.Header.Set("Authorization", "Bearer write-tok")
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr
	}

	svgPayload := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><circle r="5"/></svg>`)
	svgRR := uploadFile("diagram.svg", svgPayload, "Network diagram")
	if svgRR.Code != http.StatusCreated {
		t.Fatalf("multipart .svg upload = %d, want 201 (%s)", svgRR.Code, svgRR.Body.String())
	}
	var svgItem inbox.Item
	if err := json.Unmarshal(svgRR.Body.Bytes(), &svgItem); err != nil {
		t.Fatalf("decode svg item: %v", err)
	}
	if svgItem.AssetPath != "raw/assets/diagram.svg" {
		t.Fatalf("svg asset_path = %q, want raw/assets/diagram.svg", svgItem.AssetPath)
	}

	pngPayload := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	pngRR := uploadFile("shot.png", pngPayload, "Screenshot")
	if pngRR.Code != http.StatusCreated {
		t.Fatalf("multipart .png upload = %d, want 201 (%s)", pngRR.Code, pngRR.Body.String())
	}

	// Reject .exe upload with 400.
	exeRR := uploadFile("payload.exe", []byte("MZ"), "")
	if exeRR.Code != http.StatusBadRequest {
		t.Fatalf("multipart .exe upload = %d, want 400 (%s)", exeRR.Code, exeRR.Body.String())
	}

	// GET /api/v1/raw-assets/diagram.svg emits nosniff + sandbox CSP.
	assetRR := doReq(t, env.handler, http.MethodGet, "/api/v1/raw-assets/diagram.svg", nil, readHeaders)
	if assetRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/raw-assets/diagram.svg = %d, want 200 (%s)", assetRR.Code, assetRR.Body.String())
	}
	if got := assetRR.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := assetRR.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("Content-Security-Policy = %q, want default-src 'none'; sandbox", got)
	}
	if !bytes.Equal(assetRR.Body.Bytes(), svgPayload) {
		t.Fatalf("asset body mismatch")
	}

	// Private raw/ companion asset must be blocked for read scope and allowed for readwrite.
	privAssetRR := uploadFile("secret-diagram.svg", svgPayload, "Secret diagram")
	if privAssetRR.Code != http.StatusCreated {
		t.Fatalf("upload secret-diagram.svg = %d", privAssetRR.Code)
	}
	var privAssetItem inbox.Item
	if err := json.Unmarshal(privAssetRR.Body.Bytes(), &privAssetItem); err != nil {
		t.Fatalf("decode privAssetItem: %v", err)
	}
	privNoteGet := doReq(t, env.handler, http.MethodGet, "/api/v1/notes/"+privAssetItem.Path, nil, writeHeaders)
	if privNoteGet.Code != http.StatusOK {
		t.Fatalf("GET companion note = %d", privNoteGet.Code)
	}
	var privNoteResp struct {
		Checksum   string `json:"checksum"`
		RawContent string `json:"raw_content"`
	}
	if err := json.Unmarshal(privNoteGet.Body.Bytes(), &privNoteResp); err != nil {
		t.Fatalf("decode companion note: %v", err)
	}
	privUpdated := strings.Replace(privNoteResp.RawContent, "status: inbox", "status: inbox\nvisibility: private", 1)
	privPut := doReq(t, env.handler, http.MethodPut, "/api/v1/notes/"+privAssetItem.Path, map[string]any{
		"content":           privUpdated,
		"expected_checksum": privNoteResp.Checksum,
	}, writeHeaders)
	if privPut.Code != http.StatusOK {
		t.Fatalf("mark companion note private = %d (%s)", privPut.Code, privPut.Body.String())
	}

	readPrivAsset := doReq(t, env.handler, http.MethodGet, "/api/v1/raw-assets/secret-diagram.svg", nil, readHeaders)
	if readPrivAsset.Code != http.StatusForbidden {
		t.Fatalf("read GET private raw asset = %d, want 403 (%s)", readPrivAsset.Code, readPrivAsset.Body.String())
	}
	writePrivAsset := doReq(t, env.handler, http.MethodGet, "/api/v1/raw-assets/secret-diagram.svg", nil, writeHeaders)
	if writePrivAsset.Code != http.StatusOK {
		t.Fatalf("write GET private raw asset = %d, want 200 (%s)", writePrivAsset.Code, writePrivAsset.Body.String())
	}

	// GET /api/v1/inbox returns captured items.
	inboxListRR := doReq(t, env.handler, http.MethodGet, "/api/v1/inbox", nil, readHeaders)
	if inboxListRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/inbox = %d, want 200", inboxListRR.Code)
	}
	var inboxResp struct {
		Items []inbox.Item `json:"items"`
		Count int          `json:"count"`
	}
	if err := json.Unmarshal(inboxListRR.Body.Bytes(), &inboxResp); err != nil {
		t.Fatalf("decode inbox list: %v", err)
	}
	if inboxResp.Count != 3 || len(inboxResp.Items) != 3 {
		t.Fatalf("inbox count = %d len=%d, want 3", inboxResp.Count, len(inboxResp.Items))
	}

	// Checkpoint create -> mutate -> list -> restore leaves HEAD untouched.
	cpCreateRR := doReq(t, env.handler, http.MethodPost, "/api/v1/checkpoints", map[string]string{
		"label": "before-edit",
	}, writeHeaders)
	if cpCreateRR.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/checkpoints = %d, want 201 (%s)", cpCreateRR.Code, cpCreateRR.Body.String())
	}
	var cp inbox.CheckpointInfo
	if err := json.Unmarshal(cpCreateRR.Body.Bytes(), &cp); err != nil {
		t.Fatalf("decode checkpoint: %v", err)
	}
	if cp.ID == "" || !strings.HasPrefix(cp.BeforeRef, "refs/kernmd/checkpoints/") {
		t.Fatalf("unexpected checkpoint: %+v", cp)
	}

	mutRR := doReq(t, env.handler, http.MethodPost, "/api/v1/notes", map[string]string{
		"path":    "wiki/temp.md",
		"content": "---\nid: temp\nkind: host\ntitle: Temp\nstatus: active\n---\nTemp\n",
	}, writeHeaders)
	if mutRR.Code != http.StatusCreated {
		t.Fatalf("POST temp note = %d", mutRR.Code)
	}

	cpListRR := doReq(t, env.handler, http.MethodGet, "/api/v1/checkpoints", nil, readHeaders)
	if cpListRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/checkpoints = %d", cpListRR.Code)
	}
	var cpListResp struct {
		Checkpoints []inbox.CheckpointInfo `json:"checkpoints"`
		Count       int                    `json:"count"`
	}
	if err := json.Unmarshal(cpListRR.Body.Bytes(), &cpListResp); err != nil {
		t.Fatalf("decode checkpoints list: %v", err)
	}
	if cpListResp.Count != 1 || cpListResp.Checkpoints[0].ID != cp.ID {
		t.Fatalf("unexpected checkpoints list: %+v", cpListResp)
	}

	cpRestoreRR := doReq(t, env.handler, http.MethodPost, "/api/v1/checkpoints/"+cp.ID+"/restore", nil, writeHeaders)
	if cpRestoreRR.Code != http.StatusOK {
		t.Fatalf("POST restore checkpoint = %d (%s)", cpRestoreRR.Code, cpRestoreRR.Body.String())
	}
	if _, statErr := os.Stat(filepath.Join(env.root, "wiki", "temp.md")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected wiki/temp.md removed by checkpoint restore, stat=%v", statErr)
	}

	headAfterBytes, err := exec.Command("git", "-C", env.root, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD after: %v", err)
	}
	if strings.TrimSpace(string(headAfterBytes)) != headBefore {
		t.Fatalf("HEAD changed after checkpoint create/restore: got %s, want %s", strings.TrimSpace(string(headAfterBytes)), headBefore)
	}
}

func TestPhase2APIAndMCPPrivacyIsolation(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:     false,
		ReadToken:     "read-tok",
		WriteToken:    "write-tok",
		SensitiveDirs: []string{"private", "kasa"},
	}, map[string]string{
		"tasks/public-task.md":      "---\nkind: task\ntitle: Public Task\nstatus: inbox\n---\nVisible\n",
		"tasks/secret-fm-task.md":   "---\nkind: task\ntitle: Secret FM Task\nstatus: inbox\nvisibility: private\n---\nHidden\n",
		"kasa/secret-dir-task.md":   "---\nkind: task\ntitle: Secret Dir Task\nstatus: active\n---\nHidden dir\n",
		"raw/2026-12-09-public.md":  "---\ntitle: Public Raw\ntrust: untrusted\nstatus: inbox\n---\nVisible raw\n",
		"raw/2026-12-09-private.md": "---\ntitle: Private Raw\ntrust: untrusted\nstatus: inbox\nvisibility: private\n---\nSecret raw\n",
	})

	readHeaders := map[string]string{"Authorization": "Bearer read-tok"}
	writeHeaders := map[string]string{"Authorization": "Bearer write-tok"}

	// Read scope REST /api/v1/tasks excludes private tasks and rejects audience=private.
	readTasksRR := doReq(t, env.handler, http.MethodGet, "/api/v1/tasks", nil, readHeaders)
	if readTasksRR.Code != http.StatusOK {
		t.Fatalf("read GET /api/v1/tasks = %d", readTasksRR.Code)
	}
	var tasksResp struct {
		Tasks []tasks.Task `json:"tasks"`
		Count int          `json:"count"`
	}
	if err := json.Unmarshal(readTasksRR.Body.Bytes(), &tasksResp); err != nil {
		t.Fatalf("decode tasks: %v", err)
	}
	if tasksResp.Count != 1 || tasksResp.Tasks[0].Path != "tasks/public-task.md" {
		t.Fatalf("read GET /api/v1/tasks leaked private tasks: %+v", tasksResp)
	}
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/tasks?audience=private", nil, readHeaders); rr.Code != http.StatusForbidden {
		t.Fatalf("read GET /api/v1/tasks?audience=private = %d, want 403", rr.Code)
	}

	// Readwrite scope REST /api/v1/tasks?audience=private returns all 3 tasks.
	privTasksRR := doReq(t, env.handler, http.MethodGet, "/api/v1/tasks?audience=private", nil, writeHeaders)
	if privTasksRR.Code != http.StatusOK {
		t.Fatalf("write GET /api/v1/tasks?audience=private = %d", privTasksRR.Code)
	}
	if err := json.Unmarshal(privTasksRR.Body.Bytes(), &tasksResp); err != nil {
		t.Fatalf("decode private tasks: %v", err)
	}
	if tasksResp.Count != 3 {
		t.Fatalf("write private tasks count = %d, want 3", tasksResp.Count)
	}

	// Read scope REST /api/v1/inbox excludes private raw notes and rejects audience=private.
	readInboxRR := doReq(t, env.handler, http.MethodGet, "/api/v1/inbox", nil, readHeaders)
	if readInboxRR.Code != http.StatusOK {
		t.Fatalf("read GET /api/v1/inbox = %d", readInboxRR.Code)
	}
	var inboxResp struct {
		Items []inbox.Item `json:"items"`
		Count int          `json:"count"`
	}
	if err := json.Unmarshal(readInboxRR.Body.Bytes(), &inboxResp); err != nil {
		t.Fatalf("decode inbox: %v", err)
	}
	if inboxResp.Count != 1 || inboxResp.Items[0].Path != "raw/2026-12-09-public.md" {
		t.Fatalf("read GET /api/v1/inbox leaked private items: %+v", inboxResp)
	}
	if rr := doReq(t, env.handler, http.MethodGet, "/api/v1/inbox?audience=private", nil, readHeaders); rr.Code != http.StatusForbidden {
		t.Fatalf("read GET /api/v1/inbox?audience=private = %d, want 403", rr.Code)
	}

	// SSE stream for read scope must not receive private task/inbox mutations.
	ts := httptest.NewServer(env.handler)
	t.Cleanup(ts.Close)

	sseCtx, sseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer sseCancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatalf("new sse req: %v", err)
	}
	sseReq.Header.Set("Authorization", "Bearer read-tok")
	sseResp, err := ts.Client().Do(sseReq)
	if err != nil {
		t.Fatalf("connect sse: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()

	readSSE := make(chan Event, 16)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data:") {
				var ev Event
				if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev) == nil {
					readSSE <- ev
				}
			}
		}
	}()

	_ = doReq(t, env.handler, http.MethodPost, "/api/v1/tasks", map[string]any{
		"title":      "Private SSE Task",
		"visibility": "private",
	}, writeHeaders)
	_ = doReq(t, env.handler, http.MethodPost, "/api/v1/inbox", map[string]any{
		"mode":       "note",
		"title":      "Private SSE Raw",
		"content":    "secret",
		"visibility": "private",
	}, writeHeaders)
	_ = doReq(t, env.handler, http.MethodPost, "/api/v1/tasks", map[string]any{
		"title": "Public SSE Marker",
	}, writeHeaders)

	sawMarker := false
	for !sawMarker {
		select {
		case ev := <-readSSE:
			if strings.Contains(ev.Path, "private-sse") {
				t.Fatalf("read SSE leaked private task/inbox event: %+v", ev)
			}
			if ev.Path == "tasks/public-sse-marker.md" {
				sawMarker = true
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for public SSE marker")
		}
	}

	// HTTP /mcp with read token exposes km_task_list (forced internal) and rejects write tools.
	httpClient := &http.Client{
		Transport: authRoundTripper{base: ts.Client().Transport, token: "read-tok"},
	}
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "read-mcp", Version: "0.0.1"}, nil)
	cs, err := mcpClient.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   ts.URL + "/mcp",
		HTTPClient: httpClient,
	}, nil)
	if err != nil {
		t.Fatalf("connect read /mcp: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	listed, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	var toolNames []string
	for _, tl := range listed.Tools {
		toolNames = append(toolNames, tl.Name)
	}
	if !slices.Contains(toolNames, "km_task_list") {
		t.Fatalf("ScopeRead missing km_task_list: %v", toolNames)
	}
	for _, forbidden := range []string{"km_task_upsert", "km_inbox_add", "km_checkpoint"} {
		if slices.Contains(toolNames, forbidden) {
			t.Fatalf("ScopeRead unexpectedly registered %q", forbidden)
		}
		res, callErr := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: forbidden, Arguments: map[string]any{}})
		if callErr == nil && (res == nil || !res.IsError) {
			t.Fatalf("expected ScopeRead call to %s to fail", forbidden)
		}
	}

	taskListRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "km_task_list",
		Arguments: map[string]any{},
	})
	if err != nil || taskListRes.IsError {
		t.Fatalf("km_task_list failed: err=%v res=%+v", err, taskListRes)
	}
	tc, ok := taskListRes.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", taskListRes.Content[0])
	}
	if strings.Contains(tc.Text, "secret-fm-task") || strings.Contains(tc.Text, "secret-dir-task") || strings.Contains(tc.Text, "private-sse-task") {
		t.Fatalf("ScopeRead km_task_list leaked private tasks: %s", tc.Text)
	}
}

func TestGraphExportEndpointAndTriageRedaction(t *testing.T) {
	env := setupAPITestEnv(t, config.Config{
		LocalMode:  false,
		ReadToken:  "read-tok",
		WriteToken: "write-tok",
	}, map[string]string{
		"wiki/a.md":          "---\nid: a\ntitle: Node A\nkind: host\nstatus: active\nconfidence: low\ntags: [net]\n---\nLinks to [[b]] and [[secret]].\n",
		"wiki/b.md":          "---\nid: b\ntitle: Node B\nkind: host\nstatus: active\n---\nTarget B.\n",
		"raw/public-clip.md": "---\ntitle: Public Clip\ntrust: untrusted\n---\nUntriaged clip.\n",
		"raw/secret-clip.md": "---\ntitle: Secret Clip\ntrust: untrusted\nvisibility: private\n---\nPrivate clip.\n",
		"private/secret.md":  "---\nid: secret\ntitle: Secret Node\nkind: host\nconfidence: low\nvisibility: private\n---\nSecret body.\n",
	})

	readHeaders := map[string]string{"Authorization": "Bearer read-tok"}
	writeHeaders := map[string]string{"Authorization": "Bearer write-tok"}

	gmlRR := doReq(t, env.handler, http.MethodGet, "/api/v1/graph/export?format=graphml&folder=wiki", nil, readHeaders)
	if gmlRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/graph/export graphml = %d (%s)", gmlRR.Code, gmlRR.Body.String())
	}
	if ct := gmlRR.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/graphml+xml") {
		t.Fatalf("graphml Content-Type = %q", ct)
	}
	if cd := gmlRR.Header().Get("Content-Disposition"); !strings.Contains(cd, "kernmd-graph.graphml") {
		t.Fatalf("graphml Content-Disposition = %q", cd)
	}
	gmlBody := gmlRR.Body.String()
	if !strings.Contains(gmlBody, `id="wiki/a.md"`) || !strings.Contains(gmlBody, `target="wiki/b.md"`) {
		t.Fatalf("unexpected GraphML body:\n%s", gmlBody)
	}
	if strings.Contains(gmlBody, "private/secret.md") {
		t.Fatalf("GraphML leaked private node:\n%s", gmlBody)
	}

	csvRR := doReq(t, env.handler, http.MethodGet, "/api/v1/graph/export?format=csv&include_orphans=true", nil, readHeaders)
	if csvRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/graph/export csv = %d (%s)", csvRR.Code, csvRR.Body.String())
	}
	if ct := csvRR.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("csv Content-Type = %q", ct)
	}
	if cd := csvRR.Header().Get("Content-Disposition"); !strings.Contains(cd, "kernmd-graph.csv") {
		t.Fatalf("csv Content-Disposition = %q", cd)
	}
	csvBody := csvRR.Body.String()
	if !strings.Contains(csvBody, "record_type,source,target,relation") || !strings.Contains(csvBody, "node,wiki/a.md") {
		t.Fatalf("unexpected CSV body:\n%s", csvBody)
	}
	if strings.Contains(csvBody, "private/secret.md") || strings.Contains(csvBody, "raw/secret-clip.md") {
		t.Fatalf("CSV leaked private node:\n%s", csvBody)
	}

	forbidPriv := doReq(t, env.handler, http.MethodGet, "/api/v1/graph/export?format=csv&audience=private", nil, readHeaders)
	if forbidPriv.Code != http.StatusForbidden {
		t.Fatalf("read scope audience=private graph export = %d, want 403", forbidPriv.Code)
	}
	badFormat := doReq(t, env.handler, http.MethodGet, "/api/v1/graph/export?format=dot", nil, readHeaders)
	if badFormat.Code != http.StatusBadRequest {
		t.Fatalf("invalid format = %d, want 400", badFormat.Code)
	}

	// Read-scope triage must redact private untriaged_raw and low_confidence entries.
	triageReadRR := doReq(t, env.handler, http.MethodGet, "/api/v1/triage", nil, readHeaders)
	if triageReadRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/triage (read) = %d", triageReadRR.Code)
	}
	triageReadBody := triageReadRR.Body.String()
	if strings.Contains(triageReadBody, "raw/secret-clip.md") || strings.Contains(triageReadBody, "private/secret.md") {
		t.Fatalf("read-scope triage leaked private paths: %s", triageReadBody)
	}
	if !strings.Contains(triageReadBody, "raw/public-clip.md") || !strings.Contains(triageReadBody, "wiki/a.md") {
		t.Fatalf("read-scope triage missing public items: %s", triageReadBody)
	}

	triageWriteRR := doReq(t, env.handler, http.MethodGet, "/api/v1/triage", nil, writeHeaders)
	if triageWriteRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/triage (write) = %d", triageWriteRR.Code)
	}
	triageWriteBody := triageWriteRR.Body.String()
	if !strings.Contains(triageWriteBody, "raw/secret-clip.md") || !strings.Contains(triageWriteBody, "private/secret.md") {
		t.Fatalf("write-scope triage missing private items: %s", triageWriteBody)
	}

	// Optional ?check_freshness=true flags undated volatile count statements.
	freshSeed := doReq(t, env.handler, http.MethodPost, "/api/v1/notes", map[string]string{
		"path":    "wiki/fresh.md",
		"content": "---\nid: fresh\nkind: host\ntitle: Fresh\nstatus: active\n---\nCurrently 5 open alerts.\n",
	}, writeHeaders)
	if freshSeed.Code != http.StatusCreated {
		t.Fatalf("seed fresh.md = %d", freshSeed.Code)
	}
	triageFreshRR := doReq(t, env.handler, http.MethodGet, "/api/v1/triage?check_freshness=true", nil, readHeaders)
	if triageFreshRR.Code != http.StatusOK || !strings.Contains(triageFreshRR.Body.String(), `"category":"freshness"`) {
		t.Fatalf("GET /api/v1/triage?check_freshness=true = %d: %s", triageFreshRR.Code, triageFreshRR.Body.String())
	}
	badFreshRR := doReq(t, env.handler, http.MethodGet, "/api/v1/triage?check_freshness=maybe", nil, readHeaders)
	if badFreshRR.Code != http.StatusBadRequest {
		t.Fatalf("invalid check_freshness = %d, want 400", badFreshRR.Code)
	}
}
