# Using Cuan

## Start with an outcome

Open **Studio**, describe what you want done, optionally attach supporting files,
and submit. Cuan keeps a conversation in **Inbox**, chooses the relevant project,
and creates execution work when needed. Informational chats do not require tasks.
You can also continue an existing conversation to preserve its context.

Clear instructions can start work directly. If a necessary choice is missing,
answer the agent in the conversation. Optional proposal buttons show the actual
scope before **Approve and start**. **Change plan** opens the composer;
**Not now** defers that proposal without starting work.

## Follow work

Inbox reports current activity and results. **Detail** opens response diagnostics;
a task message links to its execution session for progress and terminal output.
The agent should report verification and remaining blockers. Human monitoring is
optional, but you can intervene when needed. Project tasks remain available under
**Projects**; they are supporting records, not a mandatory daily form workflow.

## Organize relationships

**Contacts** holds customer conversations, tags, and notes for later recall.
Use **Settings → Integrations** to configure live chat. **Settings → Agents**
contains provider accounts. **Settings → Apps & Skills** also lets an operator
connect a remote MCP server when a project needs tools that Cuan does not
provide directly. Each Cuan installation supplies its own server URL and
sign-in; no specific remote MCP provider or credential is built into the OSS
core. See [connecting a remote MCP server](remote-mcp-integration.md).
Language, appearance, account, installation, and notification preferences are
in Settings. English is the initial UI language; changing UI language does not
rewrite user content.

## When work stops

Do not submit the same instruction repeatedly. Known safe failures may recover
once automatically; uncertain outcomes require reconciliation. Use available
**Retry** or **Check status** actions rather than copying a request into a new
conversation. Capacity-waiting work resumes automatically when a route becomes
available; its waiting view offers cancellation. See [recovery details](message_task_lifecycle.md).

For hosting and backups, use [onboarding](onboarding.md) and the
[deployment guide](deployment_recovery_guide.md).
