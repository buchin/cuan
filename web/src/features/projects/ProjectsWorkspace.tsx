import { ListSearch, ListTabs, ListTab, ListRowContent } from '../../components/layout/ListControls'
import { PageHeader, PageHeaderBrand, PageTitle } from '../../components/layout/PageHeader'
import { IconButton } from '../../components/ui/IconButton'
import { cn } from '../../lib/utils'
import { ItemActions, copyItemLink } from '../../components/ui/ItemActions'
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { Folder, FolderGit2, ChevronLeft, Archive, MoreHorizontal, Sparkles, Terminal, ExternalLink, Loader2, Plus, Search, X } from 'lucide-react'
import type { Project, Task } from '../../api/types'
import { useLanguage } from '../../context/LanguageContext'
import { TaskProgress } from '../../components/ui/TaskProgress'
import { openProjectTerminal } from './open-project-terminal'
import { ProjectIcon } from './ProjectIcon'
import { ProjectWorkView } from './ProjectWorkView'
import { ProjectActivityView } from './ProjectActivityView'
import { ProjectDeploymentsView } from './ProjectDeploymentsView'
import { ProjectAccessView } from './ProjectAccessView'
import { sortProjects, type ProjectSort } from './project-sorting'

function formatProjectActivity(item: Project, language: string): string {
  const timestamp = item.updated_at || item.created_at
  if (!timestamp) return ''
  const parsed = Date.parse(timestamp)
  if (!Number.isFinite(parsed)) return ''
  const seconds = Math.max(0, Math.round((Date.now() - parsed) / 1000))
  if (language === 'id') {
    if (seconds < 60) return 'Baru saja'
    if (seconds < 3600) return `${Math.floor(seconds / 60)} mnt lalu`
    if (seconds < 86400) return `${Math.floor(seconds / 3600)} jam lalu`
    if (seconds < 604800) return `${Math.floor(seconds / 86400)} hari lalu`
    return new Date(parsed).toLocaleDateString('id-ID', { day: 'numeric', month: 'short' })
  }
  if (seconds < 60) return 'Just now'
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h ago`
  if (seconds < 604800) return `${Math.floor(seconds / 86400)}d ago`
  return new Date(parsed).toLocaleDateString(language || 'en-US', { day: 'numeric', month: 'short' })
}

export function ProjectsWorkspace({
  projects,
  project,
  tasks = [],
  taskId,
  sessionId,
  loading,
  error,
  onRetry,
  onArchiveProject,
  settingsContent,
  onNewProject,
}: {
  onNewProject?: () => void
  settingsContent?: ReactNode
  projects: Project[]
  project?: Project
  tasks?: Task[]
  taskId?: string
  sessionId?: string
  loading: boolean
  error: string
  onRetry: () => void
  onArchiveProject?: (id: string, archived: boolean) => Promise<void>
  onNewTask?: () => void
}) {
  const { t, language } = useLanguage()
  const navigate = useNavigate()
  const location = useLocation()
  const pathSegments = location.pathname.split('/').filter(Boolean)
  const deploymentsView = pathSegments[2] === 'deployments'
  const accessView = pathSegments[2] === 'access'
  const activityView = pathSegments[2] === 'tasks' || pathSegments[2] === 'activity'
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<ProjectSort>('active')
  const [searchOpen, setSearchOpen] = useState(false)
  const searchInputRef = useRef<HTMLInputElement>(null)
  const hasActiveSearch = Boolean(query.trim())
  useEffect(() => {
    if (!searchOpen) return
    const frameId = window.requestAnimationFrame(() => searchInputRef.current?.focus())
    return () => window.cancelAnimationFrame(frameId)
  }, [searchOpen])
  const [archived, setArchived] = useState(!!project?.is_archived)
  useEffect(() => {
    setArchived(!!project?.is_archived)
    setQuery('')
  }, [project?.id, project?.is_archived])
  const [busy, setBusy] = useState(false)
  const [openingTerminalId, setOpeningTerminalId] = useState('')
  const [saveError, setSaveError] = useState('')
  const { activeCount, archivedCount } = useMemo(() => {
    let active = 0
    let arch = 0
    for (const item of projects) {
      if (item.is_archived) arch++
      else active++
    }
    return { activeCount: active, archivedCount: arch }
  }, [projects])

  const visible = useMemo(() => {
    const q = query.toLowerCase().trim()
    const filtered = projects
      .filter(
        (item) =>
          !!item.is_archived === archived &&
          (!q || item.name.toLowerCase().includes(q)),
      )
    return sortProjects(filtered, sort)
  }, [projects, archived, query, sort])
  async function archive() {
    if (!project || !onArchiveProject || busy) return
    if (
      !confirm(
        `${t(project.is_archived ? 'Restore project' : 'Archive project')} “${project.name}”?`,
      )
    )
      return
    setBusy(true)
    setSaveError('')
    try {
      await onArchiveProject(project.id, !project.is_archived)
    } catch {
      setSaveError(
        'Could not save changes. Try again; your project data is still available.',
      )
    } finally {
      setBusy(false)
    }
  }

  const terminalAutoOpenedRef = useRef(false)
  useEffect(() => {
    const searchParams = new URLSearchParams(location.search)
    const hasTerminalParam = searchParams.get('terminal') === 'open'
    const hasTerminalState = Boolean(
      (location.state as { openTerminal?: boolean } | null)?.openTerminal,
    )

    if (
      (hasTerminalParam || hasTerminalState) &&
      project?.id &&
      !openingTerminalId &&
      !taskId &&
      !terminalAutoOpenedRef.current
    ) {
      terminalAutoOpenedRef.current = true
      // Clean up the URL / history state on the project workspace so that returning via back button
      // does not re-trigger the auto-open effect.
      if (hasTerminalParam) {
        searchParams.delete('terminal')
        const newSearch = searchParams.toString()
          ? `?${searchParams.toString()}`
          : ''
        try {
          window.history.replaceState(null, '', `${location.pathname}${newSearch}`)
        } catch {}
      } else if (hasTerminalState) {
        const { openTerminal, ...cleanState } =
          (location.state as Record<string, unknown>) || {}
        try {
          window.history.replaceState(cleanState, '', `${location.pathname}${location.search}`)
        } catch {}
      }
      void handleOpenProjectTerminal(project.id)
    }
  }, [location.search, location.state, project?.id, taskId])

  const handleOpenProjectTerminal = async (projId: string, popout = false) => {
    if (openingTerminalId) return
    setOpeningTerminalId(projId)
    setSaveError('')
    try {
      await openProjectTerminal({
        project:
          project?.id === projId
            ? project
            : projects.find((p) => p.id === projId),
        projectId: projId,
        tasks,
        popout,
        navigate,
      })
    } catch {
      setSaveError(t('Could not load project terminal. Try again.'))
    } finally {
      setOpeningTerminalId('')
    }
  }
  return (
    <section
      className="flex h-full min-h-0 min-w-0 overflow-hidden"
      aria-label={t('Projects')}
    >
      <aside
        aria-label={t('Project list')}
        className={`min-h-0 w-full min-w-0 flex-col min-[1200px]:w-80 min-[1200px]:shrink-0 min-[1200px]:border-r ${project ? 'hidden min-[1200px]:flex' : 'flex'}`}
      >
        <PageHeader className="relative">
          <div className="flex min-w-0 items-center gap-2">
            <PageHeaderBrand />
            <PageTitle>{t('Projects')}</PageTitle>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <IconButton
              type="button"
              active={searchOpen || hasActiveSearch}
              aria-expanded={searchOpen}
              aria-controls="projects-search-toolbar"
              onClick={() => setSearchOpen((open) => !open)}
              label={t('Search projects')}
              className={cn('relative rounded-md', searchOpen && 'bg-accent text-foreground')}
            >
              <Search className="h-4 w-4" />
              {hasActiveSearch && (
                <span aria-hidden="true" className="absolute right-2 top-2 h-1.5 w-1.5 rounded-full bg-primary" />
              )}
            </IconButton>
            {onNewProject && (
              <IconButton
                type="button"
                onClick={onNewProject}
                label={t('New project')}
                title={t('New project')}
              >
                <Plus className="h-4 w-4" aria-hidden="true" />
              </IconButton>
            )}
          </div>
        </PageHeader>
        <div className="shrink-0 border-b border-border/40 px-4">
          {searchOpen && (
            <div id="projects-search-toolbar" className="flex min-w-0 items-center gap-2 pt-3">
              <ListSearch
                ref={searchInputRef}
                aria-label={t('Search projects')}
                placeholder={t('Search projects…')}
                value={query}
                onChange={event => setQuery(event.target.value)}
                onKeyDown={event => {
                  if (event.key === 'Escape') {
                    event.preventDefault()
                    setSearchOpen(false)
                  }
                }}
                className="[&::-webkit-search-cancel-button]:hidden"
                trailing={
                  query ? (
                    <button
                      type="button"
                      onClick={() => {
                        setQuery('')
                        searchInputRef.current?.focus()
                      }}
                      aria-label={t('Clear search')}
                      title={t('Clear search')}
                      className="inline-flex h-7 w-7 items-center justify-center rounded-sm text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      <X className="h-3.5 w-3.5" aria-hidden="true" />
                    </button>
                  ) : undefined
                }
              />
            </div>
          )}
          <ListTabs className={cn('w-full border-b-0', searchOpen && 'mt-2')} aria-label={t('Project filters')}>
            {[false, true].map(value => (
              <ListTab
                key={String(value)}
                selected={archived === value}
                count={value ? archivedCount : activeCount}
                onClick={() => setArchived(value)}
              >
                {t(value ? 'Archived' : 'Active')}
              </ListTab>
            ))}
          </ListTabs>
          <div className="flex min-h-10 items-center justify-between gap-2 border-t border-border/30 py-1.5">
            <span data-testid="visible-project-count" className="text-xs tabular-nums text-muted-foreground">
              {visible.length} {t('projects')}
            </span>
            <label className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
              <span className="sr-only">{t('Sort projects')}</span>
              <select
                aria-label={t('Sort projects')}
                value={sort}
                onChange={(event) => setSort(event.target.value as ProjectSort)}
                className="max-w-[10.5rem] min-h-8 truncate bg-transparent py-1 text-xs text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <option value="active">{t('Most active')}</option>
                <option value="updated">{t('Recently updated')}</option>
                <option value="name">{t('Name A–Z')}</option>
              </select>
            </label>
          </div>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto p-2">
          {visible.map((item) => {
            const hasProgress = Boolean(
              item.task_progress &&
                ((item.task_progress.active || 0) > 0 ||
                  (item.task_progress.queued || 0) > 0 ||
                  (item.task_progress.review || 0) > 0 ||
                  (item.task_progress.blocked || 0) > 0)
            )
            return (
              <ItemActions key={item.id} label={item.name} actions={[
                { label: 'Open project', run: () => navigate('/projects/' + encodeURIComponent(item.id) + '/tasks') },
                { label: 'Settings', run: () => navigate('/projects/' + encodeURIComponent(item.id) + '/settings') },
                { label: 'Terminal', run: () => void handleOpenProjectTerminal(item.id) },
                { label: 'Copy link', run: () => copyItemLink('/projects/' + encodeURIComponent(item.id) + '/tasks') },
                ...(onArchiveProject ? [{ label: item.is_archived ? 'Restore project' : 'Archive project', run: () => onArchiveProject(item.id, !item.is_archived) }] : []),
              ]}>
                <div data-project-row className={`group flex rounded-lg min-h-[4.5rem] items-center transition-colors ${project?.id === item.id ? 'bg-accent' : ''}`}>
                  <Link
                    key={item.id}
                    to={`/projects/${encodeURIComponent(item.id)}/tasks`}
                    aria-current={project?.id === item.id ? 'page' : undefined}
                    className="project-list-row flex-1 min-w-0 flex items-center gap-3 px-3 py-2.5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-lg"
                  >
                    <ListRowContent
                      leading={
                        <span className="relative inline-flex shrink-0">
                          <ProjectIcon repoUrl={item.repo_url} />
                          {hasProgress && (
                            <TaskProgress compact {...item.task_progress} className="absolute -bottom-1 -right-1" />
                          )}
                        </span>
                      }
                      title={<span className="block truncate font-medium text-foreground">{item.name}</span>}
                      description={formatProjectActivity(item, language)}
                    />
                  </Link>
                  <button
                    type="button"
                    disabled={Boolean(openingTerminalId)}
                    onClick={(e) => {
                      e.stopPropagation()
                      e.preventDefault()
                      void handleOpenProjectTerminal(item.id)
                    }}
                    className="icon-action text-muted-foreground hover:text-foreground shrink-0 inline-flex transition-colors"
                    title={t('Open terminal for this project')}
                    aria-label={t('Open terminal for this project')}
                  >
                    {openingTerminalId === item.id ? (
                      <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
                    ) : (
                      <Terminal className="h-4 w-4 text-muted-foreground hover:text-foreground transition-colors" />
                    )}
                  </button>
                </div>
              </ItemActions>
            )
          })}
          {(error || saveError) && !project && (
            <div role="alert" className="p-3 text-sm">
              <p>{t(error || saveError)}</p>
              <button className="action-secondary mt-2" onClick={onRetry}>
                {t('Try again')}
              </button>
            </div>
          )}
          {loading && !projects.length && (
            <p role="status" className="p-3 text-sm">
              {t('Loading…')}
            </p>
          )}
          {!loading && !error && !visible.length && (
            <p className="p-4 text-sm text-muted-foreground">
              {t(
                query
                  ? 'No matching projects.'
                  : archived
                    ? 'No archived projects.'
                    : 'No projects yet.',
              )}
            </p>
          )}
        </div>
      </aside>
      <div
        className={`min-h-0 min-w-0 flex-1 flex-col ${project ? 'flex' : 'hidden min-[1200px]:flex'}`}
      >
        {project ? (
          <>
            {!taskId && <div className="flex shrink-0 h-14 md:h-13 items-center justify-between gap-2 border-b px-3 sm:px-5">
              <div className="flex min-w-0 items-center gap-2">
                <Link
                  to="/projects"
                  className="icon-action min-[1200px]:hidden"
                  aria-label={t('Back to projects')}
                >
                  <ChevronLeft className="h-4 w-4" />
                </Link>
                {project.repo_url ? (
                  <FolderGit2 className="h-4 w-4 text-primary shrink-0" />
                ) : (
                  <Folder className="h-4 w-4 text-muted-foreground shrink-0" />
                )}
                {Boolean(
                  project.task_progress &&
                    ((project.task_progress.active || 0) > 0 ||
                      (project.task_progress.queued || 0) > 0 ||
                      (project.task_progress.review || 0) > 0 ||
                      (project.task_progress.blocked || 0) > 0)
                ) && <TaskProgress {...project.task_progress} />}
                <h2 className="truncate text-sm font-semibold">
                  {project.name}
                </h2>
                {project.is_archived && (
                  <span className="text-xs text-muted-foreground">
                    {t('Archived')}
                  </span>
                )}
              </div>
              <div className="flex shrink-0 items-center gap-1">
                <Link
                  to={`/studio?project=${encodeURIComponent(project.id)}`}
                  className="icon-action"
                  title={t('New work for this project')}
                  aria-label={t('New work for this project')}
                >
                  <Plus className="h-4 w-4" />
                </Link>
                <button
                  type="button"
                  disabled={Boolean(openingTerminalId)}
                  onClick={() => void handleOpenProjectTerminal(project.id)}
                  className="icon-action"
                  title={t('Open terminal for this project')}
                  aria-label={t('Open terminal for this project')}
                >
                  {openingTerminalId === project.id ? (
                    <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
                  ) : (
                    <Terminal className="h-4 w-4" />
                  )}
                </button>
                <details className="relative">
                  <summary className="icon-action cursor-pointer list-none [&::-webkit-details-marker]:hidden" aria-label={t('Project actions')}><MoreHorizontal className="h-4 w-4" /></summary>
                  <div className="absolute right-0 top-full z-20 mt-1 min-w-56 rounded-lg border bg-popover p-1 text-popover-foreground shadow-lg">
                    <button
                      className="flex min-h-11 w-full items-center gap-2 rounded-md px-3 text-left text-sm hover:bg-accent cursor-pointer disabled:opacity-50"
                      disabled={Boolean(openingTerminalId)}
                      onClick={() => void handleOpenProjectTerminal(project.id, true)}
                    >
                      {openingTerminalId === project.id ? (
                        <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
                      ) : (
                        <ExternalLink className="h-4 w-4 text-muted-foreground" />
                      )}
                      {t('Buka terminal di jendela terpisah')}
                    </button>
                    {onArchiveProject && <button className="flex min-h-11 w-full items-center gap-2 rounded-md px-3 text-left text-sm hover:bg-accent cursor-pointer" disabled={busy} onClick={() => void archive()}><Archive className="h-4 w-4" />{t(project.is_archived ? 'Restore project' : 'Archive project')}</button>}
                  </div>
                </details>
              </div>
            </div>}
            {!taskId && <nav aria-label={t('Project navigation')} className="flex shrink-0 gap-5 border-b bg-transparent px-4 sm:px-5 overflow-x-auto no-scrollbar scrollbar-none">
              {[
                {label: 'Activity', path: 'tasks', active: activityView || (!settingsContent && !deploymentsView && !accessView)},
                {label: 'Deployments', path: 'deployments', active: deploymentsView},
                {label: 'Access & materials', path: 'access', active: accessView},
                {label: 'Settings', path: 'settings', active: !!settingsContent && !deploymentsView && !accessView}
              ].map(item => <Link
                key={item.path}
                to={`/projects/${encodeURIComponent(project.id)}/${item.path}`}
                aria-current={item.active ? 'page' : undefined}
                className={`inline-flex min-h-11 items-center border-b-2 text-sm bg-transparent transition-colors shrink-0 whitespace-nowrap focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring ${item.active ? 'border-primary font-medium text-primary' : 'border-transparent text-muted-foreground hover:text-foreground'}`}
              >{t(item.label)}</Link>)}
            </nav>}
            {saveError && (
              <p role="alert" className="p-3 text-sm text-destructive">
                {t(saveError)}
              </p>
            )}
            <div className={`min-h-0 flex-1 ${settingsContent || accessView ? 'overflow-y-auto' : 'overflow-hidden'}`}>
              {settingsContent || (accessView ? (
                <ProjectAccessView project={project} />
              ) : deploymentsView ? (
                <ProjectDeploymentsView
                  project={project}
                  onRetry={onRetry}
                />
              ) : taskId ? (
                <ProjectWorkView
                  project={project}
                  tasks={tasks}
                  taskId={taskId}
                  sessionId={sessionId}
                  loading={loading}
                  error={error}
                  onRetry={onRetry}
                />
              ) : (
                <ProjectActivityView
                  project={project}
                  onRetry={onRetry}
                />
              ))}
            </div>
          </>
        ) : (
          <div className="flex h-full flex-col items-center justify-center gap-3 p-6 text-center text-sm text-muted-foreground">
            <Folder className="h-8 w-8 text-muted-foreground/60" />
            <p className="max-w-xs">{t('Select a project from the left or create a new workspace.')}</p>
            {onNewProject && (
              <button
                type="button"
                id="projects-workspace-empty-create-btn"
                onClick={onNewProject}
                className="action-secondary inline-flex items-center gap-1.5 text-xs py-1.5 px-3 mt-1"
              >
                <Sparkles className="h-3.5 w-3.5 text-amber-500" />
                <span>{t('Create project')}</span>
              </button>
            )}
          </div>
        )}
      </div>
    </section>
  )
}
