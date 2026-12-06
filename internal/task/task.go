// Package task manages stress-test jobs: creation, lifecycle, progress, and
// on-disk persistence so the web UI can show history across restarts.
package task

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"stream-push/internal/report"
	"stream-push/internal/runner"
)

// Status is the lifecycle state of a task.
type Status string

const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusStopped   Status = "stopped"
)

// Config is the web-facing configuration (seconds instead of Duration).
type Config struct {
	URLTemplate    string  `json:"url_template"`
	Count          int     `json:"count"`
	DurationSec    int     `json:"duration_sec"` // 0 = continuous
	Transport      string  `json:"transport"`
	Username       string  `json:"username"`
	Password       string  `json:"password"`
	Screenshot     bool    `json:"screenshot"`
	ShotDelaySec   int     `json:"shot_delay_sec"`
	ShotTimeoutSec int     `json:"shot_timeout_sec"`
	RampSec        int     `json:"ramp_sec"`
	SourcePath     string  `json:"source_path"`

	BandwidthKbps  int     `json:"bandwidth_kbps"`
	LatencyMs      int     `json:"latency_ms"`
	JitterMs       int     `json:"jitter_ms"`
	LossPercent    float64 `json:"loss_percent"`

	ChurnEnabled     bool `json:"churn_enabled"`
	ChurnMinInterval int  `json:"churn_min_interval_sec"`
	ChurnMaxInterval int  `json:"churn_max_interval_sec"`
	ChurnMinDown     int  `json:"churn_min_down_sec"`
	ChurnMaxDown     int  `json:"churn_max_down_sec"`

	Speed        float64 `json:"speed"`
	StreamName   string  `json:"stream_name"`
	ShotInterval int     `json:"shot_interval_sec"`

	PlayEnabled   bool `json:"play_enabled"`
	PlayCount     int  `json:"play_count"`
	PlayPerStream int  `json:"play_per_stream"`
}

// Task holds all state for one stress-test job.
type Task struct {
	ID        string           `json:"id"`
	Config    Config           `json:"config"`
	Status    Status           `json:"status"`
	Progress  runner.Progress  `json:"progress"`
	Report    *report.Report   `json:"report,omitempty"`
	Error     string           `json:"error,omitempty"`
	CreatedAt time.Time        `json:"created_at"`
	StartedAt *time.Time       `json:"started_at,omitempty"`
	EndedAt   *time.Time       `json:"ended_at,omitempty"`

	cancel context.CancelFunc `json:"-"`
	dir    string             `json:"-"`
}

// Manager owns all tasks and guards concurrent access.
type Manager struct {
	mu         sync.RWMutex
	tasks      map[string]*Task
	dataDir    string
	sourcePath string
}

// New creates a manager and loads any tasks persisted from a previous run.
func New(dataDir, sourcePath string) (*Manager, error) {
	tasksDir := filepath.Join(dataDir, "tasks")
	if err := os.MkdirAll(tasksDir, 0755); err != nil {
		return nil, err
	}
	m := &Manager{
		tasks:      make(map[string]*Task),
		dataDir:    dataDir,
		sourcePath: sourcePath,
	}

	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		metaPath := filepath.Join(tasksDir, e.Name(), "task.json")
		data, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var t Task
		if err := json.Unmarshal(data, &t); err != nil {
			continue
		}
		// A task that was running when the server stopped can no longer be live.
		if t.Status == StatusRunning || t.Status == StatusPending {
			t.Status = StatusFailed
			t.Error = "server restarted while task was running"
			now := time.Now()
			t.EndedAt = &now
		}
		t.dir = filepath.Join(tasksDir, t.ID)
		m.tasks[t.ID] = &t
	}
	return m, nil
}

func newID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%s", time.Now().Format("20060102-150405"), hex.EncodeToString(b))
}

// normalizeConfig validates the config and fills in defaults.
func (m *Manager) normalizeConfig(cfg Config) (Config, error) {
	if cfg.Count <= 0 || cfg.Count > 500 {
		return cfg, fmt.Errorf("stream count must be between 1 and 500")
	}
	if cfg.URLTemplate == "" {
		return cfg, fmt.Errorf("URL template is required")
	}
	if cfg.SourcePath == "" {
		cfg.SourcePath = m.sourcePath
	}
	// DurationSec 0 deliberately means continuous.
	if cfg.DurationSec < 0 {
		return cfg, fmt.Errorf("duration cannot be negative")
	}
	if cfg.Transport == "" {
		cfg.Transport = "tcp"
	}
	if cfg.ShotDelaySec <= 0 {
		cfg.ShotDelaySec = 5
	}
	if cfg.ShotTimeoutSec <= 0 {
		cfg.ShotTimeoutSec = 20
	}
	return cfg, nil
}

// Create validates the config, persists the task, and starts it asynchronously.
func (m *Manager) Create(cfg Config) (*Task, error) {
	var err error
	cfg, err = m.normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}

	t := &Task{
		ID:        newID(),
		Config:    cfg,
		Status:    StatusPending,
		CreatedAt: time.Now(),
	}
	t.dir = filepath.Join(m.dataDir, "tasks", t.ID)

	m.mu.Lock()
	m.tasks[t.ID] = t
	m.mu.Unlock()

	if err := m.save(t); err != nil {
		return nil, err
	}
	go m.execute(t)
	return t, nil
}

func (m *Manager) execute(t *Task) {
	cfg := runner.Config{
		URLTemplate:  t.Config.URLTemplate,
		Count:        t.Config.Count,
		SourcePath:   t.Config.SourcePath,
		Duration:     time.Duration(t.Config.DurationSec) * time.Second,
		Transport:    t.Config.Transport,
		Username:     t.Config.Username,
		Password:     t.Config.Password,
		Screenshot:   t.Config.Screenshot,
		ShotDelay:    time.Duration(t.Config.ShotDelaySec) * time.Second,
		ShotTimeout:  time.Duration(t.Config.ShotTimeoutSec) * time.Second,
		Ramp:         time.Duration(t.Config.RampSec) * time.Second,
		OutputDir:    t.dir,
		Network: runner.NetworkConfig{
			BandwidthKbps: t.Config.BandwidthKbps,
			LatencyMs:     t.Config.LatencyMs,
			JitterMs:      t.Config.JitterMs,
			LossPercent:   t.Config.LossPercent,
		},
		Churn: runner.ChurnConfig{
			Enabled:        t.Config.ChurnEnabled,
			MinIntervalSec: t.Config.ChurnMinInterval,
			MaxIntervalSec: t.Config.ChurnMaxInterval,
			MinDownSec:     t.Config.ChurnMinDown,
			MaxDownSec:     t.Config.ChurnMaxDown,
		},
		Speed:        t.Config.Speed,
		StreamName:   t.Config.StreamName,
		ShotInterval: time.Duration(t.Config.ShotInterval) * time.Second,
		PlayEnabled:  t.Config.PlayEnabled,
		PlayCount:    t.Config.PlayCount,
		PlayPerStream: t.Config.PlayPerStream,
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	t.cancel = cancel
	t.Status = StatusRunning
	now := time.Now()
	t.StartedAt = &now
	m.mu.Unlock()
	_ = m.save(t)

	res, err := runner.Run(ctx, cfg, func(p runner.Progress) {
		m.mu.Lock()
		t.Progress = p
		m.mu.Unlock()
	})

	m.mu.Lock()
	defer m.mu.Unlock()

	// Determine final status: an explicit cancellation wins over a runner error.
	// Keep the report in all cases so stopped continuous runs still show results.
	if res.Report.Streams != nil {
		r := res.Report
		t.Report = &r
	}
	if ctx.Err() != nil {
		t.Status = StatusStopped
		t.Error = "stopped by user"
	} else if err != nil {
		t.Status = StatusFailed
		t.Error = err.Error()
	} else {
		t.Status = StatusCompleted
	}
	end := time.Now()
	t.EndedAt = &end
	_ = m.save(t)
}

// Update replaces the config of a task that is not currently running.
func (m *Manager) Update(id string, cfg Config) (*Task, error) {
	var err error
	cfg, err = m.normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	if t.Status == StatusRunning || t.Status == StatusPending {
		return nil, fmt.Errorf("cannot edit a running task; stop it first")
	}
	t.Config = cfg
	if err := m.save(t); err != nil {
		return nil, err
	}
	cp := *t
	return &cp, nil
}

// Restart creates a brand-new task using the given task's current config,
// so the original run and its artifacts are preserved as history.
func (m *Manager) Restart(id string) (*Task, error) {
	m.mu.RLock()
	t, ok := m.tasks[id]
	var cfg Config
	if ok {
		cfg = t.Config
	}
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	return m.Create(cfg)
}

// Get returns a snapshot of one task.
func (m *Manager) Get(id string) (*Task, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasks[id]
	if !ok {
		return nil, false
	}
	cp := *t
	return &cp, true
}

// List returns all tasks, newest first.
func (m *Manager) List() []*Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		cp := *t
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// Stop cancels a running task.
func (m *Manager) Stop(id string) error {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("task not found: %s", id)
	}
	m.mu.RLock()
	running := t.Status == StatusRunning || t.Status == StatusPending
	cancel := t.cancel
	m.mu.RUnlock()
	if !running {
		return fmt.Errorf("task is not running: %s", id)
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

// Delete stops (if needed) and removes a task and its artifacts.
func (m *Manager) Delete(id string) error {
	_ = m.Stop(id)
	m.mu.Lock()
	t, ok := m.tasks[id]
	if ok {
		delete(m.tasks, id)
	}
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("task not found: %s", id)
	}
	return os.RemoveAll(t.dir)
}

// Dir returns the artifact directory for a task.
func (m *Manager) Dir(id string) string {
	return filepath.Join(m.dataDir, "tasks", id)
}

// Save persists a task's metadata. Exposed for tests and external updates.
func (m *Manager) Save(id string) error {
	m.mu.RLock()
	t, ok := m.tasks[id]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("task not found: %s", id)
	}
	return m.save(t)
}

func (m *Manager) save(t *Task) error {
	dir := filepath.Join(m.dataDir, "tasks", t.ID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "task.json"), data, 0644)
}
