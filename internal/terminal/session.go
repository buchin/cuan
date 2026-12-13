package terminal

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Mode represents the client or session operational mode.
type Mode string

const (
	ModeWatch       Mode = "watch"       // Read-only live output stream
	ModeInteractive Mode = "interactive" // Bidirectional PTY (stdin + stdout/stderr + resize)
)

var (
	ErrReadOnlySession = errors.New("terminal is in watch mode (read-only); take over to send input")
	ErrSessionClosed   = errors.New("terminal session is closed")
)

// Subscriber represents a client receiver connected to a terminal session.
type Subscriber struct {
	ID        string
	Mode      Mode
	SendChan  chan []byte
	CloseChan chan struct{}
}

// Session manages an active PTY process, historical output buffer, and client subscribers.
type Session struct {
	id            string
	taskID        string
	pty           *PTYProcess
	defaultMode   Mode
	createdAt     time.Time
	lastActivity  time.Time
	lastInput     time.Time
	mu            sync.RWMutex
	subscribers   map[string]*Subscriber
	historyBuffer *ringBuffer
	closed        bool
	isPersistent  bool
	closeChan     chan struct{}
	onEmpty       func(s *Session)
	onOutput      func([]byte)
	readerDone    chan struct{}
	// screenAddressed records that the program draws with absolute cursor
	// movement, i.e. it replaces its viewport rather than appending to it.
	screenAddressed bool
	// redrawsInPlace records that the program rewrites lines it already
	// printed, i.e. it is a TUI whose screen cannot be rebuilt by replaying raw
	// bytes.
	redrawsInPlace bool
	// repaintMu serializes forced repaints so overlapping attach requests
	// cannot interleave their width changes.
	repaintMu sync.Mutex
	// launchGitEnabled records whether this session was spawned with the
	// Owner-authorized Git tools approved (Codex project terminals only).
	// Launch capabilities are frozen into the agent process, so a session
	// spawned before those approvals existed can never gain them in place.
	launchGitEnabled bool
}

// NewSession creates and starts a managed terminal session for a spawned PTY process.
func NewSession(id, taskID string, proc *PTYProcess, defaultMode Mode, output ...func([]byte)) *Session {
	if defaultMode == "" {
		defaultMode = ModeInteractive
	}

	s := &Session{
		id:            id,
		taskID:        taskID,
		pty:           proc,
		defaultMode:   defaultMode,
		createdAt:     time.Now().UTC(),
		lastActivity:  time.Now().UTC(),
		subscribers:   make(map[string]*Subscriber),
		historyBuffer: newRingBuffer(256 * 1024), // 256 KB scrollback retention
		closeChan:     make(chan struct{}),
	}

	s.readerDone = make(chan struct{})
	if len(output) > 0 {
		s.onOutput = output[0]
	}
	// Start background reader loop pumping PTY output to all subscribers
	go s.readPump()

	return s
}

// ID returns the unique session ID.
func (s *Session) ID() string {
	return s.id
}

// TaskID returns the associated task ID.
func (s *Session) TaskID() string {
	return s.taskID
}

// PTY returns the underlying PTYProcess.
func (s *Session) PTY() *PTYProcess {
	return s.pty
}

// CreatedAt returns the session spawn timestamp.
func (s *Session) CreatedAt() time.Time {
	return s.createdAt
}

// LastActivity returns the last interaction timestamp.
func (s *Session) LastActivity() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastActivity
}

// SetOnEmpty sets a callback triggered when all subscribers disconnect.
func (s *Session) SetOnEmpty(fn func(s *Session)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onEmpty = fn
}

// IsPersistent returns whether this session should outlive client disconnects.
func (s *Session) IsPersistent() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isPersistent
}

// SetPersistent configures whether this session should persist when clients disconnect.
func (s *Session) SetPersistent(p bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.isPersistent = p
}

// SetLaunchGitEnabled records whether the session was launched with the
// authorized Codex Git tools approved.
func (s *Session) SetLaunchGitEnabled(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.launchGitEnabled = enabled
}

// LaunchGitEnabled reports whether the session was launched with the
// authorized Codex Git tools approved.
func (s *Session) LaunchGitEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.launchGitEnabled
}

// Subscribe registers a new subscriber to receive output stream.
// It immediately pushes bounded historical terminal history (up to DefaultAttachSeedMaxBytes) to the subscriber.
func (s *Session) Subscribe(subID string, clientMode Mode) (*Subscriber, []byte, error) {
	return s.SubscribeWithSeedCap(subID, clientMode, DefaultAttachSeedMaxBytes)
}

// SubscribeWithSeedCap registers a new subscriber with a configurable history seed cap in bytes.
// If maxBytes <= 0, DefaultAttachSeedMaxBytes is used.
// A subscriber that falls a single chunk behind is detached permanently, because
// a resumed viewer would replay a corrupted screen. That is the right rule for a
// browser screen, which redraws from a full replay.
//
// It is the wrong rule for the runner's diagnostic logger. A redrawing TUI emits
// thousands of small frames, so a busy host dropped every log subscriber within
// seconds of the first turn: production attempt att_68944eb1 reported "Diagnostic
// log viewer fell behind and detached" and then persisted nothing for the rest of
// a working run, which is exactly the "terminal looks dead" symptom. Logs are
// append-only text and tolerate a delay, so give that consumer far more room.
const (
	subscriberSendBuffer = 256
	loggerSendBuffer     = 8192
)

// loggerBlocked reports a subscriber that must not be dropped for being briefly
// slow: the diagnostic log writer only appends, so late delivery is still correct.
func loggerBlocked(subID string) bool {
	return strings.HasPrefix(subID, "logger-")
}

func (s *Session) SubscribeWithSeedCap(subID string, clientMode Mode, maxBytes int) (*Subscriber, []byte, error) {
	buffer := subscriberSendBuffer
	if loggerBlocked(subID) {
		buffer = loggerSendBuffer
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil, nil, ErrSessionClosed
	}

	if clientMode == "" {
		clientMode = s.defaultMode
	}

	sub := &Subscriber{
		ID:        subID,
		Mode:      clientMode,
		SendChan:  make(chan []byte, buffer),
		CloseChan: make(chan struct{}),
	}

	s.subscribers[subID] = sub
	s.lastActivity = time.Now().UTC()

	// Snapshot historical buffer for the new client, bounded & sanitized for instant reload
	rawHistory := s.historyBuffer.Bytes()
	history := SanitizePTYReplay(rawHistory, maxBytes)

	return sub, history, nil
}

// RawHistory returns the complete unbounded historical buffer.
func (s *Session) RawHistory() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.historyBuffer == nil {
		return nil
	}
	return s.historyBuffer.Bytes()
}

// NudgeRepaint asks the running program to redraw its screen.
func (s *Session) NudgeRepaint() error {
	s.mu.Lock()
	closed := s.closed
	pty := s.pty
	s.mu.Unlock()
	if closed {
		return ErrSessionClosed
	}
	if pty == nil {
		return ErrPTYClosed
	}
	return pty.NudgeRepaint()
}

// Unsubscribe removes a client subscriber.
func (s *Session) Unsubscribe(subID string) {
	s.mu.Lock()
	sub, exists := s.subscribers[subID]
	if exists {
		delete(s.subscribers, subID)
		close(sub.CloseChan)
	}
	remaining := len(s.subscribers)
	onEmpty := s.onEmpty
	s.mu.Unlock()

	if exists && remaining == 0 && onEmpty != nil {
		onEmpty(s)
	}
}

// SubscriberCount returns active client count.
func (s *Session) SubscriberCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.subscribers)
}

// SetSubscriberMode updates the operational mode for a specific subscriber.
func (s *Session) SetSubscriberMode(subID string, mode Mode) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return ErrSessionClosed
	}

	sub, exists := s.subscribers[subID]
	if !exists {
		return errors.New("subscriber not found")
	}

	sub.Mode = mode
	s.lastActivity = time.Now().UTC()
	return nil
}

// WriteInput writes input to the PTY from a specific subscriber.
// If the subscriber is in ModeWatch, input is rejected with ErrReadOnlySession.
func (s *Session) WriteInput(subID string, data []byte) (int, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, ErrSessionClosed
	}

	sub, exists := s.subscribers[subID]
	if exists && sub.Mode == ModeWatch {
		s.mu.Unlock()
		return 0, ErrReadOnlySession
	}

	s.lastActivity = time.Now().UTC()
	s.lastInput = s.lastActivity
	s.mu.Unlock()

	// In raw PTY mode (used by interactive Node.js/Ink CLIs like CommandCode),
	// trailing \r or \n must arrive as a distinct keypress event so the CLI parser
	// correctly registers a "return/enter" keypress instead of treating \r as pasted inline text.
	if len(data) > 1 && (data[len(data)-1] == '\r' || data[len(data)-1] == '\n') {
		n1, err := s.pty.Write(data[:len(data)-1])
		if err != nil {
			return n1, err
		}
		time.Sleep(120 * time.Millisecond)
		n2, err := s.pty.Write(data[len(data)-1:])
		return n1 + n2, err
	}

	return s.pty.Write(data)
}

// LastInputAt tracks user input separately from output, resize and viewers.
func (s *Session) LastInputAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastInput
}

// BroadcastBytes sends raw byte chunk to all active subscribers.
func (s *Session) BroadcastBytes(chunk []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.historyBuffer.Write(chunk)
	s.noteRedraw(chunk)
	for _, sub := range s.subscribers {
		select {
		case sub.SendChan <- chunk:
		default:
		}
	}
}

// noteRedraw records how the program paints. Callers hold mu.
func (s *Session) noteRedraw(chunk []byte) {
	if !s.screenAddressed && addressesScreen(chunk) {
		s.screenAddressed = true
	}
	if !s.redrawsInPlace && redrawsInPlace(chunk) {
		s.redrawsInPlace = true
	}
}

// UsesCursorAddressing reports whether the program on this PTY replaces its
// viewport with absolute cursor movement. Such a repaint discards the seed, so
// an attaching client is given the whole retained scrollback to scroll through.
func (s *Session) UsesCursorAddressing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.screenAddressed
}

// UsesInPlaceRedraw reports whether the program on this PTY rewrites lines it
// already printed (a TUI) rather than appending new ones. Such a screen cannot
// be restored from a slice of the raw stream, so a client attaching to it must
// let the program repaint instead.
func (s *Session) UsesInPlaceRedraw() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.redrawsInPlace
}

// ForceRepaint asks a redrawing program to paint its whole frame again.
//
// Nothing else can restore it: raw bytes cannot rebuild a rewritten screen, and
// a SIGWINCH that keeps the window size is ignored by Ink-based TUIs (Command
// Code compares the reported size and only repaints on a real change). A
// one-column change and back is a genuine resize, so it does.
func (s *Session) ForceRepaint() error {
	s.mu.Lock()
	closed := s.closed
	pty := s.pty
	s.mu.Unlock()
	if closed {
		return ErrSessionClosed
	}
	if pty == nil {
		return ErrPTYClosed
	}
	s.repaintMu.Lock()
	defer s.repaintMu.Unlock()
	return pty.ForceRepaint()
}

// redrawsInPlace reports whether a chunk rewrites its own output: absolute
// cursor positioning, an alternate screen switch, or the Ink/Node pattern of
// moving the cursor up and erasing the line in place. A line-oriented shell
// appends new lines instead, which those sequences do not appear in.
func redrawsInPlace(chunk []byte) bool {
	return addressesScreen(chunk) || (movesCursorUp(chunk) && erasesLine(chunk))
}

// addressesScreen reports whether a chunk positions the cursor absolutely or
// switches to the alternate screen.
func addressesScreen(chunk []byte) bool {
	for i := 0; i+1 < len(chunk); i++ {
		if chunk[i] != 0x1b || chunk[i+1] != '[' {
			continue
		}
		j := i + 2
		// Alternate screen: ESC [ ? 1049 h
		if j < len(chunk) && chunk[j] == '?' {
			k := j + 1
			for k < len(chunk) && chunk[k] >= '0' && chunk[k] <= '9' {
				k++
			}
			if k < len(chunk) && chunk[k] == 'h' && string(chunk[j+1:k]) == "1049" {
				return true
			}
			continue
		}
		// Cursor position: ESC [ {row} ; {col} H   or   ESC [ H
		k := j
		for k < len(chunk) && ((chunk[k] >= '0' && chunk[k] <= '9') || chunk[k] == ';') {
			k++
		}
		if k < len(chunk) && chunk[k] == 'H' && k > j {
			return true
		}
	}
	return false
}

// movesCursorUp reports whether a chunk contains ESC [ {n} A with an explicit
// row count, i.e. the program scrolled its own output back up to rewrite it.
func movesCursorUp(chunk []byte) bool {
	for i := 0; i+1 < len(chunk); i++ {
		if chunk[i] != 0x1b || chunk[i+1] != '[' {
			continue
		}
		j := i + 2
		for j < len(chunk) && chunk[j] >= '0' && chunk[j] <= '9' {
			j++
		}
		if j > i+2 && j < len(chunk) && chunk[j] == 'A' {
			return true
		}
	}
	return false
}

// erasesLine reports whether a chunk contains a line-erase sequence (EL), which
// a redrawing program pairs with moving back up over the line.
func erasesLine(chunk []byte) bool {
	for i := 0; i+1 < len(chunk); i++ {
		if chunk[i] != 0x1b || chunk[i+1] != '[' {
			continue
		}
		k := i + 2
		for k < len(chunk) && chunk[k] >= '0' && chunk[k] <= '2' {
			k++
		}
		if k < len(chunk) && chunk[k] == 'K' {
			return true
		}
	}
	return false
}

// Resize updates the terminal size.
func (s *Session) Resize(cols, rows uint16) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSessionClosed
	}
	s.lastActivity = time.Now().UTC()
	s.mu.Unlock()

	return s.pty.SetSize(cols, rows)
}

// Close terminates the session and its PTY process.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.closeChan)

	// Close all subscriber channels
	for _, sub := range s.subscribers {
		close(sub.CloseChan)
	}
	s.subscribers = make(map[string]*Subscriber)
	s.mu.Unlock()

	return s.pty.Close()
}

// IsClosed returns true if the session has terminated.
func (s *Session) IsClosed() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closed
}

// Scrollback returns retained output without requiring a live session. A fast
// process can exit before a reader subscribes; its output is still evidence and
// must not be reported as a closed-session error.
func (s *Session) Scrollback() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]byte(nil), s.historyBuffer.Bytes()...)
}

// publishOutput never lets a slow subscriber continue after losing PTY bytes.
// ANSI and UTF-8 sequences span chunks: a silent gap corrupts the screen. Keep
// the history and detach only the lagging viewer so it can replay on reconnect.
func (s *Session) publishOutput(chunk []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.historyBuffer.Write(chunk)
	s.noteRedraw(chunk)
	s.lastActivity = time.Now().UTC()
	for id, sub := range s.subscribers {
		select {
		case sub.SendChan <- chunk:
		default:
			delete(s.subscribers, id)
			close(sub.CloseChan)
		}
	}
}

// readPump continuously reads from the PTY master descriptor and fans out to all subscribers.
func (s *Session) readPump() {
	defer close(s.readerDone)
	buf := make([]byte, 4096)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])

			s.publishOutput(chunk)
			if s.onOutput != nil {
				s.onOutput(chunk)
			}
		}

		if err != nil {
			// EOF and EIO both mean the master side has no more bytes. On Linux a
			// PTY master returns EIO once the slave is closed *and* every buffered
			// byte has been read, so reaching it proves the transcript is fully
			// drained; anything read above was already published. ErrPTYClosed means
			// an explicit Close already ran. Treat all three as end-of-stream.
			if errors.Is(err, io.EOF) || errors.Is(err, syscall.EIO) || errors.Is(err, ErrPTYClosed) || errors.Is(err, io.ErrClosedPipe) {
				_ = s.Close()
				return
			}
			// Check if process has exited
			if s.pty.IsClosed() {
				_ = s.Close()
				return
			}
		}
	}
}

// ringBuffer implements an in-memory fixed-capacity circular byte buffer for scrollback history.
type ringBuffer struct {
	buf   []byte
	size  int
	start int
	count int
	mu    sync.Mutex
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{
		buf:  make([]byte, capacity),
		size: capacity,
	}
}

func (r *ringBuffer) Write(p []byte) (n int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	l := len(p)
	if l == 0 {
		return 0, nil
	}

	if l >= r.size {
		// Truncate to the last r.size bytes
		p = p[l-r.size:]
		copy(r.buf, p)
		r.start = 0
		r.count = r.size
		return l, nil
	}

	for _, b := range p {
		pos := (r.start + r.count) % r.size
		r.buf[pos] = b
		if r.count < r.size {
			r.count++
		} else {
			r.start = (r.start + 1) % r.size
		}
	}
	return l, nil
}

func (r *ringBuffer) Bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.count == 0 {
		return nil
	}

	out := make([]byte, r.count)
	if r.start+r.count <= r.size {
		copy(out, r.buf[r.start:r.start+r.count])
	} else {
		firstPart := r.size - r.start
		copy(out[:firstPart], r.buf[r.start:])
		copy(out[firstPart:], r.buf[:r.count-firstPart])
	}
	return bytes.TrimRight(out, "\x00")
}
