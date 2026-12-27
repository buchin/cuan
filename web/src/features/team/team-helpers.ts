export function formatJoinedDate(isoString?: string, language: string = 'id'): string {
  if (!isoString) return '-'
  const date = new Date(isoString)
  if (isNaN(date.getTime())) return isoString
  return date.toLocaleDateString(language === 'en' ? 'en-US' : 'id-ID', {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
  })
}

export function formatVerificationTime(isoString?: string): string {
  if (!isoString) return ''
  const date = new Date(isoString)
  if (isNaN(date.getTime())) return isoString
  const now = new Date()
  const diffMs = now.getTime() - date.getTime()
  if (diffMs >= 0 && diffMs < 60_000) return 'Just now'
  if (diffMs >= 0 && diffMs < 3600_000) {
    const mins = Math.floor(diffMs / 60_000)
    return `${mins}m ago`
  }
  const isToday = date.toDateString() === now.toDateString()
  const timeStr = date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  if (isToday) return `Today, ${timeStr}`
  return `${date.toLocaleDateString([], { month: 'short', day: 'numeric' })}, ${timeStr}`
}

// Same refresh-survival contract as the AI brains settings drawer: a reconnect
// session lives server-side for up to 10 minutes, so its id is persisted per
// agent in sessionStorage and restored when the agent drawer reopens.
export const AGENT_RECONNECT_WINDOW_MS = 10 * 60_000
const agentReconnectStorageKey = (agentId: string) => `cuan-agent-reconnect:${agentId}`

export function storeAgentReconnectSession(agentId: string, accountId: string, sessionId: string) {
  try {
    sessionStorage.setItem(
      agentReconnectStorageKey(agentId),
      JSON.stringify({ accountId, sessionId, startedAt: Date.now() })
    )
  } catch { /* storage unavailable: the in-memory form still works */ }
}

export function readAgentReconnectSession(agentId: string): { accountId: string; sessionId: string } | null {
  try {
    const raw = sessionStorage.getItem(agentReconnectStorageKey(agentId))
    if (!raw) return null
    const parsed = JSON.parse(raw) as { accountId?: string; sessionId?: string; startedAt?: number }
    if (!parsed.accountId || !parsed.sessionId || Date.now() - (parsed.startedAt || 0) > AGENT_RECONNECT_WINDOW_MS) {
      clearAgentReconnectSession(agentId)
      return null
    }
    return { accountId: parsed.accountId, sessionId: parsed.sessionId }
  } catch {
    return null
  }
}

export function clearAgentReconnectSession(agentId: string) {
  try { sessionStorage.removeItem(agentReconnectStorageKey(agentId)) } catch { /* ignore */ }
}
