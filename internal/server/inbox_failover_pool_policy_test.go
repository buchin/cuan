package server

import (
	"reflect"
	"testing"

	"github.com/buchin/cuan/internal/agent"
	"github.com/buchin/cuan/internal/db"
)

func TestFilterOutAccountRoutes(t *testing.T) {
	routeA1 := inboxAccountRoute{accountID: "acct-a", model: "m1", provider: "agy"}
	routeB1 := inboxAccountRoute{accountID: "acct-b", model: "m2", provider: "claude"}
	routeA2 := inboxAccountRoute{accountID: "acct-a", model: "m3", provider: "agy"}
	routeC1 := inboxAccountRoute{accountID: "acct-c", model: "m4", provider: "codex"}

	tests := []struct {
		name      string
		routes    []inboxAccountRoute
		accountID string
		want      []inboxAccountRoute
	}{
		{
			name:      "empty accountID returns input routes unchanged",
			routes:    []inboxAccountRoute{routeA1, routeB1},
			accountID: "",
			want:      []inboxAccountRoute{routeA1, routeB1},
		},
		{
			name:      "matching accountID removes all routes for that account preserving order",
			routes:    []inboxAccountRoute{routeA1, routeB1, routeA2, routeC1},
			accountID: "acct-a",
			want:      []inboxAccountRoute{routeB1, routeC1},
		},
		{
			name:      "non-matching accountID keeps all routes",
			routes:    []inboxAccountRoute{routeA1, routeB1},
			accountID: "acct-missing",
			want:      []inboxAccountRoute{routeA1, routeB1},
		},
		{
			name:      "all matching routes returns empty slice",
			routes:    []inboxAccountRoute{routeA1, routeA2},
			accountID: "acct-a",
			want:      []inboxAccountRoute{},
		},
		{
			name:      "nil routes with accountID returns empty slice",
			routes:    nil,
			accountID: "acct-a",
			want:      []inboxAccountRoute{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			orig := append([]inboxAccountRoute(nil), tc.routes...)
			got := filterOutAccountRoutes(tc.routes, tc.accountID)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("filterOutAccountRoutes(%v, %q) = %v, want %v", tc.routes, tc.accountID, got, tc.want)
			}
			if !reflect.DeepEqual(tc.routes, orig) {
				t.Fatalf("filterOutAccountRoutes mutated input slice: got %v, want %v", tc.routes, orig)
			}
		})
	}
}

func TestIsPublicCuanIdentity(t *testing.T) {
	tests := []struct {
		name  string
		agent *db.Agent
		want  bool
	}{
		{
			name:  "nil agent",
			agent: nil,
			want:  false,
		},
		{
			name:  "empty agent id",
			agent: &db.Agent{ID: ""},
			want:  false,
		},
		{
			name:  "other agent id",
			agent: &db.Agent{ID: "agent_other"},
			want:  false,
		},
		{
			name:  "@cuan identity",
			agent: &db.Agent{ID: db.AgentIDCuan},
			want:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isPublicCuanIdentity(tc.agent); got != tc.want {
				t.Fatalf("isPublicCuanIdentity(%+v) = %v, want %v", tc.agent, got, tc.want)
			}
		})
	}
}

func TestBrainHandlesTurnItself(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		want     bool
	}{
		{name: "empty provider", provider: "", want: true},
		{name: "whitespace only", provider: "   \t\n", want: true},
		{name: "agy lowercase", provider: "agy", want: true},
		{name: "agy uppercase with whitespace", provider: "  AGY  ", want: true},
		{name: "antigravity mixed case", provider: " AntiGravity ", want: true},
		{name: "commandcode mixed case", provider: "\tCommandCode\n", want: true},
		{name: "anthropic delegates to account harness check", provider: "anthropic", want: true},
		{name: "claude uppercase with whitespace", provider: " CLAUDE ", want: true},
		{name: "openai delegates to account harness check", provider: "openai", want: true},
		{name: "codex delegates to account harness check", provider: "codex", want: true},
		{name: "grok delegates to account harness check", provider: "grok", want: true},
		{name: "xai delegates to account harness check", provider: "xai", want: true},
		{name: "opencode delegates to account harness check", provider: "opencode", want: true},
		{name: "unknown provider", provider: "unknown-provider", want: false},
		{name: "endpoint-only deepseek", provider: "deepseek", want: false},
		{name: "endpoint-only openrouter with whitespace", provider: " OpenRouter ", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := brainHandlesTurnItself(tc.provider); got != tc.want {
				t.Fatalf("brainHandlesTurnItself(%q) = %v, want %v", tc.provider, got, tc.want)
			}
		})
	}
}

func TestRouteLaunchHarness(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		want     string
	}{
		{name: "agy", provider: "agy", want: "agy"},
		{name: "antigravity uppercase with whitespace", provider: "  ANTIGRAVITY ", want: "agy"},
		{name: "google", provider: "google", want: "agy"},
		{name: "gemini mixed case", provider: " Gemini ", want: "agy"},
		{name: "cuan", provider: "cuan", want: "agy"},
		{name: "anthropic", provider: "anthropic", want: "claude"},
		{name: "claude uppercase", provider: "CLAUDE", want: "claude"},
		{name: "openai", provider: "openai", want: "codex"},
		{name: "codex with whitespace", provider: "\tcodex\n", want: "codex"},
		{name: "grok", provider: "grok", want: "grok"},
		{name: "xai uppercase", provider: " XAI ", want: "grok"},
		{name: "opencode", provider: "opencode", want: agent.HarnessOpenCode},
		{name: "commandcode", provider: "commandcode", want: "commandcode"},
		{name: "command_code mixed case with whitespace", provider: " Command_Code ", want: "commandcode"},
		{name: "empty provider", provider: "", want: ""},
		{name: "whitespace only", provider: "   \t", want: ""},
		{name: "unknown provider", provider: "unknown-provider", want: ""},
		{name: "endpoint-only openrouter", provider: "openrouter", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := routeLaunchHarness(tc.provider); got != tc.want {
				t.Fatalf("routeLaunchHarness(%q) = %v, want %v", tc.provider, got, tc.want)
			}
		})
	}
}

func TestPoolRunnable(t *testing.T) {
	tests := []struct {
		name    string
		account *agent.ProviderAccount
		want    bool
	}{
		{
			name:    "nil account",
			account: nil,
			want:    false,
		},
		{
			name: "legacy account",
			account: &agent.ProviderAccount{
				Legacy:             true,
				CredentialsPresent: true,
				State:              "active",
			},
			want: false,
		},
		{
			name: "no credentials",
			account: &agent.ProviderAccount{
				CredentialsPresent: false,
				State:              "active",
			},
			want: false,
		},
		{
			name: "login_required",
			account: &agent.ProviderAccount{
				CredentialsPresent: true,
				State:              "login_required",
			},
			want: false,
		},
		{
			name: "unavailable",
			account: &agent.ProviderAccount{
				CredentialsPresent: true,
				State:              "unavailable",
			},
			want: false,
		},
		{
			name: "setup_incomplete",
			account: &agent.ProviderAccount{
				CredentialsPresent: true,
				State:              "setup_incomplete",
			},
			want: false,
		},
		{
			name: "quota_limited remains pool-runnable for fresh probe",
			account: &agent.ProviderAccount{
				CredentialsPresent: true,
				State:              "quota_limited",
			},
			want: true,
		},
		{
			name: "active account",
			account: &agent.ProviderAccount{
				CredentialsPresent: true,
				State:              "active",
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := poolRunnable(tc.account); got != tc.want {
				t.Fatalf("poolRunnable(%+v) = %v, want %v", tc.account, got, tc.want)
			}
		})
	}
}
