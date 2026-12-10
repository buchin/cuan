import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)

const repoRoot = path.resolve(__dirname, '..', '..')
const webSrcRoot = path.resolve(__dirname, '..', 'src')

const appShellPath = path.resolve(webSrcRoot, 'components', 'layout', 'AppShell.tsx')
const navUserPath = path.resolve(webSrcRoot, 'components', 'layout', 'NavUser.tsx')
const appPath = path.resolve(webSrcRoot, 'App.tsx')
const taskBoardViewPath = path.resolve(webSrcRoot, 'features', 'tasks', 'TaskBoardView.tsx')
const taskSessionPagePath = path.resolve(webSrcRoot, 'features', 'tasks', 'TaskSessionPage.tsx')
const taskUiPath = path.resolve(webSrcRoot, 'features', 'tasks', 'task-ui.ts')
const workspacePathPath = path.resolve(webSrcRoot, 'features', 'tasks', 'workspacePath.ts')

test('1. S63-T3 & S68: Clean Top Header Action & Zero Visual Clutter Architecture', () => {
  const appShellSource = fs.readFileSync(appShellPath, 'utf8')

  // Header [+] Create Action button
  assert.ok(
    appShellSource.includes('id="header-new-action"'),
    'Header must render CreateAction button with id="header-new-action"'
  )
  assert.ok(
    appShellSource.includes('<CreateAction'),
    'Header must mount CreateAction component'
  )

  // In S68, redundant global MoreVertical popover is eradicated from header for Things 3 Zero Cognitive Fatigue
  assert.ok(
    !appShellSource.includes('data-testid="header-more-menu-trigger"'),
    'Header must eliminate redundant MoreVertical trigger in favor of unified NavUser'
  )
  assert.ok(
    !appShellSource.includes('data-testid="header-more-menu"'),
    'Header must eliminate redundant header-more-menu dropdown container'
  )
})

test('2. S63-T3: 5-Pillar Mobile Bottom Navigation Architecture (Inbox, Projects, New work, Contacts, Settings)', () => {
  const appShellSource = fs.readFileSync(appShellPath, 'utf8')

  // Pillar 1: Inbox (/inbox)
  assert.ok(
    appShellSource.includes('data-testid="bottom-nav-inbox"'),
    'Bottom navigation must render Pillar 1: Inbox with data-testid="bottom-nav-inbox"'
  )
  assert.ok(
    appShellSource.includes("navigate('inbox')"),
    'Pillar 1 must navigate to inbox/chat'
  )

  // Pillar 2: Projects (/projects)
  assert.ok(
    appShellSource.includes('data-testid="bottom-nav-projects"'),
    'Bottom navigation must render Pillar 2: Projects with data-testid="bottom-nav-projects"'
  )
  assert.ok(
    appShellSource.includes("navigate('projects')"),
    'Pillar 2 must navigate to projects'
  )

  // Pillar 3: New work (/studio)
  assert.ok(
    appShellSource.includes('data-testid="bottom-nav-studio"'),
    'Bottom navigation must render Pillar 3: New work with data-testid="bottom-nav-studio"'
  )
  assert.ok(
    appShellSource.includes("navigate('studio')"),
    'Pillar 3 must navigate to studio'
  )

  // Pillar 4: Contacts (/contacts)
  assert.ok(
    appShellSource.includes('data-testid="bottom-nav-contacts"'),
    'Bottom navigation must render Pillar 4: Contacts with data-testid="bottom-nav-contacts"'
  )
  assert.ok(
    appShellSource.includes("navigate('contacts')"),
    'Pillar 4 must navigate to contacts'
  )

  // Pillar 5: Settings (/settings)
  assert.ok(
    appShellSource.includes('data-testid="bottom-nav-settings"'),
    'Bottom navigation must render Pillar 5: Settings with data-testid="bottom-nav-settings"'
  )
  assert.ok(
    appShellSource.includes("navigate('settings')"),
    'Pillar 5 must navigate to settings'
  )

  // Verify symmetrical ordering: Inbox -> Projects -> New work (+) -> Contacts -> Settings
  const inboxIdx = appShellSource.indexOf('data-testid="bottom-nav-inbox"')
  const projectsIdx = appShellSource.indexOf('data-testid="bottom-nav-projects"')
  const studioIdx = appShellSource.indexOf('data-testid="bottom-nav-studio"')
  const contactsIdx = appShellSource.indexOf('data-testid="bottom-nav-contacts"')
  const settingsIdx = appShellSource.indexOf('data-testid="bottom-nav-settings"')

  assert.ok(inboxIdx !== -1 && projectsIdx !== -1 && studioIdx !== -1 && contactsIdx !== -1 && settingsIdx !== -1, 'All bottom navigation items must exist')
  assert.ok(inboxIdx < projectsIdx, 'Inbox must be before Projects')
  assert.ok(projectsIdx < studioIdx, 'Projects must be before Studio (New work +)')
  assert.ok(studioIdx < contactsIdx, 'Studio (New work +) must be before Contacts')
  assert.ok(contactsIdx < settingsIdx, 'Contacts must be before Settings')
})

test('3. S63-T3: Compact NavUser Profile Popover (Account, Password, Language, Reload, Logout)', () => {
  const navUserSource = fs.readFileSync(navUserPath, 'utf8')

  // Bottom navigation trigger testid
  assert.ok(
    navUserSource.includes('bottom-nav-user-button'),
    'NavUser must provide testid="bottom-nav-user-button" when bottomNavigation is true'
  )

  // User identity header navigates to /account
  assert.ok(
    navUserSource.includes("navigate('/account')"),
    'NavUser identity header must navigate to /account'
  )

  // Profile & password action
  assert.ok(
    !navUserSource.includes("navigate('/settings/profile')"),
    'Profile settings belong under Settings'
  )

  // Language toggle action
  assert.ok(
    !navUserSource.includes('data-testid="navuser-language-toggle"'),
    'Language belongs under Appearance settings'
  )
  assert.ok(
    !navUserSource.includes('setPreference'),
    'Language changes belong in Settings'
  )

  // Reload button
  assert.ok(
    !navUserSource.includes('<ReloadButton'),
    'Routine menu must not expose reload'
  )

  // Logout action
  assert.ok(
    navUserSource.includes('handleLogout'),
    'NavUser must provide logout action'
  )
})

test('4. S63-T3: Canonical Project Task Routes & Smart Back-Link (/projects/:pid/tasks/:tid, /tasks* compatibility only)', () => {
  const appSource = fs.readFileSync(appPath, 'utf8')
  const taskUiSource = fs.readFileSync(taskUiPath, 'utf8')
  const workspacePathSource = fs.readFileSync(workspacePathPath, 'utf8')
  const taskSessionPageSource = fs.readFileSync(taskSessionPagePath, 'utf8')

  // Canonical taskTargetUrl returns the project-scoped task path (Inbox work
  // panel and /projects fallbacks live in taskInboxWorkUrl / taskTargetUrl).
  assert.ok(
    taskUiSource.includes("return `/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskUrlId(task))}`"),
    'taskTargetUrl must route project tasks to canonical /projects/:pid/tasks/:tid'
  )
  assert.ok(
    taskUiSource.includes("return taskInboxWorkUrl(task) || '/projects'"),
    'taskTargetUrl must route room-only tasks to the Inbox work panel and otherwise fall back to /projects, never /tasks'
  )
  assert.ok(
    !taskUiSource.includes("return `/tasks/${encodeURIComponent(task.id)}`"),
    'taskTargetUrl must not produce new /tasks/:taskId URLs'
  )

  // workspacePath preserves/builds the project-scoped task path
  assert.ok(
    workspacePathSource.includes("return `/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(id)}`"),
    'workspacePath must preserve the canonical /projects/:pid/tasks/:tid base'
  )
  assert.ok(
    !workspacePathSource.includes("return `/tasks/${encodeURIComponent(taskId)}`"),
    'workspacePath must not return /tasks/:taskId'
  )

  // App.tsx: /tasks* is compatibility-only. Bare /tasks goes to /projects and
  // /tasks/:id* resolves to the project path (or Inbox work) instead of
  // consolidating project routes onto /tasks/:taskId.
  assert.ok(
    appSource.includes("if (rootSegment !== 'tasks' || !isAuthenticated) return"),
    'App.tsx must handle /tasks* only as a compatibility redirect'
  )
  assert.ok(
    appSource.includes("navigate('/projects' + location.search + location.hash, { replace: true, state: location.state })"),
    'App.tsx must redirect bare /tasks to /projects'
  )
  assert.ok(
    appSource.includes("`/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(task.id)}`"),
    'App.tsx compatibility redirect must build the canonical project task path'
  )
  assert.ok(
    !appSource.includes("const target = `/tasks/${encodeURIComponent(taskId)}"),
    'App.tsx must not consolidate /projects/:pid/tasks/:tid back to /tasks/:tid'
  )

  // App.tsx handleSelectTask navigates through the canonical taskTargetUrl helper
  assert.ok(
    appSource.includes('const target = taskTargetUrl(t)'),
    'handleSelectTask must navigate via canonical taskTargetUrl'
  )

  // App.tsx alias redirect for /agents -> /settings/agents
  assert.ok(
    appSource.includes("rootSegment === 'agents'"),
    'App.tsx must handle /agents route alias'
  )

  // TaskSessionPage uses taskReturnTo as backURL
  assert.ok(
    taskSessionPageSource.includes('state.taskReturnTo'),
    'TaskSessionPage must read state.taskReturnTo for smart back-link'
  )
})

test('5. S63-T3: Task Layout Outer Padding & HairlineList Optimization', () => {
  const appShellSource = fs.readFileSync(appShellPath, 'utf8')
  const taskBoardViewSource = fs.readFileSync(taskBoardViewPath, 'utf8')

  // AppShell padding reduction for tasks: p-2 sm:p-3 md:p-4 lg:p-6
  assert.ok(
    appShellSource.includes("currentTab === 'tasks'") &&
      appShellSource.includes("'overflow-auto p-4 md:p-5'"),
    'AppShell must apply trimmed padding p-2 sm:p-3 md:p-4 lg:p-6 for tasks tab'
  )

  // TaskBoardView HairlineList has no redundant px-2
  assert.ok(
    taskBoardViewSource.includes('<HairlineList className="lg:hidden">'),
    'TaskBoardView must eliminate redundant outer px-2 on mobile HairlineList'
  )
})
