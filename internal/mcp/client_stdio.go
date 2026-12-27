package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// buildSandboxedStdioEnv constructs a minimal, isolated environment for a stdio MCP subprocess
// without inheriting host environment variables or SSH agent sockets.
func buildSandboxedStdioEnv(explicit map[string]string, isolatedHome string) []string {
	pathVal := os.Getenv("PATH")
	if strings.TrimSpace(pathVal) == "" {
		pathVal = "/usr/local/bin:/usr/bin:/bin"
	}
	envMap := map[string]string{
		"PATH":   pathVal,
		"HOME":   isolatedHome,
		"TMPDIR": os.TempDir(),
		"LANG":   "C.UTF-8",
	}
	for k, v := range explicit {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if k == "SSH_AUTH_SOCK" || k == "SSH_AGENT_PID" || strings.HasPrefix(k, "CUAN_TASK_") {
			continue
		}
		envMap[k] = v
	}
	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func (c *Client) ensureStdioStarted(ctx context.Context) error {
	c.stdioMu.Lock()
	if c.stdioCmd != nil && c.stdioClosed != nil {
		select {
		case <-c.stdioClosed:
			// Process exited; restart below.
		default:
			c.stdioMu.Unlock()
			return nil
		}
	}

	command := strings.TrimSpace(c.cfg.Command)
	if command == "" {
		c.stdioMu.Unlock()
		return errors.New("mcp stdio command is required")
	}

	isolatedHome, err := os.MkdirTemp("", "cuan-mcp-stdio-*")
	if err != nil {
		if len(c.cfg.SecretFiles) > 0 {
			c.stdioMu.Unlock()
			return fmt.Errorf("create private MCP credential directory: %w", err)
		}
		isolatedHome = os.TempDir()
	}
	launchEnv := c.cfg.Env
	if len(c.cfg.SecretFiles) > 0 {
		launchEnv = make(map[string]string, len(c.cfg.Env)+len(c.cfg.SecretFiles))
		for key, value := range c.cfg.Env {
			launchEnv[key] = value
		}
		secretDir := filepath.Join(isolatedHome, ".cuan-secrets")
		if err := os.Mkdir(secretDir, 0o700); err != nil {
			if isolatedHome != os.TempDir() {
				_ = os.RemoveAll(isolatedHome)
			}
			c.stdioMu.Unlock()
			return errors.New("create private MCP credential directory")
		}
		for name, contents := range c.cfg.SecretFiles {
			path := filepath.Join(secretDir, name)
			file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				if isolatedHome != os.TempDir() {
					_ = os.RemoveAll(isolatedHome)
				}
				c.stdioMu.Unlock()
				return errors.New("materialize private MCP credential file")
			}
			_, writeErr := file.WriteString(contents)
			closeErr := file.Close()
			if writeErr != nil || closeErr != nil {
				if isolatedHome != os.TempDir() {
					_ = os.RemoveAll(isolatedHome)
				}
				c.stdioMu.Unlock()
				return errors.New("write private MCP credential file")
			}
			launchEnv[name] = path
		}
	}

	procCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(procCtx, command, c.cfg.Args...)
	cmd.Env = buildSandboxedStdioEnv(launchEnv, isolatedHome)
	if strings.TrimSpace(c.cfg.WorkingDir) != "" {
		cmd.Dir = strings.TrimSpace(c.cfg.WorkingDir)
	} else {
		cmd.Dir = isolatedHome
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		if isolatedHome != os.TempDir() {
			_ = os.RemoveAll(isolatedHome)
		}
		c.stdioMu.Unlock()
		return fmt.Errorf("failed to open mcp stdio stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		if isolatedHome != os.TempDir() {
			_ = os.RemoveAll(isolatedHome)
		}
		c.stdioMu.Unlock()
		return fmt.Errorf("failed to open mcp stdio stdout: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &limitedWriter{buf: &stderrBuf, limit: 4096}

	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdin.Close()
		if isolatedHome != os.TempDir() {
			_ = os.RemoveAll(isolatedHome)
		}
		c.stdioMu.Unlock()
		return fmt.Errorf("failed to start mcp stdio process %q: %w", command, err)
	}

	closedCh := make(chan struct{})
	c.stdioCmd = cmd
	c.stdioStdin = stdin
	c.stdioCancel = cancel
	c.stdioClosed = closedCh
	c.stdioHomeDir = isolatedHome
	if c.stdioPending == nil {
		c.stdioPending = make(map[int64]chan sseRPCResult)
	}
	c.stdioMu.Unlock()

	go func() {
		defer close(closedCh)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var rpcResp jsonRPCResponse
			if uErr := json.Unmarshal([]byte(line), &rpcResp); uErr != nil {
				continue
			}
			if idNum, ok := parseRPCID(rpcResp.ID); ok {
				c.stdioMu.Lock()
				ch, exists := c.stdioPending[idNum]
				c.stdioMu.Unlock()
				if exists {
					select {
					case ch <- sseRPCResult{resp: &rpcResp}:
					default:
					}
				}
			}
		}
		waitErr := cmd.Wait()
		c.sessionMu.Lock()
		c.initialized = false
		c.sessionMu.Unlock()

		// Notify any pending callers if process exited unexpectedly.
		errMsg := "mcp stdio process exited"
		if waitErr != nil {
			errMsg = fmt.Sprintf("mcp stdio process exited: %v", waitErr)
		}
		if snippet := strings.TrimSpace(stderrBuf.String()); snippet != "" {
			errMsg += ": " + snippet
		}
		c.stdioMu.Lock()
		homeDir := ""
		var stdin io.WriteCloser
		if c.stdioCmd == cmd && c.stdioClosed == closedCh {
			homeDir = c.stdioHomeDir
			stdin = c.stdioStdin
			c.stdioHomeDir = ""
			c.stdioStdin = nil
			c.stdioCancel = nil
			c.stdioCmd = nil
			c.stdioClosed = nil
		}
		for id, ch := range c.stdioPending {
			select {
			case ch <- sseRPCResult{err: errors.New(errMsg)}:
			default:
			}
			delete(c.stdioPending, id)
		}
		c.stdioMu.Unlock()
		if stdin != nil {
			_ = stdin.Close()
		}
		if homeDir != "" && homeDir != os.TempDir() {
			_ = os.RemoveAll(homeDir)
		}
	}()

	select {
	case <-ctx.Done():
		c.closeStdio()
		return ctx.Err()
	default:
		return nil
	}
}

func (c *Client) writeStdioPayload(payload jsonRPCRequest) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to encode json-rpc request: %w", err)
	}
	data = append(data, '\n')

	c.stdioMu.Lock()
	stdin := c.stdioStdin
	c.stdioMu.Unlock()
	if stdin == nil {
		return errors.New("mcp stdio stdin is not open")
	}

	c.stdioWriteMu.Lock()
	defer c.stdioWriteMu.Unlock()
	if _, err := stdin.Write(data); err != nil {
		return fmt.Errorf("failed to write mcp stdio request: %w", err)
	}
	return nil
}

func (c *Client) callStdioJSONRPC(ctx context.Context, reqID int64, payload jsonRPCRequest) (*jsonRPCResponse, error) {
	ch := make(chan sseRPCResult, 1)
	c.stdioMu.Lock()
	if c.stdioPending == nil {
		c.stdioPending = make(map[int64]chan sseRPCResult)
	}
	c.stdioPending[reqID] = ch
	closedCh := c.stdioClosed
	c.stdioMu.Unlock()

	defer func() {
		c.stdioMu.Lock()
		delete(c.stdioPending, reqID)
		c.stdioMu.Unlock()
	}()

	if err := c.writeStdioPayload(payload); err != nil {
		return nil, err
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return nil, res.err
		}
		if res.resp == nil {
			return nil, errors.New("empty mcp stdio json-rpc response")
		}
		if res.resp.Error != nil {
			return nil, fmt.Errorf("mcp rpc error %d: %s", res.resp.Error.Code, res.resp.Error.Message)
		}
		return res.resp, nil
	case <-closedCh:
		select {
		case res := <-ch:
			if res.err != nil {
				return nil, res.err
			}
			if res.resp != nil {
				if res.resp.Error != nil {
					return nil, fmt.Errorf("mcp rpc error %d: %s", res.resp.Error.Code, res.resp.Error.Message)
				}
				return res.resp, nil
			}
		default:
		}
		return nil, errors.New("mcp stdio process closed before response arrived")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Client) sendStdioNotification(ctx context.Context, payload jsonRPCRequest) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	return c.writeStdioPayload(payload)
}

func (c *Client) closeStdio() {
	c.stdioMu.Lock()
	stdin := c.stdioStdin
	cancel := c.stdioCancel
	closedCh := c.stdioClosed
	homeDir := c.stdioHomeDir
	c.stdioStdin = nil
	c.stdioCancel = nil
	c.stdioCmd = nil
	c.stdioClosed = nil
	c.stdioHomeDir = ""
	c.stdioMu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cancel != nil {
		cancel()
	}
	if closedCh != nil {
		select {
		case <-closedCh:
		case <-time.After(2 * time.Second):
		}
	}
	if homeDir != "" && homeDir != os.TempDir() {
		_ = os.RemoveAll(homeDir)
	}
}

type limitedWriter struct {
	mu    sync.Mutex
	buf   *bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf.Len() < w.limit {
		rem := w.limit - w.buf.Len()
		if len(p) > rem {
			w.buf.Write(p[:rem])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}
