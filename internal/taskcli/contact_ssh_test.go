package taskcli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunContactSSHCommandScrubsSecretsAndValidatesHost(t *testing.T) {
	const secret = "SuperRootPass#2027"
	const token = "cap-token-xyz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/task-agent/task-1/contact-credentials/cred-1/reveal" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id":       "cred-1",
			"label":    "VPS Dracin",
			"host":     "202.155.94.46:2222",
			"username": "root",
			"secret":   secret,
		})
	}))
	defer srv.Close()

	prev := runContactSSHProcess
	defer func() { runContactSSHProcess = prev }()
	var gotHost, gotPort, gotUser, gotSecret, gotCmd string
	runContactSSHProcess = func(ctx context.Context, host, port, username, sec, command string) (string, string, int, bool, error) {
		gotHost, gotPort, gotUser, gotSecret, gotCmd = host, port, username, sec, command
		return "ok leak=" + sec, "err token=" + token, 0, false, nil
	}

	var out, errOut bytes.Buffer
	code := runContactSSHCommand(Capability{API: srv.URL + "/api/v1/task-agent/task-1", Token: token, TaskID: "task-1"}, "cred-1", "df -h", 15, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected 0, got %d: stderr=%s", code, errOut.String())
	}
	if gotHost != "202.155.94.46" || gotPort != "2222" || gotUser != "root" || gotSecret != secret || gotCmd != "df -h" {
		t.Fatalf("unexpected ssh invocation: host=%q port=%q user=%q cmd=%q", gotHost, gotPort, gotUser, gotCmd)
	}
	if strings.Contains(out.String(), secret) || strings.Contains(out.String(), token) {
		t.Fatalf("output leaked secret or token: %s", out.String())
	}
	if !strings.Contains(out.String(), "[REDACTED]") {
		t.Fatalf("expected redacted marker in output: %s", out.String())
	}

	if _, _, err := splitSSHHostPort("-oProxyCommand=evil"); err == nil {
		t.Fatal("expected option-injection host to be rejected")
	}
	if validSSHToken("-root") || validSSHToken("root@host") == false {
		t.Fatal("unexpected validSSHToken result")
	}
}
