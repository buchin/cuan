# Cuan OSS Extensibility: MCP Servers and Skills

## Cuan stays provider-neutral

Cuan is open source and self-hostable. Its core should provide a reusable MCP
client and a clear way to connect tools. Provider-specific services remain
optional: each Cuan operator can connect the instance they control, without
making Cuan depend on that provider or shipping its endpoint and secret in the
core repository.

This keeps the useful integration work shareable across Cuan installations:
the protocol support, connection flow, credential handling, discovery, agent
permissions, and failure reporting belong in Cuan. A provider can publish an
optional connector recipe or setup guide for its own server.

## Connection model

Cuan connects to MCP servers through the standard MCP protocol. The registered
client supports the current stateless `2026-07-28` lifecycle over Streamable
HTTP and stdio, and falls back to the `2025-11-25` initialize handshake for
servers on earlier revisions. The older SSE transport keeps its legacy
handshake. It discovers tools from the server and calls them through MCP; it
does not assume provider-specific paths such as `/mcp/tools` or `/mcp/call`.
Text, image/audio data, resource links, embedded resources, and structured
results are preserved when returned by the server.

An operator can add a server from **Settings → Integrations**. A remote server
uses its MCP endpoint and, when required, a bearer token, provider-specific HTTP
authentication header, or provider sign-in. A local stdio server runs as a
process on the Cuan host; the operator supplies its installed command, one
argument per field, and any environment variables it needs. Cuan validates the
connection and returns the tools it discovered. Remote HTTP(S) destinations are
checked against Cuan's public network policy; loopback, private, and link-local
targets are rejected by default.

The operator can make a connector available to all projects or assign it to
one project. All-projects remains the default for existing and new connectors.
A project assignment controls where Inbox, task, and project-terminal work can
discover and execute the connector's tools. Cuan derives that project from the
server-side room, task, or terminal capability. The endpoint or project name
sent by an agent is not accepted as proof of project access. Connector URLs and
encrypted credentials remain owned by the Cuan installation; project scope
does not create another provider account.

Credentials are encrypted in Cuan's connector store. Custom headers are
available to HTTP/SSE connectors. Stdio environment variables are encrypted
with the connector and sent only to that local process. They must come from the
operator's own provider account or deployment. Cuan must never borrow a
developer's ambient login or put secrets in URLs, command arguments, or logs.
The operator is responsible for installing and trusting a stdio server package
on the Cuan host.

## Agent permissions

Discovering a tool does not by itself grant it to every agent. A tool must be
available to the current project and permitted by the agent's per-agent
connector/skill bindings. Tool names are namespaced by connector when needed to
avoid collisions.

An agent can be granted a connector and each remote tool can be allowed or
blocked separately in the agent's skill settings. Disabling the connector
blocks all of its tools. Older connector bindings without a saved tool list
retain their previous behavior and allow all discovered tools until an
operator narrows that list. New tools discovered after an explicit list is
saved remain blocked until an operator allows them.

Review existing connections in each agent's skill settings. A legacy connection
with no saved list is shown with its current tools enabled; changing a tool
permission saves an explicit list for that agent and connector. Check the full
list before saving so tools that should remain available stay enabled. Repeat the
review for each agent that uses the connector.

Where a provider supports it, use a read-only credential or a separate server
configuration for read-only work as an additional boundary. Do not claim that
MCP tool discovery is a security review.

## Provider-owned MCP servers

A provider that already offers an MCP server does not need a provider-specific
implementation in Cuan. An operator can connect a server they control using
its documented MCP endpoint and authentication. The endpoint, credentials, and
enabled tools belong to that operator's Cuan configuration. Providers can
publish optional setup recipes alongside their own server documentation; Cuan
core stays independent of those providers.

Before assigning a provider connector, review the tools it exposes, the account
behind its credential, and whether the tools can change customer data, payments,
or access. Use per-tool permissions to leave write actions disabled when an
agent only needs read access. A provider credential or separate server with
narrower access remains an additional boundary where available.

## Skills

Skills provide instructions and domain knowledge; MCP servers provide callable
tools. A skill may explain when and how an agent should use tools, but it does
not grant tool access. OSS communities can distribute skills as Markdown
without requiring a Cuan core release, while each installation controls which
agents receive each connector.

## Current limitations

- Existing remote MCP bindings without an explicit allowlist continue to allow
  every discovered tool until an operator narrows them in the agent settings.
- A provider's server must be reachable from the Cuan host and accept the
  configured MCP transport and authentication.
- Project assignment controls tool availability. Provider credentials are
  still held by the Cuan installation and are not separate per-project
  accounts.
- Private or local network endpoints are rejected by default for remote
  connections. An owner can opt in per HTTP/SSE connector in its advanced
  connection settings. The connector's project scope still controls which
  project work can use it. Self-hosted operators may also set
  `CUAN_MCP_ALLOW_PRIVATE_NETWORK=true` as a broad installation-wide override;
  this applies to every remote connector and trusts connector owners with the
  Cuan host's reachable network.
- A successful connection and tool listing confirm protocol availability, not
  that a tool is safe for every task or that a requested side effect completed.
- For MCP 2026-07-28 multi-round-trip calls, the client preserves an
  `input_required` result and can retry with the provider's opaque request state
  and typed responses. The Cuan stdio MCP bridge carries the standard
  `resultType`, `inputRequests`, and `requestState` result fields; a capable
  host can retry `tools/call` with `requestState` and `inputResponses`. Inbox
  also collects supported form and URL elicitation requests and resumes the
  same tool call. Form requests are limited to scalar string, boolean, number,
  and integer fields; unsupported schemas are reported instead of being sent
  as an incomplete response. Each provider response is treated as untrusted
  data, and a completed continuation is recorded before Cuan resumes the
  conversation.

See [Integration Principles](integration-principles.md) for connection UX,
credential isolation, cancellation, and verification requirements.
