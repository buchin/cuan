import { useEffect, useState } from 'react'
import { accountsApi, type AccountUsage, type ProviderAccount } from '../../api/accounts'
import { useLanguage } from '../../context/LanguageContext'

export function AccountUsageDetails({ account }: { account: ProviderAccount }) {
  const { t, language } = useLanguage()
  const [usage, setUsage] = useState<AccountUsage | null>(null)
  const [loading, setLoading] = useState(false)
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)

  const isCodex = account.provider === 'codex' || account.provider === 'openai'
  const isCodexSubscription = isCodex && (account.auth_mode === 'subscription' || account.auth_type === 'subscription')
  const supportsUsage =
    isCodexSubscription ||
    account.provider === 'agy' ||
    account.provider === 'antigravity' ||
    (account.provider === 'google' && !account.id.startsWith('byok_'))

  useEffect(() => {
    let current = true
    setUsage(null); setFailed(false)
    if (!account.credentials_present || !supportsUsage) return
    setLoading(true)
    // Fetch usage directly from the quota API without cross-referencing the
    // local model catalog. The catalog may omit Gemini models installed under
    // the same account, causing them to be silently dropped from the display.
    void accountsApi.usage(account.id)
      .then((result) => {
        if (current) setUsage(result)
      })
      .catch(() => { if (current) setFailed(true) })
      .finally(() => { if (current) setLoading(false) })
    return () => { current = false }
  }, [account.id, account.credentials_present, supportsUsage, attempt])

  if (!account.credentials_present || (!supportsUsage && !isCodex)) return null

  const rows = isCodexSubscription
    ? (usage?.windows || []).map(row => {
        const minutes = row.duration_minutes || 0
        const unit = minutes % 1440 === 0 ? 'day' : minutes % 60 === 0 ? 'hour' : 'minute'
        const duration = minutes > 0
          ? new Intl.NumberFormat(language, { style: 'unit', unit, unitDisplay: 'long' })
              .format(minutes / (unit === 'day' ? 1440 : unit === 'hour' ? 60 : 1))
          : t(row.window === 'primary' ? 'Primary limit' : 'Secondary limit')
        const bucket = row.name || (row.bucket === 'codex' ? '' : row.bucket)
        return { ...row, key: `${row.bucket}:${row.window}`, label: bucket ? `${bucket} · ${duration}` : duration }
      })
    : (usage?.models || []).map(row => ({ ...row, key: row.model, label: row.model }))
  const unavailable = failed || !usage?.available || !rows.length
  const refusedUntil = account.state === 'quota_limited' && account.quota_retry_at
    ? new Date(account.quota_retry_at)
    : null
  const refused = account.state === 'quota_limited'

  return (
    <section aria-label={t('Usage')} className="space-y-3">
      <div className="flex items-center justify-between gap-3">
        <h3 className="text-sm font-medium">{t('Usage')}</h3>
        {supportsUsage && <button
          type="button"
          className="min-h-11 text-xs text-muted-foreground underline"
          disabled={loading}
          onClick={() => setAttempt(old => old + 1)}
        >
          {t(loading ? 'Checking…' : 'Refresh usage')}
        </button>}
      </div>

      {refused && (
        <p role="status" className="text-xs leading-5 text-muted-foreground">
          {t('The provider is refusing requests for this account.')}
          {refusedUntil && Number.isFinite(refusedUntil.getTime())
            ? ` ${t('Next capacity check')}: ${refusedUntil.toLocaleString(language)}.`
            : ''}{' '}
          {!isCodex && t('The model quota below is not current availability.')}
        </p>
      )}

      {loading ? (
        <p role="status" className="text-xs text-muted-foreground">{t('Checking usage…')}</p>
      ) : unavailable ? (
        <p role="status" className="text-xs leading-5 text-muted-foreground">
          {t('Usage is unavailable. Remaining quota is unknown.')}
        </p>
      ) : (
        <div className="space-y-4">
          {rows.map(row => {
            const known = Number.isFinite(row.remaining_percent) && row.remaining_percent >= 0
            const remaining = Math.min(100, Math.max(0, row.remaining_percent))
            const reset = row.reset_at ? new Date(row.reset_at) : null
            return (
              <div key={row.key} className="space-y-1.5">
                <div className="flex items-baseline justify-between gap-3 text-xs">
                  <span className="min-w-0 break-words text-muted-foreground">{row.label}</span>
                  <span className="shrink-0 tabular-nums">
                    {known ? `${Math.round(remaining)}% ${t('remaining')}` : t('Unknown')}
                  </span>
                </div>
                {known && (
                  <div
                    role="meter"
                    aria-label={row.label + ' ' + t('remaining')}
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-valuenow={remaining}
                    className="h-1 overflow-hidden rounded-full bg-muted"
                  >
                    <div
                      className="h-full rounded-full bg-muted-foreground/50"
                      style={{ width: `${remaining}%` }}
                    />
                  </div>
                )}
                {reset && Number.isFinite(reset.getTime()) && (
                  <p className="text-xs leading-5 text-muted-foreground">
                    {t('Resets')}: {reset.toLocaleString(language)}
                  </p>
                )}
              </div>
            )
          })}
        </div>
      )}

      {usage?.checked_at && Number.isFinite(new Date(usage.checked_at).getTime()) && (
        <p className="text-xs text-muted-foreground">
          {t('Last checked')}: {new Date(usage.checked_at).toLocaleString(language)}
        </p>
      )}
      {!isCodex && <p className="text-xs leading-5 text-muted-foreground">
        {t('Provider-reported quota. Available quota does not guarantee a successful connection.')}
      </p>}
    </section>
  )
}
