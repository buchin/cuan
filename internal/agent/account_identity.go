package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
)

// Resolve identity only within this account's explicit private provider profile.
// Failure to read identity must not prevent execution or invent an email address.
func lookupGoogleAccountEmail(ctx context.Context, home string, client *http.Client) string {
	if home == "" {
		return ""
	}
	var access string
	for _, path := range []string{AntigravityCredentialsFilePath(home), AntigravityLegacyCredentialsFilePath(home)} {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var value struct {
			AccessToken string `json:"access_token"`
			Token       struct {
				AccessToken string `json:"access_token"`
			} `json:"token"`
		}
		if json.Unmarshal(raw, &value) == nil {
			access = value.AccessToken
			if access == "" {
				access = value.Token.AccessToken
			}
			if access != "" {
				break
			}
		}
	}
	if access == "" || strings.ContainsAny(access, "\r\n") {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://openidconnect.googleapis.com/v1/userinfo", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+access)
	// Never forward an account token across a redirect, including with injected clients.
	safe := *client
	safe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := safe.Do(req)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	var identity struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 16384)).Decode(&identity) != nil || !identity.Verified || !strings.Contains(identity.Email, "@") || strings.ContainsAny(identity.Email, "\r\n") {
		return ""
	}
	return identity.Email
}

// Identity claims are for display. The Codex CLI verifies the sign-in.
func codexSubscriptionIdentity(raw []byte) (email, identifier string) {
	var saved struct {
		Tokens struct {
			IDToken   string `json:"id_token"`
			AccountID string `json:"account_id"`
		} `json:"tokens"`
	}
	if json.Unmarshal(raw, &saved) != nil {
		return "", ""
	}
	identifier = displayAccountIdentifier(saved.Tokens.AccountID)
	parts := strings.Split(saved.Tokens.IDToken, ".")
	if len(parts) != 3 {
		return "", identifier
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", identifier
	}
	var claims struct {
		Email   string `json:"email"`
		Profile struct {
			Email string `json:"email"`
		} `json:"https://api.openai.com/profile"`
		Auth struct {
			AccountID string `json:"chatgpt_account_id"`
			UserID    string `json:"chatgpt_user_id"`
			LegacyID  string `json:"user_id"`
		} `json:"https://api.openai.com/auth"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return "", identifier
	}
	for _, value := range []string{claims.Email, claims.Profile.Email} {
		if value = displayAccountIdentifier(value); strings.Contains(value, "@") {
			email = value
			break
		}
	}
	for _, value := range []string{identifier, claims.Auth.AccountID, claims.Auth.UserID, claims.Auth.LegacyID} {
		if value = displayAccountIdentifier(value); value != "" {
			return email, value
		}
	}
	return email, ""
}

func displayAccountIdentifier(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 254 || strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}) {
		return ""
	}
	return value
}
