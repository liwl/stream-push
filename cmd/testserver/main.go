// Command testserver is a minimal multi-path RTSP server used for local
// self-tests of stream-push. It accepts H.264 pushes and re-serves them.
package main

import (
	"flag"
	"log"
	"sync"

	"github.com/pion/rtp"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
)

type streamState struct {
	stream    *gortsplib.ServerStream
	publisher *gortsplib.ServerSession
}

type handler struct {
	server *gortsplib.Server
	mutex  sync.RWMutex
	paths  map[string]*streamState
}

func (h *handler) OnConnOpen(_ *gortsplib.ServerHandlerOnConnOpenCtx)  {}
func (h *handler) OnConnClose(_ *gortsplib.ServerHandlerOnConnCloseCtx) {}
func (h *handler) OnSessionOpen(_ *gortsplib.ServerHandlerOnSessionOpenCtx) {}

func (h *handler) OnSessionClose(ctx *gortsplib.ServerHandlerOnSessionCloseCtx) {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	for path, st := range h.paths {
		if st.publisher == ctx.Session {
			st.stream.Close()
			delete(h.paths, path)
			log.Printf("[server] publisher gone: %s", path)
		}
	}
}

func (h *handler) OnDescribe(ctx *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	h.mutex.RLock()
	defer h.mutex.RUnlock()
	st, ok := h.paths[ctx.Path]
	if !ok {
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, st.stream, nil
}

func (h *handler) OnAnnounce(ctx *gortsplib.ServerHandlerOnAnnounceCtx) (*base.Response, error) {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	if old, ok := h.paths[ctx.Path]; ok {
		old.stream.Close()
		old.publisher.Close()
	}
	st := &streamState{stream: &gortsplib.ServerStream{Server: h.server, Desc: ctx.Description}}
	if err := st.stream.Initialize(); err != nil {
		return &base.Response{StatusCode: base.StatusInternalServerError}, err
	}
	st.publisher = ctx.Session
	h.paths[ctx.Path] = st
	log.Printf("[server] publish: %s", ctx.Path)
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func (h *handler) OnSetup(ctx *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	if ctx.Session.State() == gortsplib.ServerSessionStatePreRecord {
		return &base.Response{StatusCode: base.StatusOK}, nil, nil
	}
	h.mutex.RLock()
	defer h.mutex.RUnlock()
	st, ok := h.paths[ctx.Path]
	if !ok {
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, st.stream, nil
}

func (h *handler) OnPlay(_ *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func (h *handler) OnRecord(ctx *gortsplib.ServerHandlerOnRecordCtx) (*base.Response, error) {
	h.mutex.RLock()
	st, ok := h.paths[ctx.Request.URL.Path]
	h.mutex.RUnlock()
	if !ok {
		return &base.Response{StatusCode: base.StatusNotFound}, nil
	}
	ctx.Session.OnPacketRTPAny(func(medi *description.Media, _ format.Format, pkt *rtp.Packet) {
		if err := st.stream.WritePacketRTP(medi, pkt); err != nil {
			log.Printf("[server] route err: %v", err)
		}
	})
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func main() {
	addr := flag.String("addr", ":8554", "RTSP listen address")
	flag.Parse()

	h := &handler{paths: make(map[string]*streamState)}
	h.server = &gortsplib.Server{
		Handler:           h,
		RTSPAddress:       *addr,
		UDPRTPAddress:     ":8000",
		UDPRTCPAddress:    ":8001",
		MulticastIPRange:  "224.1.0.0/16",
		MulticastRTPPort:  8002,
		MulticastRTCPPort: 8003,
	}
	log.Printf("test RTSP server listening on %s", *addr)
	panic(h.server.StartAndWait())
}
