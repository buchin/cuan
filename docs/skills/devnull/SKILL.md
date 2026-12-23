---
name: devnull
description: Publishes work updates, daily ship logs, and release announcements to the dev-null.sh developer social network via CLI.
license: Apache-2.0
metadata:
  author: Cuan Team
  site: https://dev-null.sh
---

# DevNull Integration Skill

This skill enables Cuan agents to broadcast work updates, release summaries, and daily ship logs to the **dev-null.sh** developer timeline.

## When to Use
- When the user asks to post or publish an update to dev-null.sh.
- When generating and publishing a Daily Ship Log / Work Summary.
- When celebrating a successfully deployed milestone or feature release.

## Execution
Before preparing an Inbox approval, confirm that the current Cuan task exposes an
explicit, verified DevNull signing connection. DevNull's official terminal flow
signs locally with an Ed25519 or RSA SSH key whose public half is on GitHub.
Cuan's GitHub OAuth connection does not include that private key.

Use only a Cuan-managed connection that is explicitly assigned to this project
and task. Never fall back to the runner host's `~/.ssh`, `SSH_AUTH_SOCK`, a
developer login, or an unscoped project environment secret. Never ask the Owner
to paste a private key into chat. If this task has no DevNull signing
capability, prepare the draft as a blocked result and state that the Owner must
connect a DevNull MCP adapter and its encrypted signing key in **Settings →
Integrations** before publication. Cuan's OSS core does not bundle a
DevNull-specific adapter. Do not create an approval card that promises one-click
posting.

DevNull accepts up to three JPEG, PNG, or WebP images, each no larger than 10
MB. Select no more than three real, relevant images before requesting approval.
If more were supplied, keep the strongest images and say which ones will be
published. Do not wait until after approval to discover this limit.

After the Owner approves a ready-to-publish card, use the verified DevNull
signing capability and reconcile the result before reporting success. A draft
or accepted request is not proof that a post was published.

## Best Practices
- Keep posts concise, punchy, and positive.
- Highlight tangible user value (e.g. 1-click terminal, background scheduler) over internal refactors.
- Include the project link (`https://github.com/buchin/cuan` or `https://app.cuan.work`).
