package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A stored API key for a plain endpoint provider must NOT be materialised as a
// brain. DeepSeek, OpenRouter, Groq and Ollama have no agent runtime, so listing
// them as brains offered work they could never do. The key stays in the provider
// store and is used as the endpoint behind a harness brain instead.
func TestListProviderAccountsDoesNotMaterializeEndpointProviderAsBrain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	enc, err := EncryptCredential("fixture-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := DefaultAIProviderStore().SaveConfig(AIProviderConfig{
		ID:              ProviderDeepSeek,
		Mode:            "byok",
		EncryptedAPIKey: enc,
		BaseURL:         "https://api.deepseek.com/v1",
		DefaultModel:    "deepseek-chat",
		Enabled:         true,
	}); err != nil {
		t.Fatal(err)
	}

	accounts, err := ListProviderAccounts("owner")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range accounts {
		if strings.HasPrefix(a.ID, "byok_"+ProviderDeepSeek) {
			t.Fatalf("an endpoint-only provider was listed as a brain: %+v", a)
		}
	}
	// The key is untouched and still usable as an endpoint.
	if _, keyErr := DefaultAIProviderStore().GetDecryptedAPIKey(ProviderDeepSeek); keyErr != nil {
		t.Fatalf("the stored key must survive: %v", keyErr)
	}
}

// A record left on disk by an older build must also stay hidden, not just
// newly-created ones.
func TestListProviderAccountsHidesLegacyEndpointBrain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	SeedLegacyBYOKAccountForTest("owner", ProviderDeepSeek, "DeepSeek", "deepseek-chat")

	accounts, err := ListProviderAccounts("owner")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range accounts {
		if strings.HasPrefix(a.ID, "byok_"+ProviderDeepSeek) {
			t.Fatalf("a legacy endpoint-only brain is still listed: %+v", a)
		}
	}
}

// Installing must never fake a binary. The old bootstrap script was rejected by
// its own verification, so the install failed after writing a stand-in.
func TestInstallBinaryNeverWritesStandInScript(t *testing.T) {
	dir := t.TempDir()
	mgr := NewBinaryManager(dir)
	for _, harness := range []string{HarnessClaude, HarnessCodex, HarnessGrok} {
		_, err := mgr.InstallBinary(context.Background(), harness)
		if err == nil {
			t.Fatalf("%s reported a successful install without a real CLI", harness)
		}
		if _, statErr := os.Stat(filepath.Join(dir, harness)); statErr == nil {
			t.Fatalf("%s left a stand-in script at the install path", harness)
		}
	}
}

// classifyBYOKProbe is the quota contract: the status code decides the verdict.
func TestClassifyBYOKProbe(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{200, `{"choices":[{"message":{"content":""}}]}`, BYOKAvailable},
		{402, `{"error":{"message":"insufficient credits"}}`, BYOKQuotaEmpty},
		{429, `{"error":{"message":"rate limit"}}`, BYOKQuotaEmpty},
		{401, `{"error":{"message":"invalid key"}}`, BYOKKeyRejected},
		{403, `{"error":{"message":"forbidden"}}`, BYOKKeyRejected},
		{503, `{}`, BYOKUnreachable},
		{404, `{"error":{"message":"model deepseek-x not found"}}`, BYOKUnreachable},
		{400, `{"error":{"message":"bad request"}}`, BYOKUnknown},
	}
	for _, tc := range cases {
		got := classifyBYOKProbe(tc.status, []byte(tc.body), "deepseek-flash")
		if got.State != tc.want {
			t.Errorf("status %d: got state %q (%s), want %q", tc.status, got.State, got.Message, tc.want)
		}
		if tc.want == BYOKAvailable && !got.Available {
			t.Errorf("status %d: available flag not set", tc.status)
		}
	}
}

// The probe must send the smallest possible request, with the brain's own key.
func TestProbeBYOKBrainSendsOneTokenRequest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var gotAuth, gotModel string
	var gotMaxTokens float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Model     string  `json:"model"`
			MaxTokens float64 `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel, gotMaxTokens = body.Model, body.MaxTokens
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()

	enc, err := EncryptCredential("probe-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := DefaultAIProviderStore().SaveConfig(AIProviderConfig{
		ID: ProviderOpenCode, Mode: "byok", EncryptedAPIKey: enc,
		BaseURL: srv.URL + "/v1", DefaultModel: "deepseek-flash", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	account := &ProviderAccount{ID: "byok_opencode", OwnerID: "owner", Provider: ProviderOpenCode, ModelID: "deepseek-flash"}
	probe := ProbeBYOKBrain(context.Background(), account, true)
	if !probe.Available || probe.State != BYOKAvailable {
		t.Fatalf("probe did not report availability: %+v", probe)
	}
	if gotAuth != "Bearer probe-key" || gotModel != "deepseek-flash" || gotMaxTokens != 1 {
		t.Fatalf("probe request wrong: auth=%q model=%q max_tokens=%v", gotAuth, gotModel, gotMaxTokens)
	}

	// A second probe inside the TTL must reuse the cached verdict.
	gotAuth = ""
	if again := ProbeBYOKBrain(context.Background(), account, false); gotAuth != "" || !again.Available {
		t.Fatalf("cached probe was not reused: auth=%q result=%+v", gotAuth, again)
	}
}

// /usage for a BYOK brain must report probe evidence, never a token-refresh
// error that suggests the user has a sign-in problem.
func TestFetchAccountModelUsageReportsBYOKProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()

	enc, err := EncryptCredential("probe-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := DefaultAIProviderStore().SaveConfig(AIProviderConfig{
		ID: ProviderOpenCode, Mode: "byok", EncryptedAPIKey: enc,
		BaseURL: srv.URL, DefaultModel: "deepseek-flash", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureBYOKProviderAccount("owner", ProviderOpenCode, "OpenCode", "deepseek-flash"); err != nil {
		t.Fatal(err)
	}
	usage := FetchAccountModelUsage(context.Background(), "owner", "byok_opencode")
	if !usage.Available {
		t.Fatalf("BYOK usage was not probed: %+v", usage)
	}
	if len(usage.Models) != 1 || usage.Models[0].Model != "deepseek-flash" {
		t.Fatalf("usage did not report the probed model: %+v", usage.Models)
	}
}