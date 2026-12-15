package terminal

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSocketInputRequiresMatchingDeliveryAcknowledgement(t *testing.T) {
	for _, scenario := range []string{"no acknowledgement", "wrong request", "rejected"} {
		t.Run(scenario, func(t *testing.T) {
			id := strings.ReplaceAll(t.Name(), "/", "-")
			path := SocketPath(id)
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			defer os.Remove(path)
			done := make(chan struct{})
			go func() {
				defer close(done)
				connection, err := listener.Accept()
				if err != nil {
					return
				}
				defer connection.Close()
				_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
				var request TerminalMessage
				if json.NewDecoder(connection).Decode(&request) != nil {
					return
				}
				// A socket accepting bytes is not evidence of a PTY write.
				if scenario == "no acknowledgement" {
					return
				}
				ack := TerminalMessage{Type: "stdin_ack", RequestID: request.RequestID, Mode: "failed"}
				if scenario == "wrong request" {
					ack.RequestID, ack.Mode = "another-input", "accepted"
				}
				_ = json.NewEncoder(connection).Encode(ack)
			}()
			if err := SendSocketInput(id, "approved instruction\r"); err == nil {
				t.Fatal("socket write was incorrectly reported as delivered")
			}
			<-done
		})
	}
}

func TestSocketBridge_LifecycleAndStreaming(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "cuan-bridge-test-*")
	if err != nil {
		t.Fatalf("create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	taskID := "test-task-bridge-123"
	sockPath := filepath.Join(tmpDir, "bridge.sock")

	// 1. Spawn a real PTY process running sh
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proc, err := SpawnPTY(ctx, PTYConfig{
		TaskID:      taskID,
		WorkDir:     tmpDir,
		Shell:       "/bin/sh",
		InitialCols: 80,
		InitialRows: 24,
	})
	if err != nil {
		t.Fatalf("spawn pty: %v", err)
	}
	defer proc.Close()

	sess := NewSession("sess-1", taskID, proc, ModeInteractive)
	defer sess.Close()

	// 2. Start SocketBridge
	bridge, err := NewSocketBridge(sess, sockPath)
	if err != nil {
		t.Fatalf("new socket bridge: %v", err)
	}
	defer bridge.Close()

	if _, err := os.Stat(sockPath); os.IsNotExist(err) {
		t.Fatalf("socket file does not exist at %s", sockPath)
	}

	// 3. Connect client 1 via Unix domain socket
	conn1, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial unix socket: %v", err)
	}
	defer conn1.Close()

	// Send an echo command to the shell
	cmd := "echo CUAN_PTY_LIVE_TEST_OK\n"
	if _, err := conn1.Write([]byte(cmd)); err != nil {
		t.Fatalf("write to socket: %v", err)
	}

	// Read output from PTY
	buf := make([]byte, 4096)
	foundOutput := false
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn1.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, rErr := conn1.Read(buf)
		if n > 0 {
			out := string(buf[:n])
			if strings.Contains(out, "CUAN_PTY_LIVE_TEST_OK") {
				foundOutput = true
				break
			}
		}
		if rErr != nil && !strings.Contains(rErr.Error(), "timeout") {
			break
		}
	}

	if !foundOutput {
		t.Errorf("expected to read CUAN_PTY_LIVE_TEST_OK from socket, but didn't receive it")
	}

	// 4. Simulate web server restart / reconnect:
	// Close client 1
	_ = conn1.Close()

	// Connect client 2 (like after cuan-server restarts during deploy)
	conn2, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("client 2 dial unix socket: %v", err)
	}
	defer conn2.Close()

	// Client 2 should immediately receive scrollback history containing CUAN_PTY_LIVE_TEST_OK
	receivedHistory := false
	deadline2 := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline2) {
		_ = conn2.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, rErr := conn2.Read(buf)
		if n > 0 {
			out := string(buf[:n])
			if strings.Contains(out, "CUAN_PTY_LIVE_TEST_OK") {
				receivedHistory = true
				break
			}
		}
		if rErr != nil && !strings.Contains(rErr.Error(), "timeout") {
			break
		}
	}

	if !receivedHistory {
		t.Errorf("client 2 expected to receive scrollback history containing previous output")
	}

	// 5. Test resize control message over socket
	resizeMsg := `{"type":"resize","cols":120,"rows":35}`
	if _, err := conn2.Write([]byte(resizeMsg)); err != nil {
		t.Errorf("write resize to socket: %v", err)
	}

	// Wait briefly for resize to apply
	time.Sleep(100 * time.Millisecond)
	cols, rows := proc.GetSize()
	if cols != 120 || rows != 35 {
		t.Errorf("expected PTY size 120x35 after resize message, got %dx%d", cols, rows)
	}

	// 6. Close bridge and verify socket file is removed
	if err := bridge.Close(); err != nil {
		t.Errorf("bridge close error: %v", err)
	}

	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Errorf("expected socket file to be deleted after bridge close")
	}
}

func TestSocketBridge_RepaintControlRedrawsInPlaceTUI(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "sizes")
	ready := filepath.Join(dir, "ready")
	script := filepath.Join(dir, "tui.sh")
	// A program that reports only genuine size changes, like the Ink-based CLIs
	// that ignore a SIGWINCH leaving the size as it was.
	body := `#!/bin/sh
last=$(stty size 2>/dev/null)
report() { now=$(stty size 2>/dev/null); if [ -n "$now" ] && [ "$now" != "$last" ]; then echo "$now" >> "` + marker + `"; last="$now"; fi; }
trap report WINCH
printf '\033[2K\033[1A\033[2K\r\342\235\257 ready\n'
: > "` + ready + `"
i=0
while [ $i -lt 200 ]; do sleep 0.02; i=$((i+1)); done
`
	if err := os.WriteFile(script, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proc, err := SpawnPTY(ctx, PTYConfig{TaskID: "bridge-repaint", WorkDir: dir, Shell: script, InitialCols: 100, InitialRows: 30})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	defer proc.Close()

	sess := NewSession("sess-repaint", "bridge-repaint", proc, ModeInteractive)
	defer sess.Close()
	sockPath := SocketPath("bridge-repaint-repaint")
	bridge, err := NewSocketBridge(sess, sockPath)
	if err != nil {
		t.Fatalf("bridge: %v", err)
	}
	defer bridge.Close()

	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if sess.UsesInPlaceRedraw() {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !sess.UsesInPlaceRedraw() {
		t.Fatal("an Ink-style frame must be recognised as a redrawing TUI")
	}

	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()

	// An attach asks for the dimensions it renders at, then for a repaint.
	if _, err := conn.Write([]byte(`{"type":"resize","cols":100,"rows":30}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte(`{"type":"repaint"}`)); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(marker); err == nil {
			fields := strings.Fields(string(raw))
			if len(fields) >= 2 && fields[len(fields)-1] == "100" {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the repaint control message never resized the program, so a reloaded TUI would stay blank")
}

func TestSocketBridge_ConcatenatedControlFrames(t *testing.T) {
	tmpDir := t.TempDir()
	taskID := "task-concat-frames-test"
	sockPath := SocketPath(taskID)
	defer os.Remove(sockPath)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proc, err := SpawnPTY(ctx, PTYConfig{
		TaskID:      taskID,
		WorkDir:     tmpDir,
		Shell:       "/bin/sh",
		InitialCols: 80,
		InitialRows: 24,
	})
	if err != nil {
		t.Fatalf("spawn pty: %v", err)
	}
	defer proc.Close()

	sess := NewSession("sess-concat", taskID, proc, ModeInteractive)
	defer sess.Close()

	bridge, err := NewSocketBridge(sess, sockPath)
	if err != nil {
		t.Fatalf("new socket bridge: %v", err)
	}
	defer bridge.Close()

	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial socket: %v", err)
	}
	defer conn.Close()

	// Send two concatenated JSON control frames in a single write buffer
	concatFrames := `{"type":"stdin","data":"echo HELLO_"}{"type":"stdin","data":"WORLD\n"}`
	if _, err := conn.Write([]byte(concatFrames)); err != nil {
		t.Fatalf("write concat frames: %v", err)
	}

	buf := make([]byte, 2048)
	foundTarget := false
	leakedJSON := false
	deadline := time.Now().Add(2 * time.Second)

	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		n, rErr := conn.Read(buf)
		if n > 0 {
			out := string(buf[:n])
			if strings.Contains(out, "HELLO_WORLD") {
				foundTarget = true
			}
			if strings.Contains(out, `{"type":"stdin"`) {
				leakedJSON = true
			}
			if foundTarget {
				break
			}
		}
		if rErr != nil && !strings.Contains(rErr.Error(), "timeout") {
			break
		}
	}

	if !foundTarget {
		t.Errorf("expected to read HELLO_WORLD from cat through concatenated stdin frames")
	}
	if leakedJSON {
		t.Errorf("raw JSON frame string leaked into terminal PTY stream!")
	}
}

func TestSocketBridge_FragmentedControlFrames(t *testing.T) {
	tmpDir := t.TempDir()
	taskID := "task-frag-frames-test"
	sockPath := SocketPath(taskID)
	defer os.Remove(sockPath)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proc, err := SpawnPTY(ctx, PTYConfig{
		TaskID:      taskID,
		WorkDir:     tmpDir,
		Shell:       "/bin/sh",
		InitialCols: 80,
		InitialRows: 24,
	})
	if err != nil {
		t.Fatalf("spawn pty: %v", err)
	}
	defer proc.Close()

	sess := NewSession("sess-frag", taskID, proc, ModeInteractive)
	defer sess.Close()

	bridge, err := NewSocketBridge(sess, sockPath)
	if err != nil {
		t.Fatalf("new socket bridge: %v", err)
	}
	defer bridge.Close()

	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial socket: %v", err)
	}
	defer conn.Close()

	// Simulate streaming fragmentation: first half of JSON frame arrives
	chunk1 := `{"type":"stdin","data":"echo FRAG_`
	if _, err := conn.Write([]byte(chunk1)); err != nil {
		t.Fatalf("write chunk 1: %v", err)
	}

	time.Sleep(50 * time.Millisecond)

	// Second half arrives with newline and next frame
	chunk2 := `MENTED\n"}` + "\n"
	if _, err := conn.Write([]byte(chunk2)); err != nil {
		t.Fatalf("write chunk 2: %v", err)
	}

	buf := make([]byte, 2048)
	foundTarget := false
	leakedJSON := false
	deadline := time.Now().Add(2 * time.Second)

	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		n, rErr := conn.Read(buf)
		if n > 0 {
			out := string(buf[:n])
			if strings.Contains(out, "FRAG_MENTED") {
				foundTarget = true
			}
			if strings.Contains(out, `{"type":"stdin"`) || strings.Contains(out, `"data":`) {
				leakedJSON = true
			}
			if foundTarget {
				break
			}
		}
		if rErr != nil && !strings.Contains(rErr.Error(), "timeout") {
			break
		}
	}

	if !foundTarget {
		t.Errorf("expected to read FRAG_MENTED from cat across fragmented chunks")
	}
	if leakedJSON {
		t.Errorf("raw JSON frame string leaked into terminal PTY stream during fragmentation!")
	}
}
