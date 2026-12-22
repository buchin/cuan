# Automatic deployment on push

A push is a request to deploy. Cuan treats the branch as the request and the
webhook only as the fast way to hear about it.

## The webhook is a hint

GitHub delivers a push webhook in one best-effort HTTP call to this host. On
2026-12-01 two deliveries never reached the application at all: nginx recorded
one as `408` because the request body stalled, another as `499` because the
client went away, and GitHub logged `giving up after 1 attempt`. Both were real
commits on the `dev` branch. Neither produced a deployment, and nothing said so.

The handler itself was never slow; a normal delivery is answered in under a
second. The transport is not a guarantee, so deployment cannot depend on it.

## The branch head is the source of truth

Every `CUAN_DEPLOY_BRANCH_WATCH_INTERVAL` (default `3m`; `0`, `off` or `none`
disables) Cuan reads the head of each auto-deploy project's deploy branch with
`git ls-remote origin refs/heads/<branch>` and compares it with what is deployed:

- Head is the live release (Cuan) or the last successful deployment: nothing to do.
- A deployment for that head is queued or building: nothing to do.
- That commit previously **failed to build**: not retried automatically, because
  a broken tree would otherwise be rebuilt every cycle forever.
- That commit **failed because the host interrupted or stalled it** (restart,
  timeout, release lock, build stalled): retried. This is evidence about the
  machine, not about the commit.
- Head was deployed successfully before but is not live now (a rollback): deploy.
- Head has no deployment at all: **deploy**, with trigger source `git push` and
  author `Deploy Watch`.

The watcher skips projects with `auto_deploy` disabled, archived projects,
projects without a git checkout, and any project whose lane already has a
building or queued deployment. A missed push therefore lands within one cycle,
after the current build finishes.

## One push, one deployment

Webhook deliveries are retried by GitHub, and the watcher can describe the same
push at the same moment. Both are automatic triggers, so the enqueue path
serializes the decision per project and reuses a deployment that already covers
the commit instead of building it twice. The second webhook delivery is answered
`200 {"status":"already_deployed"}` — the push is deployed, it is simply not
deployed again.

An explicit trigger (`manual`, `cli`) is an order, not a duplicate request, so it
is never deduped: asking for the same commit again is a legitimate retry after a
failure.

## What verifies a release

Set a project deployment script or provide `scripts/deploy.sh` or `deploy.sh`
in the repository. The script owns publishing the release, including any
migrations and service switch. A build without a release script is recorded as
a build with publication incomplete, even if a previous release is healthy.

Set `CUAN_PUBLICATION_HEALTH_URL` to the project's health endpoint, or configure
the project's domain so Cuan can derive `/healthz`. When the inferred path
returns HTTP 404, Cuan checks `/up` on the same origin for Laravel apps. The
health check requires a direct HTTP 2xx response. Configure the exact endpoint
if it otherwise redirects. To verify the running revision in the same check,
return a JSON object with the full Git SHA in `commit_sha`. Cuan compares it
with the commit actually checked out for the release and fails the deployment
if they differ. When the endpoint does not report a revision, a passing check
establishes endpoint health and the task still needs separate revision evidence.

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `CUAN_DEPLOY_BRANCH_WATCH_INTERVAL` | `3m` | How often branch heads are compared with deployed commits. `0`/`off`/`none` disables the watcher. |

Disabling the watcher is only appropriate where a lost webhook is acceptable.
With it enabled, a push to an auto-deploy branch always produces a deployment
without anyone watching GitHub's delivery log.

## Private repositories

A private repository deploy reads the branch head and fetches the release
commit with the project's stored token (the repository token saved on the
project). The token reaches the fetch through the same terminal askpass
machinery used by project terminals; no server-side git credential file or
credential helper is required.

Public repositories need no token: their fetch stays anonymous, and adding
the askpass environment does not change that because git only consults it
when a credential is needed.

A project without a token cannot fetch a private repository. The deployment's
Source Checkout step then fails and logs `private repo and no project token`
instead of git's cryptic `could not read Username for https://...`.
