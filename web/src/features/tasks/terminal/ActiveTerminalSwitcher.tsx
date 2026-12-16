import { useEffect, useRef, useState } from 'react'
import { Check, ChevronDown } from 'lucide-react'
import type { ActiveTerminalSession } from '../../../api/tasks'
import { StatusDot } from '../../../components/ui/StatusDot'
import { cn } from '../../../lib/utils'

/** Strips the internal "Terminal · " prefix so switcher labels stay concise. */
export function formatTerminalDisplayTitle(title?: string, fallbackTaskId?: string): string {
  const raw = (title || '').trim()
  if (!raw) return fallbackTaskId || 'Terminal'
  const stripped = raw.replace(/^Terminal\s*(?:·|:|-)\s*/i, '').trim()
  return stripped || raw
}

/** Builds a quiet single-line secondary label without repeating the primary title. */
export function formatTerminalSecondaryMeta(
  session: ActiveTerminalSession,
  displayTitle: string,
  t: (key: string) => string,
  options?: { roomName?: string },
): string {
  const titleKey = displayTitle.trim().toLowerCase()
  const roomName = (options?.roomName ?? '').trim()
  const projectName = (session.project_name || '').trim()
  const parts: string[] = []
  if (roomName && roomName.toLowerCase() !== titleKey) {
    parts.push(roomName)
  }
  if (
    projectName &&
    projectName.toLowerCase() !== titleKey &&
    projectName.toLowerCase() !== roomName.toLowerCase()
  ) {
    parts.push(projectName)
  }
  if (parts.length === 0 && session.is_dedicated) {
    parts.push(t('Project terminal'))
  }
  // The serving brain's harness and model disambiguate same-project
  // terminals in the switcher (e.g. two "cuan" terminals on different
  // brains). Appended after room/project context so truncation drops the
  // least identifying detail first.
  const brainParts = [
    (session.harness || '').trim(),
    (session.model_label || session.model_id || '').trim(),
  ]
  for (const part of brainParts) {
    if (part && !parts.some((existing) => existing.toLowerCase() === part.toLowerCase())) {
      parts.push(part)
    }
  }
  return parts.join(' · ')
}

export function ActiveTerminalSwitcher({
  currentTaskId,
  currentTitle,
  currentTitleRaw,
  sessions,
  onSelectSession,
  onRefreshSessions,
  t,
  titleDataWorkAttr = false,
}: {
  currentTaskId: string
  currentTitle: string
  currentTitleRaw?: string
  sessions: ActiveTerminalSession[]
  onSelectSession: (session: ActiveTerminalSession) => void
  onRefreshSessions?: () => void
  t: (key: string) => string
  titleDataWorkAttr?: boolean
}) {
  const [open, setOpen] = useState(false)
  const containerRef = useRef<HTMLDivElement>(null)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const menuRef = useRef<HTMLDivElement>(null)

  const hasOtherActiveTerminals = sessions.some((s) => s.task_id !== currentTaskId)

  useEffect(() => {
    setOpen(false)
  }, [currentTaskId])

  useEffect(() => {
    if (!open) return
    const handlePointerDown = (event: PointerEvent) => {
      if (!containerRef.current?.contains(event.target as Node)) {
        setOpen(false)
      }
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        setOpen(false)
        triggerRef.current?.focus()
      }
    }
    document.addEventListener('pointerdown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [open])

  if (!hasOtherActiveTerminals && !open) {
    return (
      <h2
        {...(titleDataWorkAttr ? { 'data-work-title': '' } : {})}
        className="truncate text-xs sm:text-sm font-semibold text-foreground min-w-0 tracking-tight"
        title={currentTitleRaw || currentTitle}
      >
        {currentTitle}
      </h2>
    )
  }

  return (
    <div ref={containerRef} className="min-w-0 max-w-full sm:relative">
      <button
        ref={triggerRef}
        type="button"
        onClick={() => {
          setOpen((prev) => {
            const next = !prev
            if (next) onRefreshSessions?.()
            return next
          })
        }}
        aria-expanded={open}
        aria-haspopup="menu"
        aria-label={t('Switch active terminal')}
        title={t('Switch active terminal')}
        data-terminal-switcher-trigger
        className={cn(
          'group inline-flex min-w-0 max-w-full items-center gap-1 rounded-lg px-1.5 py-1 text-left transition-colors cursor-pointer',
          'hover:bg-muted/60 active:bg-muted/80 focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring',
          open && 'bg-muted/70',
        )}
      >
        <h2
          {...(titleDataWorkAttr ? { 'data-work-title': '' } : {})}
          className="truncate text-xs sm:text-sm font-semibold text-foreground min-w-0 tracking-tight"
          title={currentTitleRaw || currentTitle}
        >
          {currentTitle}
        </h2>
        <ChevronDown
          className={cn(
            'h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-150 group-hover:text-foreground',
            open && 'rotate-180 text-foreground',
          )}
          aria-hidden="true"
        />
      </button>

      {open && (
        <div
          ref={menuRef}
          role="menu"
          aria-label={t('Active terminals')}
          data-terminal-switcher-menu
          onKeyDown={(event) => {
            if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
            const items = Array.from(
              menuRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]') || [],
            )
            if (!items.length) return
            event.preventDefault()
            const currentIndex = items.indexOf(document.activeElement as HTMLButtonElement)
            const delta = event.key === 'ArrowDown' ? 1 : -1
            const nextIndex =
              currentIndex === -1
                ? 0
                : (currentIndex + delta + items.length) % items.length
            items[nextIndex]?.focus()
          }}
          className="absolute left-2 right-2 top-[calc(100%+4px)] z-50 max-h-[min(360px,calc(100dvh-72px))] overflow-y-auto rounded-xl border border-border/80 bg-popover p-1.5 text-popover-foreground shadow-xl backdrop-blur-md sm:left-0 sm:right-auto sm:top-[calc(100%+6px)] sm:w-80"
        >
          <div className="px-2.5 py-1 text-[11px] font-medium text-muted-foreground">
            {t('Active terminals')}
          </div>
          {sessions.map((session) => {
            const isCurrent = session.task_id === currentTaskId
            const itemTitle = formatTerminalDisplayTitle(session.title, session.task_id)
            const secondaryMeta = formatTerminalSecondaryMeta(session, itemTitle, t)
            return (
              <button
                key={session.task_id}
                type="button"
                role="menuitemradio"
                aria-checked={isCurrent}
                data-terminal-switcher-item={session.task_id}
                onClick={() => {
                  setOpen(false)
                  onSelectSession(session)
                }}
                className={cn(
                  'flex min-h-11 w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors cursor-pointer focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring',
                  isCurrent
                    ? 'bg-accent/70 text-foreground'
                    : 'text-foreground/90 hover:bg-accent/50 focus-visible:bg-accent/50',
                )}
              >
                <StatusDot
                  status={session.is_dedicated ? 'healthy' : 'working'}
                  size="sm"
                  aria-hidden="true"
                />
                <div className="min-w-0 flex-1">
                  <div
                    className={cn(
                      'truncate text-xs sm:text-sm leading-snug',
                      isCurrent ? 'font-semibold' : 'font-medium',
                    )}
                  >
                    {itemTitle}
                  </div>
                  {secondaryMeta && (
                    <div className="truncate text-[11px] text-muted-foreground leading-tight mt-0.5">
                      {secondaryMeta}
                    </div>
                  )}
                </div>
                {isCurrent && (
                  <Check className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
                )}
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}
