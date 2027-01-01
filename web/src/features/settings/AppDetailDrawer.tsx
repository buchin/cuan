import { AlertCircle, RefreshCw } from 'lucide-react'
import { SlideDrawer } from '../../components/layout/SlideDrawer'
import { StatusDot } from '../../components/layout/StatusDot'
import type { App } from '../../api/appsSkills'

export function AppDetailDrawer({
  app,
  t,
  onClose,
}: {
  app: App | null
  t: (key: string) => string
  onClose: () => void
}) {
  return (
    <SlideDrawer
      isOpen={Boolean(app)}
      onClose={onClose}
      title={app?.name}
      description={app?.description}
      badge={
        app ? (
          <span className="inline-flex items-center gap-1.5 text-xs">
            <StatusDot
              status={
                app.status === 'connected'
                  ? 'healthy'
                  : app.status === 'error'
                  ? 'exception'
                  : 'neutral'
              }
              size="xs"
            />
            <span
              className={
                app.status === 'connected'
                  ? 'font-medium text-emerald-600 dark:text-emerald-400'
                  : app.status === 'error'
                  ? 'font-medium text-destructive'
                  : 'font-medium text-muted-foreground'
              }
            >
              {app.status === 'connected'
                ? t('Connected')
                : app.status === 'error'
                ? t('Connection Error')
                : t('Disconnected')}
            </span>
          </span>
        ) : undefined
      }
      size="md"
      data-testid="app-detail-drawer"
    >
      {app && (
        <div className="space-y-6">
          <section className="space-y-2">
            <h3 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
              {t('Connection Details')}
            </h3>
            <dl className="divide-y divide-border/30 text-xs">
              {app.is_custom && (
                <div className="flex items-center justify-between gap-4 py-2.5">
                  <dt className="text-muted-foreground shrink-0">{t('Connector Type')}</dt>
                  <dd className="font-medium text-foreground text-right">{t('Custom MCP')}</dd>
                </div>
              )}
              {app.category && (
                <div className="flex items-center justify-between gap-4 py-2.5">
                  <dt className="text-muted-foreground shrink-0">{t('Category')}</dt>
                  <dd className="font-medium text-foreground capitalize text-right">
                    {app.category}
                  </dd>
                </div>
              )}
              {app.base_url && (
                <div className="flex items-start justify-between gap-4 py-2.5">
                  <dt className="text-muted-foreground shrink-0">{t('Server URL')}</dt>
                  <dd className="font-mono text-foreground break-all text-right">
                    {app.base_url}
                  </dd>
                </div>
              )}
              {app.transport && (
                <div className="flex items-center justify-between gap-4 py-2.5">
                  <dt className="text-muted-foreground shrink-0">{t('Transport Protocol')}</dt>
                  <dd className="font-mono uppercase text-foreground text-right">
                    {app.transport}
                  </dd>
                </div>
              )}
              {app.status === 'connected' && app.account && (
                <div className="flex items-center justify-between gap-4 py-2.5">
                  <dt className="text-muted-foreground shrink-0">{t('Connected Account')}</dt>
                  <dd className="font-mono text-foreground text-right break-all">
                    {app.account}
                  </dd>
                </div>
              )}
            </dl>
            {app.status === 'error' && app.error && (
              <p className="text-xs text-destructive leading-relaxed pt-1">
                {app.error}
              </p>
            )}
          </section>

          <section className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <h3 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                {app.is_custom ? t('Executable tools') : t('Capabilities')}
              </h3>
              <span className="text-xs font-mono tabular-nums text-muted-foreground">
                {app.capabilities?.length ?? 0}
              </span>
            </div>

            {app.capabilities && app.capabilities.length > 0 ? (
              <ul
                className="divide-y divide-border/30"
                data-testid="app-detail-capabilities-list"
              >
                {app.capabilities.map((cap) => (
                  <li
                    key={cap}
                    className="py-2 font-mono text-xs text-foreground/90 break-words"
                  >
                    {cap}
                  </li>
                ))}
              </ul>
            ) : (
              <p className="py-2 text-xs text-muted-foreground">
                {app.is_custom && app.status === 'connected'
                  ? t('This connector provides resources or prompts.')
                  : t('No capabilities listed yet.')}
              </p>
            )}
          </section>
        </div>
      )}
    </SlideDrawer>
  )
}

export function ConfirmDestructiveDialog({
  open,
  title,
  description,
  confirmLabel,
  busyLabel,
  cancelLabel,
  busy,
  icon,
  confirmTestId,
  onCancel,
  onConfirm,
}: {
  open: boolean
  title: string
  description: string
  confirmLabel: string
  busyLabel: string
  cancelLabel: string
  busy: boolean
  icon: React.ReactNode
  confirmTestId?: string
  onCancel: () => void
  onConfirm: () => void
}) {
  if (!open) return null
  return (
    <div
      role="dialog"
      aria-modal="true"
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs animate-in fade-in"
    >
      <div className="w-full max-w-md rounded-xl border border-border bg-card p-5 shadow-xl space-y-4">
        <div className="flex items-center gap-2 text-destructive">
          <AlertCircle className="h-5 w-5" />
          <h3 className="text-sm font-bold text-foreground">{title}</h3>
        </div>

        <p className="text-xs text-muted-foreground leading-relaxed">{description}</p>

        <div className="flex flex-col-reverse sm:flex-row items-center justify-end gap-2 pt-2 border-t border-border/60">
          <button
            type="button"
            onClick={onCancel}
            disabled={busy}
            className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center rounded-lg border border-border bg-background px-4 py-2 text-xs font-medium text-foreground hover:bg-muted transition-colors disabled:opacity-50 cursor-pointer"
          >
            {cancelLabel}
          </button>
          <button
            type="button"
            onClick={onConfirm}
            disabled={busy}
            className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center gap-1.5 rounded-lg bg-destructive px-5 py-2 text-xs font-semibold text-destructive-foreground hover:bg-destructive/90 transition-colors shadow-xs disabled:opacity-50 cursor-pointer"
            data-testid={confirmTestId}
          >
            {busy ? (
              <>
                <RefreshCw className="h-3.5 w-3.5 animate-spin" />
                <span>{busyLabel}</span>
              </>
            ) : (
              <>
                {icon}
                <span>{confirmLabel}</span>
              </>
            )}
          </button>
        </div>
      </div>
    </div>
  )
}
