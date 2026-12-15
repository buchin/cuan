package terminal

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRecoveryHTTPSProxyOnlyAcceptsApprovedConnects(t *testing.T) {
	for _, tt := range []struct {
		method, host string
		allowed      bool
	}{
		{"CONNECT", "chatgpt.com:443", true},
		{"CONNECT", "registry.npmjs.org:443", true},
		{"CONNECT", "chatgpt.com:80", false},
		{"CONNECT", "chatgpt.com.example.net:443", false},
		{"CONNECT", "169.254.169.254:443", false},
		{"CONNECT", "127.0.0.1:443", false},
		{"GET", "chatgpt.com:443", false},
	} {
		req := httptest.NewRequest(tt.method, "https://example.net", nil)
		req.Host = tt.host
		_, allowed := recoveryHTTPSAddress(req)
		if allowed != tt.allowed {
			t.Errorf("%s %s allowed=%v", tt.method, tt.host, allowed)
		}
		if !tt.allowed {
			out := httptest.NewRecorder()
			recoveryHTTPSConnect(out, req)
			if out.Code != http.StatusForbidden {
				t.Errorf("%s %s returned %d", tt.method, tt.host, out.Code)
			}
		}
	}
}
