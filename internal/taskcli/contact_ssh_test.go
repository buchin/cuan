package taskcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestRunContactSSHUploadStreamsFileAndScrubsSecrets(t *testing.T) {
	const secret = "UploadSecret#2027"
	const token = "cap-token-upload"
	payload := []byte("dracin-release-payload-content")
	wantSum := sha256.Sum256(payload)
	wantHash := hex.EncodeToString(wantSum[:])
	localFile := filepath.Join(t.TempDir(), "dracin.tar.gz")
	if err := os.WriteFile(localFile, payload, 0600); err != nil {
		t.Fatal(err)
	}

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
			"host":     "202.155.94.46:22",
			"username": "root",
			"secret":   secret,
		})
	}))
	defer srv.Close()

	prev := runContactSSHUploadProcess
	defer func() { runContactSSHUploadProcess = prev }()
	var gotRemote string
	var gotBytes []byte
	runContactSSHUploadProcess = func(ctx context.Context, host, port, username, sec, remotePath string, r io.Reader) (string, string, int, bool, error) {
		gotRemote = remotePath
		b, err := io.ReadAll(r)
		if err != nil {
			return "", "", 1, false, err
		}
		gotBytes = b
		return "ok leak=" + sec, "token=" + token, 0, false, nil
	}

	var out, errOut bytes.Buffer
	cap := Capability{API: srv.URL + "/api/v1/task-agent/task-1", Token: token, TaskID: "task-1"}
	code := runContactSSHUpload(cap, "cred-1", localFile, "/tmp/dracin's release.tar.gz", 60, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected 0, got %d: stderr=%s", code, errOut.String())
	}
	if gotRemote != "/tmp/dracin's release.tar.gz" || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("unexpected upload: remote=%q bytes=%q", gotRemote, string(gotBytes))
	}
	var res contactSSHUploadResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid json response: %v (%s)", err, out.String())
	}
	if res.BytesUploaded != int64(len(payload)) || res.SHA256 != wantHash {
		t.Fatalf("unexpected digest/size: got=%+v wantHash=%s", res, wantHash)
	}
	if strings.Contains(out.String(), secret) || strings.Contains(out.String(), token) {
		t.Fatalf("upload output leaked secret or token: %s", out.String())
	}
	if q := shellSingleQuote("/tmp/a'b.tar.gz"); q != `'/tmp/a'\''b.tar.gz'` {
		t.Fatalf("unexpected shellSingleQuote: %s", q)
	}
	if validRemoteUploadPath("-evil") || validRemoteUploadPath("/tmp/a\nb") {
		t.Fatal("expected invalid remote path to be rejected")
	}
}
