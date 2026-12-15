package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// An API-key brain has no quota RPC: OpenAI-compatible endpoints do not
// publish remaining credit. The only honest evidence is trying the smallest
// possible request. A one-token chat call answers "is this usable now?" at the
// cost of one token, without running a model turn or taking a session slot.
const byokProbeMaxTokens = 1

// BYOK availability states, distinct from an account's configured state.
const (
	BYOKAvailable   = "available"
	BYOKQuotaEmpty  = "quota_exhausted"
	BYOKKeyRejected = "key_rejected"
	BYOKUnreachable = "unreachable"
	BYOKUnknown     = "unknown"
)

type BYOKProbeResult struct {
	State     string    `json:"state"`
	Available bool      `json:"available"`
	HTTP      int       `json:"http_status,omitempty"`
	Model     string    `json:"model,omitempty"`
	Message   string    `json:"message,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

var byokProbeClient = &http.Client{Timeout: 20 * time.Second}
var byokProbeCache = struct {
	sync.Mutex
	entries map[string]struct {
		at     time.Time
		result BYOKProbeResult
	}
}{entries: map[string]struct {
	at     time.Time
	result BYOKProbeResult
}{}}

// BYOKProbeCacheTTL bounds probe frequency so a rendered page can never become
// a billing or rate-limit amplifier.
const BYOKProbeCacheTTL = 60 * time.Second

// ProbeBYOKBrain reports whether a guaranteed-API-key brain can serve a request
// right now. The result is cached per account/model for BYOKProbeCacheTTL;
// pass refresh to force a new probe after the user changes a key.
func ProbeBYOKBrain(ctx context.Context, account *ProviderAccount, refresh bool) BYOKProbeResult {
	checkedAt := time.Now().UTC()
	if account == nil {
		return BYOKProbeResult{State: BYOKUnknown, Message: "No brain to probe", CheckedAt: checkedAt}
	}
	// The brain's own credential and endpoint, so probing one of a provider's
	// brains never checks another brain's key.
	key, baseURL, model, _ := account.BYOKCredential()
	if model == "" {
		model = strings.TrimSpace(DefaultAIProviderStore().GetConfig(strings.ToLower(strings.TrimSpace(account.Provider))).DefaultModel)
	}

	isCodex := account.Provider == HarnessCodex || account.Provider == ProviderOpenAI
	if isCodex {
		key, baseURL, _ = account.CodexAPIConnection()
		model = account.ExecutionModelID()
	}
	cacheKey := account.OwnerID + ":" + account.ID + ":" + model
	if !refresh {
		byokProbeCache.Lock()
		cached, ok := byokProbeCache.entries[cacheKey]
		byokProbeCache.Unlock()
		if ok && time.Since(cached.at) < BYOKProbeCacheTTL {
			return cached.result
		}
	}

	var result BYOKProbeResult
	if isCodex {
		result = ProbeCodexConnection(ctx, key, baseURL, model)
	} else {
		result = runBYOKProbe(ctx, baseURL, key, model)
	}
	result.CheckedAt = time.Now().UTC()
	byokProbeCache.Lock()
	byokProbeCache.entries[cacheKey] = struct {
		at     time.Time
		result BYOKProbeResult
	}{at: time.Now(), result: result}
	byokProbeCache.Unlock()
	return result
}

func runBYOKProbe(ctx context.Context, baseURL, apiKey, model string) BYOKProbeResult {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return BYOKProbeResult{State: BYOKUnknown, Model: model, Message: "No endpoint is configured for this brain"}
	}
	if apiKey == "" {
		return BYOKProbeResult{State: BYOKKeyRejected, Model: model, Message: "API key is missing"}
	}
	if model == "" {
		return BYOKProbeResult{State: BYOKUnknown, Message: "No model is selected for this brain"}
	}
	body, err := json.Marshal(map[string]any{
		"model":      model,
		"max_tokens": byokProbeMaxTokens,
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
	})
	if err != nil {
		return BYOKProbeResult{State: BYOKUnknown, Model: model, Message: "probe request could not be built"}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, base+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return BYOKProbeResult{State: BYOKUnknown, Model: model, Message: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := byokProbeClient.Do(req)
	if err != nil {
		return BYOKProbeResult{State: BYOKUnreachable, Model: model, Message: "Endpoint did not answer: " + err.Error()}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return classifyBYOKProbe(resp.StatusCode, raw, model)
}

// classifyBYOKProbe maps an endpoint reply to a quota verdict. A "model not
// found" answer still proves the key and endpoint work, so it is usable but
// reported as needing a model change.
func classifyBYOKProbe(status int, body []byte, model string) BYOKProbeResult {
	switch {
	case status >= 200 && status < 300:
		return BYOKProbeResult{State: BYOKAvailable, Available: true, HTTP: status, Model: model, Message: "Brain answered a request; quota is available."}
	case status == http.StatusPaymentRequired || status == http.StatusTooManyRequests:
		return BYOKProbeResult{State: BYOKQuotaEmpty, HTTP: status, Model: model, Message: "Quota or credits are exhausted for this endpoint."}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return BYOKProbeResult{State: BYOKKeyRejected, HTTP: status, Model: model, Message: "The endpoint rejected this API key."}
	case status == http.StatusNotFound:
		detail := probeErrorDetail(body)
		if detail == "" {
			detail = "the endpoint or model was not found"
		}
		return BYOKProbeResult{State: BYOKUnreachable, HTTP: status, Model: model, Message: detail}
	case status >= 500:
		return BYOKProbeResult{State: BYOKUnreachable, HTTP: status, Model: model, Message: "The endpoint reported a server error."}
	default:
		detail := probeErrorDetail(body)
		if detail == "" {
			detail = "the endpoint rejected the request"
		}
		return BYOKProbeResult{State: BYOKUnknown, HTTP: status, Model: model, Message: detail}
	}
}

func probeErrorDetail(body []byte) string {
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	if payload.Error.Message != "" {
		return payload.Error.Message
	}
	return payload.Message
}
