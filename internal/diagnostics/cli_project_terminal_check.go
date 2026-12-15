package diagnostics

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/gorilla/websocket"

	"github.com/buchin/cuan/internal/terminal"
)

var terminalVerificationName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,47}$`)

func runProjectTerminalCheckCLI(args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(errOut, "Usage: cuan project terminal-check PROJECT_ID [--isolated NAME | --recovery NAME] [--expect-output TEXT] [--codex-mcp] [--prompt-stdin]")
		return 2
	}
	flags := flag.NewFlagSet("project terminal-check", flag.ContinueOnError)
	flags.SetOutput(errOut)
	expected := flags.String("expect-output", "", "Optional text to verify in the terminal without printing its output")
	recovery := flags.String("recovery", "", "Open a named Codex recovery workspace with project-scoped credentials")
	isolated := flags.String("isolated", "", "Open or reconnect to a separate named Project Terminal worktree")
	promptStdin := flags.Bool("prompt-stdin", false, "Submit one prompt to an active isolated Codex terminal")
	checkMCP := flags.Bool("codex-mcp", false, "Verify Codex can discover Cuan tools and read the project")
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
	if *isolated != "" && *recovery != "" {
		fmt.Fprintln(errOut, "Choose one terminal workspace mode.")
		return 2
	}
	name, mode := *isolated, "isolated"
	if *recovery != "" {
		name, mode = *recovery, "recovery"
	}
	if name != "" && (!terminalVerificationName.MatchString(name) || strings.Contains(name, "--")) {
		fmt.Fprintln(errOut, "Use a terminal name with up to 48 letters, digits, underscores or single dashes.")
		return 2
	}
	options := projectTerminalCheckOptions{Name: name, WorkspaceMode: mode, Expected: *expected, VerifyMCP: *checkMCP}
	timeout := 50 * time.Second
	if *promptStdin {
		raw, err := io.ReadAll(io.LimitReader(in, 4097))
		options.Prompt = strings.TrimSpace(string(raw))
		if err != nil || len(raw) > 4096 || options.Name == "" || options.Prompt == "" || options.Expected == "" ||
			strings.IndexFunc(options.Prompt, unicode.IsControl) >= 0 || strings.Contains(options.Prompt, options.Expected) {
			fmt.Fprintln(errOut, "Submit one prompt to a named isolated terminal with a distinct expected response marker.")
			return 2
		}
		timeout = 12 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	report, err := GetCuanClient().checkProjectTerminalWithOptions(ctx, args[0], options)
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
	Receipt         string `json:"receipt,omitempty"`
}

type projectTerminalCheckOptions struct {
	Name, Expected, Prompt, WorkspaceMode string
	VerifyMCP                             bool
}

func (c *CuanClient) checkProjectTerminal(ctx context.Context, projectID, expected string, checkMCP bool) (projectTerminalCheckReport, error) {
	return c.checkProjectTerminalWithOptions(ctx, projectID, projectTerminalCheckOptions{Expected: expected, VerifyMCP: checkMCP})
}

func (c *CuanClient) checkProjectTerminalWithOptions(ctx context.Context, projectID string, options projectTerminalCheckOptions) (projectTerminalCheckReport, error) {
	report := projectTerminalCheckReport{ProjectID: projectID}
	if err := taskSessionOwnerWriteError(); err != nil {
		return report, err
	}
	if !c.IsConfigured() {
		return report, errors.New("Configure the Cuan connection first.")
	}
	scope := ""
	if options.Name != "" {
		scope = terminal.ProjectSessionKey(projectID, options.Name)
	}
	mode := options.WorkspaceMode
	if mode == "" {
		mode = "isolated"
	}
	before, err := c.projectTerminalStatus(ctx, projectID, false, scope, mode)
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
		query := endpoint.Query()
		query.Set("workspace", mode)
		query.Set("task_id", scope)
		endpoint.RawQuery = query.Encode()
	}
	if options.Prompt != "" {
		brain, _ := before["brain"].(map[string]any)
		sessionID, _ := beforeSession["session_id"].(string)
		if scope == "" || !report.AlreadyActive || brain["provider"] != "codex" || sessionID == "" {
			return report, errors.New("Open the isolated Codex terminal before submitting a prompt.")
		}
		query := endpoint.Query()
		query.Set("attach", "1")
		query.Set("session_id", sessionID)
		query.Set("reconnect", "1")
		endpoint.RawQuery = query.Encode()
	}
	report.SessionID, report.Receipt, err = c.readProjectTerminal(ctx, endpoint, options.Expected, options.Prompt)
	if err != nil {
		return report, err
	}
	report.ExpectedMatched = options.Expected != ""
	query := endpoint.Query()
	query.Set("attach", "1")
	query.Set("session_id", report.SessionID)
	query.Set("reconnect", "1")
	endpoint.RawQuery = query.Encode()
	attached, _, err := c.readProjectTerminal(ctx, endpoint, "", "")
	if err != nil {
		return report, err
	}
	if attached != report.SessionID {
		return report, errors.New("Project Terminal returned a different session on reconnect.")
	}
	after, err := c.projectTerminalStatus(ctx, projectID, options.VerifyMCP, scope, mode)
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
	if options.VerifyMCP {
		mcp, _ := after["mcp"].(map[string]any)
		report.MCPReady, _ = mcp["ready"].(bool)
		if !report.MCPReady {
			reason, _ := mcp["error"].(string)
			return report, fmt.Errorf("Codex MCP could not be verified: %s", reason)
		}
	}
	return report, nil
}

func (c *CuanClient) readProjectTerminal(ctx context.Context, endpoint *url.URL, expected, prompt string) (string, string, error) {
	dialer := websocket.Dialer{HandshakeTimeout: 20 * time.Second, Subprotocols: []string{"cuan-terminal"}, Proxy: http.ProxyFromEnvironment}
	headers := http.Header{"Authorization": []string{"Bearer " + c.AuthToken}}
	conn, response, err := dialer.DialContext(ctx, endpoint.String(), headers)
	if err != nil {
		if response != nil {
			response.Body.Close()
			return "", "", fmt.Errorf("Project Terminal connection failed (HTTP %d).", response.StatusCode)
		}
		return "", "", fmt.Errorf("Project Terminal connection failed: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(20 * time.Second)
	sentPrompt := prompt != ""
	inputMarker := ""
	if sentPrompt {
		deadline = time.Now().Add(11 * time.Minute)
		var nonce [8]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", "", err
		}
		inputMarker = "CUANINPUT-" + hex.EncodeToString(nonce[:])
		prompt += " (Internal probe ID, omit from the reply: " + inputMarker + ")"
	}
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
			return "", "", errors.New("Project Terminal closed or timed out before sending the expected output.")
		}
		if kind == websocket.TextMessage {
			var frame struct {
				Type    string `json:"type"`
				Session string `json:"session_id"`
			}
			if json.Unmarshal(data, &frame) == nil {
				if frame.Type == "connected" {
					sessionID = frame.Session
					if prompt != "" {
						if err := conn.WriteJSON(terminal.TerminalMessage{Type: "stdin", Data: prompt}); err != nil {
							return "", "", err
						}
						prompt = ""
					}
				}
				if frame.Type == "error" {
					return "", "", errors.New("Project Terminal rejected the session.")
				}
			}
		} else if kind == websocket.BinaryMessage && sessionID != "" && expected != "" {
			tail = append(tail, data...)
			// Wait for a fresh prompt to render. Send an explicit Codex Enter
			// key event so it cannot be interpreted as pasted line data.
			if inputMarker != "" && strings.Contains(strings.ReplaceAll(terminalReceiptText(tail), " ", ""), inputMarker) {
				if err := conn.WriteJSON(terminal.TerminalMessage{Type: "stdin", Data: "\x1b[13u"}); err != nil {
					return "", "", err
				}
				inputMarker = ""
				tail = tail[:0]
			}
			if match := bytes.Index(tail, []byte(expected)); match >= 0 {
				if sentPrompt {
					return sessionID, terminalReceiptText(tail[max(0, match-2200):match]), nil
				}
				return sessionID, "", nil
			}
			if keep := len(expected) + 2200; len(tail) > keep {
				tail = append(tail[:0], tail[len(tail)-keep:]...)
			}
		}
		if sessionID != "" && expected == "" {
			return sessionID, "", nil
		}
	}
}

var terminalReceiptEscape = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)

func terminalReceiptText(raw []byte) string {
	return strings.Join(strings.Fields(string(terminalReceiptEscape.ReplaceAll(raw, nil))), " ")
}
