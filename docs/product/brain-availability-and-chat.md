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

### Chat through any brain: one pool, per-CLI argument contract

- A new conversation keeps an explicitly chosen agent; only an empty or legacy
  recipient resolves to the public identity.
- A non-agy harness is started with the contract its CLI accepts. OpenCode takes
  `run <message>` and rejects `--model`/`--add-dir` (verified on v1.19.6 and
  v2.4.3); its model and endpoint come from the profile via `OPENCODE_CONFIG`.
- `--add-dir` is only passed to harnesses that declare it (claude, agy).
- No vendor is privileged; a new harness adds a contract, not a parallel path.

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