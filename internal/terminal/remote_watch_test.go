package terminal

import "testing"

func TestRemoteWatchDemandAndReplay(t *testing.T) {
	source := &remoteWatchSource{
		viewers: make(map[*remoteWatchViewer]struct{}),
		history: newRingBuffer(remoteWatchSeed),
		changed: make(chan struct{}, 1),
	}
	if source.demand().Active {
		t.Fatal("an idle relay requested output")
	}
	viewer, history := source.subscribe()
	first := source.demand()
	if !first.Active || len(history) != 0 {
		t.Fatal("first viewer should request a fresh seed")
	}
	source.broadcast(first.Generation, []byte("active output"))
	if string(<-viewer.output) != "active output" {
		t.Fatal("the current viewer did not receive output")
	}
	second, history := source.subscribe()
	if source.demand() != first || string(history) != "active output" {
		t.Fatal("another viewer should reuse the running stream")
	}
	source.remove(viewer)
	source.remove(second)
	if source.demand().Active {
		t.Fatal("the runner should stop sending after the last viewer leaves")
	}

	source.broadcast(first.Generation, []byte("late output"))
	viewer, history = source.subscribe()
	if source.demand().Generation == first.Generation || len(history) != 0 {
		t.Fatal("reconnect reused the previous watch generation")
	}
	source.broadcast(first.Generation, []byte("late output"))
	select {
	case <-viewer.output:
		t.Fatal("a stale remote frame leaked into the new watch generation")
	default:
	}
}
