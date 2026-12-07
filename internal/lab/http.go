package lab

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

func Handler(e *Engine, assets fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServer(http.FS(assets)))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { output(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("GET /api/v1/targets", func(w http.ResponseWriter, r *http.Request) {
		names := make([]string, 0, len(e.targets))
		for name := range e.targets {
			names = append(names, name)
		}
		sort.Strings(names)
		output(w, 200, names)
	})
	mux.HandleFunc("POST /api/v1/import", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			problem(w, 413, "import_limit", "document", "Input exceeds 1 MiB or could not be read.")
			return
		}
		scenario, err := Import(data)
		if err != nil {
			problem(w, 400, "invalid_import", "document", err.Error())
			return
		}
		if err = e.store.PutScenario(scenario); err != nil {
			failed(w, err)
			return
		}
		output(w, 201, scenario)
	})
	mux.HandleFunc("POST /api/v1/scenarios", func(w http.ResponseWriter, r *http.Request) {
		var s Scenario
		if !readJSON(w, r, &s) {
			return
		}
		if err := validateScenario(&s); err != nil {
			problem(w, 400, "invalid_scenario", "steps", err.Error())
			return
		}
		if err := e.store.PutScenario(s); err != nil {
			failed(w, err)
			return
		}
		output(w, 201, s)
	})
	mux.HandleFunc("GET /api/v1/scenarios/{id}", func(w http.ResponseWriter, r *http.Request) {
		s, err := e.store.Scenario(r.PathValue("id"))
		if err != nil {
			failed(w, err)
			return
		}
		output(w, 200, s)
	})
	mux.HandleFunc("GET /api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		runs, err := e.store.Runs()
		if err != nil {
			failed(w, err)
			return
		}
		output(w, 200, runs)
	})
	mux.HandleFunc("POST /api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		var req Request
		if !readJSON(w, r, &req) {
			return
		}
		run, err := e.Queue(req, r.Header.Get("Idempotency-Key"))
		if err != nil {
			status := 400
			if err.Error() == "queue is full" {
				status = 409
			}
			problem(w, status, "run_rejected", "config", err.Error())
			return
		}
		output(w, 202, run)
	})
	mux.HandleFunc("GET /api/v1/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		run, err := e.store.Run(r.PathValue("id"))
		if err != nil {
			failed(w, err)
			return
		}
		output(w, 200, run)
	})
	mux.HandleFunc("POST /api/v1/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		run, err := e.Cancel(r.PathValue("id"))
		if err != nil {
			failed(w, err)
			return
		}
		output(w, 202, run)
	})
	mux.HandleFunc("GET /api/v1/runs/{id}/compare", func(w http.ResponseWriter, r *http.Request) {
		run, err := e.store.Run(r.PathValue("id"))
		if err != nil {
			failed(w, err)
			return
		}
		base, err := e.store.Run(r.URL.Query().Get("baseline"))
		if err != nil {
			failed(w, err)
			return
		}
		output(w, 200, Compare(base, run))
	})
	mux.HandleFunc("GET /api/v1/runs/{id}/report/{format}", func(w http.ResponseWriter, r *http.Request) {
		run, err := e.store.Run(r.PathValue("id"))
		if err != nil {
			failed(w, err)
			return
		}
		if !run.Terminal() {
			problem(w, 409, "active_run", "id", "Wait for the run to finish.")
			return
		}
		var baseline *Run
		if key := r.URL.Query().Get("baseline"); key != "" {
			b, err := e.store.Run(key)
			if err != nil {
				failed(w, err)
				return
			}
			baseline = &b
		}
		format := r.PathValue("format")
		if format != "html" && format != "md" && format != "pdf" {
			problem(w, 400, "invalid_format", "format", "Use html, md or pdf.")
			return
		}
		data, media, err := Report(run, baseline, format)
		if err != nil {
			failed(w, err)
			return
		}
		w.Header().Set("Content-Type", media)
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=loadtrace-%s.%s", run.ID, format))
		_, _ = w.Write(data)
	})
	mux.HandleFunc("GET /api/v1/runs/{id}/events", func(w http.ResponseWriter, r *http.Request) { stream(e.store, w, r) })
	mux.HandleFunc("GET /api/v1/runs/{id}/review", reviewPreview(e.store))
	mux.HandleFunc("POST /api/v1/runs/{id}/review", reviewSubmit(e.store))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Cache-Control", "no-store")
		if !sameOrigin(r) {
			problem(w, 403, "origin_denied", "origin", "Cross-origin requests are disabled.")
			return
		}
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/") {
			content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if content != "application/json" && !(r.URL.Path == "/api/v1/import" && content == "application/yaml") {
				problem(w, 415, "unsupported_media_type", "content-type", "Use application/json or application/yaml for imports.")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	raw := r.Header.Get("Origin")
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host == r.Host
}

func readJSON(w http.ResponseWriter, r *http.Request, dest any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			problem(w, 413, "body_limit", "body", "Input exceeds 1 MiB.")
		} else {
			problem(w, 400, "invalid_json", "body", "Invalid JSON or unknown fields.")
		}
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		problem(w, 400, "invalid_json", "body", "Expected exactly one JSON object.")
		return false
	}
	return true
}

func output(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func problem(w http.ResponseWriter, status int, code, field, message string) {
	output(w, status, map[string]string{"code": code, "field": field, "message": message})
}

func failed(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "not_found", "id", "Resource not found.")
		return
	}
	problem(w, 500, "storage_error", "storage", "The operation could not be persisted or read.")
}

func stream(store *Store, w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := store.Run(id); err != nil {
		failed(w, err)
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: sameOrigin}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	disconnected := make(chan struct{})
	go func() {
		defer close(disconnected)
		conn.SetReadLimit(1024)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	last := -1
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		run, err := store.Run(id)
		if err != nil {
			return
		}
		if run.Sequence != last {
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if err = conn.WriteJSON(map[string]any{"run_id": id, "sequence": run.Sequence, "at": time.Now().UTC(), "type": "snapshot", "run": run}); err != nil {
				return
			}
			last = run.Sequence
		}
		if run.Terminal() {
			return
		}
		select {
		case <-disconnected:
			return
		case <-tick.C:
		case <-r.Context().Done():
			return
		}
	}
}
