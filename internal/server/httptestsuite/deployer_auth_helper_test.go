package httptestsuite

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/buchin/cuan/internal/auth"
	"github.com/buchin/cuan/internal/server"
)

var testOwnerTokens sync.Map // *server.Server -> string

func newTestOwnerAuth(t *testing.T) (*auth.Service, string) {
	t.Helper()
	authSvc := auth.NewService(auth.NewMemoryStore())
	ownerSetup, err := authSvc.Setup(context.Background(), "owner@cuan.test", "ownerPassword123")
	if err != nil {
		t.Fatalf("failed to setup test owner: %v", err)
	}
	return authSvc, ownerSetup.Token
}

func registerTestOwnerToken(t *testing.T, srv *server.Server, token string) {
	t.Helper()
	testOwnerTokens.Store(srv, token)
	t.Cleanup(func() { testOwnerTokens.Delete(srv) })
}

func serveAuthed(srv *server.Server, w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") == "" {
		if tok, ok := testOwnerTokens.Load(srv); ok {
			if s, ok := tok.(string); ok && s != "" {
				r = r.Clone(r.Context())
				r.Header.Set("Authorization", "Bearer "+s)
			}
		}
	}
	srv.Router().ServeHTTP(w, r)
}
