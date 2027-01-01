package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/buchin/cuan/internal/project"
	"github.com/buchin/cuan/internal/task"
)

const (
	builtinHTTPRequestToolName   = "cuan__http_request"
	builtinHTTPRequestMaxBody    = 64 * 1024
	builtinHTTPRequestMaxResp    = 32 * 1024
	builtinHTTPRequestDefTimeout = 20 * time.Second
	builtinHTTPRequestMaxTimeout = 60 * time.Second
)

func builtinHTTPRequestToolSchema() map[string]any {
	return map[string]any{
		"name":        builtinHTTPRequestToolName,
		"description": "Send a bounded HTTPS/HTTP API request (e.g. Cloudflare DNS, REST APIs) with server-side leased credentials from the Owner pool via bearer_secret_ref or {\"$cuan_secret\":\"secret:KEY_NAME\"} in headers; secret values never leave the server, responses are redacted, and calls are audited.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"method": map[string]any{
					"type":        "string",
					"description": "HTTP method: GET, POST, PUT, PATCH, DELETE, or HEAD (default GET).",
					"enum":        []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"},
				},
				"url": map[string]any{
					"type":        "string",
					"description": "Target public http:// or https:// URL (loopback, private, and link-local hosts are rejected).",
				},
				"bearer_secret_ref": map[string]any{
					"type":        "string",
					"description": "Optional secret resource ID (e.g. secret:ARACIN_CF_API_TOKEN) injected server-side as Authorization: Bearer <token>.",
				},
				"headers": map[string]any{
					"type":        "object",
					"description": "Optional request headers. Values may be strings or {\"$cuan_secret\":\"secret:KEY_NAME\"}.",
				},
				"body": map[string]any{
					"description": "Optional request body string (max 64 KB) or JSON object/array.",
				},
				"timeout_seconds": map[string]any{
					"type":        "integer",
					"description": "Optional request timeout in seconds (default 20, max 60).",
				},
			},
			"required":             []string{"url"},
			"additionalProperties": false,
		},
	}
}

func isAllowedHTTPMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
		return true
	default:
		return false
	}
}

func isDisallowedBrokerIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func isDisallowedBrokerHTTPTarget(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("invalid URL")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("only http:// and https:// URLs are allowed")
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return nil, errors.New("URL host is required")
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return nil, errors.New("loopback and localhost targets are not allowed")
	}
	if ip := net.ParseIP(host); ip != nil && isDisallowedBrokerIP(ip) {
		return nil, errors.New("private, loopback, and link-local targets are not allowed")
	}
	return u, nil
}

func newBrokerHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if isDisallowedBrokerIP(ipAddr.IP) {
					return nil, errors.New("target resolved to a private or loopback IP")
				}
			}
			if len(ips) == 0 {
				return nil, errors.New("target host did not resolve")
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if _, err := isDisallowedBrokerHTTPTarget(req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
}

func replaceSecretMarkers(s string, byMarker map[string]string) string {
	for marker, secret := range byMarker {
		if marker != "" {
			s = strings.ReplaceAll(s, marker, secret)
		}
	}
	return s
}

func filterBrokerResponseHeaders(h http.Header, secretByKey map[string]string) map[string]string {
	out := map[string]string{}
	for _, key := range []string{"Content-Type", "X-Request-Id", "Cf-Ray", "Retry-After"} {
		if v := strings.TrimSpace(h.Get(key)); v != "" {
			out[strings.ToLower(key)] = redactResourceSecretValues(v, secretByKey)
		}
	}
	return out
}

func doBrokerHTTPRequest(ctx context.Context, client *http.Client, method, targetURL string, headers map[string]string, bodyBytes []byte, secretByKey map[string]string) (map[string]any, error) {
	var bodyReader io.Reader
	if len(bodyBytes) > 0 {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	limited, readErr := io.ReadAll(io.LimitReader(resp.Body, builtinHTTPRequestMaxResp+1))
	if readErr != nil {
		return nil, readErr
	}
	truncated := len(limited) > builtinHTTPRequestMaxResp
	if truncated {
		limited = limited[:builtinHTTPRequestMaxResp]
	}
	bodyText := redactResourceSecretValues(string(limited), secretByKey)
	if truncated {
		bodyText += "\n...[truncated]"
	}
	return map[string]any{
		"ok":           resp.StatusCode >= 200 && resp.StatusCode < 300,
		"status":       resp.StatusCode,
		"url":          redactResourceSecretValues(targetURL, secretByKey),
		"content_type": resp.Header.Get("Content-Type"),
		"headers":      filterBrokerResponseHeaders(resp.Header, secretByKey),
		"body":         bodyText,
	}, nil
}

func (s *Server) handleTaskAgentBuiltinHTTPRequest(
	w http.ResponseWriter,
	r *http.Request,
	g taskAgentGrant,
	detail *task.TaskDetailResponse,
	settings project.Settings,
	invocationID string,
	arguments map[string]any,
) {
	now := time.Now().UTC()
	resourceID := "tool:" + builtinHTTPRequestToolName
	evalOK, evalMode, reason, _ := project.EvaluateResourceAccess(settings, resourceID, g.TaskID, "pull", now)
	if !evalOK {
		decision := "deny"
		if evalMode == "approval" {
			decision = "approval_required"
		}
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinHTTPRequestToolName, Operation: "invoke", Decision: decision, ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSONError(w, http.StatusForbidden, "resource requires owner approval")
		return
	}

	rawURL, _ := arguments["url"].(string)
	targetURL, err := isDisallowedBrokerHTTPTarget(rawURL)
	if err != nil {
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinHTTPRequestToolName, Operation: "invoke", Decision: "deny", ReasonCode: "target_rejected", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSONError(w, http.StatusForbidden, err.Error())
		return
	}

	method, _ := arguments["method"].(string)
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodGet
	}
	if !isAllowedHTTPMethod(method) {
		respondJSONError(w, http.StatusBadRequest, "unsupported HTTP method")
		return
	}

	timeout := builtinHTTPRequestDefTimeout
	if rawTimeout, ok := arguments["timeout_seconds"].(float64); ok && rawTimeout > 0 {
		timeout = time.Duration(rawTimeout) * time.Second
		if timeout > builtinHTTPRequestMaxTimeout {
			timeout = builtinHTTPRequestMaxTimeout
		}
	}

	secrets := &taskResourceSecretLeases{byKey: map[string]string{}, byMarker: map[string]string{}}
	bearerRef, _ := arguments["bearer_secret_ref"].(string)
	bearerRef = strings.TrimSpace(bearerRef)
	if bearerRef != "" {
		if !strings.HasPrefix(bearerRef, "secret:") {
			respondJSONError(w, http.StatusBadRequest, "bearer_secret_ref must reference a secret: resource")
			return
		}
		bearerName := strings.TrimPrefix(bearerRef, "secret:")
		if _, err := s.resolveResourceSecretReferences(r.Context(), settings, detail.ProjectID, g.TaskID, map[string]any{"bearer": map[string]any{"$cuan_secret": bearerRef}}, secrets); err != nil || secrets.byKey[bearerName] == "" {
			reasonCode := "credential_unavailable"
			if err != nil {
				reasonCode = err.Error()
			}
			recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: bearerRef, Category: "secret", ResourceName: bearerName, Operation: "lease", Decision: "deny", ReasonCode: reasonCode, PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
			respondJSONError(w, http.StatusForbidden, "HTTP credential "+bearerRef+" is unavailable or not granted")
			return
		}
		if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: bearerRef, Category: "secret", ResourceName: bearerName, Operation: "lease", Decision: "allow", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID}); err != nil {
			respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable; refusing secret lease")
			return
		}
	}

	headers := map[string]string{}
	if rawHeaders, ok := arguments["headers"].(map[string]any); ok {
		resolvedHeaders, err := s.resolveResourceSecretReferences(r.Context(), settings, detail.ProjectID, g.TaskID, rawHeaders, secrets)
		if err != nil {
			respondJSONError(w, http.StatusForbidden, "header secret reference is unavailable or not granted: "+err.Error())
			return
		}
		if m, ok := resolvedHeaders.(map[string]any); ok {
			for k, v := range m {
				ks := strings.TrimSpace(k)
				vs, ok := v.(string)
				if ks == "" || !ok {
					continue
				}
				headers[ks] = replaceSecretMarkers(vs, secrets.byMarker)
			}
		}
	}
	if bearerRef != "" {
		bearerName := strings.TrimPrefix(bearerRef, "secret:")
		headers["Authorization"] = "Bearer " + secrets.byKey[bearerName]
	}

	var bodyBytes []byte
	if rawBody, exists := arguments["body"]; exists && rawBody != nil {
		switch b := rawBody.(type) {
		case string:
			bodyBytes = []byte(replaceSecretMarkers(b, secrets.byMarker))
		default:
			resolvedBody, err := s.resolveResourceSecretReferences(r.Context(), settings, detail.ProjectID, g.TaskID, rawBody, secrets)
			if err != nil {
				respondJSONError(w, http.StatusForbidden, "body secret reference is unavailable or not granted: "+err.Error())
				return
			}
			encoded, err := json.Marshal(resolvedBody)
			if err != nil {
				respondJSONError(w, http.StatusBadRequest, "invalid request body")
				return
			}
			bodyBytes = []byte(replaceSecretMarkers(string(encoded), secrets.byMarker))
			hasContentType := false
			for k := range headers {
				if strings.EqualFold(k, "Content-Type") {
					hasContentType = true
					break
				}
			}
			if !hasContentType {
				headers["Content-Type"] = "application/json"
			}
		}
		if len(bodyBytes) > builtinHTTPRequestMaxBody {
			respondJSONError(w, http.StatusBadRequest, "request body exceeds maximum length")
			return
		}
	}

	if len(secrets.byKey) > 0 && bearerRef == "" {
		for name := range secrets.byKey {
			if err := recordResourceAuditErr(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: "secret:" + name, Category: "secret", ResourceName: name, Operation: "lease", Decision: "allow", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID}); err != nil {
				respondJSONError(w, http.StatusServiceUnavailable, "audit log is unavailable; refusing secret lease")
				return
			}
		}
	}

	execCtx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	respPayload, reqErr := doBrokerHTTPRequest(execCtx, newBrokerHTTPClient(timeout), method, targetURL.String(), headers, bodyBytes, secrets.byKey)
	if reqErr != nil {
		recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinHTTPRequestToolName, Operation: "invoke", Decision: "error", ReasonCode: "http_request_failed", PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
		respondJSON(w, http.StatusOK, map[string]any{
			"url":   redactResourceSecretValues(targetURL.String(), secrets.byKey),
			"ok":    false,
			"error": redactResourceSecretValues("HTTP request failed: "+reqErr.Error(), secrets.byKey),
		})
		return
	}

	decision := "allow"
	if okVal, _ := respPayload["ok"].(bool); !okVal {
		decision = "error"
	}
	recordResourceAudit(ResourceAuditEvent{TaskID: g.TaskID, ProjectID: detail.ProjectID, ResourceID: resourceID, Category: "tool", ResourceName: builtinHTTPRequestToolName, Operation: "invoke", Decision: decision, ReasonCode: reason, PolicyVersion: settings.ResourcePolicyVersion, InvocationID: invocationID})
	respondJSON(w, http.StatusOK, respPayload)
}
