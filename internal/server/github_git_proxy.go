package server

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/buchin/cuan/internal/git"
	"github.com/go-chi/chi/v5"
)

func classifyGitProxyError(err error) string {
	if err == nil {
		return "none"
	}
	var dnsErr *net.DNSError
	var tlsErr tls.RecordHeaderError
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "context_canceled"
	case errors.As(err, &dnsErr):
		return "dns_error"
	case errors.As(err, &tlsErr):
		return "tls_error"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection_reset"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "network_timeout"
	default:
		return "upstream_error"
	}
}

// githubGitBaseURL is overridable in tests only.
var githubGitBaseURL = "https://github.com"

// handleTaskAgentGitHubGitProxy exposes a strictly read-only Git Smart-HTTP
// proxy (git-upload-pack only) backed by the Owner's saved GitHub connection.
//
// Security contract:
//   - The real Owner GitHub token stays strictly inside the server process and
//     never enters the task shell, environment, CLI argv, or logs.
//   - Write operations (git-receive-pack / push) are rejected with 403 at the
//     HTTP layer before any upstream request is sent.
//   - Incoming Authorization and Cookie headers are stripped before proxying so
//     short-lived task bearer tokens never leave Cuan.
func (s *Server) handleTaskAgentGitHubGitProxy(w http.ResponseWriter, r *http.Request) {
	_, latest, ok := s.authenticateTaskAgentGrant(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")

	owner := strings.TrimSpace(chi.URLParam(r, "owner"))
	repo := strings.TrimSuffix(strings.TrimSpace(chi.URLParam(r, "repo")), ".git")
	if !git.IsValidGitHubRepoName(owner) || !git.IsValidGitHubRepoName(repo) || strings.Contains(owner, "..") || strings.Contains(repo, "..") {
		respondJSONError(w, http.StatusBadRequest, "Invalid GitHub owner or repository name.")
		return
	}

	var upstreamSuffix string
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/info/refs"):
		if r.URL.Query().Get("service") != "git-upload-pack" {
			respondJSONError(w, http.StatusForbidden, "Only read-only git-upload-pack is allowed.")
			return
		}
		upstreamSuffix = "/info/refs"
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-upload-pack"):
		upstreamSuffix = "/git-upload-pack"
	default:
		respondJSONError(w, http.StatusForbidden, "Only read-only git-upload-pack is allowed.")
		return
	}

	ownerID, err := s.taskArtifactOwner(r.Context(), latest)
	if err != nil {
		respondJSONError(w, http.StatusConflict, "This task has no owner GitHub connection scope.")
		return
	}
	_, token, _, status, err := s.loadSavedGitHubConnection(ownerID)
	if err != nil {
		respondJSONError(w, status, err.Error())
		return
	}
	target, err := url.Parse(githubGitBaseURL)
	if err != nil {
		respondJSONError(w, http.StatusInternalServerError, "Invalid upstream Git configuration.")
		return
	}

	basicAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+strings.TrimSpace(token)))
	upstreamPath := "/" + owner + "/" + repo + ".git" + upstreamSuffix
	allowedHost := target.Host

	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{
			ResponseHeaderTimeout: 30 * time.Second,
			Proxy:                 http.ProxyFromEnvironment,
		},
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.URL.Path = upstreamPath
			req.URL.RawPath = ""
			req.Host = target.Host
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			req.Header.Del("Proxy-Authorization")
			req.Header.Set("Authorization", basicAuth)
			req.Header.Set("User-Agent", "git/cuan-readonly-proxy")
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, proxyErr error) {
			log.Printf("github git proxy upstream failure method=%s owner=%s repo=%s category=%s", req.Method, owner, repo, classifyGitProxyError(proxyErr))
			respondJSONError(rw, http.StatusBadGateway, "Failed to reach upstream Git repository.")
		},
		ModifyResponse: func(resp *http.Response) error {
			if loc := resp.Header.Get("Location"); loc != "" {
				if parsed, pErr := url.Parse(loc); pErr == nil && parsed.Host != "" && !strings.EqualFold(parsed.Host, allowedHost) {
					resp.Header.Del("Location")
				}
			}
			return nil
		},
	}
	proxy.ServeHTTP(w, r)
}
