package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/claudechen/rc_chenyang/internal/model"
	"github.com/claudechen/rc_chenyang/internal/store"
)

func (s *Server) registerNotificationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /notifications", s.requireCaller(s.submitNotification))
	mux.HandleFunc("GET /notifications/{id}", s.requireCaller(s.getNotification))
}

type submitRequest struct {
	DestinationID  string            `json:"destination_id"`
	Body           json.RawMessage   `json:"body"`
	Headers        map[string]string `json:"headers"`
	IdempotencyKey string            `json:"idempotency_key"`
	Source         string            `json:"source"`
	EventType      string            `json:"event_type"`
}

type submitResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (s *Server) submitNotification(w http.ResponseWriter, r *http.Request) {
	var in submitRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if in.DestinationID == "" {
		writeError(w, http.StatusBadRequest, "destination_id is required")
		return
	}

	// Idempotency: return existing if key already seen.
	if in.IdempotencyKey != "" {
		if existing, err := s.store.GetByIdempotencyKey(r.Context(), in.IdempotencyKey); err == nil {
			writeJSON(w, http.StatusOK, submitResponse{existing.ID, string(existing.Status)})
			return
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	dest, err := s.store.GetDestination(r.Context(), in.DestinationID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusBadRequest, "unknown destination_id")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !dest.Enabled {
		writeError(w, http.StatusBadRequest, "destination is disabled")
		return
	}

	n := &model.Notification{
		ID:              uuid.NewString(),
		IdempotencyKey:  in.IdempotencyKey,
		DestinationID:   dest.ID,
		SnapshotURL:     dest.URL,
		SnapshotMethod:  dest.Method,
		SnapshotHeaders: mergeHeaders(dest, in.Headers),
		Body:            []byte(in.Body),
		MaxRetries:      dest.MaxRetries,
		Source:          in.Source,
		EventType:       in.EventType,
	}
	if err := s.store.Enqueue(r.Context(), n); err != nil {
		if errors.Is(err, store.ErrDuplicate) && in.IdempotencyKey != "" {
			// race: another request inserted same key first; return that one
			if existing, gerr := s.store.GetByIdempotencyKey(r.Context(), in.IdempotencyKey); gerr == nil {
				writeJSON(w, http.StatusOK, submitResponse{existing.ID, string(existing.Status)})
				return
			}
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, submitResponse{n.ID, string(model.StatusPending)})
}

// mergeHeaders builds the outbound header set: destination static headers and
// the injected Authorization credential take precedence over caller-supplied
// dynamic headers.
func mergeHeaders(d *model.Destination, dynamic map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range dynamic {
		out[k] = v
	}
	for k, v := range d.Headers {
		out[k] = v
	}
	if d.Auth != "" {
		out["Authorization"] = d.Auth
	}
	return out
}

type notificationDTO struct {
	ID             string `json:"id"`
	DestinationID  string `json:"destination_id"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	MaxRetries     int    `json:"max_retries"`
	LastError      string `json:"last_error"`
	LastStatusCode int    `json:"last_status_code"`
	Source         string `json:"source"`
	EventType      string `json:"event_type"`
}

func (s *Server) getNotification(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.GetNotification(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, notificationDTO{
		ID: n.ID, DestinationID: n.DestinationID, Status: string(n.Status),
		Attempts: n.Attempts, MaxRetries: n.MaxRetries, LastError: n.LastError,
		LastStatusCode: n.LastStatusCode, Source: n.Source, EventType: n.EventType,
	})
}
