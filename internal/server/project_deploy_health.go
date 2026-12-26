package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// verifyDeploymentHealth only accepts a direct success at the project target.
// An inferred /healthz can fall back to Laravel's /up on the same origin.
func verifyDeploymentHealth(ctx context.Context, endpoint string, inferred bool, expectedCommit string) (string, error) {
	if endpoint == "" {
		return "", errors.New("No project health endpoint is configured. Set CUAN_PUBLICATION_HEALTH_URL or configure the project domain.")
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	probe := func(target string) (int, json.RawMessage, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil || req.URL.Host == "" || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
			return 0, nil, errors.New("The project health endpoint must be a valid HTTP or HTTPS URL.")
		}
		response, err := client.Do(req)
		if err != nil {
			return 0, nil, errors.New("The project health endpoint could not be reached.")
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return response.StatusCode, nil, nil
		}
		const maxHealthBody = 64 << 10
		body, err := io.ReadAll(io.LimitReader(response.Body, maxHealthBody+1))
		if err != nil {
			return 0, nil, errors.New("The project health response could not be read.")
		}
		if len(body) > maxHealthBody {
			return 0, nil, errors.New("The project health response exceeds 64 KiB.")
		}
		var health map[string]json.RawMessage
		if json.Unmarshal(body, &health) != nil {
			return response.StatusCode, nil, nil
		}
		return response.StatusCode, health["commit_sha"], nil
	}
	status, commit, err := probe(endpoint)
	if err == nil && status == http.StatusNotFound && inferred && strings.HasSuffix(endpoint, "/healthz") {
		status, commit, err = probe(strings.TrimSuffix(endpoint, "/healthz") + "/up")
	}
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("project health endpoint returned HTTP %d", status)
	}
	var observed string
	if commit != nil && json.Unmarshal(commit, &observed) != nil {
		return "", errors.New("The project health endpoint returned an invalid commit_sha.")
	}
	observed = strings.TrimSpace(observed)
	if observed == "" {
		return fmt.Sprintf("Project health endpoint returned HTTP %d without a release revision", status), nil
	}
	if _, err := hex.DecodeString(observed); err != nil || (len(observed) != 40 && len(observed) != 64) {
		return "", errors.New("The project health endpoint returned an invalid commit_sha. Report the full Git commit SHA.")
	}
	if !strings.EqualFold(observed, expectedCommit) {
		return "", fmt.Errorf("project health endpoint is serving commit %s, expected %s", observed, expectedCommit)
	}
	return fmt.Sprintf("Project health endpoint returned HTTP %d for commit %s", status, observed), nil
}
