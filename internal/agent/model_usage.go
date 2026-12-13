package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Model quota RPC used by the installed Antigravity CLI and model providers.
// Reading usage never runs a model. Expired OAuth access tokens are refreshed
// atomically under the same exclusive lease used by execution.
var modelUsageClient = &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var modelUsageHosts = []string{"https://daily-cloudcode-pa.googleapis.com", "https://cloudcode-pa.googleapis.com"}
var modelIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,119}$`)

type ModelUsage struct {
	Model     string     `json:"model"`
	Remaining float64    `json:"remaining_percent"`
	ResetAt   *time.Time `json:"reset_at,omitempty"`
}
type AccountModelUsage struct {
	Available bool                 `json:"available"`
	CheckedAt time.Time            `json:"checked_at"`
	Models    []ModelUsage         `json:"models"`
	Windows   []AccountUsageWindow `json:"windows,omitempty"`
	Message   string               `json:"message,omitempty"`
}

var usageCacheMu sync.Mutex
var usageCache = map[string]struct {
	at   time.Time
	data AccountModelUsage
}{}

func IsTextModel(id string) bool {
	trimmed := strings.TrimSpace(id)
	lower := strings.ToLower(trimmed)
	if !modelIDPattern.MatchString(trimmed) {
		return false
	}
	if strings.Contains(lower, "image") || strings.Contains(lower, "embedding") || strings.Contains(lower, "computer-use") || strings.Contains(lower, "dall-e") || strings.Contains(lower, "whisper") || strings.Contains(lower, "tts-") {
		return false
	}
	if slash := strings.IndexByte(lower, '/'); slash > 0 && slash < len(lower)-1 {
		return true
	}
	knownPrefixes := []string{
		"gemini-", "claude-", "gpt-", "o1", "o3", "deepseek", "llama", "mistral", "qwen", "grok", "mixtral", "commandcode",
	}
	for _, p := range knownPrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// NormalizeModelAlias resolves common model aliases to their canonical CLI catalog IDs.
func NormalizeModelAlias(id string) string {
	lower := strings.ToLower(strings.TrimSpace(id))
	switch lower {
	case "gemini-3.8-flash", "google/gemini-3.8-flash", "gemini-3.8-flash-tiered", "gemini-flash":
		return "gemini-3.8-flash-high"
	case "gemini-1.5-pro", "gemini-pro":
		return "gemini-1.5-pro"
	case "gemini-1.5-flash":
		return "gemini-1.5-flash"
	}
	return id
}
func FetchAccountModelUsage(ctx context.Context, owner, id string) AccountModelUsage {
	result := AccountModelUsage{CheckedAt: time.Now().UTC(), Models: []ModelUsage{}, Message: "Model usage is unavailable. No remaining quota is assumed."}
	a, err := GetProviderAccount(owner, id)
	if err != nil || a.Legacy || !a.CredentialsPresent {
		return result
	}
	if a.Provider == HarnessCodex || a.Provider == ProviderOpenAI {
		// A successful Codex turn does not reveal remaining quota. Do not
		// launch paid inference in Inbox preflight or when settings polls.
		// The routing pool uses saved cooldowns and observes the real turn.
		result.Message = "Codex does not publish remaining quota for API keys."
		return result
	}
	if a.IsCommandCodeSubscription() {
		// A CLI-sign-in CommandCode brain publishes its billing-period
		// remaining quota over its own API (see commandcode_usage.go);
		// the Google token path below would only misreport it as a token
		// refresh problem.
		return FetchCommandCodeSubscriptionUsage(ctx, owner, a)
	}
	// An API-key brain has no quota RPC. Its only honest evidence is a real
	// request, so report the one-token probe instead of a token-refresh error.
	if strings.HasPrefix(a.ID, "byok_") || IsBYOKProvider(a.Provider) {
		probe := ProbeBYOKBrain(ctx, a, false)
		result.CheckedAt = probe.CheckedAt
		result.Available = probe.Available
		result.Message = probe.Message
		if probe.Model != "" {
			remaining := 0.0
			if probe.Available {
				remaining = 100
			}
			result.Models = []ModelUsage{{Model: probe.Model, Remaining: remaining}}
		}
		return result
	}
	usageCtx, cancelUsage := context.WithTimeout(ctx, 8*time.Second)
	defer cancelUsage()
	token, err := accountUsageAccessToken(usageCtx, owner, id, false)
	if err != nil {
		result.Message = "Account usage could not be checked. Token refresh may be pending or require attention."
		return result
	}
	hash := sha256.Sum256([]byte(token))
	key := owner + ":" + id + ":" + hex.EncodeToString(hash[:])
	usageCacheMu.Lock()
	cached, ok := usageCache[key]
	usageCacheMu.Unlock()
	if ok && time.Since(cached.at) < 30*time.Second {
		return cached.data
	}
	requestCtx, cancel := context.WithTimeout(usageCtx, 3*time.Second)
	defer cancel()
	for _, host := range modelUsageHosts {
		req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, host+"/v1internal:fetchAvailableModels", bytes.NewBufferString(`{}`))
		if err != nil {
			continue
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "cuan/1.0 (Antigravity/0.0.0)")
		response, err := modelUsageClient.Do(req)
		if err != nil {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		if response.StatusCode == 401 {
			fresh, refreshErr := accountUsageAccessToken(usageCtx, owner, id, true)
			if refreshErr != nil || fresh == token {
				break
			}
			token = fresh
			retryReq, err := http.NewRequestWithContext(usageCtx, http.MethodPost, host+"/v1internal:fetchAvailableModels", bytes.NewBufferString(`{}`))
			if err != nil {
				break
			}
			retryReq.Header = req.Header.Clone()
			retryReq.Header.Set("Authorization", "Bearer "+token)
			retry, err := modelUsageClient.Do(retryReq)
			if err != nil {
				break
			}
			raw, err = io.ReadAll(io.LimitReader(retry.Body, 1<<20))
			retry.Body.Close()
			if err != nil || retry.StatusCode != 200 {
				break
			}
			result.Models = parseAccountModelUsage(raw)
			if len(result.Models) > 0 {
				result.Available = true
				result.Message = ""
			}
			break
		}
		if response.StatusCode == 403 {
			break
		}
		if err != nil || response.StatusCode != 200 {
			continue
		}
		result.Models = parseAccountModelUsage(raw)
		if len(result.Models) > 0 {
			result.Available = true
			result.Message = ""
			break
		}
	}
	usageCacheMu.Lock()
	if len(usageCache) >= 128 {
		usageCache = map[string]struct {
			at   time.Time
			data AccountModelUsage
		}{}
	}
	usageCache[key] = struct {
		at   time.Time
		data AccountModelUsage
	}{time.Now(), result}
	usageCacheMu.Unlock()
	return result
}
func usageAccessToken(v map[string]any) string {
	for _, key := range []string{"access_token", "accessToken"} {
		if value, ok := v[key].(string); ok && len(value) >= 8 && !strings.ContainsAny(value, "\r\n") {
			return value
		}
	}
	for _, key := range []string{"token", "tokens"} {
		if child, ok := v[key].(map[string]any); ok {
			if token := usageAccessToken(child); token != "" {
				return token
			}
		}
	}
	return ""
}
func parseAccountModelUsage(raw []byte) []ModelUsage {
	var result struct {
		Models map[string]struct {
			QuotaInfo *struct {
				Remaining *float64 `json:"remainingFraction"`
				Reset     string   `json:"resetTime"`
			} `json:"quotaInfo"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil
	}
	out := []ModelUsage{}
	for id, m := range result.Models {
		if !IsTextModel(id) || m.QuotaInfo == nil || m.QuotaInfo.Remaining == nil {
			continue
		}
		v := *m.QuotaInfo.Remaining
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			continue
		}
		item := ModelUsage{Model: id, Remaining: v * 100}
		if reset, err := time.Parse(time.RFC3339, m.QuotaInfo.Reset); err == nil {
			item.ResetAt = &reset
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Remaining != out[j].Remaining {
			return out[i].Remaining > out[j].Remaining
		}
		return out[i].Model < out[j].Model
	})
	return out
}
