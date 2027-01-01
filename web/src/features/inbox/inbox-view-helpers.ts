import type { ChatContact, ChatMessage, InboxRequest } from '../../api/chat'

export function isSameConversation(
  a?: string | null,
  b?: string | null,
  contact?: ChatContact | null,
): boolean {
  if (!a || !b) return false
  if (a === b) return true
  if (!contact) return false
  const isDirect = Boolean(
    contact.type === 'agent' &&
      (contact.id.startsWith('contact_') ||
        contact.id === contact.agent_id ||
        contact.id === 'cuan' ||
        contact.conversation_id === 'cuan'),
  )
  const ids = new Set(
    [
      contact.conversation_id,
      contact.id,
      isDirect ? contact.agent_id : '',
      isDirect && contact.agent_id ? 'contact_' + contact.agent_id : '',
      isDirect ? contact.name?.toLowerCase() : '',
    ].filter(Boolean) as string[],
  )
  return ids.has(a) && ids.has(b)
}

export function groupRequestAttempts(requests: InboxRequest[]): Map<string, InboxRequest[]> {
  const grouped = new Map<string, InboxRequest[]>()
  for (const request of requests) {
    const attempts = grouped.get(request.message_id) || []
    attempts.push(request)
    grouped.set(request.message_id, attempts)
  }
  return grouped
}

export function indexLatestRequestsByMessage(
  messages: ChatMessage[],
  requests: InboxRequest[],
): Map<string, InboxRequest[]> {
  const ids = new Set(messages.map((message) => message.uuid).filter(Boolean))
  const index = new Map<string, InboxRequest[]>()
  const latest = new Map<string, InboxRequest>()
  for (const request of requests) {
    const previous = latest.get(request.message_id)
    if (
      !previous ||
      Date.parse(request.created_at) > Date.parse(previous.created_at) ||
      (Date.parse(request.created_at) === Date.parse(previous.created_at) &&
        request.request_id > previous.request_id)
    ) {
      latest.set(request.message_id, request)
    }
  }
  for (const request of latest.values()) {
    const key = ids.has(request.reply_id) ? request.reply_id : request.message_id
    if (key) index.set(key, [...(index.get(key) || []), request])
  }
  return index
}

export function computeRegeneratingDrafts(params: {
  messages: ChatMessage[]
  requests: InboxRequest[]
  activeConvId: string
  regenerationStart: { convId: string; requestId: string; sourceId: string } | null
  pending: { convId: string; regenerateReplyId?: string } | null
  sending: boolean
  retryCount: number
  sendError: string | null
}): Set<string> {
  const {
    messages,
    requests,
    activeConvId,
    regenerationStart,
    pending,
    sending,
    retryCount,
    sendError,
  } = params
  const sourceByControl = new Map(
    messages
      .filter((m) => m.regenerate_reply_id && m.uuid)
      .map((m) => [m.uuid!, m.regenerate_reply_id!]),
  )
  const active = new Set<string>()
  for (const q of requests) {
    const source = sourceByControl.get(q.message_id)
    if (source && ['queued', 'running', 'cancelling'].includes(q.state)) active.add(source)
  }
  if (regenerationStart?.convId === activeConvId) {
    const request = requests.find((q) => q.request_id === regenerationStart.requestId)
    if (
      (!request && (!sendError || retryCount < 3 || sending)) ||
      (request && ['queued', 'running', 'cancelling'].includes(request.state))
    ) {
      active.add(regenerationStart.sourceId)
    }
  }
  if (pending?.convId === activeConvId && pending.regenerateReplyId && (sending || retryCount < 3)) {
    active.add(pending.regenerateReplyId)
  }
  return active
}
