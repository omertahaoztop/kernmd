package api

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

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

const (
	sseClientBuffer  = 64
	sseKeepaliveTick = 30 * time.Second
)

type Event struct {
	Type string `json:"type"`
	Path string `json:"path"`
	TS   int64  `json:"ts"`
}

type hubMessage struct {
	event   Event
	private bool
}

type Hub struct {
	mu      sync.RWMutex
	clients map[chan hubMessage]struct{}
}

func NewHub() *Hub {
	return &Hub{
		clients: make(map[chan hubMessage]struct{}),
	}
}

func (h *Hub) subscribe() (<-chan hubMessage, func()) {
	ch := make(chan hubMessage, sseClientBuffer)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.clients, ch)
			close(ch)
			h.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

func (h *Hub) Broadcast(ev Event) {
	h.BroadcastPrivate(ev, false)
}

func (h *Hub) BroadcastPrivate(ev Event, private bool) {
	if h == nil {
		return
	}
	if ev.TS == 0 {
		ev.TS = time.Now().UnixMilli()
	}
	msg := hubMessage{event: ev, private: private}

	h.mu.RLock()
	for ch := range h.clients {
		select {
		case ch <- msg:
		default:
		}
	}
	h.mu.RUnlock()
}

type Deps struct {
	Config        config.Config
	Store         *vault.Store
	DB            *index.DB
	Syncer        *index.Syncer
	Searcher      *search.HybridSearcher
	Graph         *graph.Service
	Vec           *search.VectorIndex
	Tasks         *tasks.Service
	Inbox         *inbox.Service
	MCP           *mcpserver.Service
	Hub           *Hub
	DoctorOptions doctor.Options
	WebHandler    http.Handler
}

type server struct {
	cfg          config.Config
	store        *vault.Store
	db           *index.DB
	syncer       *index.Syncer
	searcher     *search.HybridSearcher
	graph        *graph.Service
	vec          *search.VectorIndex
	tasks        *tasks.Service
	inbox        *inbox.Service
	mcpSvc       *mcpserver.Service
	hub          *Hub
	doctorOpts   doctor.Options
	sessions     *sessionStore
	localCSRF    string
	privateMu    sync.Mutex
	privatePaths map[string]bool
}

func NewServer(deps Deps) http.Handler {
	if deps.Graph == nil && deps.DB != nil {
		deps.Graph = graph.NewService(deps.DB)
	}
	if deps.Syncer == nil && deps.Store != nil && deps.DB != nil {
		deps.Syncer = index.NewSyncer(deps.Store, deps.DB)
	}
	if deps.Searcher == nil && deps.DB != nil {
		deps.Searcher = search.NewHybridSearcher(deps.DB, deps.Store, deps.Vec)
	}
	if deps.Tasks == nil && deps.Store != nil && deps.DB != nil {
		deps.Tasks = tasks.NewService(deps.Store, deps.DB, deps.Syncer)
	}
	if deps.Inbox == nil && deps.Store != nil && deps.DB != nil {
		deps.Inbox = inbox.NewService(deps.Store, deps.DB, deps.Syncer)
	}
	if deps.Hub == nil {
		deps.Hub = NewHub()
	}
	if deps.MCP == nil && deps.Store != nil && deps.DB != nil {
		deps.MCP = mcpserver.New(mcpserver.Deps{
			Store:         deps.Store,
			DB:            deps.DB,
			Syncer:        deps.Syncer,
			Searcher:      deps.Searcher,
			Graph:         deps.Graph,
			Vec:           deps.Vec,
			Tasks:         deps.Tasks,
			Inbox:         deps.Inbox,
			DoctorOptions: deps.DoctorOptions,
		})
	}

	docOpts := deps.DoctorOptions
	if docOpts.StaleDays <= 0 && deps.Config.StaleDays > 0 {
		docOpts.StaleDays = deps.Config.StaleDays
	}
	if !docOpts.CheckWikiSchema && deps.Config.WikiSchema {
		docOpts.CheckWikiSchema = true
	}

	localCSRF, err := randomHexToken(32)
	if err != nil {
		panic("api: generate csrf token: " + err.Error())
	}

	s := &server{
		cfg:          deps.Config,
		store:        deps.Store,
		db:           deps.DB,
		syncer:       deps.Syncer,
		searcher:     deps.Searcher,
		graph:        deps.Graph,
		vec:          deps.Vec,
		tasks:        deps.Tasks,
		inbox:        deps.Inbox,
		mcpSvc:       deps.MCP,
		hub:          deps.Hub,
		doctorOpts:   docOpts,
		sessions:     newSessionStore(),
		localCSRF:    localCSRF,
		privatePaths: loadInitialPrivatePaths(deps.DB),
	}

	if deps.Syncer != nil {
		deps.Syncer.OnChange(func(relPath, op string) {
			isPriv := false
			if deps.Store != nil {
				isPriv = deps.Store.EffectiveVisibility(relPath, vault.Metadata{}) == "private"
			}
			if op == "deleted" {
				if s.popKnownPrivatePath(relPath) {
					isPriv = true
				}
			} else {
				if !isPriv && deps.Store != nil {
					note, readErr := deps.Store.Read(relPath)
					if readErr != nil {
						// Fail closed so unreadable notes cannot leak paths via SSE.
						isPriv = true
					} else {
						isPriv = deps.Store.EffectiveVisibility(note.Path, note.Meta) == "private"
					}
				}
				s.markPrivatePath(relPath, isPriv)
			}
			deps.Hub.BroadcastPrivate(Event{
				Type: op,
				Path: relPath,
				TS:   time.Now().UnixMilli(),
			}, isPriv)
		})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/v1/auth/session", s.handleSession)

	mux.HandleFunc("GET /api/v1/tree", s.handleTree)
	mux.HandleFunc("GET /api/v1/notes/{path...}", s.handleGetNote)
	mux.HandleFunc("PUT /api/v1/notes/{path...}", s.handlePutNote)
	mux.HandleFunc("POST /api/v1/notes", s.handlePostNote)
	mux.HandleFunc("DELETE /api/v1/notes/{path...}", s.handleDeleteNote)
	mux.HandleFunc("GET /api/v1/notes-history/{path...}", s.handleNoteHistory)

	mux.HandleFunc("GET /api/v1/search", s.handleSearch)
	mux.HandleFunc("GET /api/v1/graph", s.handleGraph)
	mux.HandleFunc("GET /api/v1/graph/export", s.handleGraphExport)
	mux.HandleFunc("GET /api/v1/export/bundle", s.handleExportBundle)
	mux.HandleFunc("GET /api/v1/triage", s.handleTriage)
	mux.HandleFunc("GET /api/v1/tasks", s.handleListTasks)
	mux.HandleFunc("POST /api/v1/tasks", s.handlePostTask)
	mux.HandleFunc("PATCH /api/v1/tasks/{path...}", s.handlePatchTask)
	mux.HandleFunc("GET /api/v1/inbox", s.handleListInbox)
	mux.HandleFunc("POST /api/v1/inbox", s.handlePostInbox)
	mux.HandleFunc("GET /api/v1/raw-assets/{name}", s.handleGetRawAsset)
	mux.HandleFunc("GET /api/v1/checkpoints", s.handleListCheckpoints)
	mux.HandleFunc("POST /api/v1/checkpoints", s.handleCreateCheckpoint)
	mux.HandleFunc("POST /api/v1/checkpoints/{id}/restore", s.handleRestoreCheckpoint)
	mux.HandleFunc("POST /api/v1/sync", s.handleSync)
	mux.HandleFunc("GET /api/v1/events", s.handleEvents)

	// Return JSON 404 for unknown API paths instead of falling through to the SPA handler.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})

	if s.mcpSvc != nil {
		mcpHandler := s.mcpSvc.HTTPHandler(scopeFromContext)
		mux.Handle("/mcp", mcpHandler)
		mux.Handle("/mcp/", mcpHandler)
	}

	webHandler := deps.WebHandler
	if webHandler == nil {
		webHandler = http.NotFoundHandler()
	}
	mux.Handle("/", webHandler)

	return s.authMiddleware(mux)
}

type healthResponse struct {
	Status    string `json:"status"`
	Mode      string `json:"mode"`
	CSRFToken string `json:"csrf_token,omitempty"`
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	mode := "server"
	csrf := ""
	if s.cfg.LocalMode {
		mode = "local"
		csrf = s.localCSRF
	}
	writeJSON(w, http.StatusOK, healthResponse{
		Status:    "ok",
		Mode:      mode,
		CSRFToken: csrf,
	})
}

func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	ac := authFromContext(r)
	ch, unsubscribe := s.hub.subscribe()
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Flush an initial SSE comment so HTTP clients finish reading response headers immediately.
	_, _ = w.Write([]byte(": connected\n\n"))
	flusher.Flush()

	ticker := time.NewTicker(sseKeepaliveTick)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case msg, open := <-ch:
			if !open {
				return
			}
			if msg.private && ac.scope != mcpserver.ScopeReadWrite {
				continue
			}
			payload, err := json.Marshal(msg.event)
			if err != nil {
				continue
			}
			if _, err := w.Write([]byte("data: " + string(payload) + "\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, `{"error":"internal marshal error"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
	_, _ = w.Write([]byte("\n"))
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func loadInitialPrivatePaths(db *index.DB) map[string]bool {
	out := make(map[string]bool)
	if db == nil || db.SQL() == nil {
		return out
	}
	rows, err := db.SQL().Query(`SELECT path FROM notes WHERE visibility = 'private'`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err == nil && p != "" {
			out[p] = true
		}
	}
	return out
}

func (s *server) markPrivatePath(relPath string, isPriv bool) {
	s.privateMu.Lock()
	if s.privatePaths == nil {
		s.privatePaths = make(map[string]bool)
	}
	if isPriv {
		s.privatePaths[relPath] = true
	} else {
		delete(s.privatePaths, relPath)
	}
	s.privateMu.Unlock()
}

func (s *server) popKnownPrivatePath(relPath string) bool {
	s.privateMu.Lock()
	priv := s.privatePaths[relPath]
	delete(s.privatePaths, relPath)
	s.privateMu.Unlock()
	return priv
}
