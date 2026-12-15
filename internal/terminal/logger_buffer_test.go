package terminal

import (
	"testing"
)

// A redrawing TUI emits thousands of small frames. The diagnostic logger used the
// browser's 256-frame buffer, so on a busy host it fell behind and was detached
// permanently — production attempt att_68944eb1 logged "Diagnostic log viewer fell
// behind and detached" and then persisted nothing while the agent kept working.
func TestLoggerSubscriberGetsABufferThatSurvivesATUI(t *testing.T) {
	s := &Session{subscribers: map[string]*Subscriber{}, historyBuffer: newRingBuffer(1024)}
	s.closed = false

	logger, _, err := s.SubscribeWithSeedCap("logger-att_1", ModeWatch, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if got := cap(logger.SendChan); got != loggerSendBuffer {
		t.Fatalf("logger buffer = %d, want %d", got, loggerSendBuffer)
	}

	// A browser screen keeps the small buffer: a late viewer would replay a
	// corrupted screen, so it must be detached and re-attached instead.
	screen, _, err := s.SubscribeWithSeedCap("sub_viewer", ModeInteractive, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if got := cap(screen.SendChan); got != subscriberSendBuffer {
		t.Fatalf("viewer buffer = %d, want %d", got, subscriberSendBuffer)
	}
	if loggerSendBuffer <= subscriberSendBuffer {
		t.Fatal("the logger must get more room than a screen viewer")
	}
}

// A burst larger than the old buffer must not detach the logger.
func TestLoggerSubscriberSurvivesABurstOfFrames(t *testing.T) {
	s := &Session{subscribers: map[string]*Subscriber{}, historyBuffer: newRingBuffer(1 << 20)}
	s.closed = false

	logger, _, err := s.SubscribeWithSeedCap("logger-att_2", ModeWatch, 1024)
	if err != nil {
		t.Fatal(err)
	}
	viewer, _, err := s.SubscribeWithSeedCap("sub_viewer2", ModeInteractive, 1024)
	if err != nil {
		t.Fatal(err)
	}

	// 1000 frames is exactly the kind of burst that used to evict a logger.
	for i := 0; i < 1000; i++ {
		s.publishOutput([]byte("frame"))
	}

	if _, still := s.subscribersAt("logger-att_2"); !still {
		t.Fatal("the diagnostic logger must survive a burst it can absorb")
	}
	// A viewer that cannot keep up is still detached, deliberately.
	if _, still := s.subscribersAt("sub_viewer2"); still {
		t.Fatal("a lagging screen viewer must still be detached")
	}
	_ = logger
	_ = viewer
}

// subscribersAt reports whether a subscriber id is still attached.
func (s *Session) subscribersAt(id string) (*Subscriber, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subscribers[id]
	return sub, ok
}
