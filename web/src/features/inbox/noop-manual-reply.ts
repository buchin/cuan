import type { ChatMessage, InboxRequest } from '../../api/chat'

type ManualReplyMessage = Pick<ChatMessage, 'author_type' | 'is_internal' | 'sender_type'>
type ManualReplyRequest = Pick<InboxRequest, 'state' | 'steps'>

// A completed request attached to a public operator message is a no-op only
// when it produced no user-facing output. Agent-authored replies keep their
// activity even when the request has no output step of its own.
export function isNoOpManualReply(
  request: ManualReplyRequest,
  message: ManualReplyMessage,
  streamingReply?: string,
): boolean {
  return (
    request.state === 'completed' &&
    !message.is_internal &&
    message.sender_type === 'operator' &&
    message.author_type !== 'agent' &&
    !(request.steps || []).some(
      (step) =>
        step.kind === 'delegation' ||
        step.kind === 'approved_plan' ||
        (step.kind === 'output' && step.text.trim().length > 0),
    ) &&
    !streamingReply
  )
}
