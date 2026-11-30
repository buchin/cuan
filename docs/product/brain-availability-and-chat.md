# Brain availability, chat routing and new-install onboarding

Status: recorded 2026-11-30. Decisions taken; implementation tracked below.

Every connected brain is the brain of `@cuan`: tasks, project terminals and chat
lease from the same brain pool. Nothing here "special-cases" OpenCode beyond its
CLI argument contract.

## Findings

### 1. BYOK brains without a harness never became accounts (blocks new installs)

`handleConnectCLIAgent` materialises an account only when
`ProviderHasAccountHarness(provider)` is true (`internal/server/agent_handlers.go`).
That helper accepts Anthropic/OpenAI/Grok/OpenCode but not DeepSeek, OpenRouter,
Groq or Ollama, so those providers store a key and never join the brain pool.
Production showed the same class of failure: after disconnecting and
reconnecting OpenCode the provider held a key while `ListProviderAccounts`
returned no account and the pool answered "AI capacity is temporarily full".

### 2. Installing Claude/Codex/Grok writes a stand-in script

`BinaryManager.InstallBinary` still writes `generateBootstrapRunner` for every
harness except OpenCode. `IsRealAgentCLI` correctly rejects that script, so the
install fails its own verification. Only OpenCode installs a real CLI (published
version from the release channel, npm artifact, sha512 integrity, atomic swap).

### 3. `--detect-agents` does not reflect the runtime

The CLI diagnostic scans `PATH` only. Production reported `agy: NOT FOUND` and no
`opencode` while both were installed and used by the server. It must report via
`BinaryManager.DetectAllHarnesses` so operators see what the runtime sees.

### 4. A BYOK brain has no quota evidence

`GET /api/v1/provider-accounts/byok_opencode/usage` returns HTTP 200 with
`available: false` and "Account usage could not be checked". `FetchAccountModelUsage`
only understands the Antigravity/Google quota RPC. An OpenAI-compatible endpoint
does not publish remaining quota, so `/usage` cannot answer for BYOK brains.
Model discovery (`/models`) does work and is fast (55 models, ~50 ms in prod).

### 5. Chat never reached the brain the user selected

`HTTP 200` on `POST /api/v1/chat/conversations` with `agent_id=agent_opencode`
returned `agent_id: agent_cuan`, and `GET /api/v1/chat/contacts` listed
`contact_agent_opencode` as `agent_cuan`. `handleCreateAgentTopic`
(`internal/server/inbox_topics.go`) rewrote every new recipient to the public
identity with the comment "Canonicalize new conversation recipients", so no chat
turn could ever be addressed to a dedicated harness. Production evidence: the
reply to a conversation created for the OpenCode brain came back as
`harness=agy model=gemini-3.8-flash-medium` in the request steps.

The Inbox CLI path also appended `--add-dir` to every attachment for every
harness, but only claude and agy accept that flag.

## Decisions

### Quota evidence for BYOK brains: one-token chat probe, cached

- `POST {baseURL}/chat/completions` with the account's model and `max_tokens: 1`.
- Outcomes: `200` = quota available; `401/403` = key rejected;
  `402/429` = quota/credit exhausted; `5xx`/timeout = endpoint unavailable.
- Cached per account (about 60 s) and triggered on lease or an explicit
  "Test connection", never per UI render.
- This is endpoint-agnostic and covers every API-key brain.
- `usage` for BYOK reports probe evidence and says plainly that the provider does
  not publish a percentage; it never invents one.

### `@cuan` is one role over one pool; a dedicated agent is not rerouted

- The owner talks to `@cuan` (project manager / scrum master) and never needs to
  pick a harness. `@cuan` resolves a brain per turn from the whole pool: any
  connected brain that is runnable is a candidate, regardless of its harness.
- The primary is chosen on evidence, not account order: available before
  unreachable, then the largest remaining quota, with the one-token BYOK probe as
  the quota signal for API-key brains.
- Cost comes before quota. An `acct_` brain signs in through the provider's own
  login and is already paid for; a `byok_` brain bills the owner's API key on
  every request. A metered endpoint answers every probe, so it reads as ~100%
  room and won on quota alone, quietly billing the key while a paid-for
  subscription sat idle. `@cuan` therefore spends an included brain first and
  answers on a metered key only when no included brain can serve the turn. The
  same rule orders failover routes, so a retry does not jump to paid capacity.
- Cost outranks model preference too: a subscription answering on a permitted
  fallback model still costs nothing, while the metered key bills every request.
  Preferred model first applies only within one cost class.
- A recorded cooldown removes the model, not the whole brain. When the preferred
  model was refused but model fallback is allowed and another permitted model can
  run, the account stays in the pool. Production lost all three subscriptions
  this way — their preferred and fallback Gemini models were cooling down — and
  `@cuan` billed the metered key instead of using the remaining models.
- The lease path accepts the same models the route builder offers. A permitted
  catalog fallback is a real choice for a pooled brain; refusing it at lease time
  dropped the subscription silently and handed the turn to the metered key with
  no `account_failover` step to explain it.
- A model cooldown is only evidence about that account when the probe actually
  listed its catalog. A timed-out or empty probe says nothing about the other
  models, so the brain stays a candidate. A lower-ranked route may also be first
  on purpose (included brain before metered key); `account_failover` is only
  reported after a failed attempt, not for a planned cheaper first choice.
- An "Auto" route (no explicit `--model`) scores `101` only inside one harness.
  Across the pool a real measured quota must win; otherwise an unmeasured brain
  silently outranks the one the probe just proved has room. For a pooled brain
  the Auto route carries the probe's result, and a probe that proved there is no
  room drops the route entirely instead of falling back to the `-1` sentinel.
- A route's model always comes from the brain that will run it. The facade's own
  record (`gemini-…`) must never be sent to an OpenCode account, and its fallback
  model likewise stays inside the pooled brain.
- A dedicated agent (`@opencode`, `@dev`, …) is bound to the harness the owner
  picked and is never rerouted to a different harness, because that would answer
  as a different brain than the one chosen. Only `@cuan` spans harnesses.
- An account's native `HOME` is resolved from that account, never from the agent
  that requested it. Resolving it through the requesting agent made every
  fallback route reuse the first account's home, so a backup account answered on
  the primary account's credentials while the UI reported a failover.

### Only a brain with its own runtime can answer a project turn

- A harness with its own CLI runtime (agy, opencode, claude, codex, grok,
  commandcode) runs the turn itself: native session, tools, workspace. Provider
  ids map through `ProviderHasAccountHarness` (anthropic → claude CLI,
  openai → codex), so a provider is never mistaken for a text-only brain.
- A plain API-key brain (deepseek, groq, openrouter, ollama) only writes text.
  It cannot open a checkout, so it is never offered a project turn: handing it a
  workspace invites invented file evidence. `@cuan` ranks only runtime-capable
  brains and never presents its own Gemini defaults as an available brain when
  the pool is empty. The brain configured on the `@cuan` identity itself is only
  offered when the owner has connected no brain at all; once a pool exists, an
  exhausted pool reports no capacity instead of quietly running that default.
- A dedicated agent bound to no account (a runner or shell agent) keeps running
  its own harness, but never borrows another persona's account, and never gains
  `@cuan`'s pool privileges. Facade access stays with the real public identity:
  a persona that merely calls itself `@cuan` is not privileged.
- `-1` means "supported but unmeasured". It is honest evidence of nothing, so it
  ranks below any positive measurement instead of silently outranking a brain
  the probe just proved has room. It is also not zero: a subscription brain whose
  model publishes no quota percentage stays usable, because dropping it pushed
  `@cuan` onto the metered API key instead.

### A reply that breaks the contract is a brain signal, not a dead pool

- Only the native CLI wraps its answer in a JSON event envelope, and only that
  path may parse an envelope. Every other brain prints the requested reply
  contract directly on stdout, and the coordinator decoder validates it; prose
  that ignores the contract goes through the existing format-repair path instead
  of being reported as an unreadable result.
- A read-only attempt (tool-free coordinator turn, review, format repair) that
  finished cleanly but failed the reply contract may be repeated on another
  permitted brain, bounded to two extra attempts. A main chat turn of a
  non-native harness stays pinned, because that process cannot report whether it
  touched the workspace.

### Chat through any brain: one pool, per-CLI argument contract

- A new conversation keeps an explicitly chosen agent; only an empty or legacy
  recipient resolves to the public identity.
- A non-agy harness is started with the contract its CLI accepts. OpenCode takes
  `run <message>` and rejects `--model`/`--add-dir` (verified on v1.19.6 and
  v2.4.3); its model and endpoint come from the profile via `OPENCODE_CONFIG`.
- `--add-dir` is only passed to harnesses that declare it (claude, agy).
- No vendor is privileged; a new harness adds a contract, not a parallel path.

### Honest attribution: who answered is platform evidence

- The owner never has to learn what a harness is. A finished reply carries one
  quiet line naming the brain that produced it, in product language
  ("Dijawab oleh Gemini 3.8 Flash (Medium)").
- The line is written from the route that actually returned output
  (`brain_answered`), never from the model's own description of itself, so a
  brain that guesses wrong cannot make the platform lie. It is recorded only on
  success, so a route that failed never takes credit for the reply.
- The label comes from the provider's catalog display name, then a humanized
  model id, then the runtime brand for Auto routes. Raw account ids, harness
  names and routing ids stay in the detail drawer, not in the attribution.

### Room continuity: the brain that answered keeps the room

- Two included subscriptions usually carry near-identical probe evidence, so
  ranking purely on remaining quota made the pool serve a room from a different
  brain every minute. A follow-up ("lanjutkan", "yang tadi") then landed on a
  brain that never saw the earlier turn, and the owner had no way to tell.
- After a successful `@cuan` turn the platform records the room's brain, account,
  model and owner (`inbox_room_brains`). The next turn prefers that brain: the
  pool picks it as the primary and the route builder marks its route sticky.
- Continuity is a preference inside the cost class, never above it. A metered
  `byok_` key that answered the previous turn must still yield to an included
  subscription that can serve the room; cost outranks continuity for the same
  reason it outranks a preferred model.
- Continuity never rescues a refused brain: a quota-limited account, a cooled
  model, or a failed probe keeps it out, the next permitted brain answers, and
  that success replaces the record. The stored model is preferred too, so a
  room that answered on a catalog fallback does not walk back into a cooled
  primary model on the next turn.
- A missing record, a repository without the capability, a read error, or a
  record written under another owner simply means the turn ranks the pool
  normally. Bookkeeping never fails a reply.

## Implementation plan

1. Materialise a brain account for every BYOK provider that has a usable key and
   endpoint, not only those with a harness.
2. Replace the bootstrap stand-in for Claude/Codex/Grok with real installation or
   an explicit refusal message; never report a stand-in as installed.
3. Report `--detect-agents` through `BinaryManager.DetectAllHarnesses`.
4. Add the one-token BYOK probe with caching and wire it into brain state.
5. Route chat through the shared pool with per-harness CLI contracts.
6. Tests: account materialised per BYOK provider; install never writes a stand-in;
   detect covers installer locations; probe maps 200/401/429 to availability;
   chat launches the selected harness.

## Verification requirements

Local tests for each item, plus production evidence after deploy: brain appears in
`GET /api/v1/provider-accounts`, `/usage` reports probe evidence, a chat message to
the OpenCode brain is answered, and the worker process shows `opencode` rather than
`agy`.