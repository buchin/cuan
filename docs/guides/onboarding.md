# Install and start using Cuan

Cuan is a self-hosted, single-owner project manager. Start in Studio with what you
want done. The coordinator keeps the conversation in Inbox and creates execution
work when needed. You do not need to choose an agent or fill in a task form.

## Choose a deployment path

| Install/runtime | What is supported |
| --- | --- |
| Native Linux service | Verified AGY chat and task execution after installing the native runtime, completing provider sign-in, and checking readiness. |
| Docker Compose | Web application and PostgreSQL. The stock image does not include an authenticated AI CLI or a verified nested AGY sandbox. |
| Other provider runtimes | Follow provider-specific setup and readiness checks. This guide does not establish that a provider CLI works inside stock Docker. |

No installer command by itself completes AI setup. The native AGY path needs a
Linux service user, persistent HOME, sandbox, provider sign-in, and a harmless
chat/task check. See [sandbox prerequisites](chat-sandbox.md). A healthy web app
or database does not prove that an agent can answer or execute work.

Allow at least 2 GB RAM for the application/build, with additional capacity for
concurrent AI processes. Use persistent storage, Git, PostgreSQL 16, and HTTPS for
remote access. Source builds require the Go version in `go.mod` (currently 1.27)
and Node.js 24 with npm. Check tool/image availability before choosing a build host.

## Docker application installation

Install Docker Engine and Compose v2 first. Clone the repository, then inspect the
plan before applying it:

```sh
git clone https://github.com/buchin/cuan.git
cd cuan
./scripts/install.sh --dry-run
./scripts/install.sh --existing-proxy
```

For Caddy-managed HTTPS, point DNS to the host and make ports 80/443 available:

```sh
./scripts/install.sh --standalone --domain cuan.example.com --email admin@example.com
```

The installer creates a private `.env` with random secrets, preserves existing
credentials, builds services, and checks both health and database readiness.
`--skip-preflight` skips hardware/port detection, not Docker/readiness validation.
Use `--port 9080` for a different host application port. An existing proxy should
forward to that port and support streaming responses. Compose publishes the app
port on host interfaces; restrict access using your host firewall when placing it
behind a proxy. PostgreSQL is not published.

For an isolated staging application, use `--staging --existing-proxy --port 9081`.
Staging Caddy uses host ports 8082/8443 by default rather than production 80/443;
set `STAGING_HTTP_PORT` and `STAGING_HTTPS_PORT` in `.env.staging` if needed.

The database, `/app/data`, and `/home/cuan` use named volumes. Keep all three:
HOME contains account profiles, while data contains application files/workspaces.
Do not use `docker compose down -v` on an installation you want to retain. Before
upgrading an older container without these mounts, stop work and export its data
and HOME first; adding an empty volume does not recover a removed container.

## Native application setup

Run the application under a dedicated Linux user with a persistent HOME and a
writable working directory. Build from a trusted checkout:

```sh
npm --prefix web ci
npm --prefix web run build
mkdir -p bin data
go build -o bin/cuan-server ./cmd/server
go build -o bin/cuan-migrate ./cmd/migrate
```

Provision PostgreSQL and configure the service environment privately:

```sh
export DATABASE_URL='postgres://USER:PASSWORD@127.0.0.1:5432/cuan?sslmode=disable'
export CUAN_AUTH_SECRET='REPLACE_WITH_A_RANDOM_SECRET_OF_AT_LEAST_32_CHARACTERS'
export CUAN_STATIC_DIR="$PWD/web/dist"
export CUAN_AUTO_MIGRATE=true
export PORT=8080
./bin/cuan-server
```

Replace both examples with real values; generate the auth secret with
`openssl rand -hex 32`. Use a protected service environment file for persistent
operation, not shell history. The binary does not automatically load `.env`.
Keep a stable service HOME, working directory, and PATH across restarts. Put the
process under your host's service manager and reverse proxy before unattended use.
For controlled production upgrades, run migrations separately, then start with
`CUAN_AUTO_MIGRATE=false`; follow the [deployment and rollback guide](deployment_recovery_guide.md).

## Keep a native installation running

For an installation created by `scripts/install-native.py`, install a managed
systemd service instead of leaving a terminal running. Replace the account and
installation path with the ones used during installation:

```sh
sudo python3 scripts/setup-native-service.py --user cuan --directory /home/cuan/cuan --dry-run
sudo python3 scripts/setup-native-service.py --user cuan --directory /home/cuan/cuan --start
sudo python3 scripts/setup-native-service.py --user cuan --directory /home/cuan/cuan --check
```

The service starts at boot and restarts after process failure. It runs as the
installation owner, keeps the saved configuration and HOME, and stops descendant
processes with the service. Readiness verifies the installed server process and
database, not AI authentication or execution. Existing unrelated units are never
overwritten; use `--name cuan-personal` when another service already uses `cuan`.
Customized managed units require explicit `--replace-managed-unit`.

After a controlled native release upgrade, use the same command with `--restart`
and verify readiness. For diagnosis, use `systemctl status cuan` and
`journalctl -u cuan`; inspect logs privately before sharing them. To stop or remove
boot startup, use `sudo systemctl disable --now cuan`. This retains application
files, account profiles, and the database. Follow the deployment guide for release
rollback; service installation does not migrate or reset data.

## First visit: account, AI, goal

1. **Create your account.** This becomes the owner of this installation.
2. **Connect your AI.** Studio checks installation prerequisites automatically.
   Write your goal first if you prefer, then use the same primary button to
   connect AI. After sign-in, Studio restores your goal and attachments.
3. **Get it done.** Review your saved goal and submit it explicitly. Signing in
   never starts a task by itself. Cuan organizes the project and execution work;
   connecting an existing project is optional.

If installation prerequisites are missing, Studio explains what needs attention
and keeps the draft. Server administrator instructions stay collapsed. Use
**Check again** after fixing the installation, or **Try again** after a temporary
check failure. These checks inspect CLI availability and the supported deployment
type only: they do not access provider accounts, spend quota, or prove successful
chat/task execution. Other supported provider paths keep their own setup checks.

## Connect an agent and verify readiness

1. Open Cuan and create the initial owner account. Protect first setup from public
   access until the owner exists.
2. Studio shows **Connect your AI** when no agent is available. It opens the
   connection flow and returns you to your saved goal when the agent is added.
   Install the provider CLI under the same Linux user/HOME that runs Cuan.
   For native AGY, run
   `sudo python3 scripts/setup-agent-runtime.py --user cuan`, replacing `cuan`
   with the actual non-root service user. This sets up the verified official CLI
   and sandbox together. Ensure `$HOME/.local/bin` is on the service PATH. Complete
   Google sign-in inside **Settings → Agents** so the account uses its dedicated
   persistent profile. Retain profiles with backups.
3. Verify with `sudo python3 scripts/setup-agent-runtime.py --user cuan --check`.
   This checks CLI startup inside isolation without accessing accounts or using
   provider quota. It does not establish authentication or task readiness. See the
   [sandbox guide](chat-sandbox.md) for PATH, isolation, and container limits.
4. Check `/healthz` and `/readyz`. Then send one harmless informational message in
   Studio and inspect **Detail** to confirm the provider can return a response.
5. Give a small, reversible work instruction. Confirm progress, evidence, and the
   final result in Inbox. A successful chat alone does not prove task execution.

A separate legacy runner is not required for the integrated local-session path.
Repository and deployment access are separate prerequisites for work that needs
them. Configure those for the intended project rather than granting broad access.

## First daily workflow

After connecting AI, Studio offers **Connect a project (optional)** for a first
project. You can skip it and let Cuan organize the work. Connecting accounts or
projects does not itself start execution; submit the goal when you are ready.

Write your desired outcome in Studio. Cuan routes the conversation and organizes
project/task details. Clear instructions can start directly. When a material choice
is unresolved, the agent asks for that choice; an exact-scope proposal can show
**Approve and start**. Planning is not a mandatory extra step.

Follow progress in Inbox and open the task/session from its message when needed.
See the [workspace guide](user_guide.md), [recovery behavior](message_task_lifecycle.md),
and [troubleshooting](troubleshooting.md).

## Repeatable native release installer

For an existing non-root Linux service account and provisioned PostgreSQL, the
native installer builds an immutable application release, keeps configuration
private, and preserves the service HOME and workspaces:

```sh
# Set DATABASE_URL privately in the service environment first.
python3 scripts/install-native.py --dry-run
python3 scripts/install-native.py --migrate --start
```

The default directory is ~/.local/share/cuan-app. Use --directory for a different
persistent location outside the source checkout and --port for a new installation.
Go and npm must already be installed as described above. For release artifacts,
supply both --binary-dir (cuan-server and cuan-migrate) and --static-dir (built web
assets containing index.html).

Existing config.json is retained, including its database URL, auth secret, HOME
and port. A conflicting --port is rejected rather than silently ignored. The
installer serializes concurrent runs, keeps previous release directories and
activates a completed build through the current symlink. It does not delete data
or existing releases. A failed migration leaves the current release unchanged,
but database changes already applied by a migration are not automatically undone.
Review migration compatibility and back up the database before upgrades.

Migrations run only with --migrate or the installed `cuan migrate` command.
Their potentially sensitive diagnostics go to private migration.log. The
installed `cuan start` loads private settings and runs in the foreground; use
your service manager to supervise this command and restart it after upgrades.
Automatic service-manager provisioning is not part of this installer yet.
`cuan check` checks local application/database readiness, not AI execution.

This installs the application only. Set up the native AI runtime using
scripts/setup-agent-runtime.py as described above, then connect AI through
Studio. Neither installation success nor web health implies AI authentication.
