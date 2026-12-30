import { useState } from 'react'
import { inboxApi, type AutoContinueSummary } from '../../api/inbox'
import { useLanguage } from '../../context/LanguageContext'
import { StatusDot } from '../../components/ui/StatusDot'

export function AutoContinueBar({
  roomId,
  summary,
  onStopped,
}: {
  roomId: string
  summary: AutoContinueSummary | null | undefined
  onStopped?: () => void
}) {
  const { language } = useLanguage()
  const isID = language === 'id'
  const [stopping, setStopping] = useState(false)

  if (!summary?.enabled || !roomId) {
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
    <div
      data-testid="inbox-auto-continue-bar"
      className="flex items-center justify-between gap-3 px-4 py-2 text-xs text-muted-foreground border-b border-border/40"
    >
      <div className="flex items-center gap-2 min-w-0">
        <StatusDot status="working" pulse />
        <span className="truncate">
          {isID
            ? `Lanjut otomatis · langkah ${summary.step}/${summary.max_steps}`
            : `Auto-continue · step ${summary.step}/${summary.max_steps}`}
        </span>
      </div>
      <button
        type="button"
        data-testid="inbox-auto-continue-stop"
        onClick={() => void handleStop()}
        disabled={stopping}
        className="shrink-0 font-medium text-foreground/80 hover:text-foreground transition-colors disabled:opacity-50"
      >
        {stopping
          ? (isID ? 'Menghentikan...' : 'Stopping...')
          : (isID ? 'Hentikan' : 'Stop')}
      </button>
    </div>
  )
}
