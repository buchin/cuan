package diagnostics

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
)

const cuanLoginUsage = `Cuan Login — Sign in and save the session token for the CLI and MCP

Usage:
  cuan login [username] [--api-url URL]

The username may be an email or username. When omitted, CUAN_USERNAME is
used, then you are prompted. The password comes from CUAN_PASSWORD when set,
otherwise it is prompted without echo on a terminal.

On success the tokens returned by POST /api/v1/auth/login (with remember=true)
are verified against /api/v1/auth/me and stored in ~/.cuan/config.json
(mode 0600). The access token lasts 7 days and then renews itself through the
stored single-use refresh token (90-day sliding window, rotated on every
use), so commands keep working without another login. Run 'cuan login' again
only after 90 days without any CLI use.
`

// RunLoginCLI handles `cuan login`: interactive or env-driven sign-in that
// replaces the manual step of copying a browser session cookie into
// ~/.cuan/config.json with `cuan config set auth_token ...`.
func RunLoginCLI(args []string, in io.Reader, out, errOut io.Writer) int {
	if err := taskSessionOwnerWriteError(); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}

	var username, apiURL string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h" || arg == "help":
			fmt.Fprint(out, cuanLoginUsage)
			return 0
		case arg == "--api-url":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "--api-url requires a value")
				return 2
			}
			i++
			apiURL = args[i]
		case strings.HasPrefix(arg, "--api-url="):
			apiURL = strings.TrimPrefix(arg, "--api-url=")
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(errOut, "unknown flag %s\n\n%s", arg, cuanLoginUsage)
			return 2
		default:
			if username != "" {
				fmt.Fprintln(errOut, "usage: cuan login [username] [--api-url URL]")
				return 2
			}
			username = arg
		}
	}

	reader := bufio.NewReader(in)
	if username == "" {
		username = strings.TrimSpace(os.Getenv("CUAN_USERNAME"))
	}
	if username == "" {
		fmt.Fprint(out, "Cuan username/email: ")
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintf(errOut, "login failed: reading username: %v\n", err)
			return 1
		}
		username = strings.TrimSpace(line)
	}
	if username == "" {
		fmt.Fprintln(errOut, "username is required")
		return 2
	}

	password := os.Getenv("CUAN_PASSWORD")
	if password == "" {
		fmt.Fprint(out, "Password: ")
		entered, err := readLoginPassword(in, reader, out)
		if err != nil {
			fmt.Fprintf(errOut, "login failed: reading password: %v\n", err)
			return 1
		}
		password = entered
	}
	if password == "" {
		fmt.Fprintln(errOut, "password is required")
		return 2
	}

	if apiURL == "" {
		apiURL = GetCuanConfig().BaseURL
	}
	apiURL = strings.TrimRight(strings.TrimSpace(apiURL), "/")
	if apiURL == "" {
		apiURL = "https://app.cuan.work"
	}

	token, refreshToken, label, err := cuanLogin(context.Background(), apiURL, username, password)
	if err != nil {
		fmt.Fprintf(errOut, "login failed: %v\n", err)
		return 1
	}
	updates := map[string]string{"api_url": apiURL, "auth_token": token}
	if refreshToken != "" {
		updates["refresh_token"] = refreshToken
	}
	if err := writeCuanConfigValues(updates); err != nil {
		fmt.Fprintf(errOut, "login succeeded but saving the token failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "Logged in to %s as %s. Token saved to ~/.cuan/config.json (%s).\n", apiURL, label, maskSessionToken(token))
	if refreshToken != "" {
		fmt.Fprintln(out, "Access renews automatically on expiry (90-day sliding window); no need to log in again while the CLI stays in use.")
	}
	return 0
}

func readLoginPassword(in io.Reader, buffered *bufio.Reader, out io.Writer) (string, error) {
	if file, ok := in.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		entered, err := term.ReadPassword(int(file.Fd()))
		fmt.Fprintln(out)
		if err != nil {
			return "", err
		}
		return string(entered), nil
	}
	line, err := buffered.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

type cuanLoginOwner struct {
	Username string `json:"username"`
	Email    string `json:"email"`
}

func cuanLoginLabel(owner cuanLoginOwner, fallback string) string {
	if owner.Username != "" {
		return owner.Username
	}
	if owner.Email != "" {
		return owner.Email
	}
	return fallback
}

func maskSessionToken(token string) string {
	if len(token) > 10 {
		return token[:6] + "..." + token[len(token)-4:]
	}
	return "******"
}

func cuanLogin(ctx context.Context, baseURL, username, password string) (string, string, string, error) {
	payload, err := json.Marshal(map[string]any{"username": username, "password": password, "remember": true})
	if err != nil {
		return "", "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/auth/login", bytes.NewReader(payload))
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", fmt.Errorf("reaching %s: %w", baseURL, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("server returned %s: %s", resp.Status, loginErrorMessage(body))
	}

	var loginResp struct {
		Token        string         `json:"token"`
		RefreshToken string         `json:"refresh_token"`
		Owner        cuanLoginOwner `json:"owner"`
	}
	if err := json.Unmarshal(body, &loginResp); err != nil {
		return "", "", "", fmt.Errorf("decoding login response: %w", err)
	}
	if strings.TrimSpace(loginResp.Token) == "" {
		return "", "", "", fmt.Errorf("server returned no token")
	}

	// Verify the freshly issued token before persisting it, so a bad login
	// can never overwrite a still-valid saved session with a dead one.
	meReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/auth/me", nil)
	if err != nil {
		return "", "", "", err
	}
	meReq.Header.Set("Authorization", "Bearer "+loginResp.Token)
	meResp, err := client.Do(meReq)
	if err != nil {
		return "", "", "", fmt.Errorf("verifying token: %w", err)
	}
	defer meResp.Body.Close()
	meBody, _ := io.ReadAll(io.LimitReader(meResp.Body, 1<<20))
	if meResp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("token verification failed (%s): %s", meResp.Status, loginErrorMessage(meBody))
	}
	var meRespBody struct {
		Owner cuanLoginOwner `json:"owner"`
	}
	_ = json.Unmarshal(meBody, &meRespBody)
	label := cuanLoginLabel(meRespBody.Owner, cuanLoginLabel(loginResp.Owner, username))
	return loginResp.Token, strings.TrimSpace(loginResp.RefreshToken), label, nil
}

func loginErrorMessage(body []byte) string {
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error != "" {
		return parsed.Error
	}
	message := strings.TrimSpace(string(body))
	if len(message) > 200 {
		message = message[:200]
	}
	if message == "" {
		return "no details"
	}
	return message
}
