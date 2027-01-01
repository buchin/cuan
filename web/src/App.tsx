import {
  NotificationsView,
  NotificationsNavigation,
  NotificationsActions,
} from './features/notifications/NotificationsView'
import { taskLaunchStorageKey } from './lib/storage-keys'
import { useEffect, useLayoutEffect, useState, useCallback, useMemo, useRef, lazy, Suspense } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { useAuth } from './context/AuthContext'
import { useLanguage } from './context/LanguageContext'
import { reloadApp } from './lib/reload'
import { tryConsumeAutoReload } from './lib/auto-reload'
import { isSelectableProject, isSystemProjectId } from './lib/system-project'
import { AppShell, AppTab } from './components/layout/AppShell'
import { IconButton } from './components/ui/IconButton'
import { Button } from './components/ui/button'
import { agentsApi, type Agent } from './api/agents'
import { projectsApi } from './api/projects'
import { tasksApi } from './api/tasks'
import { chatApi, ChatContact } from './api/chat'
import { InboxSubPanel, ContactFilterTab } from './features/inbox/InboxSubPanel'
import { buildInboxTabSearch, inboxTabOnlySearch, parseInboxWorkflowTab } from './features/inbox/conversation-workflow'
import { getRoomActiveSubstage, resolveMergedSubstage, setRoomActiveSubstage } from './features/inbox/task-substage'
import { readInboxContactsCache, writeInboxContactsCache } from './features/inbox/contacts-cache'
import { Project, Task, CreateTaskRequest, ProjectType } from './api/types'
import { taskTargetUrl, taskTerminalUrl, taskProjectId } from './features/tasks/task-ui'
import { useMediaQuery } from './hooks/useMediaQuery'
import { useInboxContactsRefresh } from './hooks/useInboxContactsRefresh'
import { Loader2, Plus } from 'lucide-react'

// Code-splitting via dynamic imports for heavy routes and dialogs
const LoginScreen = lazy(() =>
  import('./components/auth/LoginScreen').then((m) => ({
    default: m.LoginScreen,
  })),
)
const AcceptInvitePage = lazy(() =>
  import('./components/auth/AcceptInvitePage').then((m) => ({
    default: m.AcceptInvitePage,
  })),
)
const InboxView = lazy(() =>
  import('./features/inbox/InboxView').then((m) => ({
    default: m.InboxView,
  })),
)
const StudioView = lazy(() =>
  import('./features/inbox/StudioView').then((m) => ({
    default: m.StudioView,
  })),
)
const ContactsView = lazy(() =>
  import('./features/contacts/ContactsView').then((m) => ({
    default: m.ContactsView,
  })),
)
const MediaView = lazy(() =>
  import('./features/media/MediaView').then((m) => ({
    default: m.MediaView,
  })),
)
const TaskStartingPage = lazy(() =>
  import('./features/tasks/TaskStartingPage').then((m) => ({
    default: m.TaskStartingPage,
  })),
)
const TaskSessionPage = lazy(() =>
  import('./features/tasks/TaskSessionPage').then((m) => ({
    default: m.TaskSessionPage,
  })),
)
const ProjectsWorkspace = lazy(() =>
  import('./features/projects/ProjectsWorkspace').then((m) => ({
    default: m.ProjectsWorkspace,
  })),
)
const SettingsView = lazy(() =>
  import('./features/settings/SettingsView').then((m) => ({
    default: m.SettingsView,
  })),
)
const SchedulesView = lazy(() =>
  import('./features/schedules/SchedulesView').then((m) => ({
    default: m.SchedulesView,
  })),
)
const NewContactDialog = lazy(() =>
  import('./features/contacts/NewContactDialog').then((m) => ({
    default: m.NewContactDialog,
  })),
)
const CreateProjectModal = lazy(() =>
  import('./features/projects/CreateProjectModal').then((m) => ({
    default: m.CreateProjectModal,
  })),
)
const CreateTaskModal = lazy(() =>
  import('./features/tasks/CreateTaskModal').then((m) => ({
    default: m.CreateTaskModal,
  })),
)
const TaskSidePeek = lazy(() =>
  import('./features/tasks/TaskSidePeek').then((m) => ({
    default: m.TaskSidePeek,
  })),
)

function ViewFallback() {
  return (
    <div className="flex h-full min-h-[300px] w-full items-center justify-center p-8">
      <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
    </div>
  )
}

function preloadRouteChunk(pathname: string) {
  const seg = pathname.split('/').filter(Boolean)[0] || ''
  switch (seg) {
    case 'projects':
      void import('./features/projects/ProjectsWorkspace')
      break
    case 'tasks':
      break
    case 'contacts':
      void import('./features/contacts/ContactsView')
      break
    case 'media':
      void import('./features/media/MediaView')
      break
    case 'schedules':
      void import('./features/schedules/SchedulesView')
      break
    case 'settings':
    case 'account':
      void import('./features/settings/SettingsView')
      break
    case 'studio':
      void import('./features/inbox/StudioView')
      break
    case 'notifications':
      break
    default:
      void import('./features/inbox/InboxView')
      break
  }
}

function isProjectEqual(a?: Project, b?: Project): boolean {
  if (a === b) return true
  if (!a || !b) return false
  if (
    a.id !== b.id ||
    a.name !== b.name ||
    a.repo_url !== b.repo_url ||
    a.default_branch !== b.default_branch ||
    a.is_archived !== b.is_archived ||
    a.updated_at !== b.updated_at ||
    a.clone_status !== b.clone_status ||
    a.has_token !== b.has_token ||
    a.last_fetched_at !== b.last_fetched_at ||
    a.last_error !== b.last_error ||
    JSON.stringify(a.metadata) !== JSON.stringify(b.metadata)
  ) {
    return false
  }
  const pa = a.task_progress
  const pb = b.task_progress
  if (pa !== pb) {
    if (!pa || !pb) return false
    if (
      pa.total !== pb.total ||
      pa.done !== pb.done ||
      pa.active !== pb.active ||
      pa.queued !== pb.queued ||
      pa.review !== pb.review ||
      pa.blocked !== pb.blocked ||
      pa.canceled !== pb.canceled
    ) {
      return false
    }
  }
  return true
}

function areProjectsEqual(prev: Project[], next: Project[]): boolean {
  if (prev === next) return true
  if (prev.length !== next.length) return false
  for (let i = 0; i < prev.length; i++) {
    if (!isProjectEqual(prev[i], next[i])) return false
  }
  return true
}

function isContactEqual(a: ChatContact, b: ChatContact): boolean {
  return (
    a === b ||
    (a.id === b.id &&
      a.conversation_id === b.conversation_id &&
      a.name === b.name &&
      a.status === b.status &&
      a.unread_count === b.unread_count &&
      a.last_message === b.last_message &&
      a.last_message_at === b.last_message_at &&
      a.updated_at === b.updated_at &&
      a.is_online === b.is_online &&
      a.task_count === b.task_count &&
      a.active_tasks === b.active_tasks &&
      a.review_tasks === b.review_tasks &&
      a.queued_tasks === b.queued_tasks &&
      a.done_tasks === b.done_tasks &&
      a.canceled_tasks === b.canceled_tasks &&
      a.failed_tasks === b.failed_tasks &&
      a.active_substage === b.active_substage &&
      a.resolved === b.resolved &&
      Boolean(a.has_followup_activity) === Boolean(b.has_followup_activity))
  )
}

function areContactsEqual(prev: ChatContact[], next: ChatContact[]): boolean {
  if (prev === next) return true
  if (prev.length !== next.length) return false
  for (let i = 0; i < prev.length; i++) {
    if (!isContactEqual(prev[i], next[i])) return false
  }
  return true
}

export function App() {
  const { isAuthenticated, isLoading: authLoading, user, isOwner } = useAuth()
  const userIdRef = useRef<string | undefined>(user?.id)
  userIdRef.current = user?.id
  const location = useLocation()
  const navigate = useNavigate()

  // Preload active route chunk while auth status is still resolving to avoid sequential Suspense waterfall.
  useEffect(() => {
    preloadRouteChunk(location.pathname)
  }, [location.pathname])

  // Parse URL pathname segments: /:tab/:id
  const pathSegments = useMemo(
    () => location.pathname.split('/').filter(Boolean),
    [location.pathname],
  )
  const rootSegment = pathSegments[0] || ''
  const subParam = pathSegments[1] || ''
  const sessionRoute =
    rootSegment === 'tasks' &&
    !!subParam &&
    (pathSegments[2] === 'sessions' || new URLSearchParams(location.search).get('terminal') === 'open') &&
    !['detail', 'full'].includes(
      new URLSearchParams(location.search).get('view') || '',
    )
  const isProjectTaskSession =
    rootSegment === 'projects' &&
    pathSegments[2] === 'tasks' &&
    Boolean(pathSegments[3]) &&
    (pathSegments[4] === 'sessions' || new URLSearchParams(location.search).get('terminal') === 'open') &&
    !['detail', 'full'].includes(
      new URLSearchParams(location.search).get('view') || '',
    )
  const isTerminalSession = sessionRoute || isProjectTaskSession

  // Current tab derived from URL route
  const currentTab: AppTab = useMemo(() => {
    switch (rootSegment) {
      case 'notifications':
        return 'notifications'
      case 'contacts':
        return 'contacts'
      case 'media':
        return 'media'
      case 'tasks':
        return 'tasks'
      case 'schedules':
        return 'schedules'
      case 'agent':
      case 'agents':
        return 'settings'
      case 'projects':
        return 'projects'
      case 'team':
        return 'settings'
      case 'settings':
        return 'settings'
      case 'account':
        return 'account'
      case 'inbox':
        return 'inbox'
      case 'chat':
        return 'chat'
      case 'studio':
        return 'studio'
      default:
        return 'chat'
    }
  }, [rootSegment])

  // Inbox workflow tab is derived from the URL query param (?tab=) on /inbox routes
  const contactTab: ContactFilterTab = useMemo(
    () => (rootSegment === 'inbox' || rootSegment === 'chat' ? parseInboxWorkflowTab(location.search) : 'discussion'),
    [rootSegment, location.search],
  )
  const contactTabRef = useRef<ContactFilterTab>(contactTab)
  contactTabRef.current = contactTab

  // Data States
  const [projects, setProjects] = useState<Project[]>([])
  const [projectsLoading, setProjectsLoading] = useState(true)
  const [projectsError, setProjectsError] = useState('')
  const [contacts, setContacts] = useState<ChatContact[]>(() => readInboxContactsCache(user?.id, contactTab) ?? [])
  const contactsRef = useRef<ChatContact[]>(contacts)
  contactsRef.current = contacts
  const [directoryAgents, setDirectoryAgents] = useState<Agent[]>([])
  const [agentsLoaded, setAgentsLoaded] = useState(false)
  const [agentsError, setAgentsError] = useState(false)
  const [contactsLoading, setContactsLoading] = useState<boolean>(() => readInboxContactsCache(user?.id, contactTab) === undefined)
  const [contactsError, setContactsError] = useState('')
  const [hasMoreContacts, setHasMoreContacts] = useState(false)
  const [contactTabCounts, setContactTabCounts] = useState<Record<string, number>>({})
  const [inboxProjectFilter, setInboxProjectFilter] = useState('')
  const inboxProjectFilterRef = useRef(inboxProjectFilter)
  inboxProjectFilterRef.current = inboxProjectFilter

  useLayoutEffect(() => {
    if (!user?.id) {
      setContacts([])
      setContactsLoading(true)
      setContactsError('')
      return
    }
    const cached = readInboxContactsCache(user.id, contactTabRef.current)
    if (cached !== undefined) {
      setContacts(cached)
      setContactsLoading(false)
      setContactsError('')
    } else {
      setContacts([])
      setContactsLoading(true)
    }
  }, [user?.id])
  // Global unread comes from the server (stable across tab switches); the tab
  // page only carries its own subset, which previously made this badge flicker.
  const [inboxUnread, setInboxUnread] = useState(0)
  useEffect(() => {
    if (rootSegment === 'team')
      navigate('/settings/team' + location.search, { replace: true })
  }, [rootSegment, location.search, navigate])

  const { t } = useLanguage()
  const [newReleaseAvailable, setNewReleaseAvailable] = useState(false)
  const [reloadingRelease, setReloadingRelease] = useState(false)
  const initialShaRef = useRef<string | null>(null)
  const pendingReleaseShaRef = useRef<string | null>(null)
  const reloadingReleaseRef = useRef(false)
  const hasAppModalOpenRef = useRef(false)

  const triggerReleaseReload = useCallback(() => {
    if (reloadingReleaseRef.current) return
    reloadingReleaseRef.current = true
    setReloadingRelease(true)
    void reloadApp().catch(() => {
      reloadingReleaseRef.current = false
      setReloadingRelease(false)
    })
  }, [])

  const tryAutoReloadPending = useCallback(() => {
    const pendingSha = pendingReleaseShaRef.current
    if (!pendingSha || reloadingReleaseRef.current) return false
    if (
      tryConsumeAutoReload(pendingSha, {
        hasOpenModal: hasAppModalOpenRef.current,
      })
    ) {
      triggerReleaseReload()
      return true
    }
    return false
  }, [triggerReleaseReload])

  useEffect(() => {
    if (!isAuthenticated) return

    const checkLiveVersion = async () => {
      if (document.hidden) return
      try {
        const res = await fetch('/healthz')
        if (res.ok) {
          const data = await res.json()
          const currentSha = typeof data.commit_sha === 'string' ? data.commit_sha.trim() : ''
          if (currentSha) {
            if (!initialShaRef.current) {
              initialShaRef.current = currentSha
            } else if (initialShaRef.current !== currentSha) {
              pendingReleaseShaRef.current = currentSha
              if (!tryAutoReloadPending()) {
                setNewReleaseAvailable(true)
              }
            }
          }
        }
      } catch {
        // quiet ignore
      }
    }

    const handleResumeOrFocus = () => {
      if (document.hidden) return
      if (tryAutoReloadPending()) return
      void checkLiveVersion()
    }

    void checkLiveVersion()
    const timer = setInterval(checkLiveVersion, 25000)
    window.addEventListener('focus', handleResumeOrFocus)
    document.addEventListener('visibilitychange', handleResumeOrFocus)
    return () => {
      clearInterval(timer)
      window.removeEventListener('focus', handleResumeOrFocus)
      document.removeEventListener('visibilitychange', handleResumeOrFocus)
    }
  }, [isAuthenticated, tryAutoReloadPending])

  // Active selections
  const [activeProject, setActiveProject] = useState<Project | undefined>(
    undefined,
  )
  const [activeContact, setActiveContact] = useState<ChatContact | undefined>(
    undefined,
  )
  const [taskRouteError, setTaskRouteError] = useState('')
  const [taskLaunchError, setTaskLaunchError] = useState('')
  const [selectedTask, setSelectedTask] = useState<Task | null>(null)
  const [isSidePeekOpen, setIsSidePeekOpen] = useState(false)

  // Modals
  const [isCreateProjectOpen, setIsCreateProjectOpen] = useState(false)
  const [isCreateTaskOpen, setIsCreateTaskOpen] = useState(false)
  const [newFlow, setNewFlow] = useState<'contact' | null>(null)
  hasAppModalOpenRef.current =
    isCreateProjectOpen || isCreateTaskOpen || isSidePeekOpen || newFlow !== null

  useEffect(() => {
    if (!isAuthenticated || !pendingReleaseShaRef.current) return
    tryAutoReloadPending()
  }, [isAuthenticated, location.pathname, location.search, tryAutoReloadPending])
  const [contactRevision, setContactRevision] = useState(0)
  const [agentCreateRequested, setAgentCreateRequested] = useState(false)
  const openNew = (
    kind: 'message' | 'contact' | 'task' | 'project' | 'agent',
  ) => {
    setNewFlow(null)
    if (kind === 'message') navigate('/studio')
    else if (kind === 'task') setIsCreateTaskOpen(true)
    else if (kind === 'project') setIsCreateProjectOpen(true)
    else if (kind === 'agent') {
      navigate('/settings/agent')
      setAgentCreateRequested(true)
    } else setNewFlow(kind)
  }

  // Filters & Mobile
  const handleContactTabChange = useCallback(
    (tab: ContactFilterTab) => {
      const currentRaw = new URLSearchParams(location.search).get('tab')
      if (tab === contactTab && (tab !== 'discussion' || !currentRaw)) return
      const nextSearch = buildInboxTabSearch(location.search, tab)
      navigate(
        {
          pathname: location.pathname,
          search: nextSearch ? `?${nextSearch}` : '',
          hash: location.hash,
        },
        { state: location.state },
      )
    },
    [contactTab, location.hash, location.pathname, location.search, location.state, navigate],
  )
  const [contactSearch, setContactSearch] = useState('')
  const [isMobileChatActive, setIsMobileChatActive] = useState(false)

  // Chat is the default entry point.
  useEffect(() => {
    if (
      isAuthenticated &&
      (location.pathname === '/' ||
        location.pathname === '' ||
        location.pathname === '/login')
    ) {
      navigate('/chat', { replace: true })
    }
  }, [location.pathname, navigate, isAuthenticated])

  // Fetch Projects and Tasks
  const refreshProjects = useCallback(async () => {
    try {
      const data = await projectsApi.list()
      setProjects(previous => areProjectsEqual(previous, data) ? previous : data)
      setProjectsError('')
      setActiveProject(previous => {
        if (!previous) return undefined
        const next = data.find(project => project.id === previous.id) || previous
        if (previous.metadata && !next.metadata) {
          const merged = { ...next, metadata: previous.metadata }
          return isProjectEqual(previous, merged) ? previous : merged
        }
        return isProjectEqual(previous, next) ? previous : next
      })
    } catch (err) {
      setProjectsError(
        'Could not load projects. Check your connection and try again.',
      )
    } finally {
      setProjectsLoading(false)
    }
  }, [])

  const refreshTasks = useCallback(async () => {
    window.dispatchEvent(new Event('cuan:tasks-changed'))
  }, [])

  const refreshContacts = useCallback(async (tabOverride?: string) => {
    const tab = tabOverride || contactTabRef.current
    try {
      const { contacts: list, tabCounts, unreadTotal } = await chatApi.listContactsPage({ tab, limit: 50, projectId: inboxProjectFilterRef.current || undefined })
      if (tabCounts && Object.keys(tabCounts).length) setContactTabCounts(tabCounts)
      setInboxUnread(unreadTotal)
      setHasMoreContacts(list.length >= 50)
      setContacts(previous => {
        const prevMap = new Map<string, ChatContact>()
        for (const p of previous) {
          if (p.id) prevMap.set(p.id, p)
          if (p.conversation_id) prevMap.set(p.conversation_id, p)
        }
        const merged = list.map(c => {
          const id = c.conversation_id || c.id
          const prev = (c.id ? prevMap.get(c.id) : undefined) || (c.conversation_id ? prevMap.get(c.conversation_id) : undefined)
          const cachedSubstage = id ? getRoomActiveSubstage(id) : undefined
          const substage = resolveMergedSubstage(c, prev, cachedSubstage)
          if (id && c.active_substage !== undefined) {
            setRoomActiveSubstage(id, substage)
          }
          const cQueued = typeof c.queued_tasks === 'number' ? c.queued_tasks : Number(c.queued_tasks) || 0
          const prevQueued = typeof prev?.queued_tasks === 'number' ? prev.queued_tasks : Number(prev?.queued_tasks) || 0
          const queued = cQueued > 0
            ? cQueued
            : (prevQueued > 0 && (c.active_tasks || 0) === 0 && (c.review_tasks || 0) === 0 && (c.task_count || 0) > (c.done_tasks || 0) + (c.canceled_tasks || 0) ? prevQueued : cQueued)
          return {
            ...c,
            queued_tasks: queued,
            active_substage: substage,
          }
        })
        writeInboxContactsCache(userIdRef.current, merged, tab)
        return areContactsEqual(previous, merged) ? previous : merged
      })
      setContactsError('')
    } catch {
      if (contactsRef.current.length === 0) {
        setContactsError('Could not load contacts. Check your connection and try again.')
      }
    } finally { setContactsLoading(false) }
  }, [])

  const loadMoreContacts = useCallback(async () => {
    if (!hasMoreContacts) return
    try {
      const list = await chatApi.listContacts({ tab: contactTab, limit: 50, offset: contactsRef.current.length, projectId: inboxProjectFilter || undefined })
      if (list.length < 50) setHasMoreContacts(false)
      setContacts(previous => {
        const prevMap = new Map<string, ChatContact>()
        for (const p of previous) {
          if (p.id) prevMap.set(p.id, p)
          if (p.conversation_id) prevMap.set(p.conversation_id, p)
        }
        const merged = list.map(c => {
          const id = c.conversation_id || c.id
          const prev = (c.id ? prevMap.get(c.id) : undefined) || (c.conversation_id ? prevMap.get(c.conversation_id) : undefined)
          const cachedSubstage = id ? getRoomActiveSubstage(id) : undefined
          const substage = resolveMergedSubstage(c, prev, cachedSubstage)
          if (id && c.active_substage !== undefined) {
            setRoomActiveSubstage(id, substage)
          }
          const cQueued = typeof c.queued_tasks === 'number' ? c.queued_tasks : Number(c.queued_tasks) || 0
          const prevQueued = typeof prev?.queued_tasks === 'number' ? prev.queued_tasks : Number(prev?.queued_tasks) || 0
          const queued = cQueued > 0
            ? cQueued
            : (prevQueued > 0 && (c.active_tasks || 0) === 0 && (c.review_tasks || 0) === 0 && (c.task_count || 0) > (c.done_tasks || 0) + (c.canceled_tasks || 0) ? prevQueued : cQueued)
          return { ...c, queued_tasks: queued, active_substage: substage }
        })
        const existingIds = new Set(previous.map(p => p.id || p.conversation_id))
        const appended = merged.filter(c => !existingIds.has(c.id) && !existingIds.has(c.conversation_id))
        return [...previous, ...appended]
      })
    } catch {}
  }, [contactTab, hasMoreContacts])

  useEffect(() => {
    if (!isAuthenticated) return
    setHasMoreContacts(false)
    void refreshContacts(contactTab)
  }, [contactTab, inboxProjectFilter, isAuthenticated, refreshContacts])

  // Marking a conversation read/archived updates the server unread total; refresh
  // it so the sidebar badge reflects the change immediately.
  useEffect(() => {
    const onPrefs = (event: Event) => {
      const detail = (event as CustomEvent<{ kind?: string }>).detail
      if (detail?.kind === 'conversation') void refreshContacts()
    }
    window.addEventListener('cuan-item-preferences', onPrefs)
    return () => window.removeEventListener('cuan-item-preferences', onPrefs)
  }, [refreshContacts])

  useEffect(() => {
    const changed = (e?: Event) => {
      const custom = e as CustomEvent<{ roomId?: string; title?: string }> | undefined
      if (custom?.detail?.roomId && custom.detail.title) {
        const targetId = custom.detail.roomId
        const newTitle = custom.detail.title
        setContacts((prev) =>
          prev.map((c) => {
            if (
              c.conversation_id === targetId ||
              c.id === targetId ||
              c.id === 'topic_' + targetId
            ) {
              return { ...c, name: newTitle }
            }
            return c
          }),
        )
      }
      void refreshContacts()
    }
    const handleSubstage = (e?: Event) => {
      const custom = e as CustomEvent<{ roomId: string; substage?: string }> | undefined
      if (custom?.detail?.roomId) {
        const targetId = custom.detail.roomId
        const newSubstage = custom.detail.substage
        setContacts((prev) => {
          let changedAny = false
          const next = prev.map((c) => {
            if (
              c.conversation_id === targetId ||
              c.id === targetId ||
              c.id === 'topic_' + targetId
            ) {
              if (c.active_substage !== newSubstage) {
                changedAny = true
                return { ...c, active_substage: newSubstage }
              }
            }
            return c
          })
          if (changedAny) {
            writeInboxContactsCache(userIdRef.current, next, contactTabRef.current)
            return next
          }
          return prev
        })
      }
    }
    window.addEventListener('cuan-conversation-resolution', changed)
    window.addEventListener('cuan-conversation-updated', changed)
    window.addEventListener('cuan:task-substage-changed', handleSubstage)
    return () => {
      window.removeEventListener('cuan-conversation-resolution', changed)
      window.removeEventListener('cuan-conversation-updated', changed)
      window.removeEventListener('cuan:task-substage-changed', handleSubstage)
    }
  }, [refreshContacts])
  const refreshAgents = useCallback(async () => {
    try {
      const agents = await agentsApi.list()
      setAgentsError(false)
      setDirectoryAgents(previous => JSON.stringify(previous) === JSON.stringify(agents) ? previous : agents)
    } catch { setAgentsError(true) }
    finally { setAgentsLoaded(true) }
  }, [])

  useEffect(() => {
    if (!isAuthenticated) return
    void refreshProjects()
    void refreshAgents()
    const agentInterval = window.setInterval(() => { if (!document.hidden) void refreshAgents() }, 60000)
    return () => window.clearInterval(agentInterval)
  }, [isAuthenticated, refreshProjects, refreshAgents])

  useInboxContactsRefresh(isAuthenticated, refreshContacts)

  // Task/session completion must become visible without reopening the list.
  useEffect(() => {
    if (
      !isAuthenticated ||
      isTerminalSession ||
      currentTab !== 'projects'
    )
      return
    let refreshing = false
    const refresh = async () => {
      if (document.visibilityState !== 'visible' || refreshing) return
      refreshing = true
      try {
        await Promise.allSettled([refreshTasks(), ...(currentTab === 'projects' ? [refreshProjects()] : [])])
      } finally {
        refreshing = false
      }
    }
    void refresh()
    const timer = setInterval(() => void refresh(), 5000)
    const resume = () => void refresh()
    window.addEventListener('focus', resume)
    document.addEventListener('visibilitychange', resume)
    return () => {
      clearInterval(timer)
      window.removeEventListener('focus', resume)
      document.removeEventListener('visibilitychange', resume)
    }
  }, [isAuthenticated, currentTab, isTerminalSession, refreshTasks, refreshProjects])

  // Read the visible conversation directly from the URL. Back/forward and
  // responsive list mode cannot race against an effect restoring old selection.
  const wide = useMediaQuery('(min-width: 1200px)')
  const visibleContact = useMemo(() => {
    if (subParam && (rootSegment === 'inbox' || rootSegment === 'chat')) {
      const found = contacts.find(
        (c) =>
          c.conversation_id === subParam ||
          c.id === subParam ||
          c.id === 'contact_' + subParam ||
          c.id === 'topic_' + subParam ||
          c.id === 'cust_' + subParam ||
          c.name.toLowerCase() === subParam.toLowerCase(),
      )
      if (found) return found
      if (
        activeContact &&
        (activeContact.conversation_id === subParam ||
          activeContact.id === subParam ||
          activeContact.id === 'contact_' + subParam ||
          activeContact.id === 'topic_' + subParam ||
          activeContact.id === 'cust_' + subParam ||
          activeContact.name.toLowerCase() === subParam.toLowerCase())
      ) {
        return activeContact
      }
      // Fallback placeholder contact derived from subParam so deep-links directly render chat and load messages
      return {
        id: subParam,
        conversation_id: subParam,
        agent_id: subParam.startsWith('agent_') ? subParam : (subParam === 'cuan' ? 'agent_cuan' : undefined),
        name: subParam === 'cuan' || subParam === 'agent_cuan' ? 'Cuan' : 'Conversation',
        type: 'agent' as const,
        avatar: '',
        unread_count: 0,
        status: 'online' as const,
        updated_at: new Date().toISOString(),
      }
    }
    return wide && rootSegment === 'inbox'
      ? contacts.find((c) => c.id === activeContact?.id) || contacts[0]
      : undefined
  }, [subParam, rootSegment, contacts, wide, activeContact])

  // Listen for service worker notification click navigation events
  useEffect(() => {
    if (typeof navigator === 'undefined' || !('serviceWorker' in navigator)) return
    const handleSWMessage = (event: MessageEvent) => {
      if (event.data?.type === 'cuan:notification-click' && event.data?.href) {
        const target = event.data.href
        navigate(target)
        window.dispatchEvent(
          new CustomEvent('cuan:notification-navigate', { detail: { href: target } }),
        )
      }
    }
    navigator.serviceWorker.addEventListener('message', handleSWMessage)
    return () => {
      navigator.serviceWorker.removeEventListener('message', handleSWMessage)
    }
  }, [navigate])

  // URL drives the SidePeek so refresh/back/forward cannot leave a stale panel.
  const activeDetailTaskId = useMemo(() => {
    if (
      rootSegment === 'projects' &&
      pathSegments[2] === 'tasks' &&
      Boolean(pathSegments[3]) &&
      !isProjectTaskSession
    ) {
      return pathSegments[3]
    }
    return null
  }, [rootSegment, subParam, sessionRoute, pathSegments, isProjectTaskSession])

  useEffect(() => {
    let current = true
    setTaskRouteError('')
    if (!activeDetailTaskId) {
      setIsSidePeekOpen(false)
      if (rootSegment === 'tasks') setSelectedTask(null)
      return
    }
    if (!isAuthenticated) return
      tasksApi
        .get(activeDetailTaskId)
        .then((task) => {
          if (current) {
            setSelectedTask(task)
            setIsSidePeekOpen(true)
          }
        })
        .catch(() => {
          if (current) {
            setSelectedTask(null)
            setIsSidePeekOpen(false)
            setTaskRouteError('Task not found or unavailable.')
          }
        })
    return () => {
      current = false
    }
  }, [activeDetailTaskId, isAuthenticated, rootSegment])

  // Deep Link Synchronization: /projects/:projectId
  useEffect(() => {
    if (rootSegment === 'projects' && subParam) {
      let active = true
      const matched = projects.find((p) => p.id === subParam)
      if (matched && (!activeProject || activeProject.id !== subParam)) {
        setActiveProject(matched)
      }
      projectsApi.get(subParam).then((full) => {
        if (active && full) {
          setActiveProject(full)
        }
      }).catch(() => {})
      return () => {
        active = false
      }
    }
  }, [rootSegment, subParam, projects])

  useEffect(() => {
    if (rootSegment === 'projects' && subParam && pathSegments.length === 2)
      navigate(
        '/projects/' +
          encodeURIComponent(subParam) +
          '/tasks' +
          location.search,
        { replace: true, state: location.state },
      )
    if (rootSegment === 'projects' && subParam && pathSegments[2] === 'terminal')
      navigate(
        '/projects/' +
          encodeURIComponent(subParam) +
          '/tasks?terminal=open',
        { replace: true, state: { ...((location.state as object) || {}), openTerminal: true } },
      )
  }, [rootSegment, subParam, location.pathname, navigate])

  // Deep Link Synchronization & Backward Compatibility Aliases (S59-T3):
  // /chat -> /inbox (and /chat/:roomId -> /inbox/:roomId)
  // /account/contacts -> /contacts
  // /settings/schedules -> /schedules
  useEffect(() => {
    if (rootSegment === 'chat' && subParam) {
      navigate('/inbox/' + encodeURIComponent(subParam) + location.search + location.hash, {
        replace: true,
        state: location.state,
      })
    } else if (rootSegment === 'chat') {
      navigate('/inbox' + location.search + location.hash, {
        replace: true,
        state: location.state,
      })
    }
    if (
      (rootSegment === 'account' || rootSegment === 'settings') &&
      subParam === 'contacts'
    ) {
      navigate('/contacts' + location.search + location.hash, {
        replace: true,
        state: location.state,
      })
    }
    if (rootSegment === 'schedules') {
      navigate('/settings/schedules' + location.search + location.hash, {
        replace: true,
        state: location.state,
      })
    }
    if (rootSegment === 'agents' || rootSegment === 'agent') {
      navigate('/settings/agent' + location.search + location.hash, {
        replace: true,
        state: location.state,
      })
    }
    if (rootSegment === 'account' && ['general', 'team', 'ai-providers', 'memory', 'agent', 'agents', 'apps-skills', 'integrations', 'schedules'].includes(subParam)) {
      navigate('/settings/' + encodeURIComponent(subParam) + location.search + location.hash, {
        replace: true,
        state: location.state,
      })
    }
  }, [rootSegment, subParam, location.search, location.hash, location.state, navigate])

  // Compatibility redirect for saved /tasks links only. New navigation never
  // produces /tasks URLs: project tasks live under /projects/:pid/tasks/:tid,
  // room-only tasks open the Inbox work panel, and bare /tasks goes to /projects.
  useEffect(() => {
    if (rootSegment !== 'tasks' || !isAuthenticated) return
    if (!subParam) {
      navigate('/projects' + location.search + location.hash, { replace: true, state: location.state })
      return
    }
    let active = true
    const taskId = subParam
    const rest = pathSegments.slice(2).join('/')
    const params = new URLSearchParams(location.search)
    tasksApi
      .get(taskId)
      .then((task) => {
        if (!active) return
        const projectId = taskProjectId(task)
        if (projectId) {
          const target =
            `/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(task.id)}` +
            (rest ? '/' + rest : '') +
            location.search +
            location.hash
          navigate(target, { replace: true, state: location.state })
          return
        }
        const roomId = (task.source_room_id || '').trim()
        if (roomId) {
          params.set('work', task.id)
          if (rest.startsWith('sessions/') || params.get('terminal') === 'open') {
            params.set('work_view', 'terminal')
            params.delete('terminal')
          } else if (params.get('view') === 'detail' || params.get('view') === 'full') {
            params.set('work_view', 'details')
            params.delete('view')
          }
          navigate(`/inbox/${encodeURIComponent(roomId)}?${params.toString()}${location.hash}`, {
            replace: true,
            state: location.state,
          })
          return
        }
        navigate('/projects' + location.search + location.hash, { replace: true, state: location.state })
      })
      .catch(() => {
        if (active) navigate('/projects' + location.search + location.hash, { replace: true, state: location.state })
      })
    return () => {
      active = false
    }
  }, [rootSegment, subParam, isAuthenticated, pathSegments, location.search, location.hash, location.state, navigate])

  // Navigation handlers
  const handleSelectTab = (tab: AppTab) => {
    if ((tab as string) === 'studio') {
      navigate('/studio')
    } else if (tab === 'chat' || (tab as string) === 'studio' || tab === 'inbox') {
      navigate(
        activeContact
          ? `/inbox/${activeContact.conversation_id || activeContact.id}`
          : '/inbox',
      )
    } else if (tab === 'tasks') {
      navigate(selectedTask && isSidePeekOpen ? taskTargetUrl(selectedTask) : '/projects')
    } else if (tab === 'projects') {
      navigate(activeProject ? `/projects/${activeProject.id}` : '/projects')
    } else if (tab === 'schedules') {
      navigate('/settings/schedules')
    } else if (tab === 'contacts') {
      navigate('/contacts')
    } else if (tab === 'media') {
      navigate('/media')
    } else if (tab === 'agents') {
      navigate('/settings/agent')
    } else if (tab === 'team') {
      navigate('/settings/team')
    } else if (tab === 'skills') {
      navigate('/settings/apps-skills')
    } else if (tab === 'settings') {
      navigate('/settings')
    } else if (tab === 'account') {
      navigate('/account')
    } else {
      navigate(`/${tab}`)
    }
    if (tab !== 'inbox' && tab !== 'chat') {
      setIsMobileChatActive(false)
    }
  }

  const handleSelectContact = (c: ChatContact) => {
    setActiveContact(c)
    navigate(`/inbox/${c.conversation_id || c.id}${inboxTabOnlySearch(contactTab)}`)
  }

  const handleSelectTask = (t: Task) => {
    setTaskLaunchError('')
    setSelectedTask(t)
    setIsSidePeekOpen(false)
    const search = new URLSearchParams(location.search)
    search.delete('view')
    const suffix = search.toString() ? '?' + search.toString() : ''
    const returnTo = location.pathname.startsWith('/projects/')
      ? location.pathname + suffix
      : typeof location.state?.taskReturnTo === 'string'
        ? location.state.taskReturnTo
        : '/projects' + suffix
    const target = taskTargetUrl(t)
    navigate(target + (suffix ? (target.includes('?') ? '&' + suffix.slice(1) : suffix) : ''), {
      state: { taskReturnTo: returnTo },
    })
  }
  const handleCloseSidePeek = () => {
    setIsSidePeekOpen(false)
    setSelectedTask(null)
    void refreshTasks()
    const search = new URLSearchParams(location.search)
    search.delete('view')

    const taskReturn = location.state?.taskReturnTo
    if (
      typeof taskReturn === 'string' &&
      /^\/(?:tasks|projects\/[^/?#]+(?:\/tasks)?|inbox\/[^/?#]+)(?:\?[^#]*)?$/.test(
        taskReturn,
      ) &&
      !taskReturn.includes('view=')
    ) {
      navigate(taskReturn, { state: location.state })
      return
    }

    if (rootSegment === 'tasks' && subParam) {
      const target = location.state?.workspaceReturnTo
      navigate(
        typeof target === 'string' &&
          (target.startsWith('/tasks/' + encodeURIComponent(subParam)) ||
            new RegExp(
              '^/projects/[^/?#]+/tasks/' +
                encodeURIComponent(subParam) +
                '(?:/|$)',
            ).test(target)) &&
          !/[?&]view=/.test(target)
          ? target
          : (selectedTask && selectedTask.id === subParam
              ? taskTargetUrl(selectedTask) +
                (search.toString()
                  ? (taskTargetUrl(selectedTask).includes('?') ? '&' : '?') + search.toString()
                  : '')
              : '/projects' + (search.toString() ? '?' + search.toString() : '')),
        { state: location.state },
      )
      return
    }
    const fallback =
      '/projects' + (search.toString() ? '?' + search.toString() : '')
    const target = location.state?.taskReturnTo
    navigate(
      typeof target === 'string' &&
        /^\/(?:tasks|projects\/[^/?#]+(?:\/tasks)?|inbox\/[^/?#]+)(?:\?[^#]*)?$/.test(
          target,
        )
        ? target
        : fallback,
    )
  }

  // Handlers for Projects
  const handleCreateProject = async (data: {
    name: string
    project_type: ProjectType
    repo_url?: string
    github_token?: string
  }) => {
    const created = await projectsApi.create(data)
    await refreshProjects()
    setActiveProject(created)
    navigate(`/chat?project=${encodeURIComponent(created.id)}`)
  }

  const handleArchiveProject = async (id: string, isArchived: boolean) => {
    await projectsApi.archive(id, isArchived)
    await refreshProjects()
  }

  // Handlers for Tasks
  const handleCreateTask = async (
    data: CreateTaskRequest,
    startAgentId?: string,
  ) => {
    const created = await tasksApi.create(data)
    void refreshTasks()
    if (!startAgentId) {
      handleSelectTask(created)
      return
    }
    const payload = { request_id: crypto.randomUUID(), agent_id: startAgentId }
    try {
      localStorage.setItem(
        taskLaunchStorageKey(created.id),
        JSON.stringify(payload),
      )
    } catch {
      handleSelectTask(created)
      setTaskLaunchError(
        'Task saved. Browser storage is unavailable; enable it before starting a session.',
      )
      return
    }
    const next = new URLSearchParams(location.search)
    next.delete('view')
    const suffix = next.toString() ? '?' + next.toString() : ''
    const returnTo = location.pathname.startsWith('/projects/')
      ? location.pathname + suffix
      : '/projects' + suffix
    setIsSidePeekOpen(false)
    setSelectedTask(null)
    const startTarget = taskProjectId(created)
      ? `${taskTargetUrl(created)}/sessions/start`
      : taskTerminalUrl(created)
    navigate(startTarget + (suffix ? (startTarget.includes('?') ? '&' + suffix.slice(1) : suffix) : ''), {
      state: { taskReturnTo: returnTo, startRequestId: payload.request_id },
    })
  }

  const handleUpdateTask = async (taskId: string, updates: Partial<Task>) => {
    await tasksApi.update(taskId, updates)
    await refreshTasks()
    if (selectedTask?.id === taskId) {
      setSelectedTask((prev) => (prev ? { ...prev, ...updates } : null))
    }
  }

  const handleDeleteTask = async (taskId: string) => {
    await tasksApi.delete(taskId)
    await refreshTasks()
    handleCloseSidePeek()
  }

  useEffect(() => {
    const handleTaskDeleted = () => {
      void refreshTasks()
    }
    window.addEventListener('cuan:task-deleted', handleTaskDeleted)
    return () => {
      window.removeEventListener('cuan:task-deleted', handleTaskDeleted)
    }
  }, [refreshTasks])

  const handleRunAgent = async (_taskId: string) => {
    await refreshTasks()
  }

  if (rootSegment === 'invite' && subParam === 'accept') {
    return (
      <Suspense fallback={<ViewFallback />}>
        <AcceptInvitePage />
      </Suspense>
    )
  }

  if (rootSegment === 'landing' || rootSegment === 'about') {
    return (
      <Suspense fallback={<ViewFallback />}>
        <LoginScreen />
      </Suspense>
    )
  }

  if (authLoading) {
    return (
      <div className="h-dvh w-screen flex items-center justify-center bg-background">
        <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
      </div>
    )
  }

  const headerProject =
    currentTab === 'projects' && subParam
      ? projects.find((p) => p.id === subParam)
      : undefined
  const projectDetail = currentTab === 'projects' && !!subParam
  const projectSubSection = projectDetail ? pathSegments[2] : ''
  const projectSubTitles: Record<string, string> = {
    repository: 'Repository',
    environment: 'Environment',
    deployments: 'Deployments',
    activity: 'Activity',
    settings: 'Settings',
  }
  const projectSettings = projectDetail && projectSubSection !== 'tasks'
  const settingTitles: Record<string, string> = {
    agent: 'Assistant & AI Brain',
    'apps-skills': 'Apps & Skills',
    team: 'Team',
    agents: 'Assistant & AI Brain',
    'ai-providers': 'Assistant & AI Brain',
    memory: 'Agent Memory',
    integrations: 'Integrations',
    secrets: 'Secrets',
    appearance: 'Appearance',
    profile: 'Profile',
    notifications: 'Notifications',
    contacts: 'Contacts',
    general: 'General',
    schedules: 'Schedules',
  }
  const integrationSubTitles: Record<string, string> = {
    'live-chat': 'Live Chat',
    github: 'GitHub',
    resend: 'Resend Email',
    instabox: 'Instabox',
  }
  const isAccountOrSettings = currentTab === 'settings' || currentTab === 'account'
  const isAiBrainsPage =
    isAccountOrSettings &&
    (subParam === 'agent' ||
      subParam === 'agents' ||
      subParam === 'ai-providers') &&
    new URLSearchParams(location.search).get('tab') !== 'assistant'
  const settingsDetail = isAccountOrSettings && !!settingTitles[subParam]
  const headerTitle = projectDetail
    ? projectSettings
      ? projectSubTitles[projectSubSection] || 'Settings'
      : headerProject?.name || 'Project'
    : settingsDetail
      ? integrationSubTitles[pathSegments[2]] || settingTitles[subParam]
      : currentTab === 'account'
        ? 'Account'
        : currentTab === 'studio'
          ? 'New work'
          : undefined
  const headerBreadcrumbs = projectDetail
    ? [
        { label: 'Projects', to: '/projects' },
        ...(projectSettings && headerProject
          ? [
              {
                label: headerProject.name,
                to: `/projects/${encodeURIComponent(headerProject.id)}`,
              },
            ]
          : []),
      ]
    : settingsDetail
      ? [
          {
            label: currentTab === 'account' ? 'Account' : 'Settings',
            to: currentTab === 'account' ? '/account' : '/settings',
          },
          ...(integrationSubTitles[pathSegments[2]]
            ? [{ label: 'Integrations', to: '/settings/integrations' }]
            : []),
        ]
      : []

  // 2. Unauthenticated: Auth Gatekeeper
  if (!isAuthenticated) {
    return (
      <Suspense fallback={<ViewFallback />}>
        <LoginScreen />
      </Suspense>
    )
  }

  // 2b. Detached Popout Window Mode: Minimal full-viewport terminal without navigation chrome
  const isPopout = new URLSearchParams(location.search).get('popout') === 'true'
  if (isPopout && isTerminalSession) {
    const targetTaskId = sessionRoute ? subParam : pathSegments[3]
    const targetSessionId = sessionRoute ? (pathSegments[3] || 'latest') : (pathSegments[5] || 'latest')
    return (
      <Suspense fallback={<ViewFallback />}>
        <main className="h-screen w-screen overflow-hidden bg-background text-foreground flex flex-col">
          <TaskSessionPage
            key={targetTaskId}
            taskId={targetTaskId}
            sessionId={targetSessionId}
            isPopout={true}
          />
        </main>
      </Suspense>
    )
  }

  // 3. Authenticated: Sidebar-09 App Shell
  return (
    <>
      <AppShell
        currentTab={currentTab}
        headerActions={
          currentTab === 'notifications' ? (
            <NotificationsActions />
          ) : isAiBrainsPage && isOwner ? (
            <IconButton
              id="header-add-brain"
              label={t('Add brain')}
              onClick={() => setAgentCreateRequested(true)}
            >
              <Plus aria-hidden="true" />
            </IconButton>
          ) : undefined
        }
        secondaryNavigation={
          currentTab === 'notifications' ? (
            <NotificationsNavigation />
          ) : undefined
        }
        pageTitle={isTerminalSession ? 'Task session' : headerTitle}
        pageTitleIsContent={
          projectDetail && !!headerProject
        }
        breadcrumbs={headerBreadcrumbs}
        inboxUnread={inboxUnread}
        onSelectTab={handleSelectTab}
        newAction={
          currentTab === 'notifications' ||
          projectDetail ||
          (currentTab === 'inbox' && (!!subParam || isMobileChatActive)) ||
          (currentTab === 'contacts' && (!!new URLSearchParams(location.search).get('contact') || new URLSearchParams(location.search).get('view') === 'broadcast')) ||
          ((currentTab === 'settings' || currentTab === 'account') && subParam !== 'contacts') ||
          (currentTab === 'account' && subParam === 'contacts' && (!!new URLSearchParams(location.search).get('contact') || new URLSearchParams(location.search).get('view') === 'broadcast'))
            ? undefined
            : {
                label:
                  currentTab === 'inbox' || currentTab === 'chat'
                    ? 'New message'
                    : currentTab === 'contacts' || (currentTab === 'account' && subParam === 'contacts')
                      ? 'New contact'
                      : currentTab === 'tasks' || projectDetail
                        ? 'New task'
                        : currentTab === 'projects'
                          ? 'New project'
                          : 'New message',
                onClick: () =>
                  openNew(
                    currentTab === 'inbox' || currentTab === 'chat'
                      ? 'message'
                      : currentTab === 'contacts' || (currentTab === 'account' && subParam === 'contacts')
                        ? 'contact'
                        : currentTab === 'tasks' || projectDetail
                          ? 'task'
                          : currentTab === 'projects'
                            ? 'project'
                            : 'message',
                  ),
              }
        }
        contentHeader={
          (currentTab === 'projects' && (!subParam || !!headerProject)) ||
          currentTab === 'contacts' ||
          ((currentTab === 'settings' || currentTab === 'account') && subParam === 'contacts')
        }
        projectWorkspace={currentTab === 'projects' && !isProjectTaskSession}
        sessionWorkspace={isTerminalSession}
        hideBottomNav={
          isTerminalSession || (currentTab === 'inbox' && isMobileChatActive)
        }
        inboxSubPanel={
          <InboxSubPanel
            contacts={contacts}
            onNewMessage={() => openNew('message')}
            onNewStudio={() => {
              setActiveContact(undefined)
              navigate('/studio')
            }}
            agents={directoryAgents}
            loading={contactsLoading}
            error={contactsError}
            onRetry={refreshContacts}
            activeContactId={visibleContact?.id}
            onSelectContact={handleSelectContact}
            selectedTab={contactTab}
            onTabChange={handleContactTabChange}
            hasMore={hasMoreContacts}
            onLoadMore={loadMoreContacts}
            tabCounts={contactTabCounts}
            projects={projects}
            projectFilter={inboxProjectFilter}
            onProjectFilterChange={setInboxProjectFilter}
            searchQuery={contactSearch}
            onSearchChange={setContactSearch}
          />
        }
      >
        <Suspense fallback={<ViewFallback />}>
          {currentTab === 'notifications' && <NotificationsView />}
          {currentTab === 'studio' && (
            <div className="h-full flex-1 overflow-y-auto px-3 py-6 sm:px-6 md:px-8 bg-background">
              <StudioView
                onAccepted={() => void refreshContacts()}
                onConversationCreated={(id, opts) =>
                  navigate('/inbox/' + encodeURIComponent(id) + (opts?.terminalMode ? '?mode=terminal' : ''))
                }
                agentSetup={
                  !agentsLoaded ? 'loading' : agentsError ? 'error' :
                  directoryAgents.some((a) => a.enabled !== false && a.status !== 'inactive')
                    ? 'ready' : 'needed'
                }
                firstGoal={!projectsLoading && !projectsError && projects.filter(isSelectableProject).every(project => project.task_progress?.total === 0)}
                hasProject={
                  projectsLoading || !!projectsError ||
                  projects.some(isSelectableProject)
                }
                onAgentConnected={() => void refreshContacts()}
                onCreateProject={() => setIsCreateProjectOpen(true)}
                onRetrySetup={() => void refreshContacts()}
                checkRuntime={!directoryAgents.some((a) =>
                  a.enabled !== false && a.status !== 'inactive' &&
                  ['codex', 'claude'].includes(a.harness || a.provider || '')
                )}
                autoFocus={true}
                projects={projects.filter(isSelectableProject)}
              />
            </div>
          )}
          {currentTab === 'chat' && (
            <InboxView
              contacts={contacts}
              agents={directoryAgents}
              loading={contactsLoading}
              error={contactsError}
              onRetry={refreshContacts}
              activeContact={visibleContact}
              onSelectContact={handleSelectContact}
              onNewMessage={() => openNew('message')}
              onNewStudio={() => {
                setActiveContact(undefined)
                navigate('/studio')
              }}
              onContactUpdated={refreshContacts}
              contactTab={contactTab}
              onContactTabChange={handleContactTabChange}
              hasMore={hasMoreContacts}
              onLoadMore={loadMoreContacts}
              tabCounts={contactTabCounts}
              projects={projects}
              projectFilter={inboxProjectFilter}
              onProjectFilterChange={setInboxProjectFilter}
              contactSearch={contactSearch}
              onContactSearchChange={setContactSearch}
              onBackToContacts={() => {
                setActiveContact(undefined)
                navigate('/inbox' + inboxTabOnlySearch(contactTab))
              }}
              onMobileChatActiveChange={setIsMobileChatActive}
              initialMode="studio"
              checkRuntime={!directoryAgents.some((a) =>
                a.enabled !== false && a.status !== 'inactive' &&
                ['codex', 'claude'].includes(a.harness || a.provider || '')
              )}
              agentSetup={
                !agentsLoaded ? 'loading' : agentsError ? 'error' :
                directoryAgents.some((a) => a.enabled !== false && a.status !== 'inactive')
                  ? 'ready' : 'needed'
              }
              firstGoal={!projectsLoading && !projectsError && projects.every(project => project.task_progress?.total === 0)}
              hasProject={
                projectsLoading || !!projectsError ||
                projects.some((p) => !isSystemProjectId(p.id) || !!p.repo_url)
              }
              onAgentConnected={() => void refreshContacts()}
              onCreateProject={() => setIsCreateProjectOpen(true)}
              onRetrySetup={() => void refreshContacts()}
            />
          )}
          {/* 1. Messenger View — Inbox */}
          {currentTab === 'inbox' && (
            <InboxView
              contacts={contacts}
              agents={directoryAgents}
              loading={contactsLoading}
              error={contactsError}
              onRetry={refreshContacts}
              activeContact={visibleContact}
              onSelectContact={handleSelectContact}
              onNewMessage={() => openNew('message')}
              onNewStudio={() => {
                setActiveContact(undefined)
                navigate('/studio')
              }}
              onContactUpdated={refreshContacts}
              contactTab={contactTab}
              onContactTabChange={handleContactTabChange}
              hasMore={hasMoreContacts}
              onLoadMore={loadMoreContacts}
              tabCounts={contactTabCounts}
              projects={projects}
              projectFilter={inboxProjectFilter}
              onProjectFilterChange={setInboxProjectFilter}
              contactSearch={contactSearch}
              onContactSearchChange={setContactSearch}
              onBackToContacts={() => {
                setActiveContact(undefined)
                navigate('/inbox' + inboxTabOnlySearch(contactTab))
              }}
              onMobileChatActiveChange={setIsMobileChatActive}
              initialMode={visibleContact ? 'chat' : 'studio'}
              checkRuntime={!directoryAgents.some((a) =>
                a.enabled !== false && a.status !== 'inactive' &&
                ['codex', 'claude'].includes(a.harness || a.provider || '')
              )}
              agentSetup={
                !agentsLoaded ? 'loading' : agentsError ? 'error' :
                directoryAgents.some((a) => a.enabled !== false && a.status !== 'inactive')
                  ? 'ready' : 'needed'
              }
              firstGoal={!projectsLoading && !projectsError && projects.every(project => project.task_progress?.total === 0)}
              hasProject={
                projectsLoading || !!projectsError ||
                projects.some((p) => !isSystemProjectId(p.id) || !!p.repo_url)
              }
              onAgentConnected={() => void refreshContacts()}
              onCreateProject={() => setIsCreateProjectOpen(true)}
              onRetrySetup={() => void refreshContacts()}
            />
          )}

          {/* 2. Contacts View */}
          {(currentTab === 'contacts' ||
            ((currentTab === 'settings' || currentTab === 'account') &&
              subParam === 'contacts')) && (
            <ContactsView refreshKey={contactRevision} onNewContact={() => openNew('contact')} />
          )}
          {currentTab === 'media' && <MediaView />}
          {sessionRoute && pathSegments[3] === 'start' && (
            <TaskStartingPage key={subParam} taskId={subParam} />
          )}
          {sessionRoute && pathSegments[3] !== 'start' && (
            <TaskSessionPage
              key={subParam}
              taskId={subParam}
              sessionId={pathSegments[3] || 'latest'}
            />
          )}
          {currentTab === 'tasks' && !sessionRoute && taskRouteError && (
            <p role="alert" className="mb-3 text-sm text-destructive">
              {taskRouteError}
            </p>
          )}

          {/* 3. Projects Workspace & Repositories */}
          {currentTab === 'projects' &&
            (subParam && activeProject?.id !== subParam ? (
              <section className="page-content space-y-4">
                {projectsLoading ? (
                  <p role="status">Loading projects…</p>
                ) : (
                  <>
                    <p role="alert">
                      {projectsError || 'Project not found or unavailable.'}
                    </p>
                    <button
                      className="action-secondary"
                      onClick={() => {
                        void refreshProjects()
                      }}
                    >
                      Try again
                    </button>
                    <Link to="/projects" className="action-secondary">
                      All projects
                    </Link>
                  </>
                )}
              </section>
            ) : subParam && activeProject?.id === subParam ? (
              pathSegments[2] !== 'tasks' && pathSegments[2] !== 'activity' && pathSegments[2] !== 'deployments' && pathSegments[2] !== 'access' ? (
                <ProjectsWorkspace
                  onNewProject={() => openNew('project')}
                  projects={projects}
                  project={activeProject}
                  loading={projectsLoading}
                  error={projectsError}
                  onRetry={() => void refreshProjects()}
                  onArchiveProject={handleArchiveProject}
                  settingsContent={<SettingsView
                    key={activeProject.id}
                    activeProject={activeProject}
                    embeddedProject
                    onProjectUpdated={refreshProjects}
                    onDeleteProject={async (id) => {
                      await projectsApi.archive(id, true)
                      await refreshProjects()
                    }}
                  />}
                />
              ) : (
                <ProjectsWorkspace
                  onNewProject={() => openNew('project')}
                  projects={projects}
                  onArchiveProject={handleArchiveProject}
                  onNewTask={() => openNew('task')}
                  project={activeProject}
                  taskId={
                    pathSegments[2] === 'tasks' ? pathSegments[3] : undefined
                  }
                  sessionId={
                    pathSegments[4] === 'sessions' ? pathSegments[5] : undefined
                  }
                  loading={projectsLoading}
                  error={projectsError}
                  onRetry={() => void refreshTasks()}
                />
              )
            ) : (
              <ProjectsWorkspace
                  onNewProject={() => openNew('project')}
                projects={projects}
                loading={projectsLoading}
                error={projectsError}
                onRetry={() => {
                  void refreshProjects()
                  void refreshTasks()
                }}
                onArchiveProject={handleArchiveProject}
              />
            ))}

          {/* 4. Schedules Hub (Standalone fallback for /schedules) */}
          {currentTab === 'schedules' && (
            <SchedulesView />
          )}

          {/* 5. Settings / Account Configuration (Consolidated hub including /settings/schedules) */}
        {(currentTab === 'settings' || currentTab === 'account') &&
          subParam !== 'contacts' && (
            <div className="min-h-full">
                <SettingsView
                  projects={projects}
                  createAgentRequested={agentCreateRequested}
                  onCreateAgentHandled={() => setAgentCreateRequested(false)}
                  onAgentAdded={refreshContacts}
                  onDeleteProject={async (id) => {
                    await projectsApi.archive(id, true)
                    await refreshProjects()
                  }}
                />
              </div>
            )}
        </Suspense>
      </AppShell>

      {/* Modals & Drawers wrapped in Suspense */}
      <Suspense fallback={null}>
        <NewContactDialog
          open={newFlow === 'contact'}
          onClose={() => setNewFlow(null)}
          onCreated={(contact) => {
            setNewFlow(null)
            setContactRevision((n) => n + 1)
            const target = location.pathname.startsWith('/account')
              ? '/account/contacts?contact=' + encodeURIComponent(contact.id)
              : '/contacts?contact=' + encodeURIComponent(contact.id)
            navigate(target)
            void refreshContacts()
          }}
        />

        <CreateProjectModal
          isOpen={isCreateProjectOpen}
          onClose={() => setIsCreateProjectOpen(false)}
          onSubmit={handleCreateProject}
        />

        <CreateTaskModal
          isOpen={isCreateTaskOpen}
          projects={projects.filter((project) => !project.is_archived)}
          activeProjectId={projectDetail ? subParam : undefined}
          onClose={() => setIsCreateTaskOpen(false)}
          onSubmit={handleCreateTask}
        />

        <TaskSidePeek
          initialError={taskLaunchError}
          task={selectedTask}
          projects={projects}
          isOpen={isSidePeekOpen}
          onClose={handleCloseSidePeek}
          onUpdate={handleUpdateTask}
          onDelete={handleDeleteTask}
          onRunAgent={handleRunAgent}
        />
      </Suspense>

      {newReleaseAvailable && (
        <aside
          role="status"
          aria-live="polite"
          className="fixed bottom-20 md:bottom-6 right-4 md:right-6 z-50 flex items-center gap-2.5 pl-3.5 pr-2 py-1.5 rounded-full bg-secondary/95 backdrop-blur border border-border/40 shadow-sm text-xs text-foreground transition-all animate-in fade-in slide-in-from-bottom-2"
        >
          <span className="flex h-2 w-2 rounded-full bg-emerald-500" />
          <span className="font-normal text-muted-foreground">{t('Versi baru aktif')}</span>
          <Button
            type="button"
            size="sm"
            variant="default"
            disabled={reloadingRelease}
            onClick={() => {
              triggerReleaseReload()
            }}
            className="h-8 px-3 text-xs shadow-none"
          >
            {reloadingRelease && <Loader2 className="h-3 w-3 animate-spin" />}
            {reloadingRelease ? t('Memuat ulang...') : t('Muat Ulang')}
          </Button>
        </aside>
      )}
    </>
  )
}

export default App
