package mcpserver

import (
	"context"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/omertahaoztop/kernmd/internal/doctor"
	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/inbox"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/tasks"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

type Scope string

const (
	ScopeRead      Scope = "read"
	ScopeReadWrite Scope = "readwrite"
	ScopeIngest    Scope = "ingest"
)

const defaultHTTPSessionTimeout = 30 * time.Minute

type Deps struct {
	Store         *vault.Store
	DB            *index.DB
	Syncer        *index.Syncer
	Searcher      *search.HybridSearcher
	Graph         *graph.Service
	Vec           *search.VectorIndex
	Tasks         *tasks.Service
	Inbox         *inbox.Service
	DoctorOptions doctor.Options
	ServerName    string
	ServerVersion string
}

type Service struct {
	deps            Deps
	readServer      *mcp.Server
	readWriteServer *mcp.Server
}

func New(deps Deps) *Service {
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
	if deps.ServerName == "" {
		deps.ServerName = "kernmd"
	}
	if deps.ServerVersion == "" {
		deps.ServerVersion = "0.2.0"
	}

	s := &Service{deps: deps}
	s.readServer = s.buildServer(ScopeRead)
	s.readWriteServer = s.buildServer(ScopeReadWrite)
	return s
}

func normalizeScope(scope Scope) Scope {
	if scope == ScopeReadWrite {
		return ScopeReadWrite
	}
	return ScopeRead
}

func (s *Service) buildServer(scope Scope) *mcp.Server {
	effective := normalizeScope(scope)
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    s.deps.ServerName,
		Version: s.deps.ServerVersion,
	}, nil)

	s.registerReadTools(srv, effective)
	if effective == ScopeReadWrite {
		s.registerWriteTools(srv)
	}
	return srv
}

func (s *Service) ServerForScope(scope Scope) *mcp.Server {
	if normalizeScope(scope) == ScopeReadWrite {
		return s.readWriteServer
	}
	return s.readServer
}

func (s *Service) HTTPHandler(scopeFromReq func(*http.Request) Scope) http.Handler {
	opts := &mcp.StreamableHTTPOptions{
		SessionTimeout: defaultHTTPSessionTimeout,
	}
	readHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return s.readServer
	}, opts)
	readWriteHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return s.readWriteServer
	}, opts)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scope := ScopeRead
		if scopeFromReq != nil {
			scope = normalizeScope(scopeFromReq(r))
		}
		if scope == ScopeReadWrite {
			readWriteHandler.ServeHTTP(w, r)
			return
		}
		readHandler.ServeHTTP(w, r)
	})
}

func (s *Service) RunStdio(ctx context.Context) error {
	return s.ServerForScope(ScopeReadWrite).Run(ctx, &mcp.StdioTransport{})
}
