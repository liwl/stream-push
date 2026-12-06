// Package server exposes the stress-test manager over a REST API and serves
// the embedded web management UI.
package server

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"stream-push/internal/task"
)

//go:embed web/*
var webFS embed.FS

// Server is the HTTP management server.
type Server struct {
	manager    *task.Manager
	dataDir    string
	sourcePath string
}

// New creates a server instance.
func New(manager *task.Manager, dataDir, sourcePath string) *Server {
	return &Server{manager: manager, dataDir: dataDir, sourcePath: sourcePath}
}

// Handler returns the root HTTP handler with all routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	mux.HandleFunc("POST /api/tasks", s.handleCreateTask)
	mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	mux.HandleFunc("PUT /api/tasks/{id}", s.handleUpdateTask)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.handleDeleteTask)
	mux.HandleFunc("POST /api/tasks/{id}/stop", s.handleStopTask)
	mux.HandleFunc("POST /api/tasks/{id}/restart", s.handleRestartTask)
	mux.HandleFunc("GET /api/tasks/{id}/report", s.handleReport)
	mux.HandleFunc("GET /api/tasks/{id}/shots/{file}", s.handleShot)

	static, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(static))
	mux.Handle("/", fileServer)

	return withCORS(mux)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"timestamp": time.Now().Format(time.RFC3339),
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, _ *http.Request) {
	sourceInfo := map[string]any{"path": s.sourcePath, "available": false}
	if st, err := os.Stat(s.sourcePath); err == nil {
		sourceInfo["available"] = true
		sourceInfo["size"] = st.Size()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"defaults": map[string]any{
			"url_template":      "rtsp://127.0.0.1:8554/live/stream_%03d",
			"count":             10,
			"duration_sec":      30,
			"transport":         "tcp",
			"screenshot":        true,
			"shot_delay_sec":    5,
			"shot_timeout_sec":  20,
			"ramp_sec":          0,
			"bandwidth_kbps":    0,
			"latency_ms":        0,
			"jitter_ms":         0,
			"loss_percent":      0,
			"churn_enabled":     false,
			"churn_min_interval_sec": 30,
			"churn_max_interval_sec": 60,
			"churn_min_down_sec": 2,
			"churn_max_down_sec": 5,
			"speed":             1.0,
			"stream_name":       "sequential",
			"shot_interval_sec": 0,
			"play_enabled":      false,
			"play_count":        0,
			"play_per_stream":   0,
		},
		"source": sourceInfo,
	})
}

func (s *Server) handleListTasks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.manager.List())
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var cfg task.Config
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}
	t, err := s.manager.Create(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, ok := s.manager.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("task not found"))
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var cfg task.Config
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON: %w", err))
		return
	}
	t, err := s.manager.Update(id, cfg)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleRestartTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.manager.Restart(id)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.manager.Delete(id); err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

func (s *Server) handleStopTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.manager.Stop(id); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"stopped": id})
}

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.manager.Get(id); !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("task not found"))
		return
	}
	path := filepath.Join(s.manager.Dir(id), "report.json")
	data, err := os.ReadFile(path)
	if err != nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("report not ready"))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleShot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	file := r.PathValue("file")
	if strings.Contains(file, "..") || strings.Contains(file, "/") || strings.Contains(file, "\\") {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid file"))
		return
	}
	if _, ok := s.manager.Get(id); !ok {
		writeError(w, http.StatusNotFound, fmt.Errorf("task not found"))
		return
	}
	path := filepath.Join(s.manager.Dir(id), "shots", file)
	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, fmt.Errorf("screenshot not found"))
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, file, time.Time{}, f)
}
