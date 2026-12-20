package diagnostics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUpdateProviderAccountCanChangeFailoverWithoutChangingModelFallback(t *testing.T) {
	t.Setenv("CUAN_TASK_CAPABILITY_FILE", "")
	t.Setenv("CUAN_TASK_CAPABILITY_JSON", "")
	var gotEnabled *bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/api/v1/provider-accounts/account-1/failover" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var payload struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Enabled == nil {
			t.Fatalf("invalid failover payload: %+v, err=%v", payload, err)
		}
		gotEnabled = payload.Enabled
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"updated"}`))
	}))
	defer api.Close()

	client := &CuanClient{BaseURL: api.URL, AuthToken: "test-token", HTTPClient: api.Client()}
	enabled := true
	if _, err := client.UpdateProviderAccount(context.Background(), "account-1", "", "", "", nil, &enabled); err != nil {
		t.Fatal(err)
	}
	if gotEnabled == nil || !*gotEnabled {
		t.Fatalf("failover enabled payload=%v, want true", gotEnabled)
	}
	gotEnabled = nil
	disabled := false
	if _, err := client.UpdateProviderAccount(context.Background(), "account-1", "", "", "", nil, &disabled); err != nil {
		t.Fatal(err)
	}
	if gotEnabled == nil || *gotEnabled {
		t.Fatalf("failover disabled payload=%v, want false", gotEnabled)
	}
}
