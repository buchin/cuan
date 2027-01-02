package taskcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

const maxContactSSHUploadBytes int64 = 128 * 1024 * 1024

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

type contactSSHUploadResult struct {
	Host          string `json:"host"`
	Port          string `json:"port,omitempty"`
	Username      string `json:"username"`
	RemotePath    string `json:"remote_path"`
	BytesUploaded int64  `json:"bytes_uploaded"`
	SHA256        string `json:"sha256"`
	ExitCode      int    `json:"exit_code"`
	Stdout        string `json:"stdout,omitempty"`
	Stderr        string `json:"stderr,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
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

func validRemoteUploadPath(p string) bool {
	if p == "" || len(p) > 1024 || strings.HasPrefix(p, "-") {
		return false
	}
	if strings.ContainsAny(p, "\x00\r\n") {
		return false
	}
	return true
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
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

func buildContactSSHCommand(ctx context.Context, host, port, username, secret, command string) (*exec.Cmd, func(), error) {
	sshBin, lookErr := exec.LookPath("ssh")
	if lookErr != nil {
		return nil, func() {}, errors.New("ssh binary is not installed on this runner")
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
	cleanup := func() {}
	env := append([]string{}, os.Environ()...)
	if sshpassBin, spErr := exec.LookPath("sshpass"); spErr == nil {
		cmd = exec.CommandContext(ctx, sshpassBin, append([]string{"-e", sshBin}, args...)...)
		env = append(env, "SSHPASS="+secret)
	} else {
		dir, mkErr := os.MkdirTemp("", "cuan-askpass-*")
		if mkErr != nil {
			return nil, cleanup, errors.New("failed to prepare secure ssh askpass helper")
		}
		cleanup = func() { _ = os.RemoveAll(dir) }
		script := filepath.Join(dir, "askpass.sh")
		if writeErr := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s\\n' \"$CUAN_SSH_SECRET\"\n"), 0700); writeErr != nil {
			cleanup()
			return nil, func() {}, errors.New("failed to write secure ssh askpass helper")
		}
		cmd = exec.CommandContext(ctx, sshBin, args...)
		env = append(env, "SSH_ASKPASS="+script, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0", "CUAN_SSH_SECRET="+secret)
	}
	cmd.Env = env
	return cmd, cleanup, nil
}

// runContactSSHProcess executes ssh with the secret passed strictly through
// subprocess environment (sshpass -e or OpenSSH SSH_ASKPASS), never on argv or
// in returned output. Replaced only in unit tests.
var runContactSSHProcess = func(ctx context.Context, host, port, username, secret, command string) (stdout, stderr string, exitCode int, truncated bool, err error) {
	cmd, cleanup, buildErr := buildContactSSHCommand(ctx, host, port, username, secret, command)
	if buildErr != nil {
		return "", "", -1, false, buildErr
	}
	defer cleanup()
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

// runContactSSHUploadProcess streams stdin into a quoted remote file path over
// SSH using an atomic .part rename so dropped connections leave no half file.
var runContactSSHUploadProcess = func(ctx context.Context, host, port, username, secret, remotePath string, r io.Reader) (stdout, stderr string, exitCode int, truncated bool, err error) {
	quoted := shellSingleQuote(remotePath)
	quotedPart := shellSingleQuote(remotePath + ".part")
	remoteCmd := fmt.Sprintf("umask 077 && cat > %s && mv -f %s %s", quotedPart, quotedPart, quoted)
	cmd, cleanup, buildErr := buildContactSSHCommand(ctx, host, port, username, secret, remoteCmd)
	if buildErr != nil {
		return "", "", -1, false, buildErr
	}
	defer cleanup()
	cmd.Stdin = r
	outBuf := &boundedBuffer{limit: 8 * 1024}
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

func fetchRevealedContactCredential(c Capability, credID string) (*revealedContactCredential, string, string, string, error) {
	endpoint := strings.TrimRight(c.API, "/") + "/contact-credentials/" + url.PathEscape(credID) + "/reveal"
	req, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, "", "", "", errors.New("invalid contact credential request")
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
		return nil, "", "", "", errors.New(scrubSSHSecrets("failed to fetch contact credential", c.Token))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil || resp.StatusCode != http.StatusOK {
		msg := scrubSSHSecrets(strings.TrimSpace(string(body)), c.Token)
		if msg == "" {
			msg = fmt.Sprintf("contact credential unavailable (HTTP %d)", resp.StatusCode)
		}
		return nil, "", "", "", errors.New(msg)
	}
	var cred revealedContactCredential
	if err := json.Unmarshal(body, &cred); err != nil {
		return nil, "", "", "", errors.New("invalid contact credential response")
	}
	host, port, err := splitSSHHostPort(cred.Host)
	username := strings.TrimSpace(cred.Username)
	if err != nil || !validSSHToken(username) || strings.TrimSpace(cred.Secret) == "" {
		cred.Secret = ""
		return nil, "", "", "", errors.New("saved contact credential is incomplete for SSH (host, username, and secret are required)")
	}
	return &cred, host, port, username, nil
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

	cred, host, port, username, err := fetchRevealedContactCredential(c, credID)
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 1
	}
	defer func() { cred.Secret = "" }()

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

func runContactSSHUpload(c Capability, credID, localPath, remotePath string, timeoutSec int, out, errOut io.Writer) int {
	credID = strings.TrimSpace(credID)
	localPath = strings.TrimSpace(localPath)
	remotePath = strings.TrimSpace(remotePath)
	if credID == "" || strings.ContainsAny(credID, "/?#") {
		fmt.Fprintln(errOut, "credential_id is required")
		return 2
	}
	if localPath == "" {
		fmt.Fprintln(errOut, "local_path is required")
		return 2
	}
	if !validRemoteUploadPath(remotePath) {
		fmt.Fprintln(errOut, "remote_path is invalid")
		return 2
	}
	if timeoutSec <= 0 {
		timeoutSec = 120
	}
	if timeoutSec > 300 {
		timeoutSec = 300
	}

	f, err := os.Open(localPath)
	if err != nil {
		fmt.Fprintf(errOut, "failed to open local_path: %v\n", err)
		return 2
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		fmt.Fprintln(errOut, "local_path must be an existing regular file")
		return 2
	}
	if info.Size() > maxContactSSHUploadBytes {
		fmt.Fprintf(errOut, "local_path exceeds maximum upload size (%d bytes)\n", maxContactSSHUploadBytes)
		return 2
	}
	hasher := sha256.New()
	n, err := io.Copy(hasher, io.LimitReader(f, maxContactSSHUploadBytes+1))
	if err != nil {
		fmt.Fprintln(errOut, "failed to read local_path")
		return 1
	}
	if n > maxContactSSHUploadBytes {
		fmt.Fprintf(errOut, "local_path exceeds maximum upload size (%d bytes)\n", maxContactSSHUploadBytes)
		return 2
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		fmt.Fprintln(errOut, "failed to rewind local_path")
		return 1
	}
	sum := hex.EncodeToString(hasher.Sum(nil))

	cred, host, port, username, err := fetchRevealedContactCredential(c, credID)
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 1
	}
	defer func() { cred.Secret = "" }()

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec)*time.Second)
	defer cancel()
	stdout, stderr, exitCode, truncated, runErr := runContactSSHUploadProcess(ctx, host, port, username, cred.Secret, remotePath, io.LimitReader(f, n))
	stdout = scrubSSHSecrets(stdout, cred.Secret, c.Token)
	stderr = scrubSSHSecrets(stderr, cred.Secret, c.Token)
	if runErr != nil {
		fmt.Fprintln(errOut, scrubSSHSecrets(runErr.Error(), cred.Secret, c.Token))
		return 1
	}
	_ = json.NewEncoder(out).Encode(contactSSHUploadResult{
		Host:          host,
		Port:          port,
		Username:      username,
		RemotePath:    remotePath,
		BytesUploaded: n,
		SHA256:        sum,
		ExitCode:      exitCode,
		Stdout:        stdout,
		Stderr:        stderr,
		Truncated:     truncated,
	})
	return 0
}
