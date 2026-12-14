package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

const projectTerminalEmailTool = "send_project_email"

var projectTerminalEmailDefinition = mcpToolDefinition{
	Name:        projectTerminalEmailTool,
	Description: "Send one email through Cuan's connected Resend integration from this Owner Project Terminal. The sender is forced to Cuan's configured Resend from-address; recipients must be plain email addresses (max 5). Provide text, html, or both. Use only when the Owner asked for this email to be sent.",
	InputSchema: map[string]any{
		"type":     "object",
		"required": []string{"to", "subject"},
		"properties": map[string]any{
			"to":      map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "minItems": 1, "maxItems": 5, "description": "Recipient plain email addresses."},
			"subject": map[string]string{"type": "string"},
			"text":    map[string]string{"type": "string", "description": "Plain-text body. Provide text, html, or both."},
			"html":    map[string]string{"type": "string", "description": "HTML body. Provide text, html, or both."},
		},
		"additionalProperties": false,
	},
}

func sendProjectTerminalEmail(ctx context.Context, args map[string]any) (any, error) {
	if !projectTerminalGitEnabled() {
		return nil, errors.New("Email sending is available only in an authenticated Owner Project Terminal")
	}
	rawTo, _ := args["to"].([]any)
	recipients := make([]string, 0, len(rawTo))
	for _, value := range rawTo {
		if addr, _ := value.(string); strings.TrimSpace(addr) != "" {
			recipients = append(recipients, strings.TrimSpace(addr))
		}
	}
	if len(recipients) == 0 {
		return nil, errors.New("Provide at least one recipient email address in `to`.")
	}
	subject, _ := args["subject"].(string)
	text, _ := args["text"].(string)
	htmlBody, _ := args["html"].(string)
	payload := map[string]any{"to": recipients, "subject": subject}
	if text != "" {
		payload["text"] = text
	}
	if htmlBody != "" {
		payload["html"] = htmlBody
	}
	client := GetCuanClient()
	if !client.IsConfigured() {
		return nil, errors.New("The Cuan Project Terminal session is no longer connected. Reopen it.")
	}
	resp, err := client.doRequest(ctx, http.MethodPost, "/api/v1/projects/"+url.PathEscape(projectTerminalID())+"/terminal/send-email", payload)
	if err != nil {
		return nil, errors.New("Cuan could not send the email")
	}
	defer resp.Body.Close()
	var result struct {
		Status        string   `json:"status"`
		ResendEmailID string   `json:"resend_email_id"`
		Recipients    []string `json:"recipients"`
		Error         string   `json:"error,omitempty"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, errors.New("Cuan returned an unreadable send response")
	}
	if resp.StatusCode != http.StatusOK {
		if result.Error != "" {
			return nil, errors.New(result.Error)
		}
		return nil, errors.New("Cuan could not send the email")
	}
	return map[string]any{
		"status":          "sent",
		"resend_email_id": result.ResendEmailID,
		"recipients":      result.Recipients,
	}, nil
}
