import { useEffect, useState } from 'react'
import { apiFetch } from '../../api/client'
import { useLanguage } from '../../context/LanguageContext'
import { SlideDrawer } from '../../components/layout/SlideDrawer'
import { Input, Select } from '../../components/ui/forms'

type ChannelType = 'telegram' | 'discord' | 'webhook'

interface AlertChannel {
  id: string
  project_id: string
  type: ChannelType
  name: string
  is_active: boolean
  masked_config?: Record<string, string>
  created_at: string
  updated_at: string
}

const typeLabels: Record<ChannelType, string> = {
  telegram: 'Telegram',
  discord: 'Discord',
  webhook: 'Webhook',
}

export function NotificationChannelsCard({ projectId }: { projectId: string }) {
  const { t } = useLanguage()
  const [channels, setChannels] = useState<AlertChannel[]>([])
  const [eventsEnabled, setEventsEnabled] = useState(false)
  const [extensionError, setExtensionError] = useState('')
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [adding, setAdding] = useState(false)
  const [detail, setDetail] = useState<AlertChannel | null>(null)
  const [type, setType] = useState<ChannelType>('telegram')
  const [botToken, setBotToken] = useState('')
  const [chatId, setChatId] = useState('')
  const [webhookUrl, setWebhookUrl] = useState('')
  const [secret, setSecret] = useState('')

  async function load() {
    setLoading(true)
    setError('')
    try {
      const [channelData, extensionData] = await Promise.all([
        apiFetch<{ channels: AlertChannel[] }>('/api/projects/' + encodeURIComponent(projectId) + '/alert-channels'),
        apiFetch<{ extensions: Array<{ manifest: { id: string }; enabled: boolean; error?: string }> }>(
          '/api/v1/extensions?project_id=' + encodeURIComponent(projectId),
        ).catch(() => ({ extensions: [] })),
      ])
      setChannels(channelData.channels || [])
      const extension = extensionData.extensions?.find(item => item.manifest?.id === 'cuan.notify')
      setEventsEnabled(Boolean(extension?.enabled))
      setExtensionError(extension?.error || '')
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('Could not load notification channels.'))
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [projectId])

  function resetForm() {
    setBotToken('')
    setChatId('')
    setWebhookUrl('')
    setSecret('')
    setAdding(false)
    setError('')
  }

  async function addChannel() {
    setBusy('add')
    setError('')
    setNotice('')
    try {
      const body: Record<string, unknown> = { type, name: typeLabels[type] }
      if (type === 'telegram') {
        body.bot_token = botToken.trim()
        body.chat_id = chatId.trim()
      } else {
        body.webhook_url = webhookUrl.trim()
        if (type === 'webhook') body.secret = secret.trim()
      }
      await apiFetch('/api/projects/' + encodeURIComponent(projectId) + '/alert-channels', {
        method: 'POST',
        body: JSON.stringify(body),
      })
      resetForm()
      setNotice(t('Channel added.'))
      await load()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('Could not add the channel.'))
    } finally {
      setBusy('')
    }
  }

  async function runTest(channel: AlertChannel) {
    setBusy(channel.id)
    setError('')
    setNotice('')
    try {
      await apiFetch('/api/alert-channels/' + encodeURIComponent(channel.id) + '/test', { method: 'POST' })
      setNotice(t('Test notification sent.'))
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('Test notification failed.'))
    } finally {
      setBusy('')
    }
  }

  async function removeChannel(channel: AlertChannel) {
    if (!window.confirm(t('Remove this channel?'))) return
    setBusy(channel.id)
    setError('')
    try {
      await apiFetch('/api/alert-channels/' + encodeURIComponent(channel.id), { method: 'DELETE' })
      await load()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('Could not remove the channel.'))
    } finally {
      setBusy('')
    }
  }

  async function toggleEvents(enabled: boolean) {
    const previous = eventsEnabled
    setEventsEnabled(enabled)
    setBusy('events')
    setError('')
    try {
      await apiFetch('/api/v1/extensions/cuan.notify', {
        method: 'PUT',
        body: JSON.stringify({ project_id: projectId, enabled }),
      })
    } catch (cause) {
      setEventsEnabled(previous)
      setError(cause instanceof Error ? cause.message : t('Could not save event delivery.'))
    } finally {
      setBusy('')
    }
  }

  return (
    <section data-testid="notification-channels" className="w-full min-w-0 space-y-4 border-t border-border/40 pt-6">
      <div className="flex items-center justify-between gap-3">
        <h2 className="text-sm font-semibold">{t('Notifications')}</h2>
        {!adding && (
          <button type="button" className="action-secondary shrink-0" onClick={() => setAdding(true)}>
            {t('Add channel')}
          </button>
        )}
      </div>

      <div className="flex items-center justify-between gap-4 rounded-xl border border-border/40 bg-muted/20 p-4">
        <label htmlFor="notify-events" className="text-sm font-medium">{t('Kirim event task & deploy')}</label>
        <input
          id="notify-events"
          data-testid="notify-events-toggle"
          type="checkbox"
          className="h-4 w-4 shrink-0 rounded border-border text-primary cursor-pointer"
          checked={eventsEnabled}
          disabled={busy === 'events'}
          onChange={event => void toggleEvents(event.target.checked)}
        />
      </div>
      {extensionError && <p className="text-xs text-destructive">{extensionError}</p>}

      {loading ? (
        <p className="text-sm text-muted-foreground">{t('Loading…')}</p>
      ) : channels.length === 0 && !adding ? (
        <p className="text-sm text-muted-foreground">{t('No channel yet.')}</p>
      ) : (
        <ul data-testid="notification-channel-list" className="divide-y divide-border/40">
          {channels.map(channel => (
            <li key={channel.id} className="flex items-center justify-between gap-3 py-3">
              <button type="button" className="min-w-0 text-left" onClick={() => setDetail(channel)}>
                <span className="block truncate text-sm font-medium">{typeLabels[channel.type] || channel.name}</span>
                <span className="block truncate text-xs text-muted-foreground">{channel.masked_config?.chat_id || channel.masked_config?.webhook_url || channel.name}</span>
              </button>
              <div className="flex shrink-0 items-center gap-2">
                <button type="button" className="action-secondary" disabled={busy === channel.id} onClick={() => void runTest(channel)}>
                  {t('Test')}
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}

      {adding && (
        <div className="space-y-3 rounded-xl border border-border/40 p-4">
          <Select aria-label={t('Channel type')} value={type} onChange={event => setType(event.target.value as ChannelType)}>
            <option value="telegram">Telegram</option>
            <option value="discord">Discord</option>
            <option value="webhook">Webhook</option>
          </Select>
          {type === 'telegram' ? (
            <>
              <Input aria-label={t('Bot token')} placeholder={t('Bot token')} value={botToken} onChange={event => setBotToken(event.target.value)} />
              <Input aria-label={t('Chat ID')} placeholder={t('Chat ID')} value={chatId} onChange={event => setChatId(event.target.value)} />
            </>
          ) : (
            <>
              <Input aria-label={t('Webhook URL')} placeholder={t('Webhook URL')} value={webhookUrl} onChange={event => setWebhookUrl(event.target.value)} />
              {type === 'webhook' && (
                <Input aria-label={t('Signing secret')} placeholder={t('Signing secret (optional)')} value={secret} onChange={event => setSecret(event.target.value)} />
              )}
            </>
          )}
          <div className="flex items-center gap-2">
            <button type="button" className="action-primary" disabled={busy === 'add'} onClick={() => void addChannel()}>
              {t('Save')}
            </button>
            <button type="button" className="action-secondary" disabled={busy === 'add'} onClick={resetForm}>
              {t('Cancel')}
            </button>
          </div>
        </div>
      )}

      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      {notice && <p role="status" className="text-xs text-muted-foreground">{notice}</p>}

      <SlideDrawer isOpen={Boolean(detail)} onClose={() => setDetail(null)} title={detail ? typeLabels[detail.type] : ''} data-testid="notification-channel-detail">
        {detail && (
          <div className="space-y-4 text-sm">
            <div className="space-y-1">
              <p className="text-xs text-muted-foreground">{t('Channel ID')}</p>
              <p className="break-all font-mono text-xs">{detail.id}</p>
            </div>
            {detail.masked_config && Object.entries(detail.masked_config).map(([key, value]) => (
              <div key={key} className="space-y-1">
                <p className="text-xs text-muted-foreground">{key.replace(/_/g, ' ')}</p>
                <p className="break-all text-sm">{value}</p>
              </div>
            ))}
            <button type="button" className="action-secondary text-destructive" disabled={busy === detail.id} onClick={() => { const current = detail; setDetail(null); void removeChannel(current) }}>
              {t('Remove channel')}
            </button>
          </div>
        )}
      </SlideDrawer>
    </section>
  )
}
