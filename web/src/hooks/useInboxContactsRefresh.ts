import { useEffect } from 'react'

export function useInboxContactsRefresh(
  isAuthenticated: boolean,
  refreshContacts: () => Promise<void>,
) {
  useEffect(() => {
    if (!isAuthenticated) return

    let refreshing = false
    const refreshIfVisible = async () => {
      if (document.visibilityState !== 'visible' || refreshing) return
      refreshing = true
      try {
        await refreshContacts()
      } finally {
        refreshing = false
      }
    }
    const timer = window.setInterval(() => void refreshIfVisible(), 15000)
    document.addEventListener('visibilitychange', refreshIfVisible)
    window.addEventListener('focus', refreshIfVisible)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', refreshIfVisible)
      window.removeEventListener('focus', refreshIfVisible)
    }
  }, [isAuthenticated, refreshContacts])
}
