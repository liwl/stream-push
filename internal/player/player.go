// Package player implements RTSP pull-side load testing with real RTP
// sequence analysis (true packet loss) and RFC 3550 jitter calculation.
package player

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"
)

const clockRate = 90000

// LiveStats is a shared, atomic counter set for live progress reporting.
type LiveStats struct {
	Packets  atomic.Uint64
	Bytes    atomic.Uint64
	Lost     atomic.Uint64
	Players  atomic.Uint64
	FirstOK  atomic.Uint64
}

type Config struct {
	URL       string
	Transport gortsplib.Protocol
	Duration  time.Duration // 0 = run until ctx is cancelled
	Stats     *LiveStats
}

type Result struct {
	URL           string
	ConnectMs     int64   // time from start to session established
	FirstPacketMs int64   // time from start to first RTP packet
	Packets       uint64
	Bytes         uint64
	LostPackets   uint64  // RTP sequence gaps
	JitterMs      float64 // RFC 3550 interarrival jitter, in ms
	Elapsed       time.Duration
	Err           error
}

// Run opens one RTSP play session and analyzes the incoming RTP stream.
func Run(ctx context.Context, cfg Config) (res Result) {
	res = Result{URL: cfg.URL}
	start := time.Now()
	defer func() { res.Elapsed = time.Since(start) }()

	u, err := base.ParseURL(cfg.URL)
	if err != nil {
		res.Err = err
		return res
	}

	proto := cfg.Transport
	c := &gortsplib.Client{
		Scheme:   u.Scheme,
		Host:     u.Host,
		Protocol: &proto,
	}
	if err := c.Start(); err != nil {
		res.Err = err
		return res
	}
	defer c.Close()

	desc, _, err := c.Describe(u)
	if err != nil {
		res.Err = err
		return res
	}

	var forma *format.H264
	medi := desc.FindFormat(&forma)
	if medi == nil {
		res.Err = errNoH264
		return res
	}

	rtpDec, err := forma.CreateDecoder()
	if err != nil {
		res.Err = err
		return res
	}

	if _, err := c.Setup(desc.BaseURL, medi, 0, 0); err != nil {
		res.Err = err
		return res
	}

	// Stats for this session.
	var lastSeq uint16
	var hasSeq bool
	var lastTransit int64
	var jitter float64
	var packets, bytes, lost uint64
	var firstPktMs int64

	c.OnPacketRTP(medi, forma, func(pkt *rtp.Packet) {
		arrival := time.Since(start)

		if packets == 0 {
			firstPktMs = arrival.Milliseconds()
			if cfg.Stats != nil {
				cfg.Stats.FirstOK.Add(1)
			}
		}
		packets++
		bytes += uint64(len(pkt.Payload))

		// True loss via RTP sequence gaps.
		if hasSeq {
			expected := lastSeq + 1
			if pkt.SequenceNumber != expected {
				gap := int(pkt.SequenceNumber) - int(expected)
				if gap < 0 {
					gap += 65536 // wrap-around
				}
				lost += uint64(gap)
				if cfg.Stats != nil {
					cfg.Stats.Lost.Add(uint64(gap))
				}
			}
		}
		lastSeq = pkt.SequenceNumber
		hasSeq = true

		// RFC 3550 interarrival jitter.
		arrivalTicks := int64(arrival.Nanoseconds()) * clockRate / int64(time.Second)
		transit := arrivalTicks - int64(pkt.Timestamp)
		if lastTransit != 0 {
			d := transit - lastTransit
			if d < 0 {
				d = -d
			}
			jitter += (float64(d) - jitter) / 16
		}
		lastTransit = transit

		// Drain decoder so RTP -> NALU parsing stays in sync (we don't decode).
		_, _ = rtpDec.Decode(pkt)

		if cfg.Stats != nil {
			cfg.Stats.Packets.Add(1)
			cfg.Stats.Bytes.Add(uint64(len(pkt.Payload)))
		}
	})

	if _, err := c.Play(nil); err != nil {
		res.Err = err
		return res
	}
	res.ConnectMs = time.Since(start).Milliseconds()
	if cfg.Stats != nil {
		cfg.Stats.Players.Add(1)
	}

	// Run until cancelled or duration elapses.
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()

	deadline := time.Time{}
	if cfg.Duration > 0 {
		deadline = start.Add(cfg.Duration)
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	if cfg.Duration > 0 {
		timer.Reset(time.Until(deadline))
	}

	select {
	case <-ctx.Done():
	case <-timer.C:
	case err := <-done:
		// EOF is a normal end-of-stream (publisher stopped), not a failure.
		if err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
			res.Err = err
		}
	}

	res.Packets = packets
	res.Bytes = bytes
	res.LostPackets = lost
	res.FirstPacketMs = firstPktMs
	if jitter > 0 {
		res.JitterMs = jitter / clockRate * 1000
	}
	return res
}

type errString string

func (e errString) Error() string { return string(e) }

const errNoH264 = errString("no H264 media found in stream")
