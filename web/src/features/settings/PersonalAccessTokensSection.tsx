import { useEffect, useState } from 'react'
import { KeyRound, Copy, Check, Trash2, Plus } from 'lucide-react'
import { apiFetch } from '../../api/client'
import { useLanguage } from '../../context/LanguageContext'
import { GroupedSection, GroupedRow } from '../../components/layout/GroupedSection'
import { Input } from '../../components/ui/forms'

interface PersonalAccessToken {
  id: string
  owner_id: string
  name: string
  token_prefix: string
  last_used_at?: string
  expires_at?: string
  created_at: string
}

interface ListTokensResponse {
  tokens: PersonalAccessToken[]
  total?: number
}

interface CreateTokenResponse {
  token: string
  item: PersonalAccessToken
}

function formatDate(value?: string): string {
  if (!value) return ''
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return ''
  return parsed.toLocaleDateString(undefined, {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
  })
}

export function PersonalAccessTokensSection() {
  const { t } = useLanguage()
  const [tokens, setTokens] = useState<PersonalAccessToken[]>([])
  const [total, setTotal] = useState<number>(0)
  const [loading, setLoading] = useState(true)
  const [name, setName] = useState('')
  const [expiresInDays, setExpiresInDays] = useState('0')
  const [busy, setBusy] = useState(false)
  const [revokingId, setRevokingId] = useState<string | null>(null)
  const [createdToken, setCreatedToken] = useState('')
  const [copied, setCopied] = useState(false)
  const [copiedEnv, setCopiedEnv] = useState(false)
  const [error, setError] = useState('')

  const cliOrigin = typeof window !== 'undefined' ? window.location.origin : 'https://app.cuan.work'
  const envSnippet = createdToken ? `CUAN_API_URL=${cliOrigin} CUAN_AUTH_TOKEN=${createdToken}` : ''

  async function loadTokens() {
    setLoading(true)
    setError('')
    try {
      const res = await apiFetch<ListTokensResponse>('/api/v1/auth/tokens', { cache: 'no-store' })
      const nextTokens = Array.isArray(res.tokens) ? res.tokens : []
      setTokens(nextTokens)
      setTotal(typeof res.total === 'number' ? res.total : nextTokens.length)
    } catch (e) {
      setError(t(e instanceof Error ? e.message : 'Could not load access tokens.'))
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    void loadTokens()
  }, [])

  async function handleCreate(e: React.FormEvent) {
    e.preventDefault()
    const cleanName = name.trim()
    if (!cleanName || busy) {
      if (!cleanName) setError(t('Enter a name for this token.'))
      return
    }
    const days = Number.parseInt(expiresInDays, 10)
    setBusy(true)
    setError('')
    setCreatedToken('')
    setCopied(false)
    try {
      const res = await apiFetch<CreateTokenResponse>('/api/v1/auth/tokens', {
        method: 'POST',
        body: JSON.stringify({
          name: cleanName,
          expires_in_days: Number.isFinite(days) && days > 0 ? days : 0,
        }),
      })
      setCreatedToken(res.token)
      setCopiedEnv(false)
      setTokens((prev) => {
        const next = [res.item, ...prev]
        setTotal(next.length)
        return next
      })
      setName('')
    } catch (e) {
      setError(t(e instanceof Error ? e.message : 'Could not create access token.'))
    } finally {
      setBusy(false)
    }
  }

  async function handleRevoke(id: string) {
    if (revokingId) return
    setRevokingId(id)
    setError('')
    try {
      await apiFetch(`/api/v1/auth/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' })
      setTokens((prev) => {
        const next = prev.filter((item) => item.id !== id)
        setTotal(next.length)
        return next
      })
    } catch (e) {
      setError(t(e instanceof Error ? e.message : 'Could not revoke access token.'))
    } finally {
      setRevokingId(null)
    }
  }

  async function handleCopy() {
    if (!createdToken) return
    try {
      await navigator.clipboard.writeText(createdToken)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 2000)
    } catch {
      setError(t('Copy failed. Select and copy the token manually.'))
    }
  }

  async function handleCopyEnv() {
    if (!envSnippet) return
    try {
      await navigator.clipboard.writeText(envSnippet)
      setCopiedEnv(true)
      window.setTimeout(() => setCopiedEnv(false), 2000)
    } catch {
      setError(t('Copy failed. Select and copy the command manually.'))
    }
  }

  const activeCountLabel =
    total === 0
      ? t('No active tokens')
      : total === 1
      ? t('1 active token')
      : `${total} ${t('active tokens')}`

  return (
    <div className="space-y-2" data-testid="personal-access-tokens-section">
      <GroupedSection
        title={t('Access Tokens (API & MCP)')}
        description={t('Create revocable cuan_pat_ tokens for external agents, CLI, and MCP without sharing passwords or browser cookies.')}
      >
        {!loading && (
          <div className="px-4 pt-3 pb-1">
            <p data-testid="pat-active-count" className="text-xs text-muted-foreground tabular-nums">
              {activeCountLabel}
            </p>
          </div>
        )}
        <form onSubmit={handleCreate}>
          <GroupedRow
            label={t('New token')}
            description={t('The plaintext token is shown once immediately after creation.')}
            icon={<KeyRound className="h-4 w-4 text-primary" />}
            control={
              <div className="flex flex-col sm:flex-row items-stretch sm:items-center gap-2 w-full max-w-md">
                <Input
                  id="pat-name"
                  className="flex-1"
                  placeholder={t('e.g. Fural Agent')}
                  value={name}
                  maxLength={120}
                  disabled={busy}
                  onChange={(e) => {
                    setName(e.target.value)
                    setError('')
                  }}
                />
                <select
                  aria-label={t('Token expiration')}
                  value={expiresInDays}
                  disabled={busy}
                  onChange={(e) => setExpiresInDays(e.target.value)}
                  className="h-9 rounded-md border border-input bg-background px-2.5 text-xs text-foreground focus:outline-none focus:ring-1 focus:ring-ring"
                >
                  <option value="0">{t('No expiration')}</option>
                  <option value="30">{t('30 days')}</option>
                  <option value="90">{t('90 days')}</option>
                  <option value="365">{t('1 year')}</option>
                </select>
                <button
                  type="submit"
                  className="action-primary text-xs shrink-0 inline-flex items-center justify-center gap-1.5"
                  disabled={busy || !name.trim()}
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>{t(busy ? 'Creating…' : 'Create')}</span>
                </button>
              </div>
            }
          />
        </form>

        {createdToken && (
          <>
            <GroupedRow
              label={t('Copy your new token')}
              description={t('Save this now — it will not be shown again.')}
              control={
                <div className="flex items-center gap-2 w-full max-w-md">
                  <code
                    data-testid="pat-created-value"
                    className="flex-1 truncate rounded-md bg-muted/60 px-2.5 py-1.5 font-mono text-xs text-foreground select-all"
                  >
                    {createdToken}
                  </code>
                  <button
                    type="button"
                    onClick={() => void handleCopy()}
                    className="action-secondary text-xs shrink-0 inline-flex items-center gap-1.5"
                  >
                    {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                    <span>{t(copied ? 'Copied' : 'Copy')}</span>
                  </button>
                </div>
              }
            />
            <GroupedRow
              label={t('CLI / MCP environment')}
              description={t('Ready to paste into Fural Organization Secrets or a shell.')}
              control={
                <div className="flex items-center gap-2 w-full max-w-md">
                  <code
                    data-testid="pat-env-snippet"
                    className="flex-1 truncate rounded-md bg-muted/60 px-2.5 py-1.5 font-mono text-xs text-muted-foreground select-all"
                  >
                    {envSnippet}
                  </code>
                  <button
                    type="button"
                    onClick={() => void handleCopyEnv()}
                    className="action-secondary text-xs shrink-0 inline-flex items-center gap-1.5"
                  >
                    {copiedEnv ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                    <span>{t(copiedEnv ? 'Copied' : 'Copy')}</span>
                  </button>
                </div>
              }
            />
          </>
        )}

        {loading && (
          <GroupedRow
            label={t('Loading tokens…')}
            control={<span className="text-xs text-muted-foreground">—</span>}
          />
        )}

        {!loading && tokens.length === 0 && (
          <GroupedRow
            label={t('No active tokens')}
            description={t('Create a token above to connect external agents or MCP clients.')}
          />
        )}

        {!loading &&
          tokens.map((item) => {
            const metaParts = [item.token_prefix + '…']
            if (item.last_used_at) metaParts.push(`${t('Last used')} ${formatDate(item.last_used_at)}`)
            if (item.expires_at) metaParts.push(`${t('Expires')} ${formatDate(item.expires_at)}`)
            else metaParts.push(t('No expiration'))
            return (
              <GroupedRow
                key={item.id}
                label={item.name}
                description={metaParts.join(' · ')}
                control={
                  <button
                    type="button"
                    onClick={() => void handleRevoke(item.id)}
                    disabled={revokingId !== null}
                    className="action-secondary text-xs text-destructive hover:bg-destructive/10 inline-flex items-center gap-1.5"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                    <span>{t(revokingId === item.id ? 'Revoking…' : 'Revoke')}</span>
                  </button>
                }
              />
            )
          })}
      </GroupedSection>

      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
    </div>
  )
}
