import type { ChatContact, ChatMessage } from '../../api/chat'

type AlignableMessage = Pick<
  ChatMessage,
  'author_type' | 'author_id' | 'author_name' | 'sender_type' | 'is_internal' | 'mention_handle'
>

type AlignableContact = Pick<ChatContact, 'type'>

// Single source of truth for Inbox bubble alignment across UI and unit tests.
// User/operator messages align right (outgoing); agent replies and customer
// visitor messages align left (incoming).
export function isOutgoingMessage(msg: AlignableMessage, activeContact: AlignableContact): boolean {
  // In agent rooms, the backend historically emitted sender_type: 'visitor' for
  // operator_user messages. Trust author_id === 'operator_user' for those while
  // still keeping external visitor messages incoming during deep-link hydration.
  const isUserInAgentRoom =
    msg.author_type === 'user' &&
    activeContact.type === 'agent' &&
    (msg.sender_type !== 'visitor' || msg.author_id === 'operator_user')

  const isOperatorInCustomerRoom =
    activeContact.type === 'customer' &&
    (msg.sender_type === 'operator' ||
      msg.author_name === 'You' ||
      msg.author_name === 'Owner' ||
      msg.author_id === 'operator_user') &&
    !(msg.author_type === 'agent' && msg.is_internal) &&
    msg.author_name !== msg.mention_handle &&
    !msg.author_name?.startsWith('@')

  return Boolean(isUserInAgentRoom || isOperatorInCustomerRoom)
}

export function isInternalNoteMessage(
  msg: Pick<ChatMessage, 'is_internal' | 'author_type'>,
  activeContact: AlignableContact,
  isOutgoing: boolean,
): boolean {
  return Boolean(
    msg.is_internal &&
      (activeContact.type !== 'customer' || isOutgoing || msg.author_type === 'agent'),
  )
}
