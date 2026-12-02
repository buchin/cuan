import type { ChatContact } from '../../api/chat'

// One definition of "work still open" for the Inbox. Both the per-conversation
// confirmation and the bulk resolve action used to count differently (one used
// active_tasks only, the other active_tasks || task_count), so the same room got
// two different promises. They now share this function and the copy below.
export function contactUnfinishedTaskCount(contact: ChatContact) {
  const active = contact.active_tasks || 0
  const queued = contact.queued_tasks || 0
  const review = contact.review_tasks || 0
  const blocked = contact.failed_tasks || 0
  const counted = active + queued + review + blocked
  if (counted > 0) return counted
  // Older payloads only carry the totals; fall back to the difference so a room
  // with unreported work is never silently treated as finished.
  const done = (contact.done_tasks || 0) + (contact.canceled_tasks || 0)
  const total = contact.task_count || 0
  return total > done ? total - done : 0
}

export function conversationHasUnfinishedTasks(contact: ChatContact) {
  return contactUnfinishedTaskCount(contact) > 0
}

// "Resolvable" now means only "can be closed at all": a conversation with
// messages. Whether it still has unfinished work is reported separately so the
// owner can decide instead of the room being filtered out of the offer.
export function resolvableConversation(contact: ChatContact) {
  return contact.has_messages === true || (contact.message_count || 0) > 0 || (contact.task_count || 0) > 0
}

// resolvePrompt is the single confirmation sentence used by every resolve path.
// It names unfinished work honestly instead of calling blocked tasks "running".
export function resolvePrompt(t: (key: string) => string, unfinished: number) {
  if (unfinished <= 0) return null
  return t('{{count}} pekerjaan di percakapan ini belum selesai. Tutup percakapan dan batalkan sisanya?')
    .replace('{{count}}', String(unfinished))
}
