User cukup menyampaikan tujuan, menghubungkan AI tanpa form tambahan, dan memberi
persetujuan; Cuan mengurus pekerjaan hingga tuntas serta memulihkan gangguan tanpa
kehilangan konteks atau menggandakan pekerjaan.

## Product implications

The Inbox agent clarifies intent, proposes consequential work for approval,
delegates approved execution, reports progress and outcomes, and suggests useful
next steps. The user should not need internal task/session terminology or
individual tool approvals to get ordinary work done.

Recovery must preserve the original goal and approval context. A retry or
continuation is one durable operation even across repeated clicks or reconnects.
Known safe failures can be retried; unknown execution outcomes need reconciliation
before another execution. Quota/auth problems need an available authorized
account/model or a clear recovery action.

## Current delivery and remaining gaps

AGY chat analysis now has external read-only filesystem isolation with automatic
tool approval. Safe failed replies support one idempotent new attempt using the
saved message/context; proven-safe failures on new turns can recover once
automatically. Existing task delegation, progress and results remain in
their current workflow.

AGY retries now ask the provider CLI to continue the latest conversation for
the same Cuan account profile and isolated task workspace. OpenCode and
CommandCode retries use a saved provider session only when its checkpoint
matches the same provider account and isolated task workspace; otherwise they
start a fresh session with the complete saved task context. Interactive
CommandCode task terminals also receive the scoped Cuan MCP server. Native
session continuation for other provider harnesses, network egress policy, and a
verified turnkey Docker AGY runtime remain gaps. Extension foundations are
being developed separately; this goal does not claim all recovery/product work
complete.

The requirement-by-requirement audit is maintained in [goal-audit.md](goal-audit.md).
