package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/omertahaoztop/kernmd/internal/mcpserver"
)

const (
	sessionCookieName = "kernmd_session"
	csrfHeaderName    = "X-CSRF-Token"
	sessionTTL        = 24 * time.Hour
	maxAuthBodyBytes  = 64 * 1024
)

type authContextKey struct{}

type authContext struct {
	scope     mcpserver.Scope
	csrfToken string
	viaCookie bool
}

type sessionEntry struct {
	scope     mcpserver.Scope
	csrfToken string
	expiresAt time.Time
}

type sessionStore struct {
	mu       sync.Mutex
	sessions map[string]sessionEntry
}

func newSessionStore() *sessionStore {
	return &sessionStore{
		sessions: make(map[string]sessionEntry),
	}
}

func (st *sessionStore) create(scope mcpserver.Scope) (id, csrf string, err error) {
	id, err = randomHexToken(32)
	if err != nil {
		return "", "", err
	}
	csrf, err = randomHexToken(32)
	if err != nil {
		return "", "", err
	}

	now := time.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	for k, v := range st.sessions {
		if now.After(v.expiresAt) {
			delete(st.sessions, k)
		}
	}
	st.sessions[id] = sessionEntry{
		scope:     scope,
		csrfToken: csrf,
		expiresAt: now.Add(sessionTTL),
	}
	return id, csrf, nil
}

func (st *sessionStore) lookup(id string) (sessionEntry, bool) {
	if id == "" {
		return sessionEntry{}, false
	}
	now := time.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	entry, ok := st.sessions[id]
	if !ok {
		return sessionEntry{}, false
	}
	if now.After(entry.expiresAt) {
		delete(st.sessions, id)
		return sessionEntry{}, false
	}
	return entry, true
}

func (st *sessionStore) delete(id string) {
	if id == "" {
		return
	}
	st.mu.Lock()
	delete(st.sessions, id)
	st.mu.Unlock()
}

func randomHexToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// constantTimeEqual hashes both strings before ConstantTimeCompare so length
// differences do not short-circuit timing.
func constantTimeEqual(provided, expected string) bool {
	if provided == "" || expected == "" {
		return false
	}
	a := sha256.Sum256([]byte(provided))
	b := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func (s *server) authenticateBearer(token string) (mcpserver.Scope, bool) {
	writeMatch := constantTimeEqual(token, s.cfg.WriteToken)
	readMatch := constantTimeEqual(token, s.cfg.ReadToken)
	ingestMatch := constantTimeEqual(token, s.cfg.IngestToken)
	if writeMatch {
		return mcpserver.ScopeReadWrite, true
	}
	if readMatch {
		return mcpserver.ScopeRead, true
	}
	if ingestMatch {
		return mcpserver.ScopeIngest, true
	}
	return "", false
}

func parseBearerHeader(r *http.Request) (string, bool) {
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	if raw == "" {
		return "", false
	}
	const prefix = "Bearer "
	if len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return "", true
	}
	return strings.TrimSpace(raw[len(prefix):]), true
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func isLoopbackHost(hostHeader string) bool {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return false
	}
	hostname := h
	if strings.Contains(h, ":") {
		if splitHost, _, err := net.SplitHostPort(h); err == nil {
			hostname = splitHost
		} else if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
			hostname = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
		} else if net.ParseIP(h) != nil {
			hostname = h
		} else {
			return false
		}
	}
	if strings.EqualFold(hostname, "localhost") {
		return true
	}
	ip := net.ParseIP(hostname)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackOrigin(originHeader string) bool {
	u, err := url.Parse(strings.TrimSpace(originHeader))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

func isSecureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func scopeFromContext(r *http.Request) mcpserver.Scope {
	ac, ok := r.Context().Value(authContextKey{}).(authContext)
	if !ok {
		return mcpserver.ScopeRead
	}
	return ac.scope
}

func authFromContext(r *http.Request) authContext {
	ac, ok := r.Context().Value(authContextKey{}).(authContext)
	if !ok {
		return authContext{scope: mcpserver.ScopeRead}
	}
	return ac
}

func (s *server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cleanPath := path.Clean(r.URL.Path)

		isMCP := cleanPath == "/mcp" || strings.HasPrefix(cleanPath, "/mcp/")

		if s.cfg.LocalMode {
			if !isLoopbackHost(r.Host) {
				writeError(w, http.StatusForbidden, "forbidden host")
				return
			}
			origin := strings.TrimSpace(r.Header.Get("Origin"))
			if origin != "" && !isLoopbackOrigin(origin) {
				writeError(w, http.StatusForbidden, "forbidden origin")
				return
			}
			secFetchSite := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))
			if secFetchSite != "" &&
				!strings.EqualFold(secFetchSite, "same-origin") &&
				!strings.EqualFold(secFetchSite, "none") {
				writeError(w, http.StatusForbidden, "forbidden fetch site")
				return
			}
			if isMutatingMethod(r.Method) {
				if isMCP {
					// Browser requests to /mcp include Origin or Sec-Fetch-Site and must still prove CSRF.
					if (origin != "" || secFetchSite != "") && !constantTimeEqual(r.Header.Get(csrfHeaderName), s.localCSRF) {
						writeError(w, http.StatusForbidden, "invalid csrf token")
						return
					}
				} else {
					if origin == "" && !strings.EqualFold(secFetchSite, "same-origin") {
						writeError(w, http.StatusForbidden, "missing loopback origin")
						return
					}
					if !constantTimeEqual(r.Header.Get(csrfHeaderName), s.localCSRF) {
						writeError(w, http.StatusForbidden, "invalid csrf token")
						return
					}
				}
			}
			ctx := context.WithValue(r.Context(), authContextKey{}, authContext{
				scope:     mcpserver.ScopeReadWrite,
				csrfToken: s.localCSRF,
			})
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		isHealth := cleanPath == "/api/v1/health" && (r.Method == http.MethodGet || r.Method == http.MethodHead)
		isLogin := cleanPath == "/api/v1/auth/login" && r.Method == http.MethodPost
		isAPI := strings.HasPrefix(cleanPath, "/api/")

		if isHealth || isLogin || (!isAPI && !isMCP) {
			next.ServeHTTP(w, r)
			return
		}

		var ac authContext
		if bearer, hasAuth := parseBearerHeader(r); hasAuth {
			scope, ok := s.authenticateBearer(bearer)
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			ac = authContext{scope: scope}
		} else if cookie, err := r.Cookie(sessionCookieName); err == nil {
			entry, ok := s.sessions.lookup(cookie.Value)
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if isMutatingMethod(r.Method) && !constantTimeEqual(r.Header.Get(csrfHeaderName), entry.csrfToken) {
				writeError(w, http.StatusForbidden, "invalid csrf token")
				return
			}
			ac = authContext{
				scope:     entry.scope,
				csrfToken: entry.csrfToken,
				viaCookie: true,
			}
		} else {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}

		if ac.scope == mcpserver.ScopeIngest {
			// Ingest tokens are strictly write-only for POST /api/v1/inbox and cannot read or open sessions.
			if cleanPath != "/api/v1/inbox" || r.Method != http.MethodPost {
				writeError(w, http.StatusForbidden, "ingest scope only allows POST /api/v1/inbox")
				return
			}
		} else if isAPI && isMutatingMethod(r.Method) && cleanPath != "/api/v1/auth/logout" && ac.scope != mcpserver.ScopeReadWrite {
			writeError(w, http.StatusForbidden, "readwrite scope required")
			return
		}

		ctx := context.WithValue(r.Context(), authContextKey{}, ac)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type authSessionResponse struct {
	Authenticated bool   `json:"authenticated"`
	Mode          string `json:"mode"`
	Scope         string `json:"scope,omitempty"`
	CSRFToken     string `json:"csrf_token,omitempty"`
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.LocalMode {
		writeJSON(w, http.StatusOK, authSessionResponse{
			Authenticated: true,
			Mode:          "local",
			Scope:         string(mcpserver.ScopeReadWrite),
			CSRFToken:     s.localCSRF,
		})
		return
	}

	token, _ := parseBearerHeader(r)
	if token == "" && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
		var req struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid json body")
			return
		}
		token = strings.TrimSpace(req.Token)
	}

	scope, ok := s.authenticateBearer(token)
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	if scope == mcpserver.ScopeIngest {
		writeError(w, http.StatusForbidden, "ingest token cannot create browser sessions")
		return
	}

	sessID, csrf, err := s.sessions.create(scope)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sessID,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   isSecureRequest(r),
		MaxAge:   int(sessionTTL.Seconds()),
	})

	writeJSON(w, http.StatusOK, authSessionResponse{
		Authenticated: true,
		Mode:          "server",
		Scope:         string(scope),
		CSRFToken:     csrf,
	})
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.LocalMode {
		if cookie, err := r.Cookie(sessionCookieName); err == nil {
			s.sessions.delete(cookie.Value)
		}
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			Secure:   isSecureRequest(r),
			MaxAge:   -1,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": false,
	})
}

func (s *server) handleSession(w http.ResponseWriter, r *http.Request) {
	ac := authFromContext(r)
	mode := "server"
	if s.cfg.LocalMode {
		mode = "local"
	}
	writeJSON(w, http.StatusOK, authSessionResponse{
		Authenticated: true,
		Mode:          mode,
		Scope:         string(ac.scope),
		CSRFToken:     ac.csrfToken,
	})
}
