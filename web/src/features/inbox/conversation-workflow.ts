import type { ChatContact } from '../../api/chat'
import { resolveConversationStatus } from './conversation-status'

/**
 * Inbox is a workflow, not a mailbox filter. Every conversation lives in one
 * of two states, derived from the work it already carries:
 *
 *  - discussion (displayed as "Aktif"): any unfinished conversation — new chats,
 *    chats waiting for approval, stopped work, and queued, running, review, or
 *    in-flight release work all stay together here without jumping tabs.
 *  - done (displayed as "Selesai"): every task finished, or the owner closed a
 *    chat that had no tasks.
 *
 * Legacy `?tab=working` (and `?tab=active`) links/state normalize to `'discussion'`.
 */
export type InboxWorkflowTab = 'discussion' | 'done'

export function parseInboxWorkflowTab(search: string): InboxWorkflowTab {
  const raw = new URLSearchParams(search).get('tab')?.trim().toLowerCase()
  if (raw === 'done') return 'done'
  return 'discussion'
}

export function buildInboxTabSearch(search: string, tab: InboxWorkflowTab): string {
  const params = new URLSearchParams(search)
  if (tab === 'discussion') params.delete('tab')
  else params.set('tab', tab)
  return params.toString()
}

export function inboxTabOnlySearch(tab: InboxWorkflowTab): string {
  return tab === 'discussion' ? '' : `?tab=${tab}`
}

export function conversationWorkflowTab(contact: ChatContact): InboxWorkflowTab {
  if (contact.resolved) return 'done'
  const status = resolveConversationStatus(contact)
  // A finished conversation moves to Selesai even when a stale release
  // substage lingers; everything unfinished stays in Aktif.
  if (status.isComplete) return 'done'
  return 'discussion'
}
