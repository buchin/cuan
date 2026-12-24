# Connecting a remote MCP server

Cuan can discover and run tools from a remote MCP server. Each Cuan installation
owns its server URL and sign-in credentials. No provider URL, client credential,
or hosted Cuan callback is built into the open-source application.

## Set the public Cuan URL

Browser sign-in needs a callback that the MCP provider can reach. Set
`CUAN_PUBLIC_APP_URL` to the public origin people use to open this Cuan instance:

```dotenv
CUAN_PUBLIC_APP_URL=https://cuan.example.com
```

Use the origin only: include the scheme and host, with no path, query, fragment,
or trailing slash. Production requires HTTPS. For local development,
`http://localhost:8080` is allowed.

Docker Compose passes this setting into the app container. The starter value is
`http://localhost:8080`; replace it with the public HTTPS URL for a hosted
installation. Staging Compose uses port 8081 locally. After changing the
environment file, recreate or restart the app service so it receives the value.

## Connect in Cuan

1. Open **Settings → Apps & Skills → Add MCP server**.
2. Enter a name and the MCP server URL that the Cuan server can reach.
3. Choose whether the connector is available to **All projects** or one
   selected project. Project scope controls where Cuan offers and executes its
   tools; the connection and encrypted credentials remain owned by this Cuan
   installation.
4. Choose **Sign in with the provider**. Cuan uses Streamable HTTP for OAuth.
5. Complete the provider's consent page, then return to Cuan while it checks
   what the server offers. A connector can provide tools, resources, resource
   templates, or prompts. An authorized agent can discover and use them on demand.

Cuan supports the MCP authorization-code flow with PKCE and public client
registration through Client ID Metadata Documents or Dynamic Client
Registration. Some providers require an OAuth app that the installation owner
registers first. Expand **Use a pre-registered OAuth app**, register the exact
callback URL shown there with the provider, then enter that app's client ID and
secret. Cuan encrypts the secret with the rest of the connector credentials.
On reconnect, leave the fields blank to keep the saved client. To return to
standard MCP registration, select **Clear saved OAuth client and use standard
registration**. A pre-registered public client can leave the secret blank.

The provider must issue a refresh token for Cuan to keep the connection active.
If it does not, Cuan reports that sign-in could not be kept connected. Use
**Token or custom headers** for servers that require a manual credential or do
not support the standard MCP OAuth flow.

Refresh credentials are encrypted in Cuan's connector storage. The OAuth
callback and public client metadata are tied to `CUAN_PUBLIC_APP_URL`; each
self-hosted installation therefore registers itself with the provider rather
than sharing a central Cuan client identity.

For an optional first-party example, see [Connecting Dojo's MCP
server](dojo-mcp-integration.md). It uses the same generic connector and keeps
the Dojo endpoint and bearer token under each operator's control.

### Local stdio credentials that must be files

A local stdio MCP server can receive a credential as a file when its CLI or
SDK requires a file path, such as an SSH signing key. In **Settings → Apps &
Skills → Add MCP server**, choose **stdio**, add an environment variable name
for the file path, and select a text key or certificate file. The file contents
are encrypted in the connector's saved credentials. When the connector starts,
Cuan creates the file inside that process's private temporary home directory
with owner-only read and write permission, then sets the selected environment
variable to the path. Cuan removes the temporary directory when the process
stops. A local stdio process can read the credential while it is running, so
only connect tools you trust. This does not pass the host's SSH agent or reuse
ambient developer credentials.

Each file is limited to 64 KiB; a connector can save up to 16 files and 512 KiB
in total. This is for text credentials. The file picker reads the selected file
in the browser and sends its contents to this Cuan installation over the normal
authenticated connection.

## Private MCP servers on self-hosted installations

Remote MCP connectors cannot reach loopback, private, or link-local network
addresses by default. When an endpoint is intentionally hosted on a private
network, open that connector's advanced connection settings and enable private
network access for that connector. Keep its project scope as narrow as the work
requires. This permission is stored with the connector and is checked again
when Cuan restores it after a restart.

A self-hosted operator may instead set `CUAN_MCP_ALLOW_PRIVATE_NETWORK=true`
in the installation environment as a broad compatibility override for every
remote MCP connector. Docker Compose passes this setting to the app container.
Leave it `false` for the default public-endpoint policy, and recreate or restart
the app service after changing it. The per-connector setting remains visible as
the owner's explicit choice; the operator override does not rewrite it.

This setting applies to every remote MCP connector in that Cuan installation.
When enabled, connectors can reach services available from the Cuan host,
including other containers on its network. Only enable it when connector owners
are trusted with that network and the host's firewall and network isolation are
configured for those connections. It is an operator setting, not a per-provider
or per-project permission. Project scope and per-agent tool permissions still
apply to which discovered tools an agent can use.

## Provider-requested input

When a connected MCP tool needs more information, Cuan can continue the same
tool call from its Inbox card. Form requests are validated against the
provider's supported schema. For URL-mode requests, Cuan shows the reason and
destination host, then opens the provider flow only after the owner clicks.
The full URL, including any one-time flow state, stays encrypted with the MCP
continuation and is revealed to the browser only for that explicit action.
After the owner returns and confirms completion, Cuan resumes the same tool
call without sending passwords or other browser-entered secrets through the
form response. Provider URLs must use HTTPS; HTTP is allowed only for local
loopback development.

Tools that implement the [MCP Tasks extension](https://tasks.extensions.modelcontextprotocol.io/specification/2026-07-28/tasks)
can return a task handle for long-running work. When the server advertises the
extension, Cuan declares support, polls at the interval suggested by the server,
and returns the final tool result when the task reaches a terminal state. If the
task needs owner input, Cuan presents the request in Inbox and resumes that same
server task after the owner responds. When the calling Cuan execution is
cancelled, Cuan sends `tasks/cancel`; the provider controls whether its work can
stop immediately. Temporary network failures and HTTP 408, 425, 429, or 5xx
responses while reading task status use bounded backoff and retry without
cancelling the provider task. If status remains unreadable, Cuan reports that
the provider task may still be running rather than claiming it stopped.

Remote tool definitions preserve standard MCP title, input schema, output
schema, and annotations. Annotations are untrusted hints from the server; Cuan
never uses them to grant permission or treat an operation as safe.

Remote resources and prompts follow the MCP server's standard `resources/list`,
`resources/templates/list`, `resources/read`, `prompts/list`, and `prompts/get`
methods. Cuan namespaces resource URIs, templates, and prompt names by connector.
An MCP client can fill in a template and pass the resulting URI to
`resources/read`. Each read or prompt expansion checks the connector's current
connection, project scope, and agent permission. Disabling a connector for an
agent removes its context from that agent's sessions and blocks later reads.

Connector access controls resources and prompts as a whole. The per-tool
allowlist in **Settings → Apps & Skills** applies to tool calls; it does not
filter individual resources or prompts. A server that does not implement one
of these optional MCP capabilities is simply omitted from that list. Failures
loading tool, resource, or prompt definitions are reported in the standard MCP
response `_meta.cuanWarnings`; the Cuan connector-context API also returns a
`warnings` field. Warnings avoid including provider response bodies or
credentials.

## Limitations

If a tool is missing from an agent session, call `inspect_connector_tools`
with the connector's exact name or app ID. It lists only tools available in
that session. `no_available_tools` means discovery completed without tools
visible for that connector. Check its connection, project scope, and agent
permissions in Settings. `discovery_unavailable` means that a connector in the
session's scope failed to load its tools. An error for the entire discovery call
means Cuan could not verify which tools are available from any connector.

- OAuth is currently available for Streamable HTTP, not the legacy SSE transport.
- MCP Tasks are currently available for the 2026-07-28 Streamable HTTP protocol.
  Task polling runs inside the current Cuan tool execution, which is bounded
  to 30 minutes by default. Set `CUAN_MCP_TASK_TIMEOUT` to a duration from
  `1s` through `24h` to fit the installation's workload. The same bound applies
  to the HTTP request and provider polling. Missing or invalid values use the
  30-minute default. Inbox-backed calls save the opaque provider task handle
  encrypted with the owning Inbox request before polling, and save any returned
  input request or final result. A Cuan process restart does not continue polling
  in the background; when the interrupted Inbox request is resumed, Cuan can reuse
  that checkpoint to continue the same provider task without repeating the
  original `tools/call`. Recovery requires the saved Inbox request and connector
  authorization to remain available.
- Resources and prompts require an MCP transport. Legacy REST tool adapters do
  not expose those capabilities.
- Provider consent screens, scopes, account selection, and registration rules
  are controlled by that provider.
- A provider that requires a pre-registered client outside standard MCP
  registration may need a provider-specific setup before it can connect.
- A project-scoped connector is available to work in that project, including
  its Inbox rooms, tasks, and project terminal. It is hidden from other
  projects. Existing connectors remain available to all projects until their
  owner changes the scope in Settings.
- Changing the public URL after registering a provider client can invalidate
  its redirect URI. Update the provider registration to match the new callback.

