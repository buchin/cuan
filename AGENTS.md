# Cuan repository guidance

Cuan is for nondeveloper users. Keep ordinary onboarding and work management in
the application UI; agents handle technical defaults and execution details.

## Mandatory Design & UX Definition of Done (DoD)
All UI, frontend, styling, and UX changes MUST strictly adhere to the
[Design Guidelines & Quality Gate](docs/design/design_guidelines.md#7-standar-evaluasi-visual--kualitas-pengalaman-pengguna-usability--low-visual-noise-quality-gate).
Passing automated/unit tests alone is NOT sufficient. The core goal is achieving
**Zero Cognitive Fatigue** matching Bear Notes & Things 3 standards:
1. **Zero Visual Noise:** No screaming neon colors, no 1px white wireframe boxes, and no solid white `#ffffff` date/status pills.
2. **Breathing Room:** Clean whitespace, avoiding cramped DevOps/SaaS dashboard layouts.
3. **Natural Typography Hierarchy:** Effortless readability through font weight and muted tones, not nested box cards.
4. **Predictable Flow & Usability:** Clean communication flow without interrupting workflows. Secondary technical details belong in `SlideDrawer`.
5. **Mandatory Visual Inspection:** Agents must render and evaluate real screenshots (mobile 390px and desktop) before marking tasks complete.

For protected application screens, prefer the lightest real-component fixture
that actually covers the changed component (e.g. `CUAN_UI_AREAS=<area> scripts/verify-ui.sh "${CUAN_TASK_ARTIFACTS_DIR:?}/ui"`
or a small static-props component render without mocked backend/SSE).
Do NOT require updating or running the full `web/scripts/verify-inbox-work-panel.mjs`
monolith for narrow CSS, layout, icon, copy, or single-component UI edits —
reserve that suite for major Inbox workflow, routing, or API/state changes
(or when explicitly requested).
Use the inspected source checkout and isolated fixture data; do not borrow an
Owner login. A read-only verifier may use a temporary real-component fixture
outside the checkout if coverage is missing; keep the inspected source unchanged.
Never fabricate synthetic ad-hoc HTML/CSS mockups pretending to be the app.
Before capturing, assert that the requested screen, control and state are
visible, then inspect the resulting images. A successful navigation or HTTP200
to a landing/login page is not evidence of protected Inbox behavior. Report
missing behavior or access as unverified, and distinguish fixture observations
from production observations. See [protected UI verification](docs/skills/cuan-agent/SKILL.md#protected-ui-verification-without-owner-access).

## Root-Cause Problem Solving & Anti-Tambal Sulam
All changes and bug fixes MUST address the root cause, never tambal sulam:
1. **Root Cause Analysis (RCA):** Uncover and fix the core structural, contract, or invariant breakdown behind errors, not just the line throwing an exception.
2. **Anti-Tambal Sulam:** Strictly forbidden to use superficial regex hacks on structured documents, suppress/swallow errors, bypass verification checks, or hardcode fragile special-cases.
3. **Authentic Verification:** Verify against actual runtime behavior and authentic test cases, ensuring user intent is truly satisfied.

## Verification & Test Efficiency
- **No GitHub CI — verify locally, always:** This repository does not use GitHub Actions. `.github/workflows/ci.yml` cannot run because the GitHub account is billing-locked, so a red or missing check on a pull request says nothing about the change. Never create a PR to wait for CI, never block on `gh pr checks`, and never report a CI failure as evidence of a broken change. Commit and push to the approved branch, and state the exact local commands and results (`./scripts/test.sh`, `--fast`, `--backend-only`, `--frontend-only`) in the completion note. Open a pull request only when the Owner explicitly asks for one.
- **Smart Test Selection:** When changes touch only frontend files (`web/`), skip heavy backend Go test suites. Run `./scripts/test.sh --fast` or frontend validation directly.
- **Fixture Authenticity:** Verification fixtures must reflect actual usage scenarios: both customer conversations (with reply mode tabs) AND direct bot/agent conversations (without mode tabs). Ensure no artificial dead zones or visual gaps are created when tabs are hidden.

## Integrations
Before adding or changing an external integration, follow
[the integration design principles](docs/product/integration-principles.md).
Prefer a maintained official provider CLI where appropriate, with a simple Cuan
UI for connection, status, retry and cancellation. Use official APIs/SDKs where
better suited; a CLI is not mandatory for every capability. Never reuse
ambient developer credentials as Cuan user credentials.

## Cuan Platform Operations & Agent Tooling
Whenever inspecting or operating on Cuan (projects, tasks, inbox rooms, or talking with agents):
- Use the official Cuan CLI `cuan` on PATH or MCP tools (`cuan-inspect` / `cuan mcp`).
- NEVER write ad-hoc Python scripts or unauthenticated curl commands to interact with Cuan.
- Subcommands available on PATH:
  - `cuan chat new [--title "..."] [--agent <id>]`
  - `cuan chat send <room-id> "<message>" [--wait]`
  - `cuan chat list [--limit 20]`
  - `cuan chat messages <room-id>`
  - `cuan task list [--status doing]`
  - `cuan task get <task-id>`
  - `cuan task update <task-id> --status done [--complete-note "..."]`
  - `cuan repo push --project <id> [--allow-default]` (push branch via Cuan server; prefer over raw `git push` when `GIT_ASKPASS` is unavailable)
  - `cuan mcp` (stdio MCP server)
  - `cuan config show` / `cuan config set <key> <val>`
- See [cuan-agent SKILL](docs/skills/cuan-agent/SKILL.md) for complete reference.

## Autonomous Deployment Lane & Agent Scope Decoupling
Deployment is fully decoupled from developer and verifier agent execution:
1. **Zero Manual Deployments by Agents:** Agents in chat, tasks, or terminals MUST NEVER execute `./scripts/deploy.sh` or perform manual VPS SSH/rsync releases.
2. **Backlog to Done Lifecycle:** An agent's Definition of Done ends at: implementing the solution, verifying tests and fixtures locally (`./scripts/test.sh --fast` or component fixtures), and committing & pushing to the approved Git branch.
3. **Automated Pipeline Execution:** Once pushed, Cuan's Webhook Engine and dedicated FIFO Deployment Lane automatically pick up the commit, check `auto_deploy`, and execute the project's configured Deployment Script in isolation.
   - Sequential stages: 1. Source Checkout, 2. Compile & Build, 3. Database Migration, 4. Atomic Switch, 5. Health Verification.
4. **Conversational Deployment Setup in Chat:** When onboarding or discussing a project that lacks auto-deploy configuration, agents proactively propose release setup in conversational Indonesian:
   - Ask if user wants to auto-deploy on Cuan or if they already use another hosting (e.g. Laravel Cloud, Vercel, or shared hosting/cPanel WordPress).
   - If user accepts: generate the build script and configure `auto_deploy: true` via `set_deployment` action or `update_project_deployment_config` tool.
   - If user declines / uses other hosting: respect external architecture, set `auto_deploy: false`, and offer relevant integrations (e.g., WordPress REST API for shared hosting, or focusing on task dev for Laravel Cloud).

## Performance & Visual Consistency Standards (Cuan Repo)
1. **Single-VPS OSS-First Builds:** Keep `scripts/deploy.sh` serialized with the isolated host build lock (`flock`), emit accurate `::cuan-release-stage::` milestones, skip unchanged `scripts/` and non-bundle `web/scripts`/`web/tests` diffs, and keep releases idempotent (exit 0 when the exact commit is already live and healthy after acquiring the lock).
2. **Lean Frontend Unit Tests:** Keep `web/tests/*.test.mjs` as fast pure JS unit tests; never run hidden `execSync('npm run build')` or duplicate Python deploy-gate scripts inside web unit tests.
3. **Component-Scoped UI Verification:** Route narrow UI edits to lightweight standalone component fixtures (e.g. `InboxActivity.tsx`, `TaskCompletionCard.tsx`, or static-props component renders without backend/SSE mocking) in `web/scripts/ui-visual-areas.mjs` and `web/scripts/verify-ui.mjs`. Do NOT trigger or require updating the full `verify-inbox-work-panel.mjs` suite for narrow CSS, icon, copy, or single-component changes.
4. **Uniform Calm Phase Indicators:** Reuse `activePhaseDotStatus()` + `StatusDot` across active task and conversation surfaces (`working` blue, `review` purple, `deploying` teal, pulsing calmly when active). Never hardcode `status="working"` for checking/deploying phases or mix static `<Eye>` icons for active checks.
5. **Semantic UI Assertions & Stale-Selector Check:** Whenever replacing an icon, status primitive, or selector in UI components, grep the old selector across `web/tests/` and `web/scripts/` before committing. Prefer semantic assertions (`data-status-dot`, `data-testid`, `aria-label`) over brittle icon-class or JSX-literal checks (e.g. `svg.lucide-eye`, `StatusDot status="working"`).



