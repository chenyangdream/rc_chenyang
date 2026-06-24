// mockvendors runs three local vendor stubs for development:
//
//	:9001 — ad system (user registration conversion)
//	:9002 — CRM system (subscription paid → contact status)
//	:9003 — inventory system (purchase → stock change)
//
// Each vendor:
//   - Writes received requests to logs/<destination-id>.jsonl
//   - Keeps an in-memory ring buffer of the last 100 requests
//   - Exposes GET /requests returning the buffer as JSON (CORS enabled)
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"
)

const ringSize = 100

type requestRecord struct {
	Time          string          `json:"time"`
	Vendor        string          `json:"vendor"`
	DestinationID string          `json:"destination_id"`
	Method        string          `json:"method"`
	Path          string          `json:"path"`
	Authorization string          `json:"authorization"`
	ContentType   string          `json:"content_type"`
	Body          json.RawMessage `json:"body"`
}

type vendorState struct {
	name string
	mu   sync.Mutex
	ring []requestRecord
	logs map[string]*os.File // destination_id → file
}

func newVendorState(name string) *vendorState {
	return &vendorState{name: name, logs: make(map[string]*os.File)}
}

func (vs *vendorState) record(rec requestRecord) {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	// ring buffer
	if len(vs.ring) >= ringSize {
		vs.ring = vs.ring[1:]
	}
	vs.ring = append(vs.ring, rec)

	// per-destination log file
	destID := rec.DestinationID
	if destID == "" {
		destID = "unknown"
	}
	f, ok := vs.logs[destID]
	if !ok {
		if err := os.MkdirAll("logs", 0o755); err == nil {
			f, _ = os.OpenFile("logs/"+destID+".jsonl", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		}
		vs.logs[destID] = f
	}
	if f != nil {
		line, _ := json.Marshal(rec)
		_, _ = fmt.Fprintln(f, string(line))
	}
}

func (vs *vendorState) snapshot() []requestRecord {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	out := make([]requestRecord, len(vs.ring))
	copy(out, vs.ring)
	return out
}

func cors(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
}

func buildMux(vs *vendorState, webhookPath string) *http.ServeMux {
	mux := http.NewServeMux()

	// webhook receiver
	mux.HandleFunc(webhookPath, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		defer r.Body.Close()

		var bodyJSON json.RawMessage
		if json.Unmarshal(body, &bodyJSON) != nil {
			bodyJSON = json.RawMessage("null")
		}

		rec := requestRecord{
			Time:          time.Now().UTC().Format(time.RFC3339),
			Vendor:        vs.name,
			DestinationID: r.Header.Get("X-Relay-Destination-ID"),
			Method:        r.Method,
			Path:          r.URL.Path,
			Authorization: r.Header.Get("Authorization"),
			ContentType:   r.Header.Get("Content-Type"),
			Body:          bodyJSON,
		}
		vs.record(rec)

		line, _ := json.Marshal(rec)
		log.Println(string(line))

		cors(w)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"vendor":%q,"received_at":%q,"status":"ok"}`,
			vs.name, time.Now().Format(time.RFC3339))
	})

	// read API
	mux.HandleFunc("GET /requests", func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(vs.snapshot())
	})

	// CORS preflight
	mux.HandleFunc("OPTIONS /requests", func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		w.WriteHeader(http.StatusNoContent)
	})

	return mux
}

func start(vs *vendorState, addr, path string) {
	mux := buildMux(vs, path)
	log.Printf("[%s] listening on http://localhost%s%s", vs.name, addr, path)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("[%s] %v", vs.name, err)
	}
}

func main() {
	go start(newVendorState("广告系统"), ":9001", "/webhook/ad-conversion")
	go start(newVendorState("CRM系统"), ":9002", "/webhook/contact-update")
	go start(newVendorState("库存系统"), ":9003", "/webhook/inventory-change")

	log.Println("mock vendors running — press Ctrl+C to stop")
	select {}
}
