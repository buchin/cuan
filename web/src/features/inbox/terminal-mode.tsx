import { useLanguage } from '../../context/LanguageContext'
import { cn } from '../../lib/utils'

const STORAGE_KEY = 'cuan-terminal-rooms'

function readTerminalRooms(): string[] {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    const parsed = raw ? JSON.parse(raw) : []
    return Array.isArray(parsed) ? parsed.filter((id): id is string => typeof id === 'string') : []
  } catch {
    return []
  }
}

export function isTerminalModeRoom(roomId?: string): boolean {
  if (!roomId) return false
  return readTerminalRooms().includes(roomId)
}

export function markTerminalModeRoom(roomId: string, enabled: boolean): void {
  if (!roomId) return
  try {
    const current = new Set(readTerminalRooms())
    if (enabled) current.add(roomId)
    else current.delete(roomId)
    localStorage.setItem(STORAGE_KEY, JSON.stringify([...current]))
  } catch {
    // Storage unavailability must not block starting work.
  }
}

export function deriveTerminalTaskTitle(goal: string): string {
  const firstLine = goal
    .split(/\r?\n/)
    .map((line) => line.trim())
    .find(Boolean) || ''
  if (!firstLine) return 'Terminal task'
  const chars = Array.from(firstLine)
  return chars.length > 80 ? chars.slice(0, 79).join('').trimEnd() + '…' : firstLine
}

export function TerminalModeSwitch({
  checked,
  onChange,
  disabled = false,
  showChatLabel = false,
  className,
}: {
  checked: boolean
  onChange: (next: boolean) => void
  disabled?: boolean
  showChatLabel?: boolean
  className?: string
}) {
  const { language } = useLanguage()
  const isID = language === 'id'
  const ariaLabel = isID
    ? checked
      ? 'Mode Terminal aktif, ganti ke chat'
      : 'Aktifkan Mode Terminal'
    : checked
      ? 'Terminal mode on, switch to chat'
      : 'Enable Terminal mode'

  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={ariaLabel}
      data-testid={showChatLabel ? 'inbox-pane-mode-switch' : 'studio-terminal-mode-switch'}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={cn(
        'inline-flex shrink-0 items-center gap-2 rounded-full py-1 px-0.5 text-xs font-medium cursor-pointer select-none transition-colors',
        'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 disabled:cursor-not-allowed',
        className,
      )}
    >
      {showChatLabel && (
        <span className={cn('transition-colors', !checked ? 'text-foreground' : 'text-muted-foreground')}>
          Chat
        </span>
      )}
      <span
        aria-hidden="true"
        className={cn(
          'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors duration-200',
          checked ? 'bg-amber-600 dark:bg-amber-500' : 'bg-muted-foreground/30 dark:bg-muted-foreground/35',
        )}
      >
        <span
          className={cn(
            'inline-block h-3.5 w-3.5 rounded-full bg-white shadow-xs transition-transform duration-200',
            checked ? 'translate-x-[19px]' : 'translate-x-[3px]',
          )}
        />
      </span>
      <span className={cn('transition-colors', checked ? 'text-foreground' : 'text-muted-foreground')}>
        Terminal
      </span>
    </button>
  )
}
