# One assistant, multiple AI brains

Studio and new conversations use the public assistant (`agent_cuan`), including
its saved display name in **Settings → Assistant & AI Brain**. Internal account
names and historical roles are not recipients users need to choose. Existing
conversations keep their IDs and history; new turns use the public identity.

## Settings

The assistant name is saved on the server and restored after reload. The browser
cache is updated only after a successful save. AI brains appear as a quiet list;
open a row to edit its display name and preferred model, check the connection,
or disconnect it. Leave the preferred model empty for Auto. Legacy server
profiles remain read-only; their authentication is managed by the installation.
BYOK entries retain their existing provider configuration and connection checks.

The preferred model is a preference for that connection, not a promise that the
provider makes it available. An unsupported model can fail; connection status and
recorded output remain the source of truth. The UI does not infer vision support
or readiness from a hardcoded model name. Saved keys are never displayed in full.

## Native brain routing and recovery

Only the request owner's explicitly saved private native profiles are eligible.
The pool distributes new selections across eligible profiles, skips cooldowns,
and uses cross-process session leases to avoid oversubscribing an account.
The runner receives the owner identity from the authenticated server claim.
It does not borrow an ambient runner login for an owner-scoped claim.

When a native brain reports exhausted quota, the runner finishes that process,
records its cooldown, and selects another eligible brain. It keeps the same task,
attempt, workspace and approval. The continuation prompt requires inspection of
saved files, reports and external effects before performing unfinished work;
uncertain operations must be reconciled before being repeated. Native provider
sessions are not transferred across accounts. A confirmed final task report is
not repeated. Cancellation stops the routing loop as well as the current process.

Provider failures and task interruptions are different from business revisions.
Quota interruptions are recorded as usage-limit failures instead of user
cancellation. Existing launch guards, durable approval, active-work checks and
idempotency remain in force. When capacity is unavailable before launch, the
existing task stays queued and is checked automatically until its launch expires;
Cuan does not create another task or reassign the public assistant to a brain.

Safe Inbox reply turns that exhaust available capacity remain queued as the
**same saved request**. The dispatcher rechecks after 30 seconds. Cancellation
remains available, and unknown or unsafe tool outcomes are not automatically
replayed. Capacity waiting is bounded to 24 hours from acceptance; after that,
the message is retained for an explicit retry. Old failed/cancelled requests are
not silently replayed when this release is installed.

## Work status and typography

Only doing/in-progress/running tasks count as working. Review is counted
separately; backlog, queued, cancelled and completed tasks are not working.
Stopped task cards do not claim successful completion. Tasks no longer expose
an Agent column, assignee filter or assignee selector. Historical execution
metadata remains available for diagnostics.

The Project view supplies the reference hierarchy: readable 14px primary list
text, muted 12px metadata and clear spacing. Inbox and Tasks follow that hierarchy.
The sidebar brand uses a 28px mark and 18px wordmark. Account status in settings
uses a single text summary; model and connection details belong in a SlideDrawer.

## Slow repository connections

Cuan persists a new project's identity before cloning. Cloning has a 45-second
budget, reduced when necessary to leave five seconds for persisting status before
the request deadline. A slow download leaves a visible, saved project with a clear
synchronization message. Retry synchronization on that project rather than
creating a duplicate.

## Verification, rollout and rollback

On mobile, open **Akun → Pengaturan → Assistant & AI Brain** to manage the
assistant and its brains. The settings shortcut is directly below your identity
in the account menu, marked with a gear icon. It is also available from the
desktop account menu and the Settings sidebar entry.
Settings uses a single-column category list on desktop and mobile. Open a
category to edit its settings and use Back to Settings to return to the list;
existing category deep links remain supported. Brain details remain in a drawer.

Queue recovery only revives launches interrupted by a server restart or a
previous terminal-status reconciliation. Rejected or changed requests remain
stopped; a queued label must not be treated as evidence that execution started.

Targeted Go tests cover ownership, pool leases and cooldowns, quota classification,
continuation of the same workspace, cancellation, durable Inbox capacity waiting,
review counts, assistant renaming, brain metadata editing and slow clones. The
frontend deployment gate covers typechecking and browser-related regression tests.
Real desktop and mobile 390px previews are inspected before release.

Release through `fural-agent repos ship` and the repository's atomic native
release script. There is no database migration. Existing private profile metadata
accepts an optional `model_id`; older metadata remains readable. Verify the health
SHA, native runner restart, public conversation identity and saved settings after
release. The native activation script restores the previous release on failed
health checks. Operational rollback uses the existing documented release rollback;
saved conversations, credentials and project settings remain intact.

### Background review admission

Background reviews hold a separate cross-process `.review.lock` class gate, then
acquire any free slot from the same noninteractive account pool as tasks. This
limits reviews to one per account without pinning them to slot0: a task that
started first must not strand other idle slots. Total account concurrency and
reserved interactive capacity remain unchanged. Failed admission releases the
review gate, and process exit releases both OS locks. This is local capacity,
not evidence that the provider quota or a requested model is available.

### Review provider timeouts

A provider failure is not a completed review. A native timeout during a validated,
tool-free review may try another already permitted account; it cannot select an
unapproved model, bypass account cooldowns, retry task execution or hide an
uncertain tool action. The original task snapshot and native acceptance gates
remain authoritative.

When no permitted route succeeds, preserve the same durable review request in
queued state with the existing exponential backoff (30seconds to5minutes, at most
24hours from creation). No extra conversation message or execution attempt is
created. Do not start another full provider stage when the remaining request
budget cannot accommodate it. Actual errors remain in the stage journal.
Cancellation, invalid/unknown runtime activity and tool-bearing reviews do not
gain this safe retry allowance.

Historical completed reviews whose recorded last validation was a provider
failure receive one deduplicated, authorized snapshot reassessment under the
review inference reliability policy. Historical attempts, results and the failed
provider events remain unchanged. No deterministic assessment substitutes for a
provider that returned no decision.

Snapshot review runs in the isolated reply workspace. The original repository is
not added to the provider session; only explicitly delivered image directories
may be exposed for visual review. Repository AGENTS.md constraints remain in the
supplied prompt, along with saved project goal/instructions and all original
acceptance data. A focused review supplement retains ownership rules without
repeating sprint planning and worker execution procedures. Model, reasoning
preferences, timeout and native acceptance gates are unchanged. Reduced input and
workspace scope do not by themselves prove faster or successful provider output.

### Connect Codex

In **Settings → Assistant & AI Brain → Add AI Brain**, choose **OpenAI (Codex)**
and **Sign in with ChatGPT** to use your subscription. Enter the displayed
one-time code on the official ChatGPT sign-in page. The login stays available
while you reload the settings. Cancel it in the drawer if you change your mind.
ChatGPT may require you to enable **Device code login** under Security first.
Workspace administrators can manage this setting for their team.

Cuan prepares the official Codex CLI automatically when you start ChatGPT sign-in
on a supported server. Cuan verifies the download before use and checks the
private profile with `codex login status` before saving the encrypted sign-in.
The CLI handles token
refresh. Active Codex processes of one account share its private runtime cache.
Linux keeps the active cache in memory. Disconnect the brain under AI Brain
settings to remove its saved authorization. If a server restart interrupts an
unfinished login, start again from the same settings drawer.

**API key** is also available for users who want usage-based billing or a custom
Responses endpoint. Cuan checks that Codex can get a response before saving the
key. The Codex CLI must be installed on the server and runner. Under Advanced,
clear the model field to use the CLI's default.

The model picker reads the connected subscription's catalog from Codex
App Server. API-key connections read their configured endpoint's model list.
The picker keeps your saved selection if discovery temporarily fails.
For ChatGPT subscriptions, choose a reasoning effort offered by the selected
model, or select Auto to follow Codex's default. New Inbox turns, tasks, and
terminal sessions use the saved effort. A fallback model uses its own default.
**Test reply** queues one short message for that subscription through the Inbox
worker and opens the result. The check uses the saved model and effort and
allows no tools or task actions.

Cuan routes the saved account automatically. Inbox replies and assessments use
Codex in read-only mode. Approved work runs in an interactive task terminal and
uses the existing Cuan reporting and verification gates. Tasks can edit the
workspace without pausing for per-command approval. An ordinary Git workspace
gets a trust decision for the current launch. Workspaces with repository Codex
configuration still use Codex's consent prompt. Project Terminal keeps the
same live session when the browser reconnects. Disconnect a Codex brain from its
settings to remove it from routing.

For a Codex subscription, open the brain's Usage details to see the remaining
quota and reset time for each window reported by Codex App Server. A missing
snapshot leaves the remaining quota unknown. The routing cooldown comes from
the provider's actual response. Codex API-key connections do not use the
subscription meter.

An Owner can authorize publishing to a named branch from Project Terminal.
Cuan pushes using the project's existing GitHub connection. Pushing to the
project's default branch requires explicit authorization from the Owner.
