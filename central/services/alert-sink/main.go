// Command alert-sink receives local Alertmanager webhooks for notification checks.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"
)

const maxEvents = 200

type event struct {
	Received float64         `json:"received_at"`
	Status   json.RawMessage `json:"status"`
	Labels   json.RawMessage `json:"labels"`
}
type inbox struct {
	mu     sync.Mutex
	events []event
	output io.Writer
}

func (box *inbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == "GET" && r.RequestURI == "/healthz":
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"ok"}`)
	case r.Method == "GET" && r.RequestURI == "/events":
		box.mu.Lock()
		events := append([]event{}, box.events...)
		box.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(events)
	case r.Method == "POST" && r.RequestURI == "/alerts":
		box.receive(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (box *inbox) receive(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength <= 0 || r.ContentLength > 131072 {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 131072))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var payload struct{ Alerts []json.RawMessage }
	if json.Unmarshal(body, &payload) != nil || payload.Alerts == nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	box.mu.Lock()
	defer box.mu.Unlock()
	for _, raw := range payload.Alerts {
		var alert map[string]json.RawMessage
		if json.Unmarshal(raw, &alert) != nil || alert["status"] == nil || alert["labels"] == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		e := event{float64(time.Now().UnixNano()) / 1e9, alert["status"], alert["labels"]}
		if len(box.events) == maxEvents {
			box.events = slices.Delete(box.events, 0, 1)
		}
		box.events = append(box.events, e)
		json.NewEncoder(box.output).Encode(e)
	}
	w.WriteHeader(http.StatusOK)
}
func main() {
	server := http.Server{Addr: ":8080", Handler: &inbox{output: os.Stdout}, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
