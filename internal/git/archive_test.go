package git

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type archiveRoundTripFunc func(*http.Request) (*http.Response, error)

func (f archiveRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenRepositoryArchiveStreamsAndSanitizesRedirect(t *testing.T) {
	const secret = "ghp_archive_secret_fixture"
	archiveBytes := strings.Repeat("archive-data-", 128*1024)
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		if r.URL.Path == "/repos/buchin/cuanaff/tarball/abc123" {
			w.Header().Set("Content-Length", "1703936")
			_, _ = w.Write([]byte(archiveBytes))
			return
		}
		if r.URL.Path == "/repos/buchin/cuanaff/tarball" {
			_, _ = w.Write([]byte("default branch archive"))
			return
		}
		if r.URL.Path == "/repos/buchin/cuanaff/zipball/main" {
			http.Redirect(w, r, "https://archive-attacker.example/private.zip?token="+secret, http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	client := NewArchiveClient()
	client.SetAPIBaseURL(server.URL)
	resp, err := client.OpenRepositoryArchive(context.Background(), "buchin", "cuanaff", "tarball", "abc123", secret)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if auth != "Bearer "+secret || resp.ContentLength != 1703936 {
		t.Fatalf("unexpected authenticated streaming response: auth=%q length=%d", auth, resp.ContentLength)
	}
	buf, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf) != archiveBytes {
		t.Fatal("archive body was not returned intact")
	}
	defaultBranch, err := client.OpenRepositoryArchive(context.Background(), "buchin", "cuanaff", "tarball", "", secret)
	if err != nil {
		t.Fatal(err)
	}
	defaultBody, err := io.ReadAll(defaultBranch.Body)
	defaultBranch.Body.Close()
	if err != nil || string(defaultBody) != "default branch archive" {
		t.Fatalf("default branch archive request failed: body=%q err=%v", defaultBody, err)
	}

	_, err = client.OpenRepositoryArchive(context.Background(), "buchin", "cuanaff", "zipball", "main", secret)
	if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "archive-attacker") {
		t.Fatalf("redirect error was not safely rejected: %v", err)
	}
	if auth != "Bearer "+secret {
		t.Fatal("unexpected authorization state after rejecting redirect")
	}
}

func TestOpenRepositoryArchiveRejectsInvalidFormatAndRef(t *testing.T) {
	client := NewArchiveClient()
	client.SetAPIBaseURL("https://api.github.com")
	for _, tc := range []struct{ format, ref string }{
		{"zip", "main"},
		{"tarball", "../main"},
		{"tarball", "refs/../main"},
		{"tarball", "refs/./main"},
		{"tarball", "bad ref"},
		{"tarball", "refs//heads/main"},
	} {
		if _, err := client.OpenRepositoryArchive(context.Background(), "buchin", "cuanaff", tc.format, tc.ref, "fixture"); err == nil {
			t.Errorf("accepted format=%q ref=%q", tc.format, tc.ref)
		}
	}
	if IsValidGitHubRepoName("bad..owner") {
		t.Error("expected IsValidGitHubRepoName to reject double dots")
	}
	if !IsValidGitHubRepoName("valid.repo-1_2") {
		t.Error("expected IsValidGitHubRepoName to accept valid repo name")
	}
}

func TestOpenRepositoryArchivePreservesSlashRefOnWireAndHeaders(t *testing.T) {
	const secret = "ghp_wire_secret_fixture"
	var gotURIs []string
	var gotUA, gotAPIVer string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURIs = append(gotURIs, r.RequestURI)
		gotUA = r.Header.Get("User-Agent")
		gotAPIVer = r.Header.Get("X-GitHub-Api-Version")
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	client := NewArchiveClient()
	client.SetAPIBaseURL(server.URL)
	for _, tc := range []struct{ ref, wantURI string }{
		{"refs/heads/main", "/repos/buchin/cuanaff/tarball/refs/heads/main"},
		{"feature/branch", "/repos/buchin/cuanaff/tarball/feature/branch"},
	} {
		resp, err := client.OpenRepositoryArchive(context.Background(), "buchin", "cuanaff", "tarball", tc.ref, secret)
		if err != nil {
			t.Fatalf("ref=%q err=%v", tc.ref, err)
		}
		resp.Body.Close()
		got := gotURIs[len(gotURIs)-1]
		if got != tc.wantURI {
			t.Errorf("ref=%q wire RequestURI=%q want=%q", tc.ref, got, tc.wantURI)
		}
		if gotUA != "Cuan" || gotAPIVer != "2022-11-28" {
			t.Errorf("ref=%q unexpected headers User-Agent=%q X-GitHub-Api-Version=%q", tc.ref, gotUA, gotAPIVer)
		}
	}
}

func TestOpenRepositoryArchiveDoesNotForwardAuthOnGitHubRedirect(t *testing.T) {
	const secret = "ghp_redirect_secret_fixture"
	calls := 0
	client := NewArchiveClient()
	client.httpClient.Transport = archiveRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer "+secret {
				t.Fatalf("API request did not carry expected owner auth")
			}
			return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://codeload.github.com/buchin/cuanaff/legacy.tar.gz/abc123"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		}
		if r.URL.Host != "codeload.github.com" || r.Header.Get("Authorization") != "" {
			t.Fatalf("redirect request leaked auth or used an unexpected host: %s auth=%q", r.URL.Host, r.Header.Get("Authorization"))
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("archive")), Request: r}, nil
	})
	client.SetAPIBaseURL("https://api.github.com")
	resp, err := client.OpenRepositoryArchive(context.Background(), "buchin", "cuanaff", "tarball", "abc123", secret)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if calls != 2 {
		t.Fatalf("expected one safe redirect, got %d requests", calls)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil || string(got) != "archive" {
		t.Fatalf("unexpected redirected archive body %q err=%v", got, err)
	}
}

func TestOpenRepositoryArchiveHonorsRequestDeadline(t *testing.T) {
	client := NewArchiveClient()
	client.SetAPIBaseURL("https://api.github.com")
	client.httpClient.Transport = archiveRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := client.OpenRepositoryArchive(ctx, "buchin", "cuanaff", "tarball", "main", "fixture-secret"); err == nil || strings.Contains(err.Error(), "fixture-secret") {
		t.Fatalf("request deadline was not handled safely: %v", err)
	}
}
