const roomSubstageMap = new Map<string, string>()

export function setRoomActiveSubstage(roomId: string, substage?: string) {
  if (!roomId) return
  if (!substage) {
    roomSubstageMap.delete(roomId)
  } else {
    roomSubstageMap.set(roomId, substage)
  }
}

export function getRoomActiveSubstage(roomId: string): string | undefined {
  if (!roomId) return undefined
  return roomSubstageMap.get(roomId)
}

/**
 * Resolve the authoritative active substage when merging an incoming contact
 * snapshot from the server.
 *
 * - When the server explicitly includes `active_substage` (including `""`),
 *   that value is authoritative and clears any stale client/cache value.
 * - When omitted (`undefined`), keep a prior/cached substage only while the
 *   room still has live unfinished work.
 */
export function resolveMergedSubstage(
  incoming: {
    active_substage?: string
    active_tasks?: number
    queued_tasks?: number
    review_tasks?: number
  },
  previous?: { active_substage?: string },
  cachedSubstage?: string,
): string | undefined {
  if (incoming.active_substage !== undefined) {
    return incoming.active_substage || undefined
  }
  const hasLiveWork =
    (incoming.active_tasks || 0) > 0 ||
    (incoming.queued_tasks || 0) > 0 ||
    (incoming.review_tasks || 0) > 0
  return hasLiveWork ? (previous?.active_substage || cachedSubstage || undefined) : undefined
}
