package terminal

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

// PublishRemoteWatch connects a running PTY to its server. The connection reads
// only viewer-demand messages and subscribes in watch mode. No network message
// is used as PTY input or applied as a terminal resize.
func PublishRemoteWatch(ctx context.Context, endpoint string, header http.Header, session *Session) error {
	dial := websocket.Dialer{HandshakeTimeout: 5 * time.Second, Proxy: http.ProxyFromEnvironment}
	conn, response, err := dial.DialContext(ctx, endpoint, header)
	if err != nil {
		if response != nil {
			_ = response.Body.Close()
		}
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	conn.SetReadLimit(1024)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	handlePing := conn.PingHandler()
	conn.SetPingHandler(func(data string) error {
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))
		return handlePing(data)
	})

	readCtx, cancelRead := context.WithCancel(ctx)
	defer cancelRead()
	demand := make(chan remoteWatchDemand, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			var request remoteWatchDemand
			if err := conn.ReadJSON(&request); err != nil {
				return
			}
			select {
			case demand <- request:
			case <-readCtx.Done():
				return
			}
		}
	}()
	const subscriberID = "remote-watch"
	defer session.Unsubscribe(subscriberID)
	var current remoteWatchDemand
	var output <-chan []byte
	var detached <-chan struct{}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-readDone:
			return errors.New("remote terminal relay closed")
		case <-detached:
			return errors.New("remote terminal viewer fell behind")
		case next := <-demand:
			if next == current {
				continue
			}
			session.Unsubscribe(subscriberID)
			output, detached = nil, nil
			current = next
			if next.Active {
				sub, seed, err := session.SubscribeWithSeedCap(subscriberID, ModeWatch, remoteWatchSeed)
				if err != nil {
					return err
				}
				output, detached = sub.SendChan, sub.CloseChan
				if err := writeRemoteWatchOutput(conn, next.Generation, seed); err != nil {
					return err
				}
				_ = session.NudgeRepaint()
			}
		case frame := <-output:
			if err := writeRemoteWatchOutput(conn, current.Generation, frame); err != nil {
				return err
			}
		}
	}
}

func writeRemoteWatchOutput(conn *websocket.Conn, generation uint64, data []byte) error {
	for len(data) > 0 {
		size := min(len(data), remoteWatchFrame)
		frame := make([]byte, 8+size)
		binary.BigEndian.PutUint64(frame, generation)
		copy(frame[8:], data[:size])
		_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
		if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
			return err
		}
		data = data[size:]
	}
	return nil
}
