import { useEffect, useRef, useState } from 'react'
import { ExternalLink } from 'lucide-react'
import { ApiError, apiFetch } from '../../api/client'
import { useLanguage } from '../../context/LanguageContext'

type DeviceLogin = {
  id: string
  state: 'starting' | 'awaiting_authorization' | 'connected' | 'failed' | 'expired' | 'cancelled'
  user_code?: string
  // The existing account this sign-in refreshes in place (reconnect), when
  // the login was started for one. Absent for a brand-new brain.
  account_id?: string
  error?: string
}

const endpoint = '/api/v1/agents/codex/device'
const isPending = (login?: DeviceLogin) => login?.state === 'starting' || login?.state === 'awaiting_authorization'

export function CodexSubscriptionConnect({
  accountId,
  onConnected,
}: {
  // When set, the device sign-in replaces this account's expired credential
  // instead of creating a second Codex brain beside the broken one.
  accountId?: string
  onConnected: (accountId?: string) => void
}) {
  const { t } = useLanguage()
  const [login, setLogin] = useState<DeviceLogin>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const onConnectedRef = useRef(onConnected)
  onConnectedRef.current = onConnected
  const pending = isPending(login)

  useEffect(() => {
    const controller = new AbortController()
    void apiFetch<DeviceLogin>(endpoint, { signal: controller.signal }).then((saved) => {
      // Resume only a sign-in aimed at this same target: adopting a pending
      // new-brain login here would create a duplicate instead of repairing
      // the account the owner opened.
      // Authorization can finish just before a refresh or a temporary
      // disconnect. An unscoped Add-brain form must not mistake an older
      // completed login for the new account the owner is trying to add.
      if (
        !controller.signal.aborted &&
        isPending(saved) &&
        (!accountId || saved.account_id === accountId)
      )
        setLogin((current) => current || saved)
      else if (
        !controller.signal.aborted &&
        Boolean(accountId) &&
        saved.state === 'connected' &&
        saved.account_id === accountId
      ) {
        // A completed reconnect already changed the saved credential. Let the
        // parent refresh and verify the account instead of rendering a success
        // panel beside its stale "sign in required" account state.
        onConnectedRef.current(saved.account_id)
      }
    }).catch(() => {})
    return () => controller.abort()
  }, [])

  useEffect(() => {
    if (!login || !pending) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      try {
        const next = await apiFetch<DeviceLogin>(`${endpoint}/${login.id}`, { signal: controller.signal })
        if (controller.signal.aborted) return
        setLogin((current) => current?.id === next.id && isPending(current) ? next : current)
        setError('')
        if (!isPending(next)) return
      } catch (cause) {
        if (controller.signal.aborted) return
        if (cause instanceof ApiError && [401, 404].includes(cause.status)) {
          setLogin({ id: login.id, state: 'expired' })
          return
        }
        setError(t('Cuan belum bisa memeriksa login. Akan mencoba lagi.'))
      }
      timer = setTimeout(() => void poll(), 2000)
    }
    void poll()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [login?.id, pending, t])

  const start = async () => {
    setBusy(true)
    setError('')
    try {
      setLogin(
        await apiFetch<DeviceLogin>(endpoint, {
          method: 'POST',
          body: accountId ? JSON.stringify({ account_id: accountId }) : undefined,
        })
      )
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('Login Codex belum bisa dimulai. Coba lagi.'))
    } finally {
      setBusy(false)
    }
  }

  const cancel = async () => {
    if (!login) return
    setBusy(true)
    setError('')
    try {
      setLogin(await apiFetch<DeviceLogin>(`${endpoint}/${login.id}/cancel`, { method: 'POST' }))
    } catch {
      setError(t('Login belum bisa dibatalkan. Coba lagi.'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="space-y-4" aria-label={t('Koneksi ChatGPT')}>
      <p className="text-sm text-muted-foreground">{t('Hubungkan langganan ChatGPT. Cuan akan memilih Codex otomatis saat sesuai untuk pekerjaan.')}</p>
      {login?.state === 'connected' ? (
        <>
          <p role="status" className="text-sm">{t('Codex terhubung dengan ChatGPT.')}</p>
          <button type="button" className="action-primary min-h-11 px-4" onClick={() => onConnected(login.account_id)}>{t('Selesai')}</button>
        </>
      ) : pending ? (
        <>
          {login?.user_code ? (
            <div className="space-y-3">
              <p className="text-sm">{t('Masukkan kode ini di halaman resmi ChatGPT. Gunakan hanya kode dari login yang baru Anda mulai di Cuan.')}</p>
              <code className="block select-all font-mono text-lg font-medium tracking-wide" data-testid="codex-device-code">{login.user_code}</code>
              <a className="action-primary inline-flex min-h-11 items-center gap-2 px-4" href="https://auth.openai.com/codex/device" target="_blank" rel="noopener noreferrer">
                {t('Buka login ChatGPT')} <ExternalLink className="h-4 w-4" aria-hidden="true" />
              </a>
              <p role="status" className="text-sm text-muted-foreground">{t('Menunggu persetujuan di ChatGPT…')}</p>
            </div>
          ) : (
            <p role="status" className="text-sm text-muted-foreground">{t('Menyiapkan login ChatGPT…')}</p>
          )}
          <button type="button" className="action-secondary min-h-11 px-4" disabled={busy} onClick={() => void cancel()}>{t('Batalkan login')}</button>
        </>
      ) : (
        <>
          <button type="button" className="action-primary min-h-11 px-4" disabled={busy} onClick={() => void start()}>{t(accountId ? 'Sign in again' : 'Masuk dengan ChatGPT')}</button>
          <p className="text-sm text-muted-foreground">{t('Aktifkan login kode perangkat di Pengaturan → Keamanan ChatGPT jika diminta.')}</p>
        </>
      )}
      {(error || login?.error || login?.state === 'expired') && (
        <p role="alert" className="text-sm text-destructive">{error || login?.error || t('Login sudah kedaluwarsa. Mulai lagi.')}</p>
      )}
    </section>
  )
}
