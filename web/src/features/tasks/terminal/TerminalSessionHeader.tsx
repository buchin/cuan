import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Bot, Brain, Check, GitBranch, Info, Pin, PinOff, RefreshCw, Square } from 'lucide-react'
import type { ProviderAccount } from '../../../api/accounts'
import type { ActiveTerminalSession } from '../../../api/tasks'
import { cn } from '../../../lib/utils'
import { ActiveTerminalSwitcher, formatTerminalDisplayTitle } from './ActiveTerminalSwitcher'
import type { ActiveBrainInfo } from './terminal-session-helpers'

/** Remaining quota percent for sorting, or -1 when unknown (never treated as 0). */
function brainQuotaValue(account: ProviderAccount): number {
  const value = account.quota_remaining_percent
  if (typeof value !== 'number' || !Number.isFinite(value)) return -1
  return Math.min(100, Math.max(0, value))
}

function isSubscriptionQuotaAccount(account: ProviderAccount): boolean {
  if (
    account.id.startsWith('byok_') ||
    account.auth_mode === 'api_key' ||
    account.auth_type === 'byok'
  ) {
    return false
  }
  const provider = account.provider.toLowerCase().trim()
  if (provider === 'codex') {
    return account.auth_mode === 'subscription' || account.auth_type === 'subscription'
  }
  return provider === 'commandcode' || provider === 'agy' || provider === 'antigravity' || provider === 'google'
}

function hasUsableQuota(quota: number): boolean {
  return quota >= 0 && Math.round(quota) > 0
}

function isExhaustedQuota(quota: number): boolean {
  return quota >= 0 && Math.round(quota) === 0
}

/**
 * Orders brain candidates by remaining subscription quota, largest first —
 * the same binding-window metric backend auto-selection deprioritizes by.
 * Exhausted (0%) brains are excluded as handoff targets unless they are the
 * currently active brain (so the user sees why to switch away).
 * API-key / unknown quota sorts below known-positive values (>= 1%) and
 * above an active exhausted (0%) brain; ties keep API-key brains ahead of
 * unreadable subscriptions, then server order.
 */
function sortBrainsByQuota(
  accounts: ProviderAccount[] | undefined,
  activeAccountId?: string,
): ProviderAccount[] {
  const candidates = (accounts ?? []).filter((a) => {
    if (a.state !== 'verified') return false
    const isActive = Boolean(activeAccountId && a.id === activeAccountId)
    return isActive || !isExhaustedQuota(brainQuotaValue(a))
  })
  return candidates.sort((x, y) => {
    const qx = brainQuotaValue(x)
    const qy = brainQuotaValue(y)
    const ux = hasUsableQuota(qx)
    const uy = hasUsableQuota(qy)
    if (ux && uy) return qy - qx
    if (ux) return -1
    if (uy) return 1
    const ex = isExhaustedQuota(qx)
    const ey = isExhaustedQuota(qy)
    if (!ex && ey) return -1
    if (!ey && ex) return 1
    if (ex && ey) return qy - qx
    const subX = isSubscriptionQuotaAccount(x)
    const subY = isSubscriptionQuotaAccount(y)
    if (!subX && subY) return -1
    if (subX && !subY) return 1
    return 0
  })
}

export interface TerminalSessionHeaderProps {
  taskId: string
  title?: string
  branchName?: string
  assistantName?: string
  activeBrain?: ActiveBrainInfo | null
  isDedicatedTerminal?: boolean
  isStoppedOrCancelled?: boolean
  active?: boolean
  activeTerminals: ActiveTerminalSession[]
  onSelectTerminal: (session: ActiveTerminalSession) => void
  onRefreshTerminals: () => void
  leading?: ReactNode
  trailing?: ReactNode
  statusDot?: ReactNode
  statusBadge: ReactNode
  pinTerminal?: boolean
  onTogglePin?: () => void
  canRotateBrain?: boolean
  rotatingBrain?: boolean
  busy?: boolean
  onRotateBrain?: () => void
  brainAccounts?: ProviderAccount[]
  brainLoading?: boolean
  onLoadBrains?: () => void
  onSelectBrain?: (accountId: string) => void
  onStopSession?: () => void
  onOpenDetail?: () => void
  controlsRef: (el: HTMLDivElement | null) => void
  titleDataWorkAttr?: boolean
  t: (key: string) => string
  language: string
}

/**
 * Single source of truth for the compact terminal session header shared by
 * Project/Task terminal routes and Inbox terminal panels.
 */
export function TerminalSessionHeader({
  taskId,
  title,
  branchName,
  assistantName,
  activeBrain,
  isDedicatedTerminal = false,
  isStoppedOrCancelled = false,
  active = false,
  activeTerminals,
  onSelectTerminal,
  onRefreshTerminals,
  leading,
  trailing,
  statusDot,
  statusBadge,
  pinTerminal,
  onTogglePin,
  canRotateBrain = false,
  rotatingBrain = false,
  busy = false,
  onRotateBrain,
  brainAccounts,
  brainLoading = false,
  onLoadBrains,
  onSelectBrain,
  onStopSession,
  onOpenDetail,
  controlsRef,
  titleDataWorkAttr = false,
  t,
  language,
}: TerminalSessionHeaderProps) {
  const [brainOpen, setBrainOpen] = useState(false)
  const brainContainerRef = useRef<HTMLDivElement>(null)
  const brainTriggerRef = useRef<HTMLButtonElement>(null)
  const sortedBrains = useMemo(
    () => sortBrainsByQuota(brainAccounts, activeBrain?.account_id),
    [brainAccounts, activeBrain?.account_id],
  )

  useEffect(() => {
    setBrainOpen(false)
  }, [taskId])

  useEffect(() => {
    if (!brainOpen) return
    const handlePointerDown = (event: PointerEvent) => {
      if (!brainContainerRef.current?.contains(event.target as Node)) {
        setBrainOpen(false)
      }
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        setBrainOpen(false)
        brainTriggerRef.current?.focus()
      }
    }
    document.addEventListener('pointerdown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [brainOpen])

  return (
    <header className="dark relative flex h-10 shrink-0 items-center justify-between border-b border-[#303136] bg-[#17181c] px-2 sm:px-3 gap-1 text-[#e8e8ea] select-none">
      {/* Navigation & Task Title */}
      <div className="flex min-w-0 flex-1 items-center gap-0.5 sm:gap-1">
        {leading}
        <div className="flex min-w-0 flex-1 items-center gap-1.5">
          {statusDot && <span className="shrink-0 inline-flex items-center pl-0.5">{statusDot}</span>}
          <ActiveTerminalSwitcher
            currentTaskId={taskId}
            currentTitle={formatTerminalDisplayTitle(title, taskId)}
            currentTitleRaw={title}
            sessions={activeTerminals}
            onSelectSession={onSelectTerminal}
            onRefreshSessions={onRefreshTerminals}
            titleDataWorkAttr={titleDataWorkAttr}
            t={t}
          />
          {branchName && (
            <span className="hidden xs:inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-mono bg-muted/80 text-muted-foreground shrink-0 max-w-[120px] truncate border border-border/40">
              <GitBranch className="h-2.5 w-2.5 shrink-0" />
              <span className="truncate">{branchName}</span>
            </span>
          )}
          {assistantName && (
            <span
              className="hidden xs:inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-medium bg-primary/10 text-primary shrink-0 border border-primary/20 max-w-[110px] truncate"
              title={`Agent: ${assistantName}`}
            >
              <Bot className="h-2.5 w-2.5 shrink-0" />
              <span className="truncate">{assistantName}</span>
            </span>
          )}
          {isDedicatedTerminal &&
            !isStoppedOrCancelled &&
            activeBrain &&
            (activeBrain.account_label || activeBrain.model_id) && (
              <span
                className="hidden sm:inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-medium bg-muted/80 text-muted-foreground shrink-0 max-w-[160px] truncate border border-border/40"
                title={[activeBrain.account_label, activeBrain.model_id]
                  .filter(Boolean)
                  .join(' · ')}
              >
                <span className="truncate">
                  {activeBrain.account_label || activeBrain.model_id}
                </span>
              </span>
            )}
        </div>
      </div>

      {/* Action and status controls: clean single row, mobile-safe (< 360px) */}
      <div className="flex shrink-0 items-center gap-0.5">
        {statusBadge}
        {onTogglePin && (
          <button
            type="button"
            className={cn(
              'icon-action h-8 w-8 rounded-md shrink-0 transition-colors hidden sm:inline-flex',
              pinTerminal
                ? 'text-emerald-500 dark:text-emerald-400 bg-emerald-500/10 hover:bg-emerald-500/20'
                : 'text-muted-foreground hover:text-foreground hover:bg-muted/40',
            )}
            aria-label={pinTerminal ? t('Terminal pinned (Active)') : t('Pin terminal')}
            title={
              pinTerminal
                ? t('Terminal pinned: do not auto-close when completed')
                : t('Pin terminal: keep open when completed')
            }
            onClick={onTogglePin}
          >
            {pinTerminal ? (
              <Pin className="h-4 w-4 fill-emerald-500/20 dark:fill-emerald-400/20" />
            ) : (
              <PinOff className="h-4 w-4" />
            )}
          </button>
        )}
        {canRotateBrain && onSelectBrain && (
          <div ref={brainContainerRef} className="relative shrink-0">
            <button
              ref={brainTriggerRef}
              type="button"
              data-brain-menu-trigger
              aria-haspopup="menu"
              aria-expanded={brainOpen}
              aria-label={language === 'id' ? 'Brain & kuota' : 'Brain & quota'}
              title={
                language === 'id'
                  ? 'Brain & kuota — ganti brain (handoff sesi)'
                  : 'Brain & quota — switch brain (session handoff)'
              }
              className={cn(
                'icon-action h-8 w-8 rounded-md shrink-0 transition-colors',
                brainOpen
                  ? 'bg-accent/70 text-foreground'
                  : 'text-muted-foreground hover:text-foreground hover:bg-muted/40',
              )}
              disabled={rotatingBrain || busy}
              onClick={() => {
                setBrainOpen((prev) => {
                  const next = !prev
                  if (next) onLoadBrains?.()
                  return next
                })
              }}
            >
              <Brain className={cn('h-4 w-4', rotatingBrain && 'animate-pulse')} />
            </button>
            {brainOpen && (
              <div
                data-brain-menu
                role="menu"
                aria-label={language === 'id' ? 'Pilih brain' : 'Choose brain'}
                className="absolute right-0 top-[calc(100%+4px)] z-50 w-72 max-w-[86vw] rounded-xl border border-border/80 bg-popover p-1.5 text-popover-foreground shadow-xl backdrop-blur-md"
              >
                <div className="px-2.5 py-1 text-[11px] font-medium text-muted-foreground">
                  Brain
                </div>
                {brainLoading && sortedBrains.length === 0 ? (
                  <p className="px-2.5 py-2 text-xs text-muted-foreground">
                    {language === 'id' ? 'Memuat brain…' : 'Loading brains…'}
                  </p>
                ) : sortedBrains.length === 0 ? (
                  <p className="px-2.5 py-2 text-xs text-muted-foreground">
                    {language === 'id' ? 'Belum ada brain terverifikasi.' : 'No verified brain yet.'}
                  </p>
                ) : (
                  sortedBrains.map((account) => {
                    const isActive = Boolean(activeBrain?.account_id && account.id === activeBrain.account_id)
                    const quota = brainQuotaValue(account)
                    return (
                      <button
                        key={account.id}
                        type="button"
                        role="menuitemradio"
                        aria-checked={isActive}
                        aria-current={isActive ? 'true' : undefined}
                        data-brain-item={account.id}
                        disabled={rotatingBrain || busy}
                        className={cn(
                          'flex min-h-11 w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors cursor-pointer disabled:opacity-50 focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring',
                          isActive ? 'bg-accent/70 text-foreground' : 'text-foreground/90 hover:bg-accent/50 focus-visible:bg-accent/50',
                        )}
                        onClick={() => {
                          setBrainOpen(false)
                          if (!isActive) onSelectBrain(account.id)
                        }}
                      >
                        <span className="min-w-0 flex-1">
                          <span className={cn('block truncate text-xs sm:text-sm leading-snug', isActive ? 'font-semibold' : 'font-medium')}>
                            {account.label || account.email || account.id}
                          </span>
                          <span className="block truncate text-[11px] text-muted-foreground leading-tight mt-0.5">
                            {account.provider}
                            {account.model_id ? ` · ${account.model_id}` : ' · auto'}
                          </span>
                        </span>
                        {isActive && <Check className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />}
                        <span
                          className={cn(
                            'shrink-0 text-[11px] tabular-nums',
                            quota >= 0 && quota < 10
                              ? 'text-amber-600 dark:text-amber-400 font-medium'
                              : 'text-muted-foreground',
                          )}
                        >
                          {quota >= 0
                            ? `${Math.round(quota)}%`
                            : !isSubscriptionQuotaAccount(account)
                              ? 'API key'
                              : language === 'id'
                                ? 'tidak terbaca'
                                : 'unknown'}
                        </span>
                      </button>
                    )
                  })
                )}
                {onRotateBrain && (
                  <div className="mt-1 border-t border-border/60 pt-1">
                    <button
                      type="button"
                      disabled={rotatingBrain || busy}
                      className="flex min-h-11 w-full items-center gap-2 rounded-lg px-2.5 text-left text-xs text-muted-foreground hover:bg-accent/50 hover:text-foreground transition-colors cursor-pointer disabled:opacity-50"
                      onClick={() => {
                        setBrainOpen(false)
                        onRotateBrain()
                      }}
                    >
                      <RefreshCw className={cn('h-3.5 w-3.5 shrink-0', rotatingBrain && 'animate-spin')} />
                      <span>{language === 'id' ? 'Ganti ke brain sehat berikutnya' : 'Switch to the next healthy brain'}</span>
                    </button>
                    <p className="px-2.5 pb-1 pt-0.5 text-[11px] leading-snug text-muted-foreground">
                      {active
                        ? language === 'id'
                          ? 'Lanjut di folder & branch yang sama.'
                          : 'Continues in the same folder & branch.'
                        : language === 'id'
                          ? 'Mulai sesi baru dengan ringkasan terakhir.'
                          : 'Starts a new session with the last summary.'}
                    </p>
                  </div>
                )}
              </div>
            )}
          </div>
        )}
        {active && onStopSession && (
          <button
            type="button"
            className="icon-action h-8 w-8 rounded-md shrink-0 text-muted-foreground hover:text-foreground hover:bg-muted/40 transition-colors"
            aria-label={t('Stop session')}
            title={t('Stop session')}
            onClick={onStopSession}
          >
            <Square className="h-4 w-4" />
          </button>
        )}
        {onOpenDetail && (
          <button
            type="button"
            className="icon-action h-8 w-8 rounded-md shrink-0 text-muted-foreground hover:text-foreground hover:bg-muted/40 hidden sm:inline-flex"
            aria-label="Detail"
            title={t('Detail')}
            onClick={onOpenDetail}
          >
            <Info className="h-4 w-4" />
          </button>
        )}
        <div
          ref={controlsRef}
          data-work-terminal-controls
          className="flex shrink-0 items-center gap-0.5"
        />
        {trailing}
      </div>
    </header>
  )
}
