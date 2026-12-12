package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/db"
	"github.com/gorilla/websocket"
)

func runProjectTerminalCheckCLI(args []string, out, errOut io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(errOut, "Usage: cuan project terminal-check PROJECT_ID [--expect-output TEXT]")
		return 2
	}
	flags := flag.NewFlagSet("project terminal-check", flag.ContinueOnError)
	flags.SetOutput(errOut)
	expected := flags.String("expect-output", "", "Optional text to verify in the terminal without printing its output")
	checkMCP := flags.Bool("codex-mcp", false, "Check the Cuan MCP tools in a new Codex terminal")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || len(*expected) > 256 {
		fmt.Fprintln(errOut, "Provide at most one expected text value of up to 256 bytes.")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	report, err := GetCuanClient().checkProjectTerminal(ctx, args[0], *expected, *checkMCP)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}

type projectTerminalCheckReport struct {
	ProjectID       string `json:"project_id"`
	SessionID       string `json:"session_id"`
	Provider        string `json:"provider"`
	Model           string `json:"model_id"`
	AlreadyActive   bool   `json:"already_active"`
	Reattached      bool   `json:"reattached"`
	ExpectedMatched bool   `json:"expected_output_matched,omitempty"`
	MCPReady        bool   `json:"mcp_ready,omitempty"`
}

func (c *CuanClient) checkProjectTerminal(ctx context.Context, projectID, expected string, checkMCP bool) (projectTerminalCheckReport, error) {
	report := projectTerminalCheckReport{ProjectID: projectID}
	if err := taskSessionOwnerWriteError(); err != nil {
		return report, err
	}
	if !c.IsConfigured() {
		return report, errors.New("Configure the Cuan connection first.")
	}
	scope := ""
	if checkMCP {
		scope = "task_" + db.GenerateUUID()
		expected = "for shortcuts"
	}
	before, err := c.GetProjectTerminalStatus(ctx, projectID, scope)
	if err != nil {
		return report, err
	}
	beforeSession, _ := before["session"].(map[string]any)
	report.AlreadyActive, _ = beforeSession["active"].(bool)
	endpoint, err := url.Parse(c.BaseURL + "/api/v1/projects/" + url.PathEscape(projectID) + "/terminal")
	if err != nil {
		return report, errors.New("Invalid Cuan terminal URL.")
	}
	switch endpoint.Scheme {
	case "https":
		endpoint.Scheme = "wss"
	case "http":
		endpoint.Scheme = "ws"
	default:
		return report, errors.New("Invalid Cuan terminal URL scheme.")
	}
	if scope != "" {
		queries := endpoint.Query()
		queries.Set("task_id", scope)
		endpoint.RawQuery = queries.Encode()
	}
	report.SessionID, err = c.readProjectTerminal(ctx, endpoint, expected, checkMCP)
	if err != nil {
		return report, err
	}
	report.ExpectedMatched = expected != ""
	report.MCPReady = checkMCP
	query := endpoint.Query()
	query.Set("attach", "1")
	query.Set("session_id", report.SessionID)
	query.Set("reconnect", "1")
	endpoint.RawQuery = query.Encode()
	attached, err := c.readProjectTerminal(ctx, endpoint, "", false)
	if err != nil {
		return report, err
	}
	if attached != report.SessionID {
		return report, errors.New("Project Terminal returned a different session on reconnect.")
	}
	after, err := c.GetProjectTerminalStatus(ctx, projectID, scope)
	if err != nil {
		return report, err
	}
	session, _ := after["session"].(map[string]any)
	brain, _ := after["brain"].(map[string]any)
	report.Provider, _ = brain["provider"].(string)
	report.Model, _ = brain["model_id"].(string)
	if active, _ := session["active"].(bool); !active || session["session_id"] != attached || report.Provider == "" {
		return report, errors.New("Project Terminal status did not confirm the attached AI session.")
	}
	report.Reattached = true
	return report, nil
}

func (c *CuanClient) readProjectTerminal(ctx context.Context, endpoint *url.URL, expected string, checkMCP bool) (string, error) {
	dialer := websocket.Dialer{HandshakeTimeout: 20 * time.Second, Subprotocols: []string{"cuan-terminal"}, Proxy: http.ProxyFromEnvironment}
	headers := http.Header{"Authorization": []string{"Bearer " + c.AuthToken}}
	conn, response, err := dialer.DialContext(ctx, endpoint.String(), headers)
	if err != nil {
		if response != nil {
			response.Body.Close()
			return "", fmt.Errorf("Project Terminal connection failed (HTTP %d).", response.StatusCode)
		}
		return "", fmt.Errorf("Project Terminal connection failed: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(20 * time.Second)
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	conn.SetReadDeadline(deadline)
	conn.SetReadLimit(1 << 20)
	var sessionID string
	var tail []byte
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			if expected == projectTerminalPushTool {
				return "", errors.New("The Codex terminal opened but its MCP tool list did not show project publishing.")
			}
			return "", errors.New("Project Terminal closed or timed out before sending the expected output.")
		}
		if kind == websocket.TextMessage {
			var frame struct {
				Type    string `json:"type"`
				Session string `json:"session_id"`
			}
			if json.Unmarshal(data, &frame) == nil {
				if frame.Type == "connected" {
					sessionID = frame.Session
				}
				if frame.Type == "error" {
					return "", errors.New("Project Terminal rejected the session.")
				}
			}
		} else if kind == websocket.BinaryMessage && sessionID != "" && expected != "" {
			tail = append(tail, data...)
			if bytes.Contains(tail, []byte(expected)) {
				if checkMCP {
					conn.SetWriteDeadline(deadline)
					for _, input := range []string{"/mcp", "\r"} {
						if err := conn.WriteJSON(map[string]string{"type": "input", "data": input}); err != nil {
							return "", errors.New("Could not request the Codex MCP tool list.")
						}
						if input == "/mcp" {
							time.Sleep(120 * time.Millisecond)
						}
					}
					expected = projectTerminalPushTool
					checkMCP = false
					tail = nil
					continue
				}
				return sessionID, nil
			}
			if keep := len(expected) - 1; len(tail) > keep {
				tail = append(tail[:0], tail[len(tail)-keep:]...)
			}
		}
		if sessionID != "" && expected == "" {
			return sessionID, nil
		}
	}
}
