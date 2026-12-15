import { useState, useRef, useEffect, useId, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { Link } from 'react-router-dom'
import { FolderGit2, ChevronDown, Check, Plus, ExternalLink, GitBranch } from 'lucide-react'
import { useLanguage } from '../../context/LanguageContext'
import { type Project } from '../../api/types'
import { isSelectableProject } from '../../lib/system-project'

/**
 * Single-select project dropdown for the New Work composer.
 * Clicking an option selects that project (or clears the active selection) and
 * closes the listbox; Escape and outside clicks dismiss without changing state.
 */
export function StudioProjectSelector({
  projects,
  selectedProjectId,
  onSelectProject,
  onConnectProjectClick,
  disabled,
}: {
  projects: Project[]
  selectedProjectId: string
  onSelectProject: (id: string) => void
  onConnectProjectClick?: () => void
  disabled?: boolean
}) {
  const { t } = useLanguage()
  const listboxId = useId()
  const [isOpen, setIsOpen] = useState(false)
  const containerRef = useRef<HTMLDivElement>(null)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const listboxRef = useRef<HTMLDivElement>(null)
  const openTargetRef = useRef<'selected' | 'first' | 'last'>('selected')

  // Normalize project list: filter out any archived, neutral default placeholder, or invalid projects
  const validProjects = projects.filter(isSelectableProject)

  const closeMenu = (restoreFocus = false) => {
    setIsOpen(false)
    if (restoreFocus) {
      triggerRef.current?.focus({ preventScroll: true })
    }
  }

  // Focus the selected (or first/last) option when opened, and dismiss on outside click, focus leave, or Escape
  useEffect(() => {
    if (!isOpen) return

    const options = Array.from(
      listboxRef.current?.querySelectorAll<HTMLButtonElement>('button[role="option"]:not(:disabled)') || []
    )
    if (options.length > 0) {
      let target: HTMLButtonElement | undefined
      if (openTargetRef.current === 'last') {
        target = options[options.length - 1]
      } else if (openTargetRef.current === 'selected') {
        target = options.find((opt) => opt.getAttribute('aria-selected') === 'true') || options[0]
      } else {
        target = options[0]
      }
      target?.focus({ preventScroll: true })
    }
    openTargetRef.current = 'selected'

    const handleClickOutside = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setIsOpen(false)
      }
    }
    const handleFocusIn = (e: FocusEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setIsOpen(false)
      }
    }
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        closeMenu(true)
      }
    }
    document.addEventListener('mousedown', handleClickOutside)
    document.addEventListener('focusin', handleFocusIn)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('mousedown', handleClickOutside)
      document.removeEventListener('focusin', handleFocusIn)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [isOpen])

  // Derive single-select trigger label
  const selectedProject = validProjects.find((item) => item.id === selectedProjectId)
  const hasSelection = Boolean(selectedProjectId)
  const pillLabel = selectedProject
    ? selectedProject.name
    : selectedProjectId || t('Select project')

  const handleTriggerKeyDown = (e: ReactKeyboardEvent<HTMLButtonElement>) => {
    if (disabled || isOpen) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      openTargetRef.current = e.key === 'ArrowUp' ? 'last' : 'selected'
      setIsOpen(true)
    }
  }

  const handleListboxKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    const options = Array.from(
      listboxRef.current?.querySelectorAll<HTMLButtonElement>('button[role="option"]:not(:disabled)') || []
    )
    if (options.length === 0) return

    const active = document.activeElement as HTMLButtonElement | null
    const currentIndex = active ? options.indexOf(active) : -1

    if (e.key === 'ArrowDown') {
      e.preventDefault()
      const nextIndex = currentIndex >= 0 ? (currentIndex + 1) % options.length : 0
      options[nextIndex]?.focus()
      return
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault()
      const prevIndex = currentIndex >= 0 ? (currentIndex - 1 + options.length) % options.length : options.length - 1
      options[prevIndex]?.focus()
      return
    }
    if (e.key === 'Home') {
      e.preventDefault()
      options[0]?.focus()
      return
    }
    if (e.key === 'End') {
      e.preventDefault()
      options[options.length - 1]?.focus()
      return
    }

    // Lightweight type-ahead jump without extra search input chrome
    if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
      const needle = e.key.toLowerCase()
      const startIndex = currentIndex >= 0 ? (currentIndex + 1) % options.length : 0
      for (let offset = 0; offset < options.length; offset++) {
        const candidate = options[(startIndex + offset) % options.length]
        const name = (candidate.getAttribute('data-project-name') || '').toLowerCase()
        if (name.startsWith(needle)) {
          e.preventDefault()
          candidate.focus()
          break
        }
      }
    }
  }

  return (
    <div className="relative inline-block text-left" ref={containerRef}>
      <button
        ref={triggerRef}
        type="button"
        id="studio-project-selector-pill"
        onClick={() => {
          if (disabled) return
          openTargetRef.current = 'selected'
          setIsOpen((prev) => !prev)
        }}
        onKeyDown={handleTriggerKeyDown}
        disabled={disabled}
        aria-haspopup="listbox"
        aria-expanded={isOpen}
        aria-controls={isOpen ? listboxId : undefined}
        aria-label={hasSelection ? `${t('Select Project')}: ${pillLabel}` : t('Select Project')}
        className={`inline-flex min-h-11 items-center gap-1.5 rounded-full border border-border/80 bg-muted/40 px-3 py-1.5 text-xs font-medium transition-all hover:bg-muted/80 hover:border-border focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 ${
          hasSelection ? 'text-foreground' : 'text-muted-foreground'
        }`}
      >
        <FolderGit2
          className={`h-3.5 w-3.5 shrink-0 ${hasSelection ? 'text-primary' : 'text-muted-foreground'}`}
          aria-hidden="true"
        />
        <span className="truncate max-w-[130px] sm:max-w-[180px]">{pillLabel}</span>
        <ChevronDown
          className={`h-3 w-3 shrink-0 text-muted-foreground transition-transform duration-150 ${
            isOpen ? 'rotate-180' : ''
          }`}
          aria-hidden="true"
        />
      </button>

      {isOpen && (
        <div
          id={listboxId}
          ref={listboxRef}
          role="listbox"
          aria-label={t('Available Projects')}
          onKeyDown={handleListboxKeyDown}
          className="absolute bottom-full left-0 mb-2 z-50 w-72 max-w-[calc(100vw-3rem)] sm:w-80 rounded-2xl border border-input/80 bg-popover p-1.5 shadow-2xl outline-none max-h-[min(380px,calc(100vh-180px))] overflow-y-auto"
        >
          {/* Section Header: Projects */}
          <div className="px-3 pt-2 pb-1.5 flex items-center justify-between text-xs font-medium text-muted-foreground border-b border-border/40 mb-1">
            <span>{t('Projects')}</span>
            <span className="text-[11px] text-muted-foreground/60 font-normal tabular-nums">
              {validProjects.length}
            </span>
          </div>

          {/* Individual Projects List */}
          <div className="space-y-0.5 py-0.5">
            {validProjects.map((project) => {
              const isSelected = selectedProjectId === project.id
              const isFailed = project.clone_status === 'failed'

              return (
                <button
                  key={project.id}
                  type="button"
                  role="option"
                  aria-selected={isSelected}
                  data-project-name={project.name}
                  onClick={() => {
                    onSelectProject(project.id)
                    closeMenu(true)
                  }}
                  className={`group w-full min-h-[44px] flex items-center justify-between gap-3 rounded-xl px-3 py-2.5 text-left text-xs transition-colors hover:bg-accent/80 hover:text-accent-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:bg-accent/80 ${
                    isSelected ? 'bg-accent/50 text-foreground font-medium' : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  <div className="flex items-center gap-2.5 min-w-0">
                    <FolderGit2 className={`h-4 w-4 shrink-0 transition-colors ${isSelected ? 'text-primary' : 'text-muted-foreground/60'}`} aria-hidden="true" />
                    <span className="truncate text-foreground font-medium">
                      {project.name}
                    </span>
                    {isFailed && (
                      <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-rose-500" title={t('Sync failed')} />
                    )}
                  </div>

                  <div className="flex items-center gap-2 shrink-0">
                    {project.default_branch && (
                      <span
                        className="text-[11px] text-muted-foreground/50 hidden group-hover:inline-flex group-focus-visible:inline-flex items-center gap-1 transition-opacity"
                        title={project.default_branch}
                      >
                        <GitBranch className="h-2.5 w-2.5" aria-hidden="true" />
                        <span className="max-w-[70px] truncate">{project.default_branch}</span>
                      </span>
                    )}
                    {isSelected && (
                      <Check className="h-4 w-4 text-primary shrink-0 stroke-[2.5]" aria-hidden="true" />
                    )}
                  </div>
                </button>
              )
            })}
          </div>

          {/* Action Footer: Connect new project & Manage */}
          <div className="my-1 border-t border-border/50" />
          <div className="flex items-center justify-between gap-1 px-1 pt-0.5">
            {onConnectProjectClick ? (
              <button
                type="button"
                onClick={() => {
                  setIsOpen(false)
                  onConnectProjectClick()
                }}
                className="flex-1 flex items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs font-medium text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring transition-colors group"
              >
                <div className="flex h-5 w-5 items-center justify-center rounded-md border border-dashed border-border bg-muted/40 text-muted-foreground group-hover:border-primary/50 group-hover:text-primary transition-colors">
                  <Plus className="h-3 w-3" aria-hidden="true" />
                </div>
                <span>{t('Connect new project…')}</span>
              </button>
            ) : (
              <Link
                to="/projects"
                onClick={() => setIsOpen(false)}
                className="flex-1 flex items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs font-medium text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring transition-colors group"
              >
                <div className="flex h-5 w-5 items-center justify-center rounded-md border border-dashed border-border bg-muted/40 text-muted-foreground group-hover:border-primary/50 group-hover:text-primary transition-colors">
                  <Plus className="h-3 w-3" aria-hidden="true" />
                </div>
                <span>{t('Connect new project…')}</span>
              </Link>
            )}
            <Link
              to="/projects"
              onClick={() => setIsOpen(false)}
              className="inline-flex items-center gap-1 px-2 py-1.5 text-[11px] text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring transition-colors rounded-lg hover:bg-accent shrink-0"
              title={t('Manage projects')}
              aria-label={t('Manage projects')}
            >
              <ExternalLink className="h-3 w-3" aria-hidden="true" />
            </Link>
          </div>
        </div>
      )}
    </div>
  )
}
