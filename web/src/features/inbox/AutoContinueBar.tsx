import { useState } from 'react'
import { inboxApi, type AutoContinueSummary } from '../../api/inbox'
import { useLanguage } from '../../context/LanguageContext'

export function AutoContinueBar({
  roomId,
  summary,
  hasActiveWork = true,
  onStopped,
}: {
  roomId: string
  summary: AutoContinueSummary | null | undefined
  hasActiveWork?: boolean
  onStopped?: () => void
}) {
  const { language } = useLanguage()
  const isID = language === 'id'
  const [stopping, setStopping] = useState(false)

  if (!summary?.enabled || !roomId || !hasActiveWork) {
    return null
  }

  const handleStop = async () => {
    if (stopping) return
    setStopping(true)
    try {
      await inboxApi.stopAutoContinue(roomId)
      onStopped?.()
    } finally {
      setStopping(false)
    }
  }

  return (
    <button
      type="button"
      data-testid="inbox-auto-continue-stop"
      title={isID ? 'Hentikan lanjut otomatis' : 'Stop auto-continue'}
      aria-label={isID ? 'Hentikan lanjut otomatis' : 'Stop auto-continue'}
      onClick={() => void handleStop()}
      disabled={stopping}
      className="shrink-0 whitespace-nowrap rounded-md px-2 py-1 text-xs font-medium text-muted-foreground hover:text-foreground hover:bg-muted/30 transition-colors disabled:opacity-50"
    >
      {stopping
        ? (isID ? 'Menghentikan...' : 'Stopping...')
        : (isID ? 'Hentikan' : 'Stop')}
    </button>
  )
}
