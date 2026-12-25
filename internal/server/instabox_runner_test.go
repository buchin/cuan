package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/runner"
)

func TestInstaboxRunnerLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, machine, action, mutation string
		paused, busy, wantPaused        bool
		upstream                        int
		wantError                       error
	}{
		{name: "busy protects active work", machine: "running", action: "pause", busy: true, wantError: errInstaboxBusy},
		{name: "pause running", machine: "running", action: "pause", mutation: "suspend", wantPaused: true},
		{name: "resume suspended", machine: "suspended", action: "wake", mutation: "resume", paused: true},
		{name: "start stopped", machine: "stopped", action: "wake", mutation: "start", paused: true},
		{name: "recover paused claims on running machine", machine: "running", action: "wake", paused: true},
		{name: "failed wake preserves pause", machine: "suspended", action: "wake", mutation: "resume", paused: true, wantPaused: true, upstream: 409},
		{name: "denied pause leaves claims enabled", machine: "running", action: "pause", mutation: "suspend", upstream: 403},
		{name: "uncertain pause fences claims", machine: "running", action: "pause", mutation: "suspend", wantPaused: true, upstream: 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			const path = "/machines/m_testfixture"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = append(got, r.Method+" "+r.URL.Path)
				if r.Header.Get("X-API-Key") != "ibk_fixture" {
					t.Error("expected scoped provider key")
				}
				if r.Method == http.MethodGet && r.URL.Path == path {
					fmt.Fprintf(w, `{"name":"fixture","state":%q}`, tc.machine)
					return
				}
				if r.Header.Get("Idempotency-Key") == "" {
					t.Error("missing idempotency key")
				}
				if tc.upstream != 0 {
					w.WriteHeader(tc.upstream)
					fmt.Fprint(w, `{"error":{"code":"machine_cooldown"}}`)
					return
				}
				w.WriteHeader(http.StatusAccepted)
			}))
			defer server.Close()

			client := instaboxClient{base: server.URL, key: "ibk_fixture", client: server.Client()}
			paused, err := changeInstaboxRunner(context.Background(), client, path, tc.action, tc.paused, tc.busy)
			if tc.upstream != 0 {
				var rejected *instaboxAPIError
				if !errors.As(err, &rejected) || rejected.code != "machine_cooldown" {
					t.Fatalf("want provider rejection, got %v", err)
				}
			} else if !errors.Is(err, tc.wantError) {
				t.Fatalf("want %v, got %v", tc.wantError, err)
			}
			var expected []string
			if !tc.busy {
				expected = append(expected, "GET "+path)
			}
			if tc.mutation != "" {
				expected = append(expected, "POST "+path+"/"+tc.mutation)
			}
			if paused != tc.wantPaused || !reflect.DeepEqual(got, expected) {
				t.Fatalf("paused=%t, requests=%v; want %t, %v", paused, got, tc.wantPaused, expected)
			}
		})
	}
}

func TestInstaboxRunnerStatusRequiresHeartbeat(t *testing.T) {
	machine := instaboxMachine{Name: "fixture", State: "running"}
	info := &runner.RunnerInfo{Status: runner.StatusIdle, LastHeartbeatAt: time.Now().Add(-time.Minute)}
	if status := describeInstaboxRunner(machine, info); status.CanPause || status.Runner != "offline" {
		t.Fatalf("stale runner exposed as ready: %+v", status)
	}
	info.LastHeartbeatAt = time.Now()
	if status := describeInstaboxRunner(machine, info); !status.CanPause {
		t.Fatalf("idle runner cannot be paused: %+v", status)
	}
	info.ClaimsPaused = true
	if status := describeInstaboxRunner(machine, info); !status.CanWake || status.CanPause {
		t.Fatalf("paused claims cannot be recovered: %+v", status)
	}
}

func TestDescribeInstaboxRunnerStoppedState(t *testing.T) {
	status := describeInstaboxRunner(instaboxMachine{Name: "fixture", State: "stopped"}, nil)
	if !status.CanWake || status.CanPause || status.Changing {
		t.Fatalf("unexpected stopped runner status: %+v", status)
	}
}

func TestInstaboxClientRequestJSONExec(t *testing.T) {
	var gotMethod, gotPath, gotKey, gotCmd string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotKey = r.Header.Get("X-API-Key")
		var payload map[string]string
		_ = json.NewDecoder(r.Body).Decode(&payload)
		gotCmd = payload["cmd"]
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"stdout":"ok\n","stderr":"","exitCode":0}`))
	}))
	defer server.Close()

	client := instaboxClient{base: server.URL, key: "ibk_fixture", client: server.Client()}
	var result map[string]any
	if err := client.requestJSON(context.Background(), http.MethodPost, "/machines/m_fixture123456/exec", map[string]string{"cmd": "echo ok"}, &result); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodPost || gotPath != "/machines/m_fixture123456/exec" || gotKey != "ibk_fixture" || gotCmd != "echo ok" {
		t.Fatalf("unexpected request: method=%s path=%s key=%s cmd=%s", gotMethod, gotPath, gotKey, gotCmd)
	}
	if result["stdout"] != "ok\n" || result["exitCode"] != float64(0) {
		t.Fatalf("unexpected exec response: %+v", result)
	}
}
