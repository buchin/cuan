import { useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { ChevronRight, Copy, Check, KeyRound, Plus } from 'lucide-react'
import { useLanguage } from '../../context/LanguageContext'
import { SlideDrawer } from '../../components/layout/SlideDrawer'
import { StatusDot } from '../../components/ui/StatusDot'
import {
  projectsApi,
  type ProjectResource,
  type PromptSizeInventory,
  type ResourceAccessMode,
  type ResourceAuditEvent,
} from '../../api/projects'

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  return `${(bytes / 1024).toFixed(1)} KB`
}

function formatAuditTime(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
}

const GROUPS: Array<{ category: ProjectResource['category']; labelKey: string }> = [
  { category: 'secret', labelKey: 'Keys' },
  { category: 'tool', labelKey: 'Tools' },
  { category: 'context', labelKey: 'Guides & files' },
]

export function ProjectResourceAccess({
  projectId,
  resources,
  loaded,
  busy,
  loadError,
  promptInventory,
  auditEvents = [],
  settingsHref = '',
  onModeChange,
  onGrant,
  onRevoke,
  onResourceChanged,
}: {
  projectId?: string
  resources: ProjectResource[]
  loaded: boolean
  busy: boolean
  loadError: string
  promptInventory?: PromptSizeInventory
  auditEvents?: ResourceAuditEvent[]
  settingsHref?: string
  onModeChange: (id: string, mode: ResourceAccessMode) => Promise<void>
  onGrant?: (id: string, scope: 'project' | 'task') => Promise<void>
  onRevoke?: (id: string) => Promise<void>
  onResourceChanged?: () => Promise<void>
}) {
  const { t } = useLanguage()
  const [error, setError] = useState('')
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [addOpen, setAddOpen] = useState(false)
  const [addKind, setAddKind] = useState<ProjectResource['category']>('secret')
  const [sshKeyName, setSSHKeyName] = useState('VPS_PRIMARY_SSH_KEY')
  const [sshKeyScope, setSSHKeyScope] = useState<'shared' | 'project'>('shared')
  const [sshKeyBusy, setSSHKeyBusy] = useState(false)
  const [sshKeyError, setSSHKeyError] = useState('')
  const [generatedPublicKey, setGeneratedPublicKey] = useState('')
  const [copiedPublicKey, setCopiedPublicKey] = useState(false)

  const handleGenerateSSHKey = async () => {
    if (!projectId || sshKeyBusy) return
    setSSHKeyBusy(true)
    setSSHKeyError('')
    setCopiedPublicKey(false)
    try {
      const result = await projectsApi.generateSSHKey(projectId, sshKeyName.trim() || 'VPS_PRIMARY_SSH_KEY', sshKeyScope)
      setGeneratedPublicKey(result.public_key)
      await onResourceChanged?.()
    } catch (cause) {
      setSSHKeyError(cause instanceof Error ? cause.message : t('Failed to generate SSH key.'))
    } finally {
      setSSHKeyBusy(false)
    }
  }

  const handleCopyPublicKey = async () => {
    if (!generatedPublicKey) return
    try {
      await navigator.clipboard.writeText(generatedPublicKey)
      setCopiedPublicKey(true)
      window.setTimeout(() => setCopiedPublicKey(false), 2000)
    } catch {
      setSSHKeyError(t('Could not copy automatically. Select and copy the key text below.'))
    }
  }

  const selected = useMemo(
    () => resources.find(item => item.id === selectedId) || null,
    [resources, selectedId],
  )

  const selectedEvents = useMemo(() => {
    if (!selected) return []
    return auditEvents.filter(
      ev => ev.resource_id === selected.id || (ev.resource_name && ev.resource_name === selected.name),
    )
  }, [auditEvents, selected])

  const scopeLabel = (resource: ProjectResource) => {
    if (resource.scope === 'shared' || resource.scope === 'global') return t('All projects')
    return t('This project')
  }

  const modeLabel = (mode: ResourceAccessMode) => {
    if (mode === 'auto') return t('Always available')
    if (mode === 'pull') return t('When requested')
    return t('Approval required')
  }

  const dotStatus = (resource: ProjectResource) => {
    if (resource.grant_status === 'revoked') return 'exception' as const
    if (resource.risk_level === 'high' && !resource.authorized) return 'warning' as const
    if (resource.authorized) return 'healthy' as const
    return 'neutral' as const
  }

  const handleMode = async (id: string, mode: ResourceAccessMode) => {
    setError('')
    try {
      await onModeChange(id, mode)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('Could not save access mode.'))
    }
  }

  const handleGrant = async (id: string) => {
    if (!onGrant) return
    setError('')
    try {
      await onGrant(id, 'project')
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('Could not approve access.'))
    }
  }

  const handleRevoke = async (id: string) => {
    if (!onRevoke) return
    setError('')
    try {
      await onRevoke(id)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('Could not revoke access.'))
    }
  }

  return (
    <section aria-labelledby="project-resources-heading" className="space-y-6 border-t border-border/40 pt-6">
      <div className="flex items-center justify-between gap-3">
        <h2 id="project-resources-heading" className="text-sm font-semibold text-foreground">
          {t('Access & materials')}
        </h2>
        <button
          type="button"
          className="action-secondary inline-flex min-h-11 items-center gap-1.5 px-3 text-xs font-medium"
          onClick={() => setAddOpen(true)}
          data-testid="resource-add-button"
        >
          <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          <span>{t('Add')}</span>
        </button>
      </div>

      {(error || loadError) && (
        <p role="alert" className="text-sm text-destructive">
          {error || loadError}
        </p>
      )}

      {loaded && resources.length === 0 && !error && !loadError && (
        <p className="text-sm text-muted-foreground">{t('No resources are connected to this project.')}</p>
      )}

      <div className="space-y-6">
        {GROUPS.map(group => {
          const items = resources.filter(item => item.category === group.category)
          if (items.length === 0) return null
          return (
            <div key={group.category} className="space-y-1">
              <h3 className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
                {t(group.labelKey)}
              </h3>
              <div className="divide-y divide-border/40">
                {items.map(resource => {
                  const metaParts = [scopeLabel(resource), modeLabel(resource.access_mode)]
                  if (resource.grant_status === 'revoked') {
                    metaParts.push(t('Revoked'))
                  } else if (resource.risk_level === 'high') {
                    metaParts.push(t('Broad access'))
                  } else if (resource.legacy_compatibility) {
                    metaParts.push(t('Legacy access'))
                  }
                  return (
                    <div
                      key={resource.id}
                      className="flex flex-col gap-2 py-3 sm:flex-row sm:items-center sm:justify-between"
                    >
                      <button
                        type="button"
                        onClick={() => setSelectedId(resource.id)}
                        className="group flex min-h-11 min-w-0 flex-1 items-center gap-3 rounded-lg text-left transition-colors hover:bg-muted/30 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                        data-testid={`resource-row-${resource.id}`}
                      >
                        <StatusDot status={dotStatus(resource)} />
                        <div className="min-w-0 flex-1">
                          <p className="truncate text-sm font-medium text-foreground">{resource.name}</p>
                          <p className="truncate text-xs text-muted-foreground">
                            {metaParts.join(' · ')}
                          </p>
                        </div>
                        <ChevronRight
                          className="h-4 w-4 shrink-0 text-muted-foreground/50 transition-colors group-hover:text-foreground"
                          aria-hidden="true"
                        />
                      </button>

                      <label className="flex min-h-11 shrink-0 items-center gap-2 text-xs text-muted-foreground">
                        <span className="sr-only">
                          {t('Access mode for')} {resource.name}
                        </span>
                        <select
                          aria-label={`${t('Access mode for')} ${resource.name}`}
                          className="field-control min-h-11 w-full sm:w-auto"
                          value={resource.access_mode}
                          disabled={busy}
                          onChange={event => handleMode(resource.id, event.target.value as ResourceAccessMode)}
                        >
                          <option value="auto">{t('Always available')}</option>
                          <option value="pull">{t('When requested')}</option>
                          <option value="approval">{t('Approval required')}</option>
                        </select>
                      </label>
                    </div>
                  )
                })}
              </div>
            </div>
          )
        })}
      </div>

      {promptInventory && (
        <p className="hidden text-xs text-muted-foreground tabular-nums sm:block" data-testid="prompt-footprint-summary">
          {t('Prompt footprint')}: {t('Always available')} {formatBytes(promptInventory.total_auto_bytes)} ·{' '}
          {t('When requested')} {formatBytes(promptInventory.total_pull_bytes)}
        </p>
      )}

      <SlideDrawer
        isOpen={selected !== null}
        onClose={() => setSelectedId(null)}
        title={selected?.name || ''}
        description={
          selected
            ? `${t(selected.category === 'secret' ? 'Keys' : selected.category === 'tool' ? 'Tools' : 'Guides & files')} · ${scopeLabel(selected)}`
            : undefined
        }
        size="md"
      >
        {selected && (
          <div className="space-y-6">
            <div className="space-y-2 border-b border-border/40 pb-4">
              {selected.summary && (
                <p className="text-sm text-foreground/90">{selected.summary}</p>
              )}
              <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
                <span>
                  {t('Scope')}: {scopeLabel(selected)}
                </span>
                <span>
                  {t('Status')}:{' '}
                  {selected.grant_status === 'revoked'
                    ? t('Revoked')
                    : selected.authorized
                      ? t('Available')
                      : t('Approval required')}
                </span>
                {selected.risk_level === 'high' && (
                  <span className="text-amber-600 dark:text-amber-400">{t('Broad access')}</span>
                )}
                {selected.size_bytes ? (
                  <span className="tabular-nums">{formatBytes(selected.size_bytes)}</span>
                ) : null}
              </div>
              {selected.category === 'secret' && (
                <p className="text-xs text-muted-foreground">
                  {t('Secret values are never shown in prompts, chat, logs, or this drawer.')}
                </p>
              )}
            </div>

            <div className="space-y-3 border-b border-border/40 pb-5">
              <h3 className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
                {t('Permissions')}
              </h3>
              <label className="block space-y-1.5 text-sm">
                <span className="text-xs text-muted-foreground">{t('Access mode')}</span>
                <select
                  aria-label={`${t('Drawer access mode for')} ${selected.name}`}
                  className="field-control min-h-11 w-full"
                  value={selected.access_mode}
                  disabled={busy}
                  onChange={event => handleMode(selected.id, event.target.value as ResourceAccessMode)}
                >
                  <option value="auto">{t('Always available')}</option>
                  <option value="pull">{t('When requested')}</option>
                  <option value="approval">{t('Approval required')}</option>
                </select>
              </label>

              <div className="flex flex-wrap gap-2 pt-1">
                {onGrant && (
                  <button
                    type="button"
                    className="action-secondary min-h-11 px-3.5 text-xs font-medium"
                    disabled={busy}
                    onClick={() => handleGrant(selected.id)}
                    data-testid="resource-grant-button"
                  >
                    {t('Approve access')}
                  </button>
                )}
                {onRevoke && (
                  <button
                    type="button"
                    className="action-secondary min-h-11 px-3.5 text-xs font-medium text-destructive"
                    disabled={busy}
                    onClick={() => handleRevoke(selected.id)}
                    data-testid="resource-revoke-button"
                  >
                    {t('Revoke access')}
                  </button>
                )}
              </div>
            </div>

            <div className="space-y-2">
              <h3 className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
                {t('Audit history')}
              </h3>
              {selectedEvents.length === 0 ? (
                <p className="text-xs text-muted-foreground">{t('No recent activity recorded.')}</p>
              ) : (
                <div className="divide-y divide-border/40">
                  {selectedEvents.slice(0, 12).map(ev => (
                    <div key={ev.event_id} className="flex items-center justify-between gap-3 py-2.5 text-xs">
                      <div className="min-w-0">
                        <p className="truncate font-medium text-foreground">
                          {ev.operation} · {ev.decision}
                        </p>
                        {ev.reason_code && (
                          <p className="truncate text-muted-foreground">{ev.reason_code}</p>
                        )}
                      </div>
                      <span className="shrink-0 text-muted-foreground tabular-nums">
                        {formatAuditTime(ev.requested_at)}
                      </span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        )}
      </SlideDrawer>

      <SlideDrawer
        isOpen={addOpen}
        onClose={() => setAddOpen(false)}
        title={t('Add access or material')}
        description={t('New resources default to safe on-demand or approval-gated access.')}
        size="sm"
        data-testid="resource-add-drawer"
      >
        <div className="space-y-5">
          <div className="space-y-1.5">
            <span className="text-xs text-muted-foreground">{t('Category')}</span>
            <select
              aria-label={t('Category')}
              data-testid="resource-add-category"
              className="field-control min-h-11 w-full"
              value={addKind}
              onChange={event => setAddKind(event.target.value as ProjectResource['category'])}
            >
              <option value="secret">{t('Keys')}</option>
              <option value="tool">{t('Tools')}</option>
              <option value="context">{t('Guides & files')}</option>
            </select>
          </div>

          <p className="text-xs leading-relaxed text-muted-foreground">
            {addKind === 'secret' &&
              t('Add project credentials in the Environment section above or store them centrally in Cuan. They are isolated from new task snapshots until approved.')}
            {addKind === 'tool' &&
              t('Connect external services in Settings > Integrations. New tools appear here automatically without restarting active sessions.')}
            {addKind === 'context' &&
              t('Manage Brand & Technical preferences in Settings > Taste, or edit Project instructions above. Set items to When requested to keep prompts light.')}
          </p>

          {resources.filter(item => item.category === addKind).length > 0 && (
            <div className="space-y-1 border-t border-border/40 pt-4">
              <h3 className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
                {t(addKind === 'secret' ? 'Keys' : addKind === 'tool' ? 'Tools' : 'Guides & files')}
              </h3>
              <div className="divide-y divide-border/40">
                {resources
                  .filter(item => item.category === addKind)
                  .map(item => (
                    <div key={item.id} className="space-y-1.5 py-3">
                      <div className="min-w-0">
                        <p className="truncate text-sm font-medium text-foreground">{item.name}</p>
                        <p className="truncate text-xs text-muted-foreground">{scopeLabel(item)}</p>
                      </div>
                      <select
                        aria-label={`${t('Access mode for')} ${item.name}`}
                        data-testid={`resource-add-mode-${item.id}`}
                        className="field-control min-h-10 w-full text-xs"
                        value={item.access_mode}
                        disabled={busy}
                        onChange={event => handleMode(item.id, event.target.value as ResourceAccessMode)}
                      >
                        <option value="auto">{t('Always available')}</option>
                        <option value="pull">{t('When requested')}</option>
                        <option value="approval">{t('Approval required')}</option>
                      </select>
                    </div>
                  ))}
              </div>
            </div>
          )}

          <div className="space-y-4 border-t border-border/40 pt-4">
            {addKind === 'secret' && projectId && (
              <div className="space-y-3 rounded-xl border border-border/40 bg-muted/20 p-3.5" data-testid="ssh-key-generator">
                <div className="space-y-0.5">
                  <div className="flex items-center gap-1.5 text-sm font-medium text-foreground">
                    <KeyRound className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
                    <span>{t('Generate SSH key')}</span>
                  </div>
                  <p className="text-xs leading-relaxed text-muted-foreground">
                    {t('Private key stays encrypted inside Cuan. Copy only the public key to your VPS panel.')}
                  </p>
                </div>
                <div className="grid gap-2 sm:grid-cols-[1fr_auto]">
                  <input
                    type="text"
                    aria-label={t('SSH key name')}
                    data-testid="ssh-key-name-input"
                    value={sshKeyName}
                    onChange={event => setSSHKeyName(event.target.value.toUpperCase())}
                    placeholder="VPS_PRIMARY_SSH_KEY"
                    className="field-control min-h-10 font-mono text-xs"
                    disabled={sshKeyBusy}
                  />
                  <select
                    aria-label={t('SSH key scope')}
                    data-testid="ssh-key-scope-select"
                    value={sshKeyScope}
                    onChange={event => setSSHKeyScope(event.target.value as 'shared' | 'project')}
                    className="field-control min-h-10 text-xs"
                    disabled={sshKeyBusy}
                  >
                    <option value="shared">{t('All projects')}</option>
                    <option value="project">{t('This project')}</option>
                  </select>
                </div>
                <button
                  type="button"
                  onClick={() => void handleGenerateSSHKey()}
                  disabled={sshKeyBusy || busy}
                  data-testid="ssh-key-generate-button"
                  className="action-primary inline-flex min-h-10 w-full items-center justify-center gap-1.5 text-sm"
                >
                  <KeyRound className="h-4 w-4" aria-hidden="true" />
                  <span>{t(sshKeyBusy ? 'Generating…' : 'Generate SSH key')}</span>
                </button>
                {sshKeyError && <p role="alert" className="text-xs text-destructive">{sshKeyError}</p>}
                {generatedPublicKey && (
                  <div className="space-y-2 border-t border-border/40 pt-3" data-testid="ssh-key-public-output">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-medium text-foreground">{t('Public key')}</span>
                      <button
                        type="button"
                        onClick={() => void handleCopyPublicKey()}
                        className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground hover:text-foreground cursor-pointer"
                        data-testid="ssh-key-copy-button"
                      >
                        {copiedPublicKey ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                        <span>{t(copiedPublicKey ? 'Copied' : 'Copy')}</span>
                      </button>
                    </div>
                    <textarea
                      readOnly
                      rows={3}
                      value={generatedPublicKey}
                      className="field-control w-full resize-none font-mono text-[11px] leading-relaxed"
                      aria-label={t('Generated SSH public key')}
                    />
                  </div>
                )}
              </div>
            )}
            {addKind === 'secret' && (
              <Link to={`${settingsHref}#project-settings-environment`} onClick={() => setAddOpen(false)} className="action-secondary inline-flex min-h-11 w-full items-center justify-center px-3.5 text-sm" data-testid="resource-add-secret-link">
                {t('Open project environment')}
              </Link>
            )}
            {addKind === 'tool' && (
              <Link to="/settings/integrations" onClick={() => setAddOpen(false)} className="action-secondary inline-flex min-h-11 w-full items-center justify-center px-3.5 text-sm" data-testid="resource-add-tool-link">
                {t('Open integrations')}
              </Link>
            )}
            {addKind === 'context' && (
              <Link to={`${settingsHref}#project-instructions`} onClick={() => setAddOpen(false)} className="action-secondary inline-flex min-h-11 w-full items-center justify-center px-3.5 text-sm" data-testid="resource-add-context-link">
                {t('Edit project instructions')}
              </Link>
            )}
          </div>

          {promptInventory && (
            <p className="border-t border-border/40 pt-3 text-xs text-muted-foreground tabular-nums" data-testid="drawer-prompt-footprint">
              {t('Prompt footprint')}: {t('Always available')} {formatBytes(promptInventory.total_auto_bytes)} ·{' '}
              {t('When requested')} {formatBytes(promptInventory.total_pull_bytes)}
            </p>
          )}
        </div>
      </SlideDrawer>
    </section>
  )
}
