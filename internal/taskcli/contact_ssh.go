package taskcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type revealedContactCredential struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Host     string `json:"host"`
	Username string `json:"username"`
	Secret   string `json:"secret"`
}

type contactSSHResult struct {
	Host      string `json:"host"`
	Port      string `json:"port,omitempty"`
	Username  string `json:"username"`
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated,omitempty"`
}

type boundedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return origLen, nil
	}
	if len(p) > remaining {
		p = p[:remaining]
		b.truncated = true
	}
	_, err := b.buf.Write(p)
	return origLen, err
}

func validSSHToken(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func splitSSHHostPort(raw string) (host, port string, err error) {
	raw = strings.TrimSpace(raw)
	if h, p, splitErr := net.SplitHostPort(raw); splitErr == nil {
		host, port = strings.TrimSpace(h), strings.TrimSpace(p)
	} else {
		host = raw
	}
	if !validSSHToken(host) {
		return "", "", errors.New("invalid SSH host")
	}
	if port != "" && !validSSHToken(port) {
		return "", "", errors.New("invalid SSH port")
	}
	return host, port, nil
}

func scrubSSHSecrets(text string, secrets ...string) string {
	out := text
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if len(s) >= 2 {
			out = strings.ReplaceAll(out, s, "[REDACTED]")
			if esc := url.QueryEscape(s); esc != s && len(esc) >= 3 {
				out = strings.ReplaceAll(out, esc, "[REDACTED]")
			}
		}
	}
	return out
}

// runContactSSHProcess executes ssh with the secret passed strictly through
// subprocess environment (sshpass -e or OpenSSH SSH_ASKPASS), never on argv or
// in returned output. Replaced only in unit tests.
var runContactSSHProcess = func(ctx context.Context, host, port, username, secret, command string) (stdout, stderr string, exitCode int, truncated bool, err error) {
	sshBin, lookErr := exec.LookPath("ssh")
	if lookErr != nil {
		return "", "", -1, false, errors.New("ssh binary is not installed on this runner")
	}
	args := []string{
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=15",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=2",
		"-o", "PreferredAuthentications=password,keyboard-interactive",
		"-o", "PubkeyAuthentication=no",
		"-T",
	}
	if port != "" {
		args = append(args, "-p", port)
	}
	args = append(args, username+"@"+host, "--", command)

	var cmd *exec.Cmd
	env := append([]string{}, os.Environ()...)
	if sshpassBin, spErr := exec.LookPath("sshpass"); spErr == nil {
		cmd = exec.CommandContext(ctx, sshpassBin, append([]string{"-e", sshBin}, args...)...)
		env = append(env, "SSHPASS="+secret)
	} else {
		dir, mkErr := os.MkdirTemp("", "cuan-askpass-*")
		if mkErr != nil {
			return "", "", -1, false, errors.New("failed to prepare secure ssh askpass helper")
		}
		defer os.RemoveAll(dir)
		script := filepath.Join(dir, "askpass.sh")
		if writeErr := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s\\n' \"$CUAN_SSH_SECRET\"\n"), 0700); writeErr != nil {
			return "", "", -1, false, errors.New("failed to write secure ssh askpass helper")
		}
		cmd = exec.CommandContext(ctx, sshBin, args...)
		env = append(env, "SSH_ASKPASS="+script, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0", "CUAN_SSH_SECRET="+secret)
	}
	cmd.Env = env
	cmd.Stdin = nil
	outBuf := &boundedBuffer{limit: 32 * 1024}
	errBuf := &boundedBuffer{limit: 16 * 1024}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	runErr := cmd.Run()
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
			runErr = nil
		}
	}
	return outBuf.buf.String(), errBuf.buf.String(), exitCode, outBuf.truncated || errBuf.truncated, runErr
}

func runContactSSHCommand(c Capability, credID, command string, timeoutSec int, out, errOut io.Writer) int {
	credID = strings.TrimSpace(credID)
	command = strings.TrimSpace(command)
	if credID == "" || strings.ContainsAny(credID, "/?#") {
		fmt.Fprintln(errOut, "credential_id is required")
		return 2
	}
	if command == "" || len(command) > 16*1024 {
		fmt.Fprintln(errOut, "command must be non-empty and at most 16384 bytes")
		return 2
	}
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	if timeoutSec > 120 {
		timeoutSec = 120
	}

	endpoint := strings.TrimRight(c.API, "/") + "/contact-credentials/" + url.PathEscape(credID) + "/reveal"
	req, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		fmt.Fprintln(errOut, "invalid contact credential request")
		return 1
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintln(errOut, scrubSSHSecrets("failed to fetch contact credential", c.Token))
		return 1
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil || resp.StatusCode != http.StatusOK {
		msg := scrubSSHSecrets(strings.TrimSpace(string(body)), c.Token)
		if msg == "" {
			msg = fmt.Sprintf("contact credential unavailable (HTTP %d)", resp.StatusCode)
		}
		fmt.Fprintln(errOut, msg)
		return 1
	}
	var cred revealedContactCredential
	if err := json.Unmarshal(body, &cred); err != nil {
		fmt.Fprintln(errOut, "invalid contact credential response")
		return 1
	}
	defer func() { cred.Secret = "" }()

	host, port, err := splitSSHHostPort(cred.Host)
	if err != nil || !validSSHToken(strings.TrimSpace(cred.Username)) || strings.TrimSpace(cred.Secret) == "" {
		fmt.Fprintln(errOut, "saved contact credential is incomplete for SSH (host, username, and secret are required)")
		return 1
	}
	username := strings.TrimSpace(cred.Username)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()
	stdout, stderr, exitCode, truncated, runErr := runContactSSHProcess(ctx, host, port, username, cred.Secret, command)
	stdout = scrubSSHSecrets(stdout, cred.Secret, c.Token)
	stderr = scrubSSHSecrets(stderr, cred.Secret, c.Token)
	if runErr != nil {
		fmt.Fprintln(errOut, scrubSSHSecrets(runErr.Error(), cred.Secret, c.Token))
		return 1
	}
	_ = json.NewEncoder(out).Encode(contactSSHResult{
		Host:      host,
		Port:      port,
		Username:  username,
		ExitCode:  exitCode,
		Stdout:    stdout,
		Stderr:    stderr,
		Truncated: truncated,
	})
	return 0
}
