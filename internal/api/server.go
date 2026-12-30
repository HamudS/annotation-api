// Package api serves the HTTP API and the dashboard.
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/HamudS/annotation-api/internal/store"
)

//go:embed openapi.yaml
var openAPI []byte

//go:embed dashboard
var dashboard embed.FS

// Server answers requests. Create it with New.
type Server struct {
	store     *store.Store
	adminHash [32]byte
	log       *slog.Logger
	now       func() time.Time
}

// New returns the handler for the whole service.
func New(st *store.Store, adminKey string, log *slog.Logger, now func() time.Time) http.Handler {
	s := &Server{store: st, adminHash: sha256.Sum256([]byte(adminKey)), log: log, now: now}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/projects", s.admin(s.listProjects))
	mux.HandleFunc("POST /v1/projects", s.admin(s.createProject))
	mux.HandleFunc("DELETE /v1/projects/{project}", s.admin(s.deleteProject))
	mux.HandleFunc("POST /v1/projects/{project}/key", s.admin(s.replaceKey))

	mux.HandleFunc("POST /v1/projects/{project}/labels", s.project(s.addLabels))
	mux.HandleFunc("GET /v1/projects/{project}/items/{item}", s.project(s.getItem))
	mux.HandleFunc("DELETE /v1/projects/{project}/items/{item}/labels/{annotator}", s.project(s.withdrawLabel))
	mux.HandleFunc("GET /v1/projects/{project}/report", s.project(s.getReport))
	mux.HandleFunc("GET /v1/projects/{project}/review", s.project(s.getReview))
	mux.HandleFunc("GET /v1/projects/{project}/drift", s.project(s.getDrift))
	mux.HandleFunc("GET /v1/projects/{project}/history", s.project(s.getHistory))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", s.ready)
	mux.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(openAPI)
	})
	files, err := fs.Sub(dashboard, "dashboard")
	if err != nil {
		panic(err) // the folder is compiled in
	}
	mux.Handle("GET /", http.FileServerFS(files))

	return s.observe(mux)
}

// problem is an error that the client caused and can read about.
type problem struct {
	status  int
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Details []detail `json:"details,omitempty"`
}

// detail points at one bad label in a batch.
type detail struct {
	At      string `json:"at"`
	Message string `json:"message"`
}

func (p *problem) Error() string { return p.Code + ": " + p.Message }

func badRequest(message string) error {
	return &problem{status: http.StatusBadRequest, Code: "bad_request", Message: message}
}

func notFound(message string) error {
	return &problem{status: http.StatusNotFound, Code: "not_found", Message: message}
}

var errUnauthorized = &problem{
	status: http.StatusUnauthorized, Code: "unauthorized",
	Message: "send a valid key for this resource as: Authorization: Bearer <key>",
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var p *problem
	if !errors.As(err, &p) {
		if r.Context().Err() == nil {
			s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		}
		p = &problem{status: http.StatusInternalServerError, Code: "internal", Message: "something went wrong on our side"}
	}
	if p.status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	writeJSON(w, p.status, map[string]*problem{"error": p})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	// The status is already sent, so a failure here means the client has gone.
	_ = json.NewEncoder(w).Encode(body)
}

type handler func(w http.ResponseWriter, r *http.Request) error

func (s *Server) admin(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !matches(bearer(r), s.adminHash[:]) {
			s.fail(w, r, errUnauthorized)
			return
		}
		if err := next(w, r); err != nil {
			s.fail(w, r, err)
		}
	}
}

type projectHandler func(w http.ResponseWriter, r *http.Request, p store.Project) error

// project lets in the project's own key and the admin key. Without the admin
// key, a project that does not exist looks the same as a wrong key.
func (s *Server) project(next projectHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := bearer(r)
		isAdmin := matches(key, s.adminHash[:])
		p, err := s.store.Project(r.Context(), r.PathValue("project"))
		switch {
		case errors.Is(err, store.ErrNotFound) && isAdmin:
			err = notFound("no project with this name")
		case errors.Is(err, store.ErrNotFound):
			err = errUnauthorized
		case err == nil && !isAdmin && !matches(key, p.KeyHash):
			err = errUnauthorized
		}
		if err == nil {
			err = next(w, r, p)
		}
		if err != nil {
			s.fail(w, r, err)
		}
	}
}

func bearer(r *http.Request) string {
	scheme, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return key
}

func matches(key string, hash []byte) bool {
	sum := sha256.Sum256([]byte(key))
	return subtle.ConstantTimeCompare(sum[:], hash) == 1
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		s.log.Warn("database is not answering", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "database unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// observe logs each request, turns a panic into an error and sets the headers
// that keep the dashboard to its own scripts and data.
func (s *Server) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			h.Set("Cache-Control", "no-store")
		}
		defer func() {
			if p := recover(); p != nil {
				s.log.Error("panic", "path", r.URL.Path, "panic", p, "stack", string(debug.Stack()))
				s.fail(rec, r, errors.New("panic"))
			}
			s.log.Info("request", "method", r.Method, "path", r.URL.Path,
				"status", rec.status, "ms", time.Since(started).Milliseconds())
		}()
		next.ServeHTTP(rec, r)
	})
}
