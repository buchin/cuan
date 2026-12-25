package server

import (
	"context"
	"testing"
	"time"

	"github.com/buchin/cuan/internal/config"
)

func TestExternalRunnerHeartbeatQuarantinedNoDBOrLocal(t *testing.T) {
	now := time.Now().UTC()
	s := &Server{cfg: &config.Config{PreferredCodeRunnerID: "instabox", RunnerID: "cuan-runner"}}
	if s.externalRunnerHeartbeatQuarantined(context.Background(), "instabox", now) {
		t.Fatal("nil db must fail open")
	}
	if s.externalRunnerHeartbeatQuarantined(context.Background(), "cuan-runner", now) {
		t.Fatal("local runner must never be quarantined as external")
	}
	if s.externalRunnerHeartbeatQuarantined(context.Background(), "other-runner", now) {
		t.Fatal("unconfigured runner must not be quarantined")
	}
	if !s.isExternalCodeRunner("instabox") {
		t.Fatal("expected instabox to be recognized as external code runner")
	}
}
