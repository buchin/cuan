package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSharedEnvHandlers_LifecycleAndNoPlaintextLeak(t *testing.T) {
	s, _, call, _ := inboxFixture(t)
	secretValue := "super-secret-vps-password-12345"

	body, _ := json.Marshal(map[string]any{"values": map[string]string{"TEST_SHARED_VPS_PASS": secretValue}})
	rec := call(http.MethodPut, "/api/v1/settings/shared-env", string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT shared-env status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretValue) {
		t.Fatal("PUT shared-env must never echo plaintext secret")
	}

	recList := call(http.MethodGet, "/api/v1/settings/shared-env", "")
	if recList.Code != http.StatusOK {
		t.Fatalf("GET shared-env status=%d body=%s", recList.Code, recList.Body.String())
	}
	if !strings.Contains(recList.Body.String(), "TEST_SHARED_VPS_PASS") || strings.Contains(recList.Body.String(), secretValue) {
		t.Fatalf("GET shared-env must return key names only, got=%s", recList.Body.String())
	}

	recDel := call(http.MethodDelete, "/api/v1/settings/shared-env/TEST_SHARED_VPS_PASS", "")
	if recDel.Code != http.StatusOK {
		t.Fatalf("DELETE shared-env status=%d body=%s", recDel.Code, recDel.Body.String())
	}
	keys, err := s.projectSvc.ListSharedEnvironmentKeys(t.Context())
	if err != nil || len(keys) != 0 {
		t.Fatalf("expected empty shared-env after delete, err=%v keys=%v", err, keys)
	}
}
