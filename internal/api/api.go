// Package api exposes the HTTP interface. The router uses only the standard
// library (Go 1.22+ method/path patterns) and keeps all request parsing explicit
// so no client-supplied SQL or arbitrary query dimension can reach storage.
package api

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/flusher"
	"github.com/rdatabase/rdatabase/internal/service"
	"github.com/rdatabase/rdatabase/internal/version"
)

// Server wires HTTP handlers to the service and flusher.
type Server struct {
	svc     *service.Service
	flusher *flusher.Flusher
	cfg     config.Config
	log     *slog.Logger
	keys    [][]byte
	started time.Time
	hm      *httpMetrics
	handler http.Handler
}

func New(svc *service.Service, fl *flusher.Flusher, cfg config.Config, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		svc:     svc,
		flusher: fl,
		cfg:     cfg,
		log:     log,
		started: time.Now(),
		hm:      newHTTPMetrics(),
	}
	for _, k := range cfg.Server.APIKeys {
		s.keys = append(s.keys, []byte(k))
	}
	mux := http.NewServeMux()
	s.routes(mux)
	s.handler = s.wrap(mux)
	return s
}

func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", s.handleLiveness)
	mux.HandleFunc("GET /readyz", s.handleReadiness)
	mux.HandleFunc("GET /v1/health", s.handleHealth)
	mux.HandleFunc("GET /v1/stats", s.handleStats)
	mux.HandleFunc("GET /metrics", s.handleMetrics)

	mux.HandleFunc("POST /v1/events", s.handleCreateEvent)
	mux.HandleFunc("POST /v1/events/batch", s.handleCreateBatch)
	mux.HandleFunc("GET /v1/events", s.handleListEvents)
	mux.HandleFunc("GET /v1/events/{id}", s.handleGetEvent)
	mux.HandleFunc("PATCH /v1/events/{id}", s.handleUpdateEvent)
	mux.HandleFunc("DELETE /v1/events/{id}", s.handleDeleteEvent)
	mux.HandleFunc("GET /v1/analytics/count", s.handleCount)

	mux.HandleFunc("POST /v1/admin/flush", s.handleFlush)
	mux.HandleFunc("GET /{$}", s.handleInfo)
	mux.HandleFunc("/", s.handleNotFound)
}

func (s *Server) wrap(mux http.Handler) http.Handler {
	var h http.Handler = mux
	h = s.auth(h)
	h = s.observe(h)
	h = s.cors(h)
	h = s.accessLog(h)
	h = s.requestID(h)
	h = s.securityHeaders(h)
	h = s.recoverer(h)
	return h
}

func (s *Server) isPublic(path string) bool {
	switch path {
	case "/", "/healthz", "/readyz", "/v1/health":
		return true
	}
	return false
}

func (s *Server) authorized(r *http.Request) bool {
	if len(s.keys) == 0 {
		return true
	}
	key := strings.TrimSpace(r.Header.Get("X-API-Key"))
	if key == "" {
		auth := r.Header.Get("Authorization")
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			key = strings.TrimSpace(auth[7:])
		}
	}
	if key == "" {
		return false
	}
	given := []byte(key)
	ok := 0
	for _, want := range s.keys {
		if len(want) == len(given) {
			ok |= subtle.ConstantTimeCompare(want, given)
		}
	}
	return ok == 1
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.isPublic(r.URL.Path) || s.authorized(r) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="rdatabase"`)
		s.fail(w, r, http.StatusUnauthorized, "unauthorized", "missing or invalid API key", "")
	})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]any{
		"name":    "rdatabase",
		"version": version.Version,
		"commit":  version.Commit,
		"time":    time.Now().UTC(),
		"api":     "v1",
	})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	s.fail(w, r, http.StatusNotFound, "not_found", "route not found", "")
}

func (s *Server) handleLiveness(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleReadiness(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	stats, err := s.svc.Stats(ctx)
	if err != nil {
		w.Header().Set("Retry-After", "5")
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status":       "unavailable",
			"redis_ok":     false,
			"warehouse_ok": false,
		})
		return
	}
	status := "ok"
	code := http.StatusOK
	if !stats.WarehouseOK {
		status = "degraded"
	}
	s.writeJSON(w, code, map[string]any{
		"status":       status,
		"redis_ok":     true,
		"warehouse_ok": stats.WarehouseOK,
		"pending":      stats.Buffer.Pending,
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	stats, err := s.svc.Stats(ctx)
	if err != nil {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "unavailable",
			"error":  err.Error(),
			"time":   time.Now().UTC(),
		})
		return
	}
	status := "ok"
	if !stats.WarehouseOK {
		status = "degraded"
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"status":         status,
		"version":        version.Version,
		"commit":         version.Commit,
		"uptime_seconds": int64(time.Since(s.started).Seconds()),
		"redis":          map[string]any{"ok": true, "pending": stats.Buffer.Pending, "hot": stats.Buffer.Hot},
		"warehouse":      map[string]any{"type": s.cfg.Warehouse.Type, "ok": stats.WarehouseOK, "error": stats.WarehouseError},
		"flusher":        s.flusher.Snapshot(),
		"time":           time.Now().UTC(),
	})
}

type statsResponse struct {
	Status        string           `json:"status"`
	Version       string           `json:"version"`
	UptimeSeconds int64            `json:"uptime_seconds"`
	Buffer        any              `json:"buffer"`
	Warehouse     map[string]any   `json:"warehouse"`
	Flusher       flusher.Snapshot `json:"flusher"`
	Time          time.Time        `json:"time"`
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	stats, err := s.svc.Stats(ctx)
	if err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "unavailable", err.Error(), "")
		return
	}
	status := "ok"
	if !stats.WarehouseOK {
		status = "degraded"
	}
	s.writeJSON(w, http.StatusOK, statsResponse{
		Status:        status,
		Version:       version.Version,
		UptimeSeconds: int64(time.Since(s.started).Seconds()),
		Buffer:        stats.Buffer,
		Warehouse: map[string]any{
			"type":  s.cfg.Warehouse.Type,
			"ok":    stats.WarehouseOK,
			"error": stats.WarehouseError,
		},
		Flusher: s.flusher.Snapshot(),
		Time:    time.Now().UTC(),
	})
}

func (s *Server) handleFlush(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := s.flusher.Flush(ctx); err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "flush_failed", err.Error(), "")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"flusher": s.flusher.Snapshot(),
	})
}
