package terminal

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/webfetch"
)

const (
	recoveryProxySocket = "/cuan-runtime/https.sock"
	recoveryMCPSocket   = "/cuan-runtime/mcp.sock"
)

var recoveryHTTPSHosts = map[string]bool{
	"api.openai.com": true, "chatgpt.com": true, "auth.openai.com": true,
	"registry.npmjs.org": true, "github.com": true, "api.github.com": true,
	"codeload.github.com": true, "proxy.golang.org": true, "sum.golang.org": true,
	"storage.googleapis.com": true,
}

func recoveryHTTPSAddress(r *http.Request) (string, bool) {
	host, port, err := net.SplitHostPort(r.Host)
	host = strings.ToLower(host)
	return net.JoinHostPort(host, port), r.Method == http.MethodConnect && err == nil && port == "443" && recoveryHTTPSHosts[host]
}

func recoveryHTTPSConnect(w http.ResponseWriter, r *http.Request) {
	address, ok := recoveryHTTPSAddress(r)
	if !ok {
		http.Error(w, "Destination is outside the recovery terminal network policy", http.StatusForbidden)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "HTTPS tunnel unavailable", http.StatusInternalServerError)
		return
	}
	upstream, err := webfetch.DialPublicHTTPS(r.Context(), address)
	if err != nil {
		http.Error(w, "Approved HTTPS destination is unavailable", http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || buffered.Flush() != nil {
		return
	}
	_ = client.SetDeadline(time.Now().Add(20 * time.Minute))
	_ = upstream.SetDeadline(time.Now().Add(20 * time.Minute))
	copyRecoveryDuplex(client, buffered.Reader, upstream)
}

func copyRecoveryDuplex(front net.Conn, reader io.Reader, back net.Conn) {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(back, reader)
		_ = back.Close()
		close(done)
	}()
	_, _ = io.Copy(front, back)
	_ = front.Close()
	_ = back.Close()
	<-done
}

func startRecoveryBrokers(ctx context.Context, proxy, mcp net.Listener, workspace string, env []string) {
	server := &http.Server{
		Handler: http.HandlerFunc(recoveryHTTPSConnect), ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 8192,
	}
	go func() { _ = server.Serve(proxy) }()
	go func() {
		<-ctx.Done()
		_ = server.Close()
		_ = mcp.Close()
	}()
	// The guest connects to MCP on a private socket. The host process owns the
	// scoped API credential; the shell never receives it.
	go func() {
		for {
			conn, err := mcp.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				childCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				cmd := exec.CommandContext(childCtx, agent.ResolveCuanMCPBinary(), "mcp")
				cmd.Dir = workspace
				cmd.Env = env
				cmd.Stdin, cmd.Stdout = conn, conn
				_ = cmd.Run()
			}()
		}
	}()
}

// RunRecoveryMCPClient is the guest stdio adapter for the host MCP broker.
func RunRecoveryMCPClient(in io.Reader, out io.Writer) error {
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: recoveryMCPSocket, Net: "unix"})
	if err != nil {
		return errors.New("recovery terminal MCP broker unavailable")
	}
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, in)
		_ = conn.CloseWrite()
	}()
	_, err = io.Copy(out, conn)
	return err
}

// RunRecoveryGuest starts the loopback side of the HTTPS broker, then runs
// Codex under the same network and mount namespaces as its shell tools.
func RunRecoveryGuest(args []string) error {
	if len(args) == 0 || args[0] != "/cuan-runtime/codex" {
		return errors.New("invalid recovery guest command")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return errors.New("recovery loopback network is unavailable")
	}
	defer listener.Close()
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer client.Close()
				conn, err := net.DialTimeout("unix", recoveryProxySocket, 5*time.Second)
				if err != nil {
					return
				}
				defer conn.Close()
				copyRecoveryDuplex(client, client, conn)
			}()
		}
	}()
	proxy := "http://" + listener.Addr().String()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "HTTPS_PROXY="+proxy, "HTTP_PROXY="+proxy, "https_proxy="+proxy, "http_proxy="+proxy, "NO_PROXY=localhost,127.0.0.1,::1", "no_proxy=localhost,127.0.0.1,::1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
