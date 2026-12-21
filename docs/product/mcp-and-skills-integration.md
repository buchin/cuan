# Cuan OSS Extensibility: MCP Servers and Skills

## Cuan stays provider-neutral

Cuan is open source and self-hostable. Its core should provide a reusable MCP
client and a clear way to connect tools. Provider-specific services such as
Dojo remain optional: each Cuan operator can connect the instance they control,
without making Cuan depend on that provider or shipping its endpoint and secret
in the core repository.

This keeps the useful integration work shareable across Cuan installations:
the protocol support, connection flow, credential handling, discovery, agent
permissions, and failure reporting belong in Cuan. A provider can publish an
optional connector recipe or setup guide for its own server.

## Connection model

Cuan connects to MCP servers through the standard MCP protocol. The registered
client supports HTTP and SSE transports for remote servers, and stdio for a
process configured on the Cuan host. It discovers tools from the server and
calls them through MCP; it does not assume provider-specific paths such as
`/mcp/tools` or `/mcp/call`.

An operator can add a server from **Settings → Integrations**. For a remote
server, the connection needs its MCP endpoint and, when required by that
server, an API key. Cuan validates the connection and returns the tools it
discovered. Remote HTTP(S) destinations are checked against Cuan's public
network policy; loopback, private, and link-local targets are rejected by
default.

Credentials are encrypted in Cuan's connector store. They must come from the
operator's own provider account or deployment. Cuan must never borrow a
developer's ambient login or put secrets in URLs, command arguments, or logs.

## Agent permissions

Discovering a tool does not by itself grant it to every agent. Cuan exposes
connected MCP tools to agents through per-agent connector/skill bindings. Tool
names are namespaced by connector when needed to avoid collisions.

The current permission boundary is the whole connector for an agent; Cuan does
not yet support an allowlist of individual tools within one connector. Treat a
connector that contains write actions as granting those actions to every agent
bound to it. Where a provider supports it, use a read-only credential or a
separate server configuration for read-only work. Do not describe the current
binding as per-tool permission or claim that MCP tool discovery is a security
review.

## Provider-owned MCP servers

A provider that already offers an MCP server does not need a provider-specific
implementation in Cuan. For example, an operator can connect their own Dojo
deployment using that deployment's documented MCP endpoint and token. The
endpoint, token, and enabled Dojo tools belong to that operator's Cuan
configuration, not to Cuan's default installation.

Before enabling a provider connector, review the tools it exposes, the account
behind its credential, and whether the tools can change customer data, payments,
or access. If the connector combines read and write actions and the provider
cannot issue a suitably limited credential, keep it unassigned until Cuan
supports per-tool permissions or the provider offers a narrower MCP server.

## Skills

Skills provide instructions and domain knowledge; MCP servers provide callable
tools. A skill may explain when and how an agent should use tools, but it does
not grant tool access. OSS communities can distribute skills as Markdown
without requiring a Cuan core release, while each installation controls which
agents receive each connector.

## Current limitations

- Remote MCP permissions are assigned per connector to an agent, not per tool.
- A provider's server must be reachable from the Cuan host and accept the
  configured MCP transport and authentication.
- Private or local network endpoints are rejected by default for remote
  connections; local-process stdio configuration is a separate host-level
  operator choice.
- A successful connection and tool listing confirm protocol availability, not
  that a tool is safe for every task or that a requested side effect completed.

See [Integration Principles](integration-principles.md) for connection UX,
credential isolation, cancellation, and verification requirements.
