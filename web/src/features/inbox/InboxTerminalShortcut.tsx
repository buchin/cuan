import { useEffect, useMemo, useRef, useState } from 'react'
import { Check, Terminal } from 'lucide-react'
import type { ChatContact } from '../../api/chat'
import type { ActiveTerminalSession } from '../../api/tasks'
import { IconButton } from '../../components/ui/IconButton'
import { StatusDot } from '../../components/ui/StatusDot'
import {
  formatTerminalDisplayTitle,
  formatTerminalSecondaryMeta,
} from '../tasks/terminal/ActiveTerminalSwitcher'
import { cn } from '../../lib/utils'

function resolveSessionRoomName(
  session: ActiveTerminalSession,
  contactsByRoomId: Map<string, string>,
): string {
  const explicit = (session.room_name || '').trim()
  if (explicit) return explicit
  const roomId = (session.source_room_id || '').trim()
  if (!roomId) return ''
  return contactsByRoomId.get(roomId) || ''
}

export function formatActiveTerminalsMenuLabel(
  sessionCount: number,
  t: (key: string) => string,
): string {
  return sessionCount > 1
    ? `${t('Active terminals')} (${sessionCount})`
    : t('Active terminals')
}

export function InboxTerminalShortcut({
  sessions,
  contacts = [],
  activeWorkTaskId,
  onSelectSession,
  onRefreshSessions,
  t,
}: {
  sessions: ActiveTerminalSession[]
  contacts?: ChatContact[]
  activeWorkTaskId?: string
  onSelectSession: (session: ActiveTerminalSession) => void
  onRefreshSessions?: () => void
  t: (key: string) => string
}) {
  const [open, setOpen] = useState(false)
  const containerRef = useRef<HTMLDivElement>(null)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const menuRef = useRef<HTMLDivElement>(null)

  const contactsByRoomId = useMemo(() => {
    const map = new Map<string, string>()
    for (const contact of contacts) {
      const name = (contact.name || '').trim()
      if (!name) continue
      if (contact.conversation_id) map.set(contact.conversation_id, name)
      if (contact.id) map.set(contact.id, name)
    }
    return map
  }, [contacts])

  useEffect(() => {
    if (sessions.length <= 1) setOpen(false)
  }, [sessions.length])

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

  if (sessions.length === 0) return null

  const isSingle = sessions.length === 1
  const singleTitle = isSingle
    ? formatTerminalDisplayTitle(sessions[0].title, sessions[0].task_id)
    : ''
  const triggerLabel = isSingle
    ? `${t('Open active terminal')}: ${singleTitle}`
    : `${t('Active terminals')} (${sessions.length})`

  return (
    <div ref={containerRef} className="inline-flex items-center">
      <IconButton
        ref={triggerRef}
        type="button"
        data-testid="inbox-terminal-shortcut"
        data-inbox-terminal-trigger
        className="group"
        active={open || (isSingle && activeWorkTaskId === sessions[0].task_id)}
        label={triggerLabel}
        title={triggerLabel}
        aria-expanded={isSingle ? undefined : open}
        aria-haspopup={isSingle ? undefined : 'menu'}
        onClick={() => {
          if (isSingle) {
            setOpen(false)
            onSelectSession(sessions[0])
            return
          }
          setOpen((prev) => {
            const next = !prev
            if (next) onRefreshSessions?.()
            return next
          })
        }}
      >
        <span className="relative inline-flex items-center justify-center">
          <Terminal className="h-[18px] w-[18px]" aria-hidden="true" />
          {sessions.length > 1 && (
            <span
              data-inbox-terminal-count
              aria-hidden="true"
              className={`notification-count absolute -right-2 -top-1.5 inline-flex h-4 min-w-4 items-center justify-center rounded-full px-1 font-mono text-[10px] font-bold leading-none tabular-nums text-background transition-colors ${
                open || (isSingle && activeWorkTaskId === sessions[0].task_id)
                  ? 'bg-foreground'
                  : 'bg-muted-foreground group-hover:bg-foreground group-active:bg-foreground group-focus-visible:bg-foreground'
              }`}
            >
              {sessions.length > 99 ? '99+' : sessions.length}
            </span>
          )}
        </span>
      </IconButton>

      {open && sessions.length > 1 && (
        <div
          ref={menuRef}
          role="menu"
          aria-label={formatActiveTerminalsMenuLabel(sessions.length, t)}
          data-inbox-terminal-menu
          onKeyDown={(event) => {
            if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
            const items = Array.from(
              menuRef.current?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') || [],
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
          className="absolute right-3 top-[calc(100%-2px)] z-30 max-h-[min(360px,calc(100dvh-96px))] w-[min(312px,calc(100%-1.5rem))] overflow-y-auto rounded-xl border border-border/80 bg-popover p-1.5 text-popover-foreground shadow-xl backdrop-blur-md"
        >
          <div className="px-2.5 py-1 text-[11px] font-medium text-muted-foreground">
            {t('Active terminals')}
          </div>
          {sessions.map((session) => {
            const isCurrent = Boolean(activeWorkTaskId && session.task_id === activeWorkTaskId)
            const itemTitle = formatTerminalDisplayTitle(session.title, session.task_id)
            const roomName = resolveSessionRoomName(session, contactsByRoomId)
            const secondaryMeta = formatTerminalSecondaryMeta(session, itemTitle, t, { roomName })
            return (
              <button
                key={session.task_id}
                type="button"
                role="menuitem"
                data-inbox-terminal-item={session.task_id}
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
