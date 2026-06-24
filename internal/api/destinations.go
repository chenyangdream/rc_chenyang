package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/claudechen/rc_chenyang/internal/model"
	"github.com/claudechen/rc_chenyang/internal/store"
)

type destinationDTO struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	URL        string            `json:"url"`
	Method     string            `json:"method"`
	Headers    map[string]string `json:"headers"`
	Auth       string            `json:"auth"`
	TimeoutMS  int               `json:"timeout_ms"`
	MaxRetries int               `json:"max_retries"`
	Enabled    bool              `json:"enabled"`
}

func toDTO(d *model.Destination) destinationDTO {
	auth := ""
	if d.Auth != "" {
		auth = "***" // mask credential on read
	}
	return destinationDTO{d.ID, d.Name, d.URL, d.Method, d.Headers, auth, d.TimeoutMS, d.MaxRetries, d.Enabled}
}

func (s *Server) createDestination(w http.ResponseWriter, r *http.Request) {
	var in destinationDTO
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if in.ID == "" || in.URL == "" {
		writeError(w, http.StatusBadRequest, "id and url are required")
		return
	}
	if err := s.validator.ValidateURL(in.URL); err != nil {
		writeError(w, http.StatusBadRequest, "url rejected: "+err.Error())
		return
	}
	if in.Method == "" {
		in.Method = "POST"
	}
	if in.TimeoutMS == 0 {
		in.TimeoutMS = s.defaultTimeoutMS
	}
	if in.MaxRetries == 0 {
		in.MaxRetries = s.defaultMaxRetries
	}
	d := &model.Destination{
		ID: in.ID, Name: in.Name, URL: in.URL, Method: in.Method, Headers: in.Headers,
		Auth: in.Auth, TimeoutMS: in.TimeoutMS, MaxRetries: in.MaxRetries, Enabled: in.Enabled,
	}
	if err := s.store.CreateDestination(r.Context(), d); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			writeError(w, http.StatusConflict, "destination already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toDTO(d))
}

func (s *Server) listDestinations(w http.ResponseWriter, r *http.Request) {
	ds, err := s.store.ListDestinations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]destinationDTO, 0, len(ds))
	for _, d := range ds {
		out = append(out, toDTO(d))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getDestination(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetDestination(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toDTO(d))
}

func (s *Server) updateDestination(w http.ResponseWriter, r *http.Request) {
	var in destinationDTO
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if in.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if in.Auth == "***" {
		writeError(w, http.StatusBadRequest, "auth must be the real credential, not the masked value \"***\"")
		return
	}
	if err := s.validator.ValidateURL(in.URL); err != nil {
		writeError(w, http.StatusBadRequest, "url rejected: "+err.Error())
		return
	}
	d := &model.Destination{
		ID: r.PathValue("id"), Name: in.Name, URL: in.URL, Method: in.Method, Headers: in.Headers,
		Auth: in.Auth, TimeoutMS: in.TimeoutMS, MaxRetries: in.MaxRetries, Enabled: in.Enabled,
	}
	if d.Method == "" {
		d.Method = "POST"
	}
	err := s.store.UpdateDestination(r.Context(), d)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toDTO(d))
}

func (s *Server) deleteDestination(w http.ResponseWriter, r *http.Request) {
	err := s.store.DeleteDestination(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
