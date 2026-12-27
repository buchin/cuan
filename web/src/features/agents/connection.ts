import type { Agent } from '../../api/agents'
import type { ChatContact } from '../../api/chat'

export function agentForContact(contact: ChatContact, agents: Agent[]) {
  return contact.type === 'agent'
    ? agents.find(
        (a) =>
          a.id === (contact.agent_id || contact.id.replace(/^contact_/, '')),
      )
    : undefined
}

export function connectionStatus(agent?: Agent, _now = Date.now()) {
  if (agent && (agent.enabled === false || agent.status === 'inactive'))
    return { state: 'disabled', label: 'Disabled', verified: false }
  const state = agent?.connection_state || 'unknown'
  const labels: Record<string, string> = {
    verified: 'Connected',
    login_required: 'Sign-in required',
    quota_limited: 'Quota limited',
    unavailable: 'Connection error',
    unknown: 'Not checked',
    disabled: 'Disabled',
  }
  return {
    state,
    label: labels[state] || labels.unknown,
    verified: state === 'verified',
  }
}

// Render operational provider/account refusal strings in plain user-facing copy.
export function friendlyAccountText(
  text: string,
  t: (key: string) => string,
): string {
  if (/not eligible for Antigravity/i.test(text)) {
    return t(
      'This Google account cannot be used for Antigravity yet. Your sign-in itself is fine — Google is refusing this account, not the login. Verify the account with Google, or reconnect with a different personal Google account.',
    )
  }
  if (/last sign-in attempt failed|authorization failed/i.test(text)) {
    return t(
      'The last sign-in attempt failed, but your saved login did not change. Use Check connection to see the current status.',
    )
  }
  return text
}
