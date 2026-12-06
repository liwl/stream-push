// Package report writes a JSON + HTML summary of a stress-test run.
package report

import (
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"time"

	"stream-push/internal/player"
	"stream-push/internal/pusher"
	"stream-push/internal/verify"
)

type StreamResult struct {
	Index          int         `json:"index"`
	URL            string      `json:"url"`
	Frames         uint64      `json:"frames"`
	Bytes          uint64      `json:"bytes"`
	Reconnects     uint64      `json:"reconnects"`
	DroppedPackets uint64      `json:"dropped_packets"`
	ElapsedMs      int64       `json:"elapsed_ms"`
	PushError      string      `json:"push_error,omitempty"`
	Shot           *ShotResult `json:"shot,omitempty"`
}

type ShotResult struct {
	OK        bool   `json:"ok"`
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
	ElapsedMs int64  `json:"elapsed_ms"`
	FileSize  int64  `json:"file_size"`
}

// PlayResult is the per-player pull-side outcome.
type PlayResult struct {
	Index         int     `json:"index"`
	URL           string  `json:"url"`
	ConnectMs     int64   `json:"connect_ms"`
	FirstPacketMs int64   `json:"first_packet_ms"`
	Packets       uint64  `json:"packets"`
	Bytes         uint64  `json:"bytes"`
	LostPackets   uint64  `json:"lost_packets"`
	JitterMs      float64 `json:"jitter_ms"`
	Error         string  `json:"error,omitempty"`
}

// Percentiles summarizes latency samples as P50/P95/P99.
type Percentiles struct {
	P50 int64 `json:"p50"`
	P95 int64 `json:"p95"`
	P99 int64 `json:"p99"`
	Max int64 `json:"max"`
}

func percentiles(samples []int64) Percentiles {
	if len(samples) == 0 {
		return Percentiles{}
	}
	s := append([]int64(nil), samples...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	pick := func(q float64) int64 {
		idx := int(q * float64(len(s)))
		if idx >= len(s) {
			idx = len(s) - 1
		}
		return s[idx]
	}
	return Percentiles{P50: pick(0.50), P95: pick(0.95), P99: pick(0.99), Max: s[len(s)-1]}
}

type Summary struct {
	TotalStreams   int          `json:"total_streams"`
	PushSucceeded  int          `json:"push_succeeded"`
	ShotSucceeded  int          `json:"shot_succeeded"`
	TotalFrames    uint64       `json:"total_frames"`
	TotalBytes     uint64       `json:"total_bytes"`
	TotalReconnects uint64      `json:"total_reconnects"`
	TotalDropped   uint64       `json:"total_dropped"`
	AvgBitrateKbps float64      `json:"avg_bitrate_kbps"`
	DurationSec    float64      `json:"duration_sec"`
	GeneratedAt    string       `json:"generated_at"`

	// Pull-side
	TotalPlayers   int          `json:"total_players"`
	PlaySucceeded  int          `json:"play_succeeded"`
	PlayPackets    uint64       `json:"play_packets"`
	PlayLost       uint64       `json:"play_lost"`
	PlayBytes      uint64       `json:"play_bytes"`
	LossRatePct    float64      `json:"loss_rate_pct"`
	AvgJitterMs    float64      `json:"avg_jitter_ms"`
	ConnectMs      Percentiles  `json:"connect_ms"`
	FirstPacketMs  Percentiles  `json:"first_packet_ms"`
}

type Report struct {
	Summary Summary        `json:"summary"`
	Streams []StreamResult `json:"streams"`
	Players []PlayResult   `json:"players,omitempty"`
	Source  string         `json:"source"`
}

// Build assembles a report from raw push and verify results.
func Build(source string, pushes []pusher.Result, shots []verify.Result, plays []player.Result, duration time.Duration) Report {
	r := Report{
		Source:  source,
		Streams: make([]StreamResult, 0, len(pushes)),
		Players: make([]PlayResult, 0, len(plays)),
	}

	var totalFrames, totalBytes, totalReconnects, totalDropped uint64
	var elapsedSum time.Duration
	var connectSamples []int64
	for i, p := range pushes {
		sr := StreamResult{
			Index:          i,
			URL:            p.URL,
			Frames:         p.Frames,
			Bytes:          p.Bytes,
			Reconnects:     p.Reconnects,
			DroppedPackets: p.DroppedPackets,
			ElapsedMs:      p.Elapsed.Milliseconds(),
		}
		if p.Err != nil {
			sr.PushError = p.Err.Error()
		} else {
			r.Summary.PushSucceeded++
		}
		if i < len(shots) {
			s := shots[i]
			sr.Shot = &ShotResult{
				OK:        s.OK,
				Output:    s.Output,
				ElapsedMs: s.Elapsed.Milliseconds(),
				FileSize:  s.FileSize,
			}
			if s.Err != nil {
				sr.Shot.Error = s.Err.Error()
			}
			if s.OK {
				r.Summary.ShotSucceeded++
			}
		}
		totalFrames += p.Frames
		totalBytes += p.Bytes
		totalReconnects += p.Reconnects
		totalDropped += p.DroppedPackets
		elapsedSum += p.Elapsed
		r.Streams = append(r.Streams, sr)
	}

	r.Summary.TotalStreams = len(pushes)
	r.Summary.TotalFrames = totalFrames
	r.Summary.TotalBytes = totalBytes
	r.Summary.TotalReconnects = totalReconnects
	r.Summary.TotalDropped = totalDropped
	r.Summary.DurationSec = duration.Seconds()
	if len(pushes) > 0 && elapsedSum > 0 {
		avg := elapsedSum / time.Duration(len(pushes))
		if avg > 0 {
			r.Summary.AvgBitrateKbps = float64(totalBytes) * 8 / 1000 / (avg.Seconds() * float64(len(pushes)))
		}
	}

	// Pull-side aggregation.
	var firstSamples []int64
	var playPackets, playLost, playBytes uint64
	var jitterSum float64
	var jitterN int
	for i, pl := range plays {
		pr := PlayResult{
			Index:         i,
			URL:           pl.URL,
			ConnectMs:     pl.ConnectMs,
			FirstPacketMs: pl.FirstPacketMs,
			Packets:       pl.Packets,
			Bytes:         pl.Bytes,
			LostPackets:   pl.LostPackets,
			JitterMs:      pl.JitterMs,
		}
		if pl.Err != nil {
			pr.Error = pl.Err.Error()
		} else {
			r.Summary.PlaySucceeded++
		}
		if pl.ConnectMs > 0 {
			connectSamples = append(connectSamples, pl.ConnectMs)
		}
		if pl.FirstPacketMs > 0 {
			firstSamples = append(firstSamples, pl.FirstPacketMs)
		}
		playPackets += pl.Packets
		playLost += pl.LostPackets
		playBytes += pl.Bytes
		if pl.JitterMs > 0 {
			jitterSum += pl.JitterMs
			jitterN++
		}
		r.Players = append(r.Players, pr)
	}

	r.Summary.TotalPlayers = len(plays)
	r.Summary.PlayPackets = playPackets
	r.Summary.PlayLost = playLost
	r.Summary.PlayBytes = playBytes
	if playPackets+playLost > 0 {
		r.Summary.LossRatePct = float64(playLost) / float64(playPackets+playLost) * 100
	}
	if jitterN > 0 {
		r.Summary.AvgJitterMs = jitterSum / float64(jitterN)
	}
	r.Summary.ConnectMs = percentiles(connectSamples)
	r.Summary.FirstPacketMs = percentiles(firstSamples)

	r.Summary.GeneratedAt = time.Now().Format(time.RFC3339)
	return r
}

// Write saves report.json and report.html into outDir.
func Write(outDir string, r Report) error {
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return err
	}

	jsonData, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, "report.json"), jsonData, 0644); err != nil {
		return err
	}

	tmpl := template.Must(template.New("report").Parse(htmlTemplate))
	f, err := os.Create(filepath.Join(outDir, "report.html"))
	if err != nil {
		return err
	}
	defer f.Close()
	if err := tmpl.Execute(f, r); err != nil {
		return fmt.Errorf("render html: %w", err)
	}
	return nil
}

const htmlTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<title>RTSP 推流压测报告</title>
<style>
body{font-family:system-ui,-apple-system,"Segoe UI",sans-serif;margin:0;padding:32px;background:#f5f6f8;color:#222}
h1{font-size:22px;margin:0 0 8px}
.meta{color:#666;font-size:13px;margin-bottom:24px}
.cards{display:flex;gap:16px;flex-wrap:wrap;margin-bottom:28px}
.card{background:#fff;border:1px solid #e2e5ea;border-radius:10px;padding:16px 22px;min-width:140px}
.card .v{font-size:26px;font-weight:600}
.card .l{font-size:12px;color:#777;margin-top:4px}
.ok{color:#1a8b4a}.bad{color:#c0392b}
table{border-collapse:collapse;width:100%;background:#fff;border:1px solid #e2e5ea;border-radius:10px;overflow:hidden;font-size:13px}
th,td{padding:9px 12px;text-align:left;border-bottom:1px solid #eef0f3}
th{background:#fafbfc;font-weight:600;color:#555}
tr:last-child td{border-bottom:none}
.shots{display:grid;grid-template-columns:repeat(auto-fill,minmax(240px,1fr));gap:14px;margin-top:24px}
.shot{background:#fff;border:1px solid #e2e5ea;border-radius:10px;overflow:hidden}
.shot img{width:100%;display:block;background:#000}
.shot .cap{padding:8px 10px;font-size:12px;color:#555;word-break:break-all}
.err{color:#c0392b;font-size:12px;padding:6px 10px}
h2{font-size:16px;margin:28px 0 12px}
</style>
</head>
<body>
<h1>RTSP 推流压测报告</h1>
<div class="meta">生成时间：{{.Summary.GeneratedAt}}　·　素材：{{.Source}}</div>
<div class="cards">
<div class="card"><div class="v">{{.Summary.TotalStreams}}</div><div class="l">推流总数</div></div>
<div class="card"><div class="v ok">{{.Summary.PushSucceeded}}</div><div class="l">推流成功</div></div>
<div class="card"><div class="v ok">{{.Summary.ShotSucceeded}}</div><div class="l">截图验证成功</div></div>
<div class="card"><div class="v">{{.Summary.TotalFrames}}</div><div class="l">总帧数</div></div>
<div class="card"><div class="v">{{printf "%.1f" .Summary.AvgBitrateKbps}}</div><div class="l">平均码率 kbps</div></div>
<div class="card"><div class="v">{{.Summary.TotalReconnects}}</div><div class="l">总重连次数</div></div>
<div class="card"><div class="v">{{.Summary.TotalDropped}}</div><div class="l">丢弃包数</div></div>
</div>
{{if .Players}}
<h2>拉流侧压测</h2>
<div class="cards">
<div class="card"><div class="v">{{.Summary.TotalPlayers}}</div><div class="l">拉流端总数</div></div>
<div class="card"><div class="v ok">{{.Summary.PlaySucceeded}}</div><div class="l">拉流成功</div></div>
<div class="card"><div class="v">{{.Summary.PlayPackets}}</div><div class="l">收到包数</div></div>
<div class="card"><div class="v">{{printf "%.3f" .Summary.LossRatePct}}%</div><div class="l">真实丢包率</div></div>
<div class="card"><div class="v">{{printf "%.2f" .Summary.AvgJitterMs}} ms</div><div class="l">平均抖动</div></div>
</div>
<div class="cards">
<div class="card"><div class="v">{{.Summary.ConnectMs.P50}} / {{.Summary.ConnectMs.P95}} / {{.Summary.ConnectMs.P99}}</div><div class="l">建连耗时 P50/P95/P99 (ms)</div></div>
<div class="card"><div class="v">{{.Summary.FirstPacketMs.P50}} / {{.Summary.FirstPacketMs.P95}} / {{.Summary.FirstPacketMs.P99}}</div><div class="l">首包耗时 P50/P95/P99 (ms)</div></div>
</div>
<table>
<tr><th>#</th><th>流地址</th><th>建连 ms</th><th>首包 ms</th><th>包数</th><th>丢包</th><th>抖动 ms</th><th>状态</th></tr>
{{range .Players}}
<tr>
<td>{{.Index}}</td>
<td>{{.URL}}</td>
<td>{{.ConnectMs}}</td>
<td>{{.FirstPacketMs}}</td>
<td>{{.Packets}}</td>
<td>{{.LostPackets}}</td>
<td>{{printf "%.2f" .JitterMs}}</td>
<td>{{if .Error}}<span class="bad">{{.Error}}</span>{{else}}<span class="ok">OK</span>{{end}}</td>
</tr>
{{end}}
</table>
{{end}}
<h2>逐路明细</h2>
<table>
<tr><th>#</th><th>流地址</th><th>帧数</th><th>字节</th><th>重连</th><th>丢包</th><th>时长</th><th>推流</th><th>截图</th></tr>
{{range .Streams}}
<tr>
<td>{{.Index}}</td>
<td>{{.URL}}</td>
<td>{{.Frames}}</td>
<td>{{.Bytes}}</td>
<td>{{.Reconnects}}</td>
<td>{{.DroppedPackets}}</td>
<td>{{.ElapsedMs}} ms</td>
<td>{{if .PushError}}<span class="bad">{{.PushError}}</span>{{else}}<span class="ok">OK</span>{{end}}</td>
<td>{{if .Shot}}{{if .Shot.OK}}<span class="ok">OK</span>{{else}}<span class="bad">失败</span>{{end}}{{else}}-{{end}}</td>
</tr>
{{end}}
</table>
<h2>截图回验</h2>
<div class="shots">
{{range .Streams}}{{if .Shot}}{{if .Shot.OK}}
<div class="shot">
<img src="{{.Shot.Output}}" alt="stream {{.Index}}">
<div class="cap">{{.URL}}</div>
</div>
{{else}}
<div class="shot"><div class="err">{{.URL}}<br>{{.Shot.Error}}</div></div>
{{end}}{{end}}{{end}}
</div>
</body>
</html>
`
