package api

import (
	"embed"
	"encoding/json"
	"net/http"

	"github.com/claudechen/rc_chenyang/internal/security"
	"github.com/claudechen/rc_chenyang/internal/store"
)

//go:embed static/admin.html
var staticFS embed.FS

type Server struct {
	store             store.Store
	validator         *security.Validator
	apiKeys           map[string]bool
	adminToken        string
	defaultTimeoutMS  int
	defaultMaxRetries int
}

func NewServer(st store.Store, v *security.Validator, apiKeys map[string]bool, adminToken string, defaultTimeoutMS, defaultMaxRetries int) *Server {
	return &Server{st, v, apiKeys, adminToken, defaultTimeoutMS, defaultMaxRetries}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// admin UI
	mux.HandleFunc("GET /admin", s.serveAdmin)
	mux.HandleFunc("GET /admin/", s.serveAdmin)
	// destinations (admin)
	mux.HandleFunc("POST /destinations", s.requireAdmin(s.createDestination))
	mux.HandleFunc("GET /destinations", s.requireAdmin(s.listDestinations))
	mux.HandleFunc("GET /destinations/{id}", s.requireAdmin(s.getDestination))
	mux.HandleFunc("PUT /destinations/{id}", s.requireAdmin(s.updateDestination))
	mux.HandleFunc("DELETE /destinations/{id}", s.requireAdmin(s.deleteDestination))
	// notifications (caller)
	s.registerNotificationRoutes(mux)
	return mux
}

func (s *Server) serveAdmin(w http.ResponseWriter, r *http.Request) {
	data, _ := staticFS.ReadFile("static/admin.html")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(data)
}

func (s *Server) requireAdmin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Admin-Token") != s.adminToken || s.adminToken == "" {
			writeError(w, http.StatusUnauthorized, "invalid admin token")
			return
		}
		h(w, r)
	}
}

func (s *Server) requireCaller(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.apiKeys[r.Header.Get("X-API-Key")] {
			writeError(w, http.StatusUnauthorized, "invalid api key")
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

