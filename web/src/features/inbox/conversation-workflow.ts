import type { ChatContact } from '../../api/chat'
import { resolveConversationStatus } from './conversation-status'

/**
 * Inbox is a workflow, not a mailbox filter. Every conversation lives in exactly
 * one of these three states, derived from the work it already carries:
 *
 *  - discussion: nothing is running. New chats, chats waiting for approval, and
 *    work that stopped and needs the owner all wait here.
 *  - working: work is queued, running, being verified, or being released.
 *  - done: every task finished, or the owner closed a chat that had no tasks.
 */
export type InboxWorkflowTab = 'discussion' | 'working' | 'done'

export function parseInboxWorkflowTab(search: string): InboxWorkflowTab {
  const raw = new URLSearchParams(search).get('tab')?.trim().toLowerCase()
  if (raw === 'working' || raw === 'done') return raw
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

// A release that is still in flight is work in progress even when the task
// aggregate has not caught up yet. These are the display states produced by
// workDisplayStatus; a finished release is never in this set.
const RELEASE_STAGES = new Set([
  'deploying',
  'waiting to deploy',
  'release pending',
  'merilis',
  'menunggu rilis',
  'rilis tertahan',
])

export function conversationWorkflowTab(contact: ChatContact): InboxWorkflowTab {
  if (contact.resolved) return 'done'
  const status = resolveConversationStatus(contact)
  const stage = (contact.active_substage || '').trim().toLowerCase()
  // A finished conversation must leave "working" even when a stale release
  // substage lingers; a genuine in-flight release (not yet complete) still
  // stays in "working" so the owner can see it.
  if (status.isComplete) return 'done'
  if (RELEASE_STAGES.has(stage)) return 'working'
  if (status.status === 'review' || status.isWorking || status.isQueued || status.hasReview) return 'working'
  return 'discussion'
}
