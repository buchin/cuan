import { useState, useEffect, useRef } from 'react'
import { MoreVertical, Pencil, Trash2 } from 'lucide-react'

export function AgentActions({
  name,
  onEdit,
  onRemove,
  disabled,
}: {
  name: string
  onEdit?: () => void
  onRemove: () => void
  disabled: boolean
}) {
  const [expanded, setExpanded] = useState(false)
  const root = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (!expanded) return
    const outside = (event: PointerEvent) => {
      if (!root.current?.contains(event.target as Node)) setExpanded(false)
    }
    const key = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setExpanded(false)
        trigger.current?.focus()
      }
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', key)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', key)
    }
  }, [expanded])
  return (
    <div
      ref={root}
      className="relative"
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget as Node))
          setExpanded(false)
      }}
    >
      <button
        ref={trigger}
        className="inline-flex min-h-11 min-w-11 h-9 w-9 sm:h-9 sm:w-9 sm:min-h-9 sm:min-w-9 items-center justify-center rounded-lg border border-border/60 hover:bg-muted text-muted-foreground hover:text-foreground disabled:opacity-50 transition-colors"
        aria-label={`Actions ${name}`}
        aria-expanded={expanded}
        onClick={() => setExpanded(!expanded)}
        disabled={disabled}
      >
        <MoreVertical className="h-4 w-4" />
      </button>
      {expanded && (
        <div className="absolute right-0 top-full z-20 mt-1 min-w-44 rounded-lg border bg-popover p-1 text-popover-foreground shadow-md">
          {onEdit && (
            <button
              className="flex min-h-11 w-full items-center gap-2 rounded-md px-3 text-sm text-foreground hover:bg-accent"
              onClick={() => {
                setExpanded(false)
                trigger.current?.focus()
                onEdit()
              }}
            >
              <Pencil className="h-4 w-4" />
              Edit {name}
            </button>
          )}
          <button
            className="flex min-h-11 w-full items-center gap-2 rounded-md px-3 text-sm text-destructive hover:bg-accent"
            onClick={() => {
              setExpanded(false)
              trigger.current?.focus()
              if (window.confirm(`Delete agent ${name}?`)) onRemove()
            }}
          >
            <Trash2 className="h-4 w-4" />
            Delete {name}
          </button>
        </div>
      )}
    </div>
  )
}
