import { useState } from 'react'
import { tasksApi } from '../../../api/tasks'
import { ActionDialog } from '../../../components/dialogs/ActionDialog'

export function TerminalStopDialog({
  open,
  taskId,
  onClose,
  onStopped,
  t,
}: {
  open: boolean
  taskId: string
  onClose: () => void
  onStopped: () => Promise<void> | void
  t: (key: string) => string
}) {
  const [busy, setBusy] = useState(false)
  const [cancelError, setCancelError] = useState('')

  const handleClose = () => {
    setCancelError('')
    onClose()
  }

  return (
    <ActionDialog
      open={open}
      title={t('Stop session?')}
      busy={busy}
      onClose={handleClose}
    >
      <p className="mb-4 text-sm">
        {t('Stop the active process? Saved output and existing file changes are retained.')}
      </p>
      {cancelError && (
        <p role="alert" className="mb-3 text-sm text-destructive">
          {cancelError}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <button
          type="button"
          className="action-secondary"
          disabled={busy}
          onClick={handleClose}
        >
          {t('Keep running')}
        </button>
        <button
          type="button"
          className="action-primary"
          disabled={busy}
          onClick={async () => {
            setBusy(true)
            setCancelError('')
            try {
              await tasksApi.cancel(taskId)
              onClose()
              await onStopped()
            } catch (e) {
              const message =
                e instanceof Error ? e.message : 'Could not stop the session.'
              if (
                message.includes('cannot cancel an attempt with status') ||
                message.includes('cannot stop an attempt with status') ||
                message.includes('no attempt is available to cancel')
              ) {
                onClose()
                setCancelError('')
                await onStopped()
              } else {
                setCancelError(message)
              }
            } finally {
              setBusy(false)
            }
          }}
        >
          {busy ? t('Stopping…') : t('Stop session')}
        </button>
      </div>
    </ActionDialog>
  )
}
