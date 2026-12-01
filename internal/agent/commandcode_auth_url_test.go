package agent

import (
	"net/url"
	"strings"
	"testing"
)

// The browser must be sent to Cuan's callback, never the CLI's own localhost
// callback. A raw 127.0.0.1 callback URL (what a failed rewrite handed over) is
// exactly the "Safari can't connect to 127.0.0.1:<port>/callback" screen: the
// user's browser tries a loopback port that only exists on the server.
func TestCommandCodeAuthURLRewritesCallbackToCuan(t *testing.T) {
	raw := "https://commandcode.ai/studio/auth/cli?callback=http%3A%2F%2F127.0.0.1%3A54321%2Fcallback&state=fixture&mode=redirect"
	rewritten, err := CommandCodeAuthURL("ccauth_fixture", raw, "https://cuan.example.com")
	if err != nil {
		t.Fatalf("rewrite failed: %v", err)
	}
	u, err := url.Parse(rewritten)
	if err != nil {
		t.Fatalf("rewritten URL does not parse: %q", rewritten)
	}
	callback := u.Query().Get("callback")
	if !strings.HasPrefix(callback, "https://cuan.example.com/api/v1/agents/commandcode/callback") {
		t.Fatalf("callback was not routed through Cuan: %q (url %q)", callback, rewritten)
	}
	if strings.Contains(callback, "127.0.0.1") {
		t.Fatalf("callback still points at the CLI's loopback port: %q", callback)
	}
	if !strings.Contains(callback, "session_id=ccauth_fixture") {
		t.Fatalf("callback lost its sign-in session: %q", callback)
	}
	// The provider still needs its own state parameter to accept the redirect.
	if u.Query().Get("state") != "fixture" {
		t.Fatalf("rewrite dropped the provider state: %q", rewritten)
	}

	// A polluted capture (control bytes + truncated duplicate) is what the old
	// reader produced; the rewrite must not turn it into a raw localhost link.
	polluted := "https://commandcode.ai/studio/auth/cli?callback=http%3A%2F%2F127.0.0.1%3A54321%2Fcallback&state=fixture&mode=redirect\ahttps://commandcode.ai/studio/auth/cli?callback=http%3A%2F%2F127.0.0.1%3A54321%2F"
	if fixed := strings.TrimSpace(commandCodeAuthURL.FindString(polluted)); fixed != raw {
		t.Fatalf("reader must extract the clean URL from polluted output, got %q", fixed)
	}
}
