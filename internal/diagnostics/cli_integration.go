package diagnostics

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type resendPublicSettings struct {
	HasWebhookSecret     bool       `json:"has_webhook_secret"`
	HasAPIKey            bool       `json:"has_api_key"`
	FromEmail            string     `json:"from_email"`
	FromName             string     `json:"from_name"`
	NotificationEmail    string     `json:"notification_email"`
	Enabled              bool       `json:"enabled"`
	ValidationStatus     string     `json:"validation_status"`
	LastValidatedAt      *time.Time `json:"last_validated_at,omitempty"`
	IdleThresholdMinutes int        `json:"idle_threshold_minutes"`
}
type resendSettingsResult struct {
	Settings resendPublicSettings `json:"settings"`
}
type resendValidationResult struct {
	Valid  bool   `json:"valid"`
	Status string `json:"validation_status"`
}
type instaboxPublicSettings struct {
	HasAPIKey        bool   `json:"has_api_key"`
	MaskedAPIKey     string `json:"masked_api_key"`
	EndpointURL      string `json:"endpoint_url"`
	Enabled          bool   `json:"enabled"`
	ValidationStatus string `json:"validation_status"`
}
type instaboxSettingsResult struct {
	Settings instaboxPublicSettings `json:"settings"`
}

// RunIntegrationCLI uses authenticated Settings endpoints. Secrets are imported
// only by explicitly named env variables; neither request bodies nor API errors
// are printed. It never sends test mail; notification policy changes are explicit.
// The `resend send` subcommand is separate: it works only inside an Owner
// Project Terminal (capability-scoped) and sends through the already-connected
// Resend integration with the sender forced server-side.
func RunIntegrationCLI(args []string, out, errOut io.Writer) int {
	const help = `Usage:
	cuan integration github show
  cuan integration instabox show
  cuan integration instabox runner
  cuan integration instabox exec --cmd "..."
  cuan integration resend show
  cuan integration resend set [--key-from-env NAME] [--webhook-secret-from-env NAME] [--from-email EMAIL] [--from-name NAME] [--notification-email EMAIL] [--enabled=true|false]
  cuan integration resend validate
  cuan integration resend send --to EMAIL [--to EMAIL] --subject "..." --text-file PATH [--html-file PATH]
Send works only inside an Owner Project Terminal and uses the connected Resend integration as-is (sender forced server-side).
Set preserves automatic-email preferences and other omitted settings.
Secret values are never accepted as arguments or returned in output.
Validate checks credentials without sending email.`
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, help)
		return 0
	}
	if args[0] == "github" {
		if len(args) != 2 || args[1] != "show" {
			fmt.Fprintln(errOut, help)
			return 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		status, err := GetCuanClient().GitHubConnection(ctx)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		if json.NewEncoder(out).Encode(status) != nil {
			return 1
		}
		return 0
	}
	if len(args) >= 2 && args[0] == "instabox" && args[1] == "exec" {
		fs := flag.NewFlagSet("integration instabox exec", flag.ContinueOnError)
		fs.SetOutput(errOut)
		cmdStr := fs.String("cmd", "", "Shell command to run inside the configured Instabox runner machine")
		if err := fs.Parse(args[2:]); err != nil {
			return 2
		}
		if strings.TrimSpace(*cmdStr) == "" {
			fmt.Fprintln(errOut, "instabox exec requires --cmd")
			return 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
		defer cancel()
		resp, err := GetCuanClient().doRequest(ctx, http.MethodPost, "/api/v1/settings/instabox/runner/exec", map[string]string{"cmd": *cmdStr})
		if err != nil {
			fmt.Fprintf(errOut, "Instabox exec request failed: %v\n", err)
			return 1
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		if resp.StatusCode != http.StatusOK {
			fmt.Fprintf(errOut, "Instabox exec failed (HTTP %d): %s\n", resp.StatusCode, strings.TrimSpace(string(body)))
			return 1
		}
		_, _ = out.Write(body)
		if len(body) == 0 || body[len(body)-1] != '\n' {
			_, _ = out.Write([]byte("\n"))
		}
		return 0
	}
	if len(args) == 2 && args[0] == "instabox" && (args[1] == "show" || args[1] == "runner") {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		path := "/api/v1/settings/instabox"
		var result any = &instaboxSettingsResult{}
		if args[1] == "runner" {
			path += "/runner"
			result = &struct {
				Configured bool   `json:"configured"`
				Name       string `json:"name,omitempty"`
				State      string `json:"state,omitempty"`
				Runner     string `json:"runner,omitempty"`
				Changing   bool   `json:"changing,omitempty"`
			}{}
		}
		resp, err := GetCuanClient().doRequest(ctx, http.MethodGet, path, nil)
		if err != nil {
			fmt.Fprintln(errOut, "Instabox status request failed.")
			return 1
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			fmt.Fprintf(errOut, "Instabox status request failed (HTTP %d).\n", resp.StatusCode)
			return 1
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(result); err != nil {
			fmt.Fprintln(errOut, "Invalid Instabox response.")
			return 1
		}
		if json.NewEncoder(out).Encode(result) != nil {
			return 1
		}
		return 0
	}
	if len(args) >= 2 && args[0] == "resend" && args[1] == "send" {
		return runResendSendCLI(args[2:], out, errOut)
	}
	if len(args) < 2 || args[0] != "resend" {
		fmt.Fprintln(errOut, help)
		return 2
	}
	fs := flag.NewFlagSet("integration resend", flag.ContinueOnError)
	fs.SetOutput(errOut)
	keyEnv := fs.String("key-from-env", "", "Explicit secret environment variable")
	webhookEnv := fs.String("webhook-secret-from-env", "", "Explicit Resend webhook signing secret variable for this Cuan installation")
	from := fs.String("from-email", "", "Sender address")
	name := fs.String("from-name", "", "Sender name")
	notify := fs.String("notification-email", "", "Notification address")
	enabled := fs.Bool("enabled", false, "Explicitly enable or disable automatic email")
	if err := fs.Parse(args[2:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || (args[1] != "set" && fs.NFlag() != 0) {
		fmt.Fprintln(errOut, help)
		return 2
	}
	client := GetCuanClient()
	if !client.IsConfigured() {
		fmt.Fprintln(errOut, "Configure Cuan API URL and auth token first.")
		return 1
	}
	method, endpoint := http.MethodGet, "/api/v1/settings/resend"
	var body any
	var result any = &resendSettingsResult{}
	switch args[1] {
	case "show":
	case "set":
		payload := map[string]any{}
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "enabled" {
				payload["enabled"] = *enabled
			}
		})
		if *webhookEnv != "" {
			if !environmentKey.MatchString(*webhookEnv) || os.Getenv(*webhookEnv) == "" {
				fmt.Fprintln(errOut, "Named webhook secret variable is invalid or empty.")
				return 2
			}
			payload["webhook_secret"] = os.Getenv(*webhookEnv)
		}
		if *keyEnv != "" {
			if !environmentKey.MatchString(*keyEnv) {
				fmt.Fprintln(errOut, "Invalid secret variable name.")
				return 2
			}
			value := os.Getenv(*keyEnv)
			if value == "" {
				fmt.Fprintln(errOut, "Named secret environment variable is empty.")
				return 2
			}
			payload["api_key"] = value
		}
		if *from != "" {
			payload["from_email"] = *from
		}
		if *name != "" {
			payload["from_name"] = *name
		}
		if *notify != "" {
			payload["notification_email"] = *notify
		}
		if len(payload) == 0 {
			fmt.Fprintln(errOut, "Specify a setting to update.")
			return 2
		}
		method = http.MethodPost
		body = payload
	case "validate":
		method = http.MethodPost
		endpoint += "/validate"
		body = map[string]string{}
		result = &resendValidationResult{}
	default:
		fmt.Fprintln(errOut, help)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := client.doRequest(ctx, method, endpoint, body)
	if err != nil {
		fmt.Fprintln(errOut, "Integration request failed.")
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(errOut, "Integration request failed (HTTP %d).\n", resp.StatusCode)
		return 1
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(result); err != nil {
		fmt.Fprintln(errOut, "Invalid integration response.")
		return 1
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return 1
	}
	if v, ok := result.(*resendValidationResult); ok && !v.Valid {
		return 1
	}
	return 0
}

type resendSendRecipients []string

func (r *resendSendRecipients) String() string { return strings.Join(*r, ",") }
func (r *resendSendRecipients) Set(v string) error {
	*r = append(*r, v)
	return nil
}

// runResendSendCLI sends one email through the connected Resend integration
// from an Owner Project Terminal. The terminal capability token scopes the
// request to this terminal's own project server-side; the sender address is
// forced from Cuan's Resend settings and cannot be chosen here.
func runResendSendCLI(args []string, out, errOut io.Writer) int {
	if !projectTerminalGitEnabled() {
		fmt.Fprintln(errOut, "Sending email here is available only inside an authenticated Owner Project Terminal.")
		return 1
	}
	fs := flag.NewFlagSet("integration resend send", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var recipients resendSendRecipients
	fs.Var(&recipients, "to", "Recipient email address (repeatable, max 5)")
	subject := fs.String("subject", "", "Email subject")
	textFile := fs.String("text-file", "", "File containing the plain-text body ('-' reads stdin)")
	htmlFile := fs.String("html-file", "", "File containing the HTML body ('-' reads stdin)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || len(recipients) == 0 || len(recipients) > 5 ||
		strings.TrimSpace(*subject) == "" || (*textFile == "" && *htmlFile == "") {
		fmt.Fprintln(errOut, "Provide 1-5 --to addresses, --subject, and --text-file and/or --html-file.")
		return 2
	}
	readBody := func(path string) (string, bool) {
		var raw []byte
		var err error
		if path == "-" {
			raw, err = io.ReadAll(io.LimitReader(os.Stdin, 256<<10))
		} else {
			raw, err = os.ReadFile(path)
		}
		if err != nil || len(raw) == 0 || len(raw) > 256<<10 {
			fmt.Fprintln(errOut, "Email body file is empty, unreadable, or too large.")
			return "", false
		}
		return string(raw), true
	}
	payload := map[string]any{"to": []string(recipients), "subject": *subject}
	if *textFile != "" {
		text, ok := readBody(*textFile)
		if !ok {
			return 2
		}
		payload["text"] = text
	}
	if *htmlFile != "" {
		htmlBody, ok := readBody(*htmlFile)
		if !ok {
			return 2
		}
		payload["html"] = htmlBody
	}
	client := GetCuanClient()
	if !client.IsConfigured() {
		fmt.Fprintln(errOut, "Configure Cuan API URL and auth token first.")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := client.doRequest(ctx, http.MethodPost, "/api/v1/projects/"+url.PathEscape(projectTerminalID())+"/terminal/send-email", payload)
	if err != nil {
		fmt.Fprintln(errOut, "Email request failed.")
		return 1
	}
	defer resp.Body.Close()
	var result struct {
		Status        string   `json:"status"`
		ResendEmailID string   `json:"resend_email_id"`
		Recipients    []string `json:"recipients"`
		Error         string   `json:"error,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&result); err != nil {
		fmt.Fprintln(errOut, "Invalid send response.")
		return 1
	}
	if resp.StatusCode != http.StatusOK {
		if result.Error != "" {
			fmt.Fprintln(errOut, result.Error)
		} else {
			fmt.Fprintf(errOut, "Email request failed (HTTP %d).\n", resp.StatusCode)
		}
		return 1
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return 1
	}
	return 0
}
