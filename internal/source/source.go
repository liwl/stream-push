// Package source loads a pre-encoded H.264 MPEG-TS file into memory and
// exposes its access units so many publishers can share the same frames.
package source

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts"
	tscodecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts/codecs"
)

// AU is one H.264 access unit (a group of NALUs sharing a timestamp).
type AU struct {
	NALUs [][]byte
	DTS   time.Duration // relative to the first access unit
}

// Source is a decoded, in-memory copy of the test video.
type Source struct {
	AUs      []AU
	Duration time.Duration
	SPS      []byte
	PPS      []byte
	Path     string
}

func findH264Track(r *mpegts.Reader) (*mpegts.Track, error) {
	for _, t := range r.Tracks() {
		if _, ok := t.Codec.(*tscodecs.H264); ok {
			return t, nil
		}
	}
	return nil, fmt.Errorf("H264 track not found in %s", "MPEG-TS source")
}

// Load reads the whole TS file once. Buffers are copied because the MPEG-TS
// reader reuses them between calls.
func Load(path string) (*Source, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	r := &mpegts.Reader{R: f}
	if err := r.Initialize(); err != nil {
		return nil, fmt.Errorf("initialize TS reader: %w", err)
	}

	track, err := findH264Track(r)
	if err != nil {
		return nil, err
	}

	dec := &mpegts.TimeDecoder{}
	dec.Initialize()

	src := &Source{Path: path}
	var firstDTS *int64
	var lastTicks int64

	r.OnDataH264(track, func(pts, dts int64, au [][]byte) error {
		dts = dec.Decode(dts)
		dec.Decode(pts) // keep decoder state consistent

		if firstDTS == nil {
			v := dts
			firstDTS = &v
		}
		rel := dts - *firstDTS

		nals := make([][]byte, len(au))
		for i, n := range au {
			nals[i] = append([]byte(nil), n...)
			if len(n) > 1 {
				switch n[0] & 0x1f {
				case 7:
					src.SPS = append([]byte(nil), n...)
				case 8:
					src.PPS = append([]byte(nil), n...)
				}
			}
		}

		src.AUs = append(src.AUs, AU{
			NALUs: nals,
			DTS:   time.Duration(rel) * time.Second / 90000,
		})
		lastTicks = rel
		return nil
	})

	for {
		err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read TS: %w", err)
		}
	}

	if len(src.AUs) == 0 {
		return nil, fmt.Errorf("no H264 access units found in %s", path)
	}
	src.Duration = time.Duration(lastTicks)*time.Second/90000 + 40*time.Millisecond
	return src, nil
}
