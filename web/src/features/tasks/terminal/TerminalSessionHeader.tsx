import type { ReactNode } from 'react'
import { Bot, GitBranch, Info, Pin, PinOff, RefreshCw, Square, Terminal } from 'lucide-react'
import type { ActiveTerminalSession } from '../../../api/tasks'
import { cn } from '../../../lib/utils'
import { ActiveTerminalSwitcher, formatTerminalDisplayTitle } from './ActiveTerminalSwitcher'
import type { ActiveBrainInfo } from './terminal-session-helpers'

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
  statusBadge: ReactNode
  pinTerminal?: boolean
  onTogglePin?: () => void
  canRotateBrain?: boolean
  rotatingBrain?: boolean
  busy?: boolean
  onRotateBrain?: () => void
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
  statusBadge,
  pinTerminal,
  onTogglePin,
  canRotateBrain = false,
  rotatingBrain = false,
  busy = false,
  onRotateBrain,
  onStopSession,
  onOpenDetail,
  controlsRef,
  titleDataWorkAttr = false,
  t,
  language,
}: TerminalSessionHeaderProps) {
  return (
    <header className="relative flex h-10 shrink-0 items-center justify-between border-b bg-background px-2 sm:px-3 gap-1 select-none">
      {/* Navigation & Task Title */}
      <div className="flex min-w-0 flex-1 items-center gap-0.5 sm:gap-1">
        {leading}
        <div className="flex min-w-0 flex-1 items-center gap-1.5">
          <Terminal className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          <div className="flex items-center gap-1.5 min-w-0">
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
      </div>

      {/* Action and status controls: clean single row, mobile-safe (< 360px) */}
      <div className="flex shrink-0 items-center gap-1 sm:gap-1.5">
        {statusBadge}
        {onTogglePin && (
          <button
            type="button"
            className={cn(
              'icon-action shrink-0 transition-colors hidden sm:inline-flex',
              pinTerminal
                ? 'text-emerald-500 dark:text-emerald-400 bg-emerald-500/10 hover:bg-emerald-500/20'
                : 'text-muted-foreground hover:text-foreground',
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
        {canRotateBrain && onRotateBrain && (
          <button
            type="button"
            className="icon-action shrink-0 text-muted-foreground hover:text-foreground transition-colors"
            aria-label={language === 'id' ? 'Ganti brain' : 'Switch brain'}
            title={
              language === 'id'
                ? 'Ganti brain & mulai sesi baru'
                : 'Switch brain & start new session'
            }
            disabled={rotatingBrain || busy}
            onClick={onRotateBrain}
          >
            <RefreshCw className={cn('h-3.5 w-3.5', rotatingBrain && 'animate-spin')} />
          </button>
        )}
        {active && onStopSession && (
          <button
            type="button"
            className="icon-action shrink-0 text-muted-foreground hover:text-foreground transition-colors"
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
            className="icon-action shrink-0 text-muted-foreground hover:text-foreground hidden sm:inline-flex"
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
          className="flex shrink-0 items-center gap-1"
        />
        {trailing}
      </div>
    </header>
  )
}
