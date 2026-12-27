package mcp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// ValidateRemoteMCPURL validates that a Remote MCP URL uses http/https, has no embedded credentials,
// and (unless allowPrivate is true) does not target loopback, private, or link-local addresses.
func ValidateRemoteMCPURL(rawURL string, allowPrivate bool) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("base_url is required for remote MCP server")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid remote MCP URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("remote MCP URL must use http or https scheme")
	}
	if parsed.User != nil {
		return errors.New("remote MCP URL must not contain embedded credentials")
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return errors.New("remote MCP URL must include a valid hostname")
	}
	if allowPrivate {
		return nil
	}

	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") ||
		strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
		return errors.New("remote MCP URL cannot target private or local hostnames")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicMCPIP(ip) {
			return errors.New("remote MCP URL cannot target loopback, private, or link-local IP addresses")
		}
	}
	return nil
}

func isPublicMCPIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast() && !addr.IsLinkLocalMulticast() && !addr.IsMulticast()
}

func newSafeMCPTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, fmt.Errorf("invalid remote MCP destination")
			}
			addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("remote MCP host could not be resolved: %w", err)
			}
			if len(addrs) == 0 {
				return nil, errors.New("remote MCP host has no IP addresses")
			}
			for _, a := range addrs {
				if a.Zone != "" || !isPublicMCPIP(a.IP) {
					return nil, errors.New("remote MCP destination must be a public network address")
				}
			}
			var lastErr error
			for _, a := range addrs {
				conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port))
				if dErr == nil {
					return conn, nil
				}
				lastErr = dErr
			}
			return nil, lastErr
		},
	}
}
