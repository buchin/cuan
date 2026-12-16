import { useCallback, useEffect, useState } from 'react'
import { tasksApi, type ActiveTerminalSession } from '../../../api/tasks'

function sameSessions(prev: ActiveTerminalSession[], next: ActiveTerminalSession[]): boolean {
  if (prev.length !== next.length) return false
  for (let i = 0; i < prev.length; i++) {
    const a = prev[i]
    const b = next[i]
    if (
      a.task_id !== b.task_id ||
      a.attempt_id !== b.attempt_id ||
      a.title !== b.title ||
      a.project_name !== b.project_name ||
      a.source_room_id !== b.source_room_id ||
      a.room_name !== b.room_name ||
      a.harness !== b.harness ||
      a.model_id !== b.model_id ||
      a.model_label !== b.model_label ||
      a.brain_label !== b.brain_label ||
      a.status !== b.status ||
      a.is_dedicated !== b.is_dedicated
    ) {
      return false
    }
  }
  return true
}

/**
 * Polls active workspace terminal sessions while the page is visible.
 * apiFetch deduplicates simultaneous GET requests across responsive mounts.
 */
export function useActiveTerminals(enabled = true, pollIntervalMs = 5000) {
  const [sessions, setSessions] = useState<ActiveTerminalSession[]>([])

  const refresh = useCallback(async () => {
    if (!enabled) return
    try {
      const list = await tasksApi.activeTerminals()
      setSessions((prev) => (sameSessions(prev, list) ? prev : list))
    } catch {
      // Keep prior sessions on transient polling errors
    }
  }, [enabled])

  useEffect(() => {
    if (!enabled) {
      setSessions([])
      return
    }
    void refresh()
    const timer = setInterval(() => {
      if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return
      void refresh()
    }, pollIntervalMs)
    const onResume = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
        void refresh()
      }
    }
    window.addEventListener('focus', onResume)
    document.addEventListener('visibilitychange', onResume)
    return () => {
      clearInterval(timer)
      window.removeEventListener('focus', onResume)
      document.removeEventListener('visibilitychange', onResume)
    }
  }, [enabled, pollIntervalMs, refresh])

  return { sessions, refresh }
}
