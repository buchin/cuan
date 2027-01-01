import { X } from 'lucide-react'
import { ActionDialog } from '../../components/dialogs/ActionDialog'
import type { ChatMessage } from '../../api/chat'

export function ChatLoadingSkeleton() {
  return (
    <div className="py-8 px-4 space-y-4 max-w-lg mx-auto animate-pulse" data-testid="chat-loading-skeleton">
      <div className="flex gap-3 items-start">
        <div className="h-8 w-8 rounded-full bg-muted/60 shrink-0" />
        <div className="space-y-2 flex-1">
          <div className="h-3 w-24 rounded bg-muted/60" />
          <div className="h-14 w-3/4 rounded-2xl bg-muted/40" />
        </div>
      </div>
      <div className="flex gap-3 items-start justify-end">
        <div className="space-y-2 flex-1 flex flex-col items-end">
          <div className="h-3 w-20 rounded bg-muted/60" />
          <div className="h-10 w-2/3 rounded-2xl bg-muted/40" />
        </div>
        <div className="h-8 w-8 rounded-full bg-muted/60 shrink-0" />
      </div>
      <div className="flex gap-3 items-start">
        <div className="h-8 w-8 rounded-full bg-muted/60 shrink-0" />
        <div className="space-y-2 flex-1">
          <div className="h-3 w-32 rounded bg-muted/60" />
          <div className="h-16 w-5/6 rounded-2xl bg-muted/40" />
        </div>
      </div>
    </div>
  )
}

export function DeleteMessageDialog({
  message,
  busy,
  error,
  t,
  onClose,
  onConfirm,
}: {
  message: ChatMessage | null
  busy: boolean
  error: string
  t: (key: string) => string
  onClose: () => void
  onConfirm: () => void
}) {
  return (
    <ActionDialog
      open={!!message}
      title={t('Delete message')}
      busy={busy}
      onClose={() => {
        if (!busy) onClose()
      }}
    >
      <div className="space-y-4">
        <p className="text-sm text-muted-foreground">
          {t('This message will be permanently deleted from the conversation.')}
        </p>
        {message && (
          <p className="rounded-md bg-muted/50 px-3 py-2 text-xs text-foreground/80 line-clamp-3">
            {message.content || message.message}
          </p>
        )}
        {error && (
          <p role="alert" className="text-xs text-destructive">{error}</p>
        )}
        <div className="flex items-center justify-end gap-2 pt-1">
          <button
            type="button"
            disabled={busy}
            onClick={onClose}
            className="btn-secondary min-h-9 px-3 py-1.5 text-sm"
          >
            {t('Cancel')}
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={onConfirm}
            data-confirm-delete-message
            className="inline-flex min-h-9 items-center justify-center rounded-md bg-destructive px-3.5 py-1.5 text-sm font-medium text-destructive-foreground hover:bg-destructive/90 disabled:opacity-50"
          >
            {t('Delete message')}
          </button>
        </div>
      </div>
    </ActionDialog>
  )
}

export function SystemUpdateToast({
  message,
  t,
  onDismiss,
}: {
  message: string
  t: (key: string) => string
  onDismiss: () => void
}) {
  return (
    <aside
      role="status"
      aria-live="polite"
      data-testid="system-update-toast"
      className="fixed inset-x-4 bottom-20 md:left-auto md:right-6 md:bottom-28 z-50 mx-auto md:mx-0 max-w-md md:max-w-sm flex items-center gap-2.5 pl-3.5 pr-2 py-2.5 rounded-2xl bg-popover/95 backdrop-blur border border-border/50 shadow-md text-xs text-popover-foreground transition-all animate-in fade-in slide-in-from-bottom-2"
    >
      <span className="h-2 w-2 rounded-full bg-emerald-500 shrink-0" />
      <span className="flex-1 font-normal text-foreground/90 leading-snug">
        {message}
      </span>
      <button
        type="button"
        onClick={onDismiss}
        className="p-1 rounded-full text-muted-foreground hover:text-foreground transition-colors shrink-0"
        aria-label={t('Dismiss')}
      >
        <X className="h-3.5 w-3.5" />
      </button>
    </aside>
  )
}
