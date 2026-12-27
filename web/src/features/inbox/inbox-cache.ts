import type { Task } from '../../api/types'
import {
  readCachedConversationFromSession,
  writeCachedConversationToSession,
} from './contacts-cache'

export interface CachedConversation {
  messages: any[]
  requests: any[]
  tasks: Task[]
  hasMore?: boolean
  cachedAt: number
}

// SWR conversation cache: eliminates blank screen and loading delays when switching conversations
const conversationCache = new Map<string, CachedConversation>()

export function getCachedConversation(convId: string): CachedConversation | undefined {
  if (!convId) return undefined
  const memory = conversationCache.get(convId)
  if (memory && memory.messages?.length > 0) return memory
  const parsed = readCachedConversationFromSession<CachedConversation>(convId)
  if (parsed) {
    conversationCache.set(convId, parsed)
    return parsed
  }
  return undefined
}

export function setCachedConversation(convId: string, data: CachedConversation) {
  if (!convId) return
  conversationCache.set(convId, data)
  writeCachedConversationToSession(convId, data)
}

export function tasksListUnchanged(prev: Task[], next: Task[]): boolean {
  if (prev.length !== next.length) return false
  for (let i = 0; i < prev.length; i++) {
    const a = prev[i]
    const b = next[i]
    if (
      a.id !== b.id ||
      a.status !== b.status ||
      a.updated_at !== b.updated_at ||
      a.title !== b.title ||
      a.execution_status !== b.execution_status ||
      a.review_state !== b.review_state ||
      a.review_action !== b.review_action ||
      a.result_kind !== b.result_kind ||
      a.latest_attempt?.status !== b.latest_attempt?.status ||
      a.latest_attempt?.cancel_requested !== b.latest_attempt?.cancel_requested ||
      a.latest_attempt?.canceled_at !== b.latest_attempt?.canceled_at ||
      a.launch?.state !== b.launch?.state ||
      a.launch?.kind !== b.launch?.kind
    ) {
      return false
    }
  }
  return true
}
