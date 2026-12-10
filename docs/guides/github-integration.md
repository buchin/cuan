# GitHub connection

## Creating an issue

Ask the assistant to open an issue on any repository your saved connection can
reach, including a public repository you do not administer (for example to thank
a maintainer or report a problem). The assistant uses the `create_github_issue`
tool, which sends `owner`, `repo`, `title` and an optional markdown `body` to
`POST /api/v1/integrations/github/issues`. It always uses the stored Cuan
connection; a token or host `gh` login is never accepted. Confirm the exact
target, title and body in the conversation before it is created.

Issue readiness is recorded when the connection is saved: `get_github_connection`
and `GET /api/v1/integrations/github` report `issue_scope` as `granted` (a
`repo` or `public_repo` OAuth token), `missing` (an OAuth token without that
scope) or `unknown` (a fine-grained token, which reports no scopes and is
confirmed by the request itself). If the token cannot write issues, creation
returns a clear message asking you to reconnect GitHub with issue permission.
Fine-grained tokens must grant the target repository **Issues: write**; issues
must be enabled on the repository. The tool refuses to run in a bound task
worker session, so issue creation stays an Owner action.

## Listing open pull requests and issues (read-only)

Agents can audit what is currently open without `gh` and without any token in
the task shell: `cuan repo prs` lists open pull requests (number, title,
labels, head/base branches, draft state, mergeable state, author, updated_at)
and `cuan repo issues` lists open issues (number, title, labels, author,
created/updated dates, comment count), with pull requests excluded so nothing
is double-counted. Add `--json` for the stable machine-readable payload, or
`--repo owner/repo` to override the repository taken from the origin remote.

Both commands use the stored Cuan connection only — server-side via
`GET /api/v1/integrations/github/pulls` and
`GET /api/v1/integrations/github/open-issues`. Inside a bound task session the
CLI uses the task capability instead and the server fixes the repository to
that task's project; the saved token never enters the task shell, CLI
arguments, logs, or environment, and `GH_TOKEN`/`GITHUB_TOKEN`/`gh` login are
never inherited as a fallback. When no connection is saved, the token lacks
scope, or GitHub returns 401/403/rate-limit, the command fails with GitHub's
own status and message instead of an empty list that would look like "nothing
is open".

## Inspecting current access

Agents can read the owner's saved Cuan connection with
`cuan integration github show` or the read-only MCP tool `get_github_connection`.
Both use the authenticated Cuan API and return connection/account identity only.
They never inspect a host's `gh` login or expose provider credentials. A saved
connection is not proof of permission to read or push a particular repository.
Bound task workers use their current task capability for this read, not Owner
API credentials. The same status is included in `task get` / `get_current_task`.
An expired or unavailable capability never falls back to an Owner credential.
The runner prepares the repository checkout before model execution; missing
standalone `gh` sign-in is not a reason to search host configuration, production
databases, account profiles or credential stores.

For blocked Inbox work whose review reported a GitHub prerequisite, Cuan records
the current original owner's connection as attempt- and scope-bound evidence.
A changed observation triggers a fresh tool-free review through the existing
review queue. Identical observations do not repeat reviews, restart work, or
reset execution correction limits. The review distinguishes an available Cuan
connection from missing standalone worker CLI credentials, and an existing
registered project from proof that newly requested setup was completed. Original
approval, cancellation, scope and normal execution/publication gates still apply.

Repository validation, clone/fetch and bound pushes use an allowlisted Git
environment, disabled ambient credential helpers/global configuration and only
explicit registered credentials. The token is passed through scoped environment
configuration, never the command URL or arguments. A developer's host sign-in is
not a Cuan connection or a way to make a private repository appear accessible.

## Current release status

Release `f40909a` includes integration service cards, contextual task connection
requirements, the task-bound push tool, scoped queued continuation and OAuth
implementation. Desktop/mobile browser tests, deterministic process/real-Git
continuation tests and production read-only/rollback/retention checks pass.

Production release `758f9f3` adds the GitHub CLI browser flow as the default when
no OAuth App is configured. Open **Sign in with GitHub**, copy the one-time code,
and choose **Continue on GitHub**. Approve access on GitHub; Cuan updates the
connected account automatically. This does not require a manual access token or
OAuth App configuration. Reload resumes the same pending sign-in while the
server is running. Cancellation stops the pending login.

Real native device challenges and UI reload/cancellation were verified on staging.
Production also produced a real challenge during that initial verification.
Later read-only checks confirmed a saved owner connection is present; this does
not prove permissions for every private repository or a successful push. No live
GitHub write was used for these connection checks. Manual token connection
remains an Advanced option.


Open Settings → Integrations → GitHub and choose **Sign in with GitHub**.
Complete GitHub's consent in the browser. Advanced settings also support a
fine-grained access token limited to selected repositories. Retained access is
validated against GitHub and stored encrypted in a private owner-scoped file.
It is never returned by connection or repository-list endpoints.

Grant Contents read access for cloning or read and write for pushing. Selecting
repositories in a fine-grained token limits what the integration can discover.
An account connection does not prove every repository permits writes. Tokens can
expire or be revoked; reconnect when GitHub rejects access.

Disconnect removes Cuan's saved connection; it does not revoke the token on
GitHub or remove credentials previously stored separately for older projects.
Revoke the token in GitHub settings to remove its upstream authority.

In Project Settings → Advanced, choose **Choose from GitHub** to browse accessible
repositories. Load more for additional pages, or enter a repository URL directly.
A changed repository uses GitHub's default branch unless you specify an override.
Saving verifies and prepares a separate workspace; existing tasks keep their
original workspace. The connection also supplies access for project sync and
branch discovery. Existing explicit project credentials take precedence.

Shared tokens are read on each repository operation, so replacement or disconnect
applies to the next operation without copying credentials into projects. This is
not itself a commit, push, merge, or deployment operation.
Agent runtime push access and the complete Git delivery workflow need separate
verification. GitHub is optional; projects without repositories remain supported.

## Task workspaces

New repository tasks carry an isolation flag in their frozen project context.
Execution prepares a stable Git worktree and branch per task and repository
workspace revision, from the locally fetched remote default branch. Resuming
reuses that worktree and keeps pending edits. Changing the project connection
continues to preserve the original repository binding.

Tasks created before this change retain their original project directory; the
upgrade does not move their pending work. Existing branch changes, missing task
workspaces and repository mismatches stop preparation with an explicit error
rather than recreating work silently. Worktrees and task branches are retained;
there is no automatic cleanup or merge yet. This has local real-Git verification;
provider-runtime compatibility and automatic Git delivery remain pending.

## Storage retention safeguards

The retention inspector considers only completed tasks after seven days, with no
active execution and an independently confirmed remote commit matching local HEAD.
Tracked changes, untracked files and ignored files all prevent eligibility. It
never treats a folder named node_modules, dist or cache as proof that its contents
are disposable. Active, blocked, review and recently completed tasks are retained.

The inspector is a prerequisite, not an enabled cleanup scheduler. Automatic
removal still requires an execution lock, remote verification, a durable retirement
record and tested restoration for reopened tasks. Until those are implemented,
workspaces are retained and this feature must not be described as automatic cleanup.

The retirement primitive now requires an exclusive execution lease and a fresh
state observation under it. It writes an authenticated retirement receipt, removes
only a clean worktree without force, and keeps the branch. A reopened task can
restore that same branch and committed files using the confirmed receipt.
Interrupted/unconfirmed retirement or a changed retained branch requires review.
Real-Git tests cover removal, restart restoration, active-lease refusal and keeping
new revision files. The automatic scheduler and live remote verification are still
not wired, so automatic cleanup remains disabled in production.

## Automatic cleanup implementation status

The server now starts an hourly retention worker. It examines at most ten done
tasks per pass, rotates through candidates, acquires the same OS execution lease
as task processes, rechecks task status, and reads the task branch ref directly
from GitHub. Missing/expired access, absent remote branches or changed commits
retain the workspace. Each observation has a 20-second deadline. No task records,
chat history, branch refs or shared project clones are deleted.

Confirmed retirement receipts are authenticated, synchronized to disk and consumed
once on restoration. A pending receipt or changed retained branch stops automatic
restoration for review. The worker and worktree isolation have not yet been
released to production; runtime compatibility and combined worker verification
remain prerequisites. Earlier implementation notes above describe the stages
leading to this wiring, not separate active cleanup mechanisms.

Combined worker verification now passes with real worktrees and fixture GitHub refs: an active execution lease prevents even a remote query; remote failure retains files; eligible completion removes its checkout; reopening restores the result; task records remain unchanged. Provider-runtime compatibility is still unverified, so the changes remain unreleased.

The actual PTY/supervisor path now passes a deterministic harness test that runs real Git commands, commits task output, reconstructs the terminal manager and continues with exactly one implementation commit. This replaces inference only and does not establish every provider sandbox behavior. Release activation now blocks worktree-unaware binaries after isolated repository tasks exist, including automatic health fallback. Six release compatibility contracts pass.

## Save a task branch

An active agent session can run `"$CUAN_TASK_EXECUTABLE" task push` after committing
its scoped changes. The capability permits only its current task and active
attempt. Cuan resolves the frozen repository/workspace, validates the managed
branch, and pushes the exact captured commit to that branch using stored access.
The GitHub credential stays out of the prompt, command arguments and remote config.

This command does not stage or commit files, save uncommitted changes, merge,
force-push, create a repository or deploy. Repeat push is safe for the same commit;
remote divergence is rejected. If the response is lost, rerun push to confirm the
same branch state rather than repeating implementation. Missing GitHub access
returns an actionable connection message; contextual connection/resume UI is still
pending. Legacy tasks on shared project branches cannot use this managed-branch
push until explicitly migrated. Tests use real local Git remotes; no live GitHub
write has been made. This command is not yet deployed.

## Missing connection in an agent task

A task push without stored GitHub access now records a system prerequisite event
and returns `github_connection_required` with a connection URL. Task details and
session pages display **Connect GitHub** while that event is unresolved. Human
instructions, current task state and local files stay unchanged. The connection
page accepts a validated local task return path and offers **Back to task** after
connection. Arbitrary/external return URLs are rejected.

A subsequent successful task push records a resolution event and hides the CTA.
This checkpoint preserves context and navigation, but does not yet automatically
restart the agent or retry the push after connection. That continuation remains
pending; connecting GitHub must not be described as completing the task. These
changes are not yet deployed or browser-verified.

A recovery worker now scans up to twenty blocked tasks per thirty-second pass
when a saved GitHub connection exists. It queues a scoped continuation through
the durable launch system only when the latest prerequisite belongs to the latest
finished attempt, original Inbox authorization still matches, and the task's
instruction fingerprint is unchanged. The prerequisite event ID deduplicates
launches across scans/reconstruction. Cancelled attempts are excluded; manual
tasks without original Inbox authorization are retained for explicit continuation.

Tests prove changed scope/wrong owner do not queue and repeated observations keep
one durable launch. This is queue-level verification, not proof of a live provider
completing the subsequent push. Browser and combined continuation verification,
plus deployment, remain pending.

## GitHub authorization without manual user tokens

The main connection action now opens GitHub's authorization page. Manual access
tokens are available under Advanced. A self-hosting administrator must register
one GitHub OAuth App and configure these private service environment variables:

- `CUAN_GITHUB_CLIENT_ID`: the registered OAuth App client ID.
- `CUAN_GITHUB_CLIENT_SECRET`: its private client secret.
- `CUAN_GITHUB_REDIRECT_URL`: the exact callback URL registered on GitHub,
  e.g. `https://cuan.example/api/v1/integrations/github/oauth/callback`.

Register the OAuth App under GitHub Settings → Developer settings → OAuth Apps.
Use the public Cuan origin as Homepage URL and the exact callback above. Restart
the Cuan service after configuring its protected environment. Ordinary users then
click Connect GitHub and review GitHub's permission page, without copying tokens.
The OAuth App requests GitHub's `repo` and `workflow` scopes. `repo` includes
private repository access; `workflow` is required to publish any reviewed change
under `.github/workflows/` (GitHub rejects such pushes from OAuth App tokens
without it). This is not the repository-selective GitHub App installation flow.
Fine-grained manual tokens remain an Advanced option for narrower repository
grants and must also carry workflow permission if a task edits CI files.

Authorization is owner/browser-bound, expires after ten minutes and is consumed
once. Service restart expires an in-flight authorization; retry connection without
recreating the saved task. Cancellation/failure returns to Settings without
changing the task. Tokens and provider error bodies never enter redirects.

OAuth App environment is currently absent in this installation. The implementation
and fixture callback tests pass; real GitHub authorization and browser verification
of the updated primary/Advanced UI remain pending. It is not yet deployed.

## Human authorship for task commits

Task sessions receive Git author/committer identity automatically. Connected
GitHub accounts with a known numeric ID use their public name/login and GitHub
no-reply email. Otherwise the authenticated Cuan owner's username/email is used.
Set `GIT_AUTHOR_NAME` and `GIT_AUTHOR_EMAIL` in the service environment to override
this explicitly (for example with another verified no-reply address). Identity
is passed only to the task process; no global Git config is overwritten.
Legacy standalone runners require explicit identity configuration. This automatic
identity change is deployed in release f40909a.

## GitHub CLI browser sign-in

The default unconfigured installation now uses `gh auth login --web`
flow behind **Sign in with GitHub**. The UI displays GitHub's one-time device
code, links to github.com/login/device, polls for completion, and shows the
connected account automatically. The owner approves access on GitHub; no personal
access token or Cuan OAuth App configuration is required for this path. GitHub
identifies this authorization as GitHub CLI. Its normal OAuth scopes apply; this
is not a repository-selective GitHub App installation.

Each login uses a temporary private HOME and GH_CONFIG_DIR, with an allowlisted
subprocess environment. Ambient GH_TOKEN, GITHUB_TOKEN, ambient credentials, SSH
agent and global gh configuration are never inherited. After verification, Cuan
stores the token encrypted in its existing owner connection and removes the
temporary profile. Cancel/disconnect prevent a pending login from saving later.
Reload resumes the same pending job while the server is running. Restarted or
expired login jobs need a new sign-in; saved project/task approvals remain intact.

Linux amd64/arm64 installations without gh download the official stable CLI to
Cuan's private runtime bin directory. The release archive is checked against its
published SHA256 before installing only the expected binary. Other platforms
need gh available in PATH. Existing explicitly configured OAuth Apps and manual
advanced connections remain supported.

Targeted tests cover isolation, single pending login, code transport, encrypted
storage, late cancellation, owner-only status, disconnect, private cleanup, CLI
cache and checksum rejection. Native GitHub device-code start, reload and cancellation passed on staging;
production start and reload passed. Real account consent and private repository
access are still pending. Do not describe a device challenge as a completed login.
