// Package pusher publishes one RTSP stream from a shared in-memory source.
// It supports continuous publishing, bandwidth/latency/jitter/loss impairment,
// and random disconnect-reconnect churn.
package pusher

import (
	"context"
	crand "crypto/rand"
	"encoding/binary"
	mrand "math/rand"
	"sync/atomic"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"

	"stream-push/internal/source"
)

const clockRate = 90000

// NetworkConfig describes link impairments applied to this stream.
type NetworkConfig struct {
	BandwidthKbps int     `json:"bandwidth_kbps"` // 0 = unlimited
	LatencyMs     int     `json:"latency_ms"`     // fixed per-packet delay
	JitterMs      int     `json:"jitter_ms"`      // +/- random delay
	LossPercent   float64 `json:"loss_percent"`   // 0-100
}

// ChurnConfig describes random disconnect/reconnect behavior.
type ChurnConfig struct {
	Enabled        bool `json:"enabled"`
	MinIntervalSec int  `json:"min_interval_sec"`
	MaxIntervalSec int  `json:"max_interval_sec"`
	MinDownSec     int  `json:"min_down_sec"`
	MaxDownSec     int  `json:"max_down_sec"`
}

// LiveStats is a shared, atomic counter set for live progress reporting.
type LiveStats struct {
	Frames     atomic.Uint64
	Bytes      atomic.Uint64
	Reconnects atomic.Uint64
	Dropped    atomic.Uint64
}

type Config struct {
	URL       string
	Source    *source.Source
	Transport gortsplib.Protocol
	Duration  time.Duration // 0 = run until ctx is cancelled
	Network   NetworkConfig
	Churn     ChurnConfig
	Speed     float64 // 1.0 = realtime, 2.0 = 2x fast, 0.5 = half speed
	Stats     *LiveStats
}

type Result struct {
	URL            string
	Frames         uint64
	Bytes          uint64
	Reconnects     uint64
	DroppedPackets uint64
	Elapsed        time.Duration
	Err            error
}

func randomTimestamp() uint32 {
	var b [4]byte
	_, _ = crand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

// bandwidthLimiter paces bytes to an average rate using a cumulative schedule.
type bandwidthLimiter struct {
	bytesPerSec float64
	start       time.Time
	totalBytes  uint64
}

func newBandwidthLimiter(kbps int) *bandwidthLimiter {
	if kbps <= 0 {
		return nil
	}
	return &bandwidthLimiter{
		bytesPerSec: float64(kbps) * 1000 / 8,
		start:       time.Now(),
	}
}

func (b *bandwidthLimiter) wait(n int) {
	if b == nil {
		return
	}
	b.totalBytes += uint64(n)
	expected := time.Duration(float64(b.totalBytes) / b.bytesPerSec * float64(time.Second))
	if d := expected - time.Since(b.start); d > 0 {
		time.Sleep(d)
	}
}

func randomDuration(r *mrand.Rand, minSec, maxSec int) time.Duration {
	if maxSec < minSec {
		maxSec = minSec
	}
	if maxSec <= minSec {
		return time.Duration(minSec) * time.Second
	}
	sec := minSec + r.Intn(maxSec-minSec+1)
	return time.Duration(sec) * time.Second
}

// Run connects, announces, and records a single RTSP stream. Frames are paced
// by their original timestamps (scaled by Speed) so the server sees a feed
// that looks real, with optional impairments and churn.
func Run(ctx context.Context, cfg Config) (res Result) {
	res = Result{URL: cfg.URL}
	start := time.Now()
	defer func() { res.Elapsed = time.Since(start) }()

	speed := cfg.Speed
	if speed <= 0 {
		speed = 1
	}

	forma := &format.H264{
		PayloadTyp:        96,
		PacketizationMode: 1,
		SPS:               cfg.Source.SPS,
		PPS:               cfg.Source.PPS,
	}
	desc := &description.Session{
		Medias: []*description.Media{{
			Type:    description.MediaTypeVideo,
			Formats: []format.Format{forma},
		}},
	}
	rtpEnc, err := forma.CreateEncoder()
	if err != nil {
		res.Err = err
		return res
	}

	limiter := newBandwidthLimiter(cfg.Network.BandwidthKbps)
	rng := mrand.New(mrand.NewSource(time.Now().UnixNano() ^ int64(binary.LittleEndian.Uint32(randomBytes4()))))
	deadline := time.Time{}
	if cfg.Duration > 0 {
		deadline = start.Add(cfg.Duration)
	}

	baseTS := randomTimestamp()
	var tsAcc uint64
	var lastTicks int64
	var pauseOffset time.Duration // shifts pacing target after downtime to avoid a burst

	nextChurn := time.Time{}
	if cfg.Churn.Enabled {
		nextChurn = start.Add(randomDuration(rng, cfg.Churn.MinIntervalSec, cfg.Churn.MaxIntervalSec))
	}

	connect := func() (*gortsplib.Client, error) {
		proto := cfg.Transport
		c := &gortsplib.Client{Protocol: &proto}
		if err := c.StartRecording(cfg.URL, desc); err != nil {
			return nil, err
		}
		return c, nil
	}

	c, err := connect()
	if err != nil {
		res.Err = err
		return res
	}
	// Use a closure so the deferred close always targets the current client.
	defer func() { c.Close() }()

	reconnect := func(down time.Duration) bool {
		c.Close()
		res.Reconnects++
		if cfg.Stats != nil {
			cfg.Stats.Reconnects.Add(1)
		}
		if down > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(down):
			}
			pauseOffset += down
		}
		var err error
		c, err = connect()
		if err != nil {
			res.Err = err
			return false
		}
		nextChurn = time.Now().Add(randomDuration(rng, cfg.Churn.MinIntervalSec, cfg.Churn.MaxIntervalSec))
		return true
	}

	for cycle := 0; ; cycle++ {
		for _, au := range cfg.Source.AUs {
			if ctx.Err() != nil || (!deadline.IsZero() && !time.Now().Before(deadline)) {
				return res
			}

			if !nextChurn.IsZero() && !time.Now().Before(nextChurn) {
				if !reconnect(randomDuration(rng, cfg.Churn.MinDownSec, cfg.Churn.MaxDownSec)) {
					return res
				}
			}

			// Pace according to original media time, scaled by speed and shifted
			// by cumulative downtime.
			mediaTime := time.Duration(cycle)*cfg.Source.Duration + au.DTS
			target := start.Add(pauseOffset).Add(time.Duration(float64(mediaTime) / speed))
			if d := time.Until(target); d > 0 {
				timer := time.NewTimer(d)
				select {
				case <-ctx.Done():
					timer.Stop()
					return res
				case <-timer.C:
				}
			}

			// Apply fixed latency + random jitter.
			if cfg.Network.LatencyMs > 0 || cfg.Network.JitterMs > 0 {
				delay := time.Duration(cfg.Network.LatencyMs) * time.Millisecond
				if cfg.Network.JitterMs > 0 {
					delay += time.Duration(rng.Intn(cfg.Network.JitterMs*2+1)-cfg.Network.JitterMs) * time.Millisecond
				}
				if delay > 0 {
					select {
					case <-ctx.Done():
						return res
					case <-time.After(delay):
					}
				}
			}

			ticks := int64(au.DTS) * clockRate / int64(time.Second)
			tsAcc += uint64(ticks - lastTicks)
			lastTicks = ticks

			packets, err := rtpEnc.Encode(au.NALUs)
			if err != nil {
				res.Err = err
				return res
			}
			for _, pkt := range packets {
				// Random packet loss (skipping the write).
				if cfg.Network.LossPercent > 0 && rng.Float64()*100 < cfg.Network.LossPercent {
					res.DroppedPackets++
					if cfg.Stats != nil {
						cfg.Stats.Dropped.Add(1)
					}
					continue
				}

				limiter.wait(len(pkt.Payload) * 2) // RTP header + payload
				pkt.Timestamp = baseTS + uint32(tsAcc)
				if err := c.WritePacketRTP(desc.Medias[0], pkt); err != nil {
					// If churn is enabled, treat a write failure as a disconnect.
					if cfg.Churn.Enabled {
						if !reconnect(randomDuration(rng, cfg.Churn.MinDownSec, cfg.Churn.MaxDownSec)) {
							return res
						}
						break
					}
					res.Err = err
					return res
				}
				res.Bytes += uint64(len(pkt.Payload))
				if cfg.Stats != nil {
					cfg.Stats.Bytes.Add(uint64(len(pkt.Payload)))
				}
			}
			res.Frames++
			if cfg.Stats != nil {
				cfg.Stats.Frames.Add(1)
			}
		}
		tsAcc += uint64(cfg.Source.Duration) * clockRate / uint64(time.Second)
		lastTicks = 0
	}
}

func randomBytes4() []byte {
	b := make([]byte, 4)
	_, _ = crand.Read(b)
	return b
}
