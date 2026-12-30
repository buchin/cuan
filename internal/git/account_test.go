package git

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAccountDiscovery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing authentication")
		}
		if r.URL.Path == "/user" {
			w.Write([]byte(`{"login":"owner","name":"Owner"}`))
			return
		}
		if r.URL.Path != "/user/repos" || r.URL.Query().Get("page") != "2" {
			t.Error("wrong pagination")
		}
		w.Write([]byte(`[{"full_name":"owner/app","default_branch":"trunk","private":true,"permissions":{"push":false}}]`))
	}))
	defer server.Close()
	client := NewClient()
	client.SetAPIBaseURL(server.URL)
	account, err := client.Account(context.Background(), "fixture")
	if err != nil || account.Login != "owner" {
		t.Fatal(account, err)
	}
	repos, err := client.AccountRepositories(context.Background(), "fixture", 2)
	if err != nil || len(repos) != 1 || repos[0].DefaultBranch != "trunk" || repos[0].Permissions.Push {
		t.Fatal(repos, err)
	}
	if _, err = client.Account(context.Background(), ""); !errors.Is(err, ErrAccessDenied) {
		t.Fatal("empty credential accepted")
	}
}
func TestAccountDiscoveryRejectsRedirect(t *testing.T) {
	reached := false
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, 302) }))
	defer source.Close()
	client := NewClient()
	client.SetAPIBaseURL(source.URL)
	if _, err := client.Account(context.Background(), "fixture"); err == nil || reached {
		t.Fatal("credential request followed redirect")
	}
}

func TestCreateRepository(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/user/repos" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"id":42,"name":"hypeshift","full_name":"buchin/hypeshift","html_url":"https://github.com/buchin/hypeshift","clone_url":"https://github.com/buchin/hypeshift.git","default_branch":"main","private":true}`))
	}))
	defer server.Close()
	client := NewClient()
	client.SetAPIBaseURL(server.URL)

	repo, err := client.CreateRepository(context.Background(), CreateRepositoryRequest{
		Name:    "hypeshift",
		Private: true,
		Token:   "fixture",
	})
	if err != nil || repo.FullName != "buchin/hypeshift" || !repo.Private || repo.HTMLURL != "https://github.com/buchin/hypeshift" {
		t.Fatalf("unexpected result: repo=%+v err=%v", repo, err)
	}
	if _, err := client.CreateRepository(context.Background(), CreateRepositoryRequest{Name: "../bad", Private: true, Token: "fixture"}); !errors.Is(err, ErrRepoInvalid) {
		t.Fatalf("expected ErrRepoInvalid, got %v", err)
	}
	if _, err := client.CreateRepository(context.Background(), CreateRepositoryRequest{Name: "hypeshift", Private: true, Token: ""}); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied, got %v", err)
	}
}

func TestInspectRepository(t *testing.T) {
	const headSHA = "c521b8e1eef7ca7e178fbb638be748e66a01fe94"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatalf("missing bearer token")
		}
		switch r.URL.Path {
		case "/repos/buchin/hypeshift":
			w.Write([]byte(`{"id":1,"name":"hypeshift","full_name":"buchin/hypeshift","html_url":"https://github.com/buchin/hypeshift","default_branch":"main","private":true,"visibility":"private","language":"Go","size":214,"created_at":"2018-03-04T05:06:07Z"}`))
		case "/repos/buchin/hypeshift/git/ref/heads/main":
			w.Write([]byte(`{"ref":"refs/heads/main","object":{"sha":"` + headSHA + `"}}`))
		case "/repos/buchin/missing":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := NewClient()
	client.SetAPIBaseURL(server.URL)

	got, err := client.InspectRepository(context.Background(), "buchin", "hypeshift", "main", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Exists || got.Empty || !got.Private || got.Visibility != "private" || got.DefaultBranch != "main" || got.Language != "Go" || got.Size != 214 || got.CreatedAt != "2018-03-04T05:06:07Z" || got.RemoteRef != "refs/heads/main" || got.RemoteHeadSHA != headSHA {
		t.Fatalf("unexpected inspection: %+v", got)
	}

	gotUnpushed, err := client.InspectRepository(context.Background(), "buchin", "hypeshift", "unborn", "fixture")
	if err != nil || !gotUnpushed.Exists || gotUnpushed.RemoteHeadSHA != "" {
		t.Fatalf("unexpected unborn-branch inspection: %+v err=%v", gotUnpushed, err)
	}

	missing, err := client.InspectRepository(context.Background(), "buchin", "missing", "main", "fixture")
	if err != nil || missing.Exists || !missing.Empty {
		t.Fatalf("unexpected missing repo inspection: %+v err=%v", missing, err)
	}
}
