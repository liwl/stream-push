// Package runner orchestrates a complete stress-test run: loading the source,
// publishing N RTSP streams, capturing verification stills, and writing a
// report. It is shared by the CLI and the web server.
package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"

	"stream-push/internal/player"
	"stream-push/internal/pusher"
	"stream-push/internal/report"
	"stream-push/internal/source"
	"stream-push/internal/verify"
)

// NetworkConfig describes link impairments.
type NetworkConfig struct {
	BandwidthKbps int     `json:"bandwidth_kbps"`
	LatencyMs     int     `json:"latency_ms"`
	JitterMs      int     `json:"jitter_ms"`
	LossPercent   float64 `json:"loss_percent"`
}

// ChurnConfig describes random disconnect/reconnect behavior.
type ChurnConfig struct {
	Enabled        bool `json:"enabled"`
	MinIntervalSec int  `json:"min_interval_sec"`
	MaxIntervalSec int  `json:"max_interval_sec"`
	MinDownSec     int  `json:"min_down_sec"`
	MaxDownSec     int  `json:"max_down_sec"`
}

// Config describes a stress-test run.
type Config struct {
	URLTemplate string        `json:"url_template"`
	Count       int           `json:"count"`
	SourcePath  string        `json:"source_path"`
	Duration    time.Duration `json:"duration"` // 0 = continuous until cancelled
	Transport   string        `json:"transport"`
	Username    string        `json:"username"`
	Password    string        `json:"password"`
	Screenshot  bool          `json:"screenshot"`
	ShotDelay   time.Duration `json:"shot_delay"`
	ShotTimeout time.Duration `json:"shot_timeout"`
	Ramp        time.Duration `json:"ramp"`
	OutputDir   string        `json:"output_dir"`

	// New test parameters
	Network      NetworkConfig `json:"network"`
	Churn        ChurnConfig   `json:"churn"`
	Speed        float64       `json:"speed"`         // 1.0 = realtime
	StreamName   string        `json:"stream_name"`   // sequential / random
	ShotInterval time.Duration `json:"shot_interval"` // 0 = only once

	// Pull-side (player) load testing: N pushes + M pulls.
	PlayCount     int  `json:"play_count"`      // total players, round-robin over streams
	PlayPerStream int  `json:"play_per_stream"` // players per stream (overrides PlayCount if set)
	PlayEnabled   bool `json:"play_enabled"`
}

// Validate checks the config and applies defaults.
func (c *Config) Validate() error {
	if c.Count <= 0 {
		return fmt.Errorf("stream count must be > 0")
	}
	if c.URLTemplate == "" {
		return fmt.Errorf("URL template is required")
	}
	if c.SourcePath == "" {
		c.SourcePath = "assets/test.ts"
	}
	// Duration 0 deliberately means continuous — do not override.
	if c.Duration < 0 {
		return fmt.Errorf("duration cannot be negative")
	}
	if c.Transport == "" {
		c.Transport = "tcp"
	}
	if !strings.EqualFold(c.Transport, "tcp") && !strings.EqualFold(c.Transport, "udp") {
		return fmt.Errorf("transport must be tcp or udp")
	}
	if c.ShotDelay <= 0 {
		c.ShotDelay = 5 * time.Second
	}
	if c.ShotTimeout <= 0 {
		c.ShotTimeout = 20 * time.Second
	}
	if c.OutputDir == "" {
		c.OutputDir = "out"
	}
	if c.Speed <= 0 {
		c.Speed = 1
	}
	if c.Network.LossPercent < 0 || c.Network.LossPercent > 100 {
		return fmt.Errorf("loss percent must be between 0 and 100")
	}
	if c.Churn.Enabled {
		if c.Churn.MinIntervalSec <= 0 || c.Churn.MaxIntervalSec <= 0 {
			c.Churn.MinIntervalSec, c.Churn.MaxIntervalSec = 30, 60
		}
		if c.Churn.MinDownSec < 0 || c.Churn.MaxDownSec < 0 {
			c.Churn.MinDownSec, c.Churn.MaxDownSec = 2, 5
		}
		if c.Churn.MaxIntervalSec < c.Churn.MinIntervalSec {
			c.Churn.MaxIntervalSec = c.Churn.MinIntervalSec
		}
		if c.Churn.MaxDownSec < c.Churn.MinDownSec {
			c.Churn.MaxDownSec = c.Churn.MinDownSec
		}
	}
	if c.StreamName == "" {
		c.StreamName = "sequential"
	}
	return nil
}

// Protocol returns the gortsplib protocol enum for the configured transport.
func (c *Config) Protocol() gortsplib.Protocol {
	if strings.EqualFold(c.Transport, "udp") {
		return gortsplib.ProtocolUDP
	}
	return gortsplib.ProtocolTCP
}

// StreamURLs expands the template into one URL per stream.
func (c *Config) StreamURLs() []string {
	urls := make([]string, c.Count)
	for i := 0; i < c.Count; i++ {
		token := fmt.Sprintf("%03d", i)
		if c.StreamName == "random" {
			b := make([]byte, 4)
			_, _ = rand.Read(b)
			token = hex.EncodeToString(b)
		}
		if strings.Contains(c.URLTemplate, "%") {
			if c.StreamName == "random" {
				urls[i] = fmt.Sprintf(c.URLTemplate, token)
			} else {
				urls[i] = fmt.Sprintf(c.URLTemplate, i)
			}
		} else {
			urls[i] = c.URLTemplate + "_" + token
		}
	}
	return urls
}

// PlayURLs computes the list of pull URLs (M players) round-robin over the
// pushed streams. PlayPerStream takes precedence over PlayCount.
func (c *Config) PlayURLs(pushURLs []string) []string {
	if !c.PlayEnabled || len(pushURLs) == 0 {
		return nil
	}
	var out []string
	if c.PlayPerStream > 0 {
		for _, u := range pushURLs {
			for i := 0; i < c.PlayPerStream; i++ {
				out = append(out, u)
			}
		}
		return out
	}
	for i := 0; i < c.PlayCount; i++ {
		out = append(out, pushURLs[i%len(pushURLs)])
	}
	return out
}

// Progress is a snapshot of a running test's state.
type Progress struct {
	Stage      string `json:"stage"` // loading / publishing / capturing / running / reporting / done
	Published  int    `json:"published"`
	Captured   int    `json:"captured"`
	Total      int    `json:"total"`
	Message    string `json:"message"`
	RunningSec int    `json:"running_sec"`
	Frames     uint64 `json:"frames"`
	Bytes      uint64 `json:"bytes"`
	Reconnects uint64 `json:"reconnects"`
	Dropped    uint64 `json:"dropped"`

	// Pull-side live stats.
	Players      int    `json:"players"`
	PlayPackets  uint64 `json:"play_packets"`
	PlayLost     uint64 `json:"play_lost"`
	PlayBytes    uint64 `json:"play_bytes"`

	IsContinuous bool      `json:"is_continuous"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// OnProgress is called whenever the run makes meaningful progress.
type OnProgress func(Progress)

// Result is the final outcome of a run.
type Result struct {
	Report   report.Report `json:"report"`
	HTMLPath string        `json:"html_path"`
	JSONPath string        `json:"json_path"`
	Dir      string        `json:"dir"`
}

// Run executes a full stress test. It blocks until the run finishes or ctx is
// cancelled. progress may be nil.
func Run(ctx context.Context, cfg Config, progress OnProgress) (Result, error) {
	var res Result
	if err := cfg.Validate(); err != nil {
		return res, err
	}

	isContinuous := cfg.Duration == 0
	emit := func(p Progress) {
		p.UpdatedAt = time.Now()
		p.IsContinuous = isContinuous
		if progress != nil {
			progress(p)
		}
	}

	emit(Progress{Stage: "loading", Message: "loading H.264 source", Total: cfg.Count})

	src, err := source.Load(cfg.SourcePath)
	if err != nil {
		return res, fmt.Errorf("load source: %w", err)
	}

	shotsDir := filepath.Join(cfg.OutputDir, "shots")
	if cfg.Screenshot {
		if err := os.MkdirAll(shotsDir, 0755); err != nil {
			return res, fmt.Errorf("create shots dir: %w", err)
		}
	}
	if err := os.MkdirAll(cfg.OutputDir, 0755); err != nil {
		return res, fmt.Errorf("create output dir: %w", err)
	}

	urls := cfg.StreamURLs()
	proto := cfg.Protocol()
	protoName := strings.ToLower(proto.String())

	pushes := make([]pusher.Result, cfg.Count)
	shots := make([]verify.Result, cfg.Count)
	var wg sync.WaitGroup
	var shotWg sync.WaitGroup
	var playWg sync.WaitGroup
	var mu sync.Mutex
	published := 0
	captured := 0
	stats := &pusher.LiveStats{}
	playStats := &player.LiveStats{}
	var playResults []player.Result

	emit(Progress{Stage: "publishing", Message: "starting publishers", Total: cfg.Count})

	startedAt := time.Now()
	for i := 0; i < cfg.Count; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if cfg.Ramp > 0 && idx > 0 {
				delay := time.Duration(idx) * cfg.Ramp / time.Duration(cfg.Count)
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
			mu.Lock()
			published++
			emit(Progress{Stage: "publishing", Published: published, Captured: captured, Total: cfg.Count,
				Message: fmt.Sprintf("publisher %d/%d started", published, cfg.Count)})
			mu.Unlock()

			pushes[idx] = pusher.Run(ctx, pusher.Config{
				URL:       urls[idx],
				Source:    src,
				Transport: proto,
				Duration:  cfg.Duration,
				Network: pusher.NetworkConfig{
					BandwidthKbps: cfg.Network.BandwidthKbps,
					LatencyMs:     cfg.Network.LatencyMs,
					JitterMs:      cfg.Network.JitterMs,
					LossPercent:   cfg.Network.LossPercent,
				},
				Churn: pusher.ChurnConfig{
					Enabled:        cfg.Churn.Enabled,
					MinIntervalSec: cfg.Churn.MinIntervalSec,
					MaxIntervalSec: cfg.Churn.MaxIntervalSec,
					MinDownSec:     cfg.Churn.MinDownSec,
					MaxDownSec:     cfg.Churn.MaxDownSec,
				},
				Speed: cfg.Speed,
				Stats: stats,
			})
		}(i)
	}

	// Periodic live stats ticker (every second) for continuous / long runs.
	var tickWg sync.WaitGroup
	tickWg.Add(1)
	go func() {
		defer tickWg.Done()
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				mu.Lock()
				emit(Progress{
					Stage:      "running",
					Published:  published,
					Captured:   captured,
					Total:      cfg.Count,
					Message:    "",
					RunningSec: int(time.Since(startedAt).Seconds()),
					Frames:     stats.Frames.Load(),
					Bytes:      stats.Bytes.Load(),
					Reconnects: stats.Reconnects.Load(),
					Dropped:    stats.Dropped.Load(),
				})
				mu.Unlock()
			}
		}
	}()

	captureOnce := func() {
		var swg sync.WaitGroup
		for i := 0; i < cfg.Count; i++ {
			swg.Add(1)
			go func(idx int) {
				defer swg.Done()
				name := fmt.Sprintf("stream_%03d.jpg", idx)
				shots[idx] = verify.Capture(ctx, verify.Config{
					URL:       urls[idx],
					Transport: protoName,
					Timeout:   cfg.ShotTimeout,
					Output:    filepath.Join(shotsDir, name),
					Username:  cfg.Username,
					Password:  cfg.Password,
				})
				mu.Lock()
				captured++
				emit(Progress{Stage: "capturing", Published: published, Captured: captured, Total: cfg.Count,
					Message: fmt.Sprintf("captured %d/%d", captured, cfg.Count),
					RunningSec: int(time.Since(startedAt).Seconds()),
					Frames: stats.Frames.Load(), Bytes: stats.Bytes.Load(),
					Reconnects: stats.Reconnects.Load(), Dropped: stats.Dropped.Load()})
				mu.Unlock()
			}(i)
		}
		swg.Wait()
	}

	if cfg.Screenshot {
		shotWg.Add(1)
		go func() {
			defer shotWg.Done()
			select {
			case <-ctx.Done():
				return
			case <-time.After(cfg.Ramp + cfg.ShotDelay):
			}
			emit(Progress{Stage: "capturing", Published: published, Captured: captured, Total: cfg.Count,
				Message: "capturing verification stills", RunningSec: int(time.Since(startedAt).Seconds()),
				Frames: stats.Frames.Load(), Bytes: stats.Bytes.Load(),
				Reconnects: stats.Reconnects.Load(), Dropped: stats.Dropped.Load()})
			captureOnce()

			// Optional periodic re-capture for continuous runs.
			if cfg.ShotInterval > 0 {
				t := time.NewTicker(cfg.ShotInterval)
				defer t.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-t.C:
						captured = 0
						captureOnce()
					}
				}
			}
		}()
	}

	// Pull-side load testing: N pushes + M pulls. Players start after publishers
	// have ramped up so the streams exist to be pulled.
	if cfg.PlayEnabled {
		playURLs := cfg.PlayURLs(urls)
		if len(playURLs) > 0 {
			plays := make([]player.Result, len(playURLs))
			playWg.Add(1)
			go func() {
				defer playWg.Done()
				select {
				case <-ctx.Done():
					return
				case <-time.After(cfg.Ramp + 2*time.Second):
				}
				emit(Progress{Stage: "playing", Published: published, Captured: captured, Total: cfg.Count,
					Message: fmt.Sprintf("starting %d players", len(playURLs)), RunningSec: int(time.Since(startedAt).Seconds()),
					Frames: stats.Frames.Load(), Bytes: stats.Bytes.Load(),
					Reconnects: stats.Reconnects.Load(), Dropped: stats.Dropped.Load(),
					Players: len(playURLs)})

				var pwg sync.WaitGroup
				for i, url := range playURLs {
					pwg.Add(1)
					go func(idx int, u string) {
						defer pwg.Done()
						plays[idx] = player.Run(ctx, player.Config{
							URL:       u,
							Transport: proto,
							Duration:  cfg.Duration,
							Stats:     playStats,
						})
					}(i, url)
				}
				pwg.Wait()
				mu.Lock()
				playResults = plays
				mu.Unlock()
			}()
		}
	}

	wg.Wait()
	shotWg.Wait()
	playWg.Wait()

	emit(Progress{Stage: "reporting", Published: published, Captured: captured, Total: cfg.Count,
		Message: "writing report", RunningSec: int(time.Since(startedAt).Seconds()),
		Frames: stats.Frames.Load(), Bytes: stats.Bytes.Load(),
		Reconnects: stats.Reconnects.Load(), Dropped: stats.Dropped.Load()})

	for i := range shots {
		if shots[i].Output != "" {
			shots[i].Output = "shots/" + filepath.Base(shots[i].Output)
		}
	}

	rep := report.Build(cfg.SourcePath, pushes, shots, playResults, time.Since(startedAt))
	if err := report.Write(cfg.OutputDir, rep); err != nil {
		return res, fmt.Errorf("write report: %w", err)
	}

	res.Report = rep
	res.HTMLPath = filepath.Join(cfg.OutputDir, "report.html")
	res.JSONPath = filepath.Join(cfg.OutputDir, "report.json")
	res.Dir = cfg.OutputDir

	emit(Progress{Stage: "done", Published: published, Captured: captured, Total: cfg.Count,
		Message: fmt.Sprintf("done: %d/%d push, %d/%d screenshots, %d players",
			rep.Summary.PushSucceeded, rep.Summary.TotalStreams,
			rep.Summary.ShotSucceeded, rep.Summary.TotalStreams,
			rep.Summary.TotalPlayers),
		RunningSec: int(time.Since(startedAt).Seconds()),
		Frames: stats.Frames.Load(), Bytes: stats.Bytes.Load(),
		Reconnects: stats.Reconnects.Load(), Dropped: stats.Dropped.Load()})

	return res, nil
}
