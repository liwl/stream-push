// Command stream-push simulates N concurrent RTSP publishers for stress
// testing a media server, then captures a still frame from each stream to
// verify the picture is actually viewable.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"stream-push/internal/runner"
)

func main() {
	urlTpl := flag.String("url", "rtsp://127.0.0.1:8554/live/stream_%03d", "RTSP URL template; use %d or %03d as stream index")
	count := flag.Int("n", 10, "number of concurrent publishers")
	srcPath := flag.String("source", "assets/test.ts", "H.264 MPEG-TS source file")
	duration := flag.Duration("duration", 30*time.Second, "how long to publish (0 = continuous until Ctrl+C)")
	transport := flag.String("transport", "tcp", "RTP transport: tcp or udp")
	username := flag.String("user", "", "RTSP username (optional)")
	password := flag.String("pass", "", "RTSP password (optional)")
	doShot := flag.Bool("screenshot", true, "capture a still frame from each stream to verify it is viewable")
	shotDelay := flag.Duration("shot-delay", 5*time.Second, "wait this long after all publishers are up before capturing")
	shotTimeout := flag.Duration("shot-timeout", 20*time.Second, "timeout for each ffmpeg capture")
	outDir := flag.String("out", "out", "output directory for screenshots and reports")
	ramp := flag.Duration("ramp", 0, "stagger publisher startup over this duration (0 = all at once)")

	// Network impairment
	bandwidth := flag.Int("bandwidth", 0, "per-stream bandwidth limit in kbps (0 = unlimited)")
	latency := flag.Int("latency", 0, "fixed latency per packet in ms")
	jitter := flag.Int("jitter", 0, "random jitter +/- ms")
	loss := flag.Float64("loss", 0, "random packet loss percentage (0-100)")

	// Churn
	churn := flag.Bool("churn", false, "enable random disconnect/reconnect")
	churnMinInt := flag.Int("churn-min-interval", 30, "min seconds between disconnects")
	churnMaxInt := flag.Int("churn-max-interval", 60, "max seconds between disconnects")
	churnMinDown := flag.Int("churn-min-down", 2, "min downtime seconds")
	churnMaxDown := flag.Int("churn-max-down", 5, "max downtime seconds")

	// Other
	speed := flag.Float64("speed", 1, "playback speed factor (1 = realtime, 2 = 2x fast, 0.5 = half)")
	streamName := flag.String("stream-name", "sequential", "stream naming: sequential or random")
	shotInterval := flag.Duration("shot-interval", 0, "re-capture screenshots at this interval (0 = once)")
	flag.Parse()

	cfg := runner.Config{
		URLTemplate:  *urlTpl,
		Count:        *count,
		SourcePath:   *srcPath,
		Duration:     *duration,
		Transport:    *transport,
		Username:     *username,
		Password:     *password,
		Screenshot:   *doShot,
		ShotDelay:    *shotDelay,
		ShotTimeout:  *shotTimeout,
		Ramp:         *ramp,
		OutputDir:    *outDir,
		Network: runner.NetworkConfig{
			BandwidthKbps: *bandwidth,
			LatencyMs:     *latency,
			JitterMs:      *jitter,
			LossPercent:   *loss,
		},
		Churn: runner.ChurnConfig{
			Enabled:        *churn,
			MinIntervalSec: *churnMinInt,
			MaxIntervalSec: *churnMaxInt,
			MinDownSec:     *churnMinDown,
			MaxDownSec:     *churnMaxDown,
		},
		Speed:        *speed,
		StreamName:   *streamName,
		ShotInterval: *shotInterval,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mode := fmt.Sprintf("%s", cfg.Duration)
	if cfg.Duration == 0 {
		mode = "continuous"
	}
	fmt.Printf("[config] streams=%d url=%s transport=%s duration=%s source=%s\n",
		cfg.Count, cfg.URLTemplate, cfg.Transport, mode, cfg.SourcePath)
	if cfg.Churn.Enabled {
		fmt.Printf("[config] churn enabled: disconnect every %d-%ds, down %d-%ds\n",
			cfg.Churn.MinIntervalSec, cfg.Churn.MaxIntervalSec, cfg.Churn.MinDownSec, cfg.Churn.MaxDownSec)
	}
	if cfg.Network.BandwidthKbps > 0 || cfg.Network.LatencyMs > 0 || cfg.Network.LossPercent > 0 {
		fmt.Printf("[config] network: bandwidth=%dkbps latency=%dms jitter=%dms loss=%.1f%%\n",
			cfg.Network.BandwidthKbps, cfg.Network.LatencyMs, cfg.Network.JitterMs, cfg.Network.LossPercent)
	}

	res, err := runner.Run(ctx, cfg, func(p runner.Progress) {
		if p.Stage == "capturing" || p.Stage == "done" {
			fmt.Printf("[%s] %s\n", p.Stage, p.Message)
		}
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	rep := res.Report
	fmt.Println()
	fmt.Printf("[done] push %d/%d succeeded, screenshot %d/%d succeeded\n",
		rep.Summary.PushSucceeded, rep.Summary.TotalStreams,
		rep.Summary.ShotSucceeded, rep.Summary.TotalStreams)
	fmt.Printf("[done] total frames=%d bytes=%d avg bitrate=%.1f kbps\n",
		rep.Summary.TotalFrames, rep.Summary.TotalBytes, rep.Summary.AvgBitrateKbps)
	fmt.Printf("[done] reconnects=%d dropped=%d\n",
		rep.Summary.TotalReconnects, rep.Summary.TotalDropped)
	fmt.Printf("[done] report: %s\n", res.HTMLPath)
	fmt.Printf("[done] json:   %s\n", res.JSONPath)
}
