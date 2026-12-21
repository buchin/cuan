package config

import "testing"

func TestMCPPrivateNetworkOptInDefaultsOff(t *testing.T) {
	t.Setenv("CUAN_ENV", "testing")
	t.Setenv("CUAN_MCP_ALLOW_PRIVATE_NETWORK", "")
	if got := Load().MCPAllowPrivateNetwork; got {
		t.Fatal("private MCP networking must remain disabled by default")
	}

	t.Setenv("CUAN_MCP_ALLOW_PRIVATE_NETWORK", "true")
	if got := Load().MCPAllowPrivateNetwork; !got {
		t.Fatal("explicit operator opt-in should enable private MCP networking")
	}

	t.Setenv("CUAN_MCP_ALLOW_PRIVATE_NETWORK", "yes")
	if got := Load().MCPAllowPrivateNetwork; got {
		t.Fatal("unrecognized values must not enable private MCP networking")
	}
}
