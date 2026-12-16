package terminal

import (
	"context"
	"encoding/binary"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	remoteWatchSeed    = 16 * 1024
	remoteWatchFrame   = 32 * 1024
	remoteWatchViewers = 4
)

type remoteWatchDemand struct {
	Generation uint64 `json:"generation"`
	Active     bool   `json:"active"`
}

// RemoteWatch relays only live output. When no browser is watching, the
// runner retains its usual local scrollback and sends no PTY output here.
type RemoteWatch struct {
	mu      sync.Mutex
	sources map[string]*remoteWatchSource
	closing bool
}

type remoteWatchSource struct {
	mu         sync.Mutex
	viewers    map[*remoteWatchViewer]struct{}
	history    *ringBuffer
	generation uint64
	changed    chan struct{}
	stop       chan struct{}
	closed     bool
}

type remoteWatchViewer struct {
	output chan []byte
	done   chan struct{}
}

func (r *RemoteWatch) source(attemptID string) *remoteWatchSource {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sources[attemptID]
}

func (r *RemoteWatch) Available(attemptID string) bool {
	return r.source(attemptID) != nil
}

func (r *RemoteWatch) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closing {
		r.closing = true
		for _, source := range r.sources {
			close(source.stop)
		}
	}
}

func (s *remoteWatchSource) subscribe() (*remoteWatchViewer, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(s.viewers) >= remoteWatchViewers {
		return nil, nil
	}
	if len(s.viewers) == 0 {
		s.generation++
		s.signal()
	}
	v := &remoteWatchViewer{output: make(chan []byte, 32), done: make(chan struct{})}
	s.viewers[v] = struct{}{}
	return v, s.history.Bytes()
}

// Must be called with the source lock held.
func (s *remoteWatchSource) signal() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *remoteWatchSource) remove(v *remoteWatchViewer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(v)
}

func (s *remoteWatchSource) removeLocked(v *remoteWatchViewer) {
	if _, ok := s.viewers[v]; !ok {
		return
	}
	delete(s.viewers, v)
	close(v.done)
	if len(s.viewers) == 0 {
		s.history = newRingBuffer(remoteWatchSeed)
		s.signal()
	}
}

func (s *remoteWatchSource) demand() remoteWatchDemand {
	s.mu.Lock()
	defer s.mu.Unlock()
	return remoteWatchDemand{Generation: s.generation, Active: len(s.viewers) > 0}
}

func (s *remoteWatchSource) broadcast(generation uint64, frame []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && generation == s.generation && len(s.viewers) > 0 {
		_, _ = s.history.Write(frame)
		for viewer := range s.viewers {
			select {
			case viewer.output <- frame:
			default:
				// A skipped VT sequence can corrupt a screen. Detach a
				// slow viewer so its next connection starts with a seed.
				s.removeLocked(viewer)
			}
		}
	}
}

var remoteWatchRunnerUpgrader = websocket.Upgrader{HandshakeTimeout: 5 * time.Second}

// AcceptRunner takes a trusted, attempt-scoped outbound runner connection.
func (r *RemoteWatch) AcceptRunner(w http.ResponseWriter, req *http.Request, attemptID string, stillActive func(context.Context) bool) {
	s := &remoteWatchSource{
		viewers: make(map[*remoteWatchViewer]struct{}),
		history: newRingBuffer(remoteWatchSeed),
		changed: make(chan struct{}, 1),
		stop:    make(chan struct{}),
	}
	r.mu.Lock()
	if r.closing || r.sources[attemptID] != nil {
		r.mu.Unlock()
		http.Error(w, "Terminal relay already connected", http.StatusConflict)
		return
	}
	r.mu.Unlock()
	conn, err := remoteWatchRunnerUpgrader.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	r.mu.Lock()
	if r.closing || r.sources[attemptID] != nil {
		r.mu.Unlock()
		return
	}
	if r.sources == nil {
		r.sources = make(map[string]*remoteWatchSource)
	}
	r.sources[attemptID] = s
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.sources, attemptID)
		r.mu.Unlock()
		s.mu.Lock()
		s.closed = true
		for viewer := range s.viewers {
			s.removeLocked(viewer)
		}
		s.mu.Unlock()
	}()

	// The request middleware bounds the HTTP handshake. After upgrade, the
	// WebSocket heartbeat and the attempt lease govern the stream's lifetime.
	ctx, cancel := context.WithCancel(context.WithoutCancel(req.Context()))
	defer cancel()
	conn.SetReadLimit(remoteWatchFrame + 8)
	setRemoteWatchReadDeadline(conn)
	go func() {
		defer conn.Close()
		tick := time.NewTicker(defaultPingInterval)
		defer tick.Stop()
		var current remoteWatchDemand
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stop:
				return
			case <-s.changed:
				next := s.demand()
				if next == current {
					continue
				}
				_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
				if err := conn.WriteJSON(next); err != nil {
					return
				}
				current = next
			case <-tick.C:
				if !stillActive(ctx) || !pingRemoteWatch(conn) {
					return
				}
			}
		}
	}()
	for {
		kind, frame, err := conn.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage || len(frame) <= 8 {
			return
		}
		s.broadcast(binary.BigEndian.Uint64(frame), frame[8:])
	}
}

func setRemoteWatchReadDeadline(conn *websocket.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})
}

func pingRemoteWatch(conn *websocket.Conn) bool {
	return conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)) == nil
}

// ServeRemoteWatch uses the browser terminal's existing authenticated upgrade
// and output protocol. Browser input, resize and takeover are never forwarded.
func (h *Handler) ServeRemoteWatch(w http.ResponseWriter, req *http.Request, r *RemoteWatch, taskID, attemptID string) {
	if err := h.validateRequestAuth(req, false); err != nil {
		http.Error(w, "Sign in to Cuan to open the terminal", http.StatusUnauthorized)
		return
	}
	s := r.source(attemptID)
	if s == nil {
		http.Error(w, "No live session. Open saved output.", http.StatusNotFound)
		return
	}
	if !websocket.IsWebSocketUpgrade(req) {
		// The browser also probes availability with plain GET. Only an
		// actual WebSocket viewer should turn on the runner's output.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	viewer, history := s.subscribe()
	if viewer == nil {
		http.Error(w, "Live terminal cannot accept another viewer.", http.StatusServiceUnavailable)
		return
	}
	defer s.remove(viewer)
	conn, err := h.upgrader.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	conn.SetReadLimit(16 * 1024)
	setRemoteWatchReadDeadline(conn)
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
	if err := conn.WriteJSON(TerminalMessage{Type: "connected", Session: "runner-sess-" + attemptID, TaskID: taskID, Mode: string(ModeWatch), ReadOnly: true}); err != nil {
		return
	}
	if len(history) > 0 && req.URL.Query().Get("skip_seed") != "1" {
		if err := conn.WriteMessage(websocket.BinaryMessage, SanitizePTYReplay(history, remoteWatchSeed)); err != nil {
			return
		}
	}
	tick := time.NewTicker(defaultPingInterval)
	defer tick.Stop()
	for {
		select {
		case <-closed:
			return
		case <-viewer.done:
			return
		case data := <-viewer.output:
			_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
				return
			}
		case <-tick.C:
			if !pingRemoteWatch(conn) {
				return
			}
		}
	}
}
