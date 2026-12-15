import { useEffect, useState } from 'react'

import { apiFetch } from '../../api/client'
import { useLanguage } from '../../context/LanguageContext'

type RunnerStatus = {
  configured: boolean
  name?: string
  state?: string
  changing?: boolean
  runner?: string
  can_pause?: boolean
  can_wake?: boolean
}

type Action = 'pause' | 'wake'
const endpoint = '/api/v1/settings/instabox/runner'

export function InstaboxRunnerControls() {
  const { t } = useLanguage()
  const [status, setStatus] = useState<RunnerStatus | null>(null)
  const [error, setError] = useState('')
  const [checking, setChecking] = useState(false)
  const [action, setAction] = useState<Action | null>(null)
  const [follow, setFollow] = useState<{ action: Action; until: number } | null>(null)

  const check = async () => {
    setChecking(true)
    setError('')
    try {
      setStatus(await apiFetch<RunnerStatus>(endpoint, { cache: 'no-store' }))
    } catch (err) {
      setError(err instanceof Error ? err.message : t('Status Instabox belum tersedia.'))
    } finally {
      setChecking(false)
    }
  }

  useEffect(() => {
    void check()
  }, [])

  useEffect(() => {
    if (!follow) return
    const abort = new AbortController()
    let timer: number
    const refresh = async () => {
      try {
        const latest = await apiFetch<RunnerStatus>(endpoint, { signal: abort.signal, cache: 'no-store' })
        if (abort.signal.aborted) return
        setStatus(latest)
        const complete = follow.action === 'pause'
          ? latest.state === 'suspended'
          : latest.state === 'running' && (latest.runner === 'idle' || latest.runner === 'busy')
        if (complete || !latest.configured || Date.now() >= follow.until) {
          setFollow(null)
          return
        }
        timer = window.setTimeout(refresh, 1500)
      } catch (err) {
        if (abort.signal.aborted) return
        setError(err instanceof Error ? err.message : t('Status Instabox belum tersedia.'))
        setFollow(null)
      }
    }
    void refresh()
    return () => {
      abort.abort()
      window.clearTimeout(timer)
    }
  }, [follow, t])

  const change = async (next: Action) => {
    setAction(next)
    setError('')
    try {
      await apiFetch(endpoint + '/' + next, { method: 'POST' })
      setFollow({ action: next, until: Date.now() + 30_000 })
    } catch (err) {
      await check()
      setError(err instanceof Error ? err.message : t('Status Instabox belum tersedia.'))
    } finally {
      setAction(null)
    }
  }

  if (!status?.configured && !error) return null

  const state = status?.state === 'running' ? t('Berjalan')
    : status?.state === 'suspended' ? t('Dijeda')
    : status?.state === 'stopped' ? t('Berhenti')
    : status?.state === 'error' ? t('Bermasalah')
    : t('Belum diketahui')
  const runner = status?.runner === 'idle' ? t('Siap menerima pekerjaan')
    : status?.runner === 'busy' ? t('Sedang bekerja')
    : status?.runner === 'paused' ? t('Penerimaan pekerjaan dijeda')
    : t('Menunggu sambungan runner')
  const locked = checking || action !== null || follow !== null || status?.changing

  return (
    <section aria-labelledby="instabox-runner-title" className="space-y-3 border-y border-border/40 py-4 sm:py-5">
      <div aria-live="polite" className="min-w-0 space-y-1">
        <h2 id="instabox-runner-title" className="text-sm font-semibold text-foreground">{t('Runner build Instabox')}</h2>
        {status?.configured && (
          <p className="break-words text-sm text-muted-foreground">
            <span className="font-medium text-foreground">{status.name}</span>
            {' · '}
            {action === 'pause' || follow?.action === 'pause' ? t('Menjeda…')
              : action === 'wake' || follow?.action === 'wake' ? t('Membangunkan…')
                : status.changing ? t('Sedang beralih…') : state}
          </p>
        )}
        {status?.configured && status.state === 'running' && !status.changing && (
          <p className="text-xs text-muted-foreground">{runner}</p>
        )}
        {error && <p className="text-xs text-destructive">{error}</p>}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <button type="button" className="action-secondary min-h-[44px]" disabled={checking || action !== null || follow !== null} onClick={() => void check()}>
          {checking ? t('Memeriksa…') : t('Cek status')}
        </button>
        {status?.state === 'running' && !status.can_wake && (
          <button type="button" className="action-secondary min-h-[44px]" disabled={locked || !status.can_pause} onClick={() => void change('pause')}>
            {t('Jeda')}
          </button>
        )}
        {status?.can_wake && (
          <button type="button" className="action-primary min-h-[44px]" disabled={locked} onClick={() => void change('wake')}>
            {status.state === 'running' ? t('Lanjutkan runner') : t('Bangunkan')}
          </button>
        )}
      </div>
      <p className="text-xs text-muted-foreground">{t('Runner lokal tetap tersedia saat Instabox dijeda.')}</p>
    </section>
  )
}
