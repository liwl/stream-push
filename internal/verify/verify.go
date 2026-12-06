// Package verify captures a still frame from a stream through ffmpeg to prove
// the media server actually received a decodable, viewable picture.
package verify

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

type Config struct {
	URL       string // RTSP URL of the stream to verify
	Transport string // tcp or udp
	Timeout   time.Duration
	Output    string // jpg path
	Username  string
	Password  string
}

type Result struct {
	URL      string
	Output   string
	OK       bool
	Err      error
	Elapsed  time.Duration
	FileSize int64
}

// Capture pulls the stream with ffmpeg and saves one frame as JPEG.
func Capture(ctx context.Context, cfg Config) Result {
	res := Result{URL: cfg.URL, Output: cfg.Output}

	if cfg.Timeout <= 0 {
		cfg.Timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	url := cfg.URL
	if cfg.Username != "" {
		url = injectAuth(url, cfg.Username, cfg.Password)
	}

	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-rtsp_transport", cfg.Transport,
		"-i", url,
		"-frames:v", "1",
		"-q:v", "3",
		"-y", cfg.Output,
	}

	start := time.Now()
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	out, err := cmd.CombinedOutput()
	res.Elapsed = time.Since(start)
	if err != nil {
		res.Err = fmt.Errorf("ffmpeg: %w: %s", err, truncate(string(out), 300))
		return res
	}

	res.OK = true
	res.FileSize = fileSize(cfg.Output)
	return res
}

func injectAuth(raw, user, pass string) string {
	const prefix = "rtsp://"
	if len(raw) <= len(prefix) || raw[:len(prefix)] != prefix {
		return raw
	}
	return prefix + user + ":" + pass + "@" + raw[len(prefix):]
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func fileSize(path string) int64 {
	if st, err := os.Stat(path); err == nil {
		return st.Size()
	}
	return 0
}
