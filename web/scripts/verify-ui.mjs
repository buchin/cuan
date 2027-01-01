import fs from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { preview } from 'vite'
import { runMermaidChecks } from './mermaid-browser-checks.mjs'
import {
  captureNamesForAreas,
  mermaidCaptureNamesForAreas,
  selectVisualAreas,
  workflowCaptureNamesForAreas,
  VISUAL_AREAS,
  VISUAL_RECEIPT_BUDGET,
} from './ui-visual-areas.mjs'

const COMPONENTS_BY_AREA = {
  diagrams: [
    'web/src/features/inbox/ChatMarkdown.tsx',
    'web/src/components/ui/MarkdownViewer.tsx',
    'web/src/components/ui/MermaidDiagram.tsx',
    'web/src/components/dialogs/FilePreviewModal.tsx',
  ],
  inbox: [
    'web/src/features/inbox/InboxView.tsx',
    'web/src/features/inbox/InboxActivity.tsx',
    'web/src/features/inbox/ComposerTasks.tsx',
    'web/src/features/inbox/InboxWorkPanel.tsx',
    'web/src/features/inbox/RoomCard.tsx',
    'web/src/features/inbox/PromptChoiceChips.tsx',
  ],
  'inbox-activity': [
    'web/src/features/inbox/InboxActivity.tsx',
  ],
  'inbox-tabs': [
    'web/src/features/inbox/conversation-workflow.ts',
    'web/src/features/inbox/conversation-status.ts',
  ],
  'inbox-terminal': [
    'web/src/features/inbox/InboxTerminalShortcut.tsx',
  ],
  'task-completion': [
    'web/src/features/inbox/TaskCompletionCard.tsx',
  ],
  session: [
    'web/src/features/tasks/TaskSessionPage.tsx',
    'web/src/features/tasks/TaskTerminal.tsx',
    'web/src/components/ui/StatusDot.tsx',
  ],
  studio: ['web/src/features/inbox/StudioView.tsx', 'web/src/features/inbox/StudioProjectSelector.tsx'],
  settings: [
    'web/src/features/settings/SettingsView.tsx',
    'web/src/features/settings/IntegrationOverview.tsx',
    'web/src/features/settings/AppsSkillsView.tsx',
    'web/src/features/agents/AgentSettingsView.tsx',
    'web/src/features/team/EditAgentModal.tsx',
  ],
  'project-access': [
    'web/src/features/settings/ProjectResourceAccess.tsx',
    'web/src/features/settings/ProjectSettings.tsx',
    'web/src/api/projects.ts',
  ],
  schedules: ['web/src/features/schedules/SchedulesView.tsx'],
  account: ['web/src/features/settings/SettingsView.tsx'],
  navigation: ['web/src/components/layout/AppShell.tsx'],
  media: ['web/src/features/media/MediaView.tsx'],
  notifications: ['web/src/features/notifications/NotificationsView.tsx'],
  contacts: ['web/src/features/contacts/ContactsView.tsx'],
  team: ['web/src/features/team/TeamMembersView.tsx'],
  'agent-memory': ['web/src/features/settings/AgentMemoryView.tsx'],
  projects: [
    'web/src/features/projects/ProjectsWorkspace.tsx',
    'web/src/features/projects/project-sorting.ts',
    'web/src/features/projects/ProjectDeploymentsView.tsx',
  ],
}

const output = path.resolve(process.argv[2] || '')
if (!process.argv[2]) throw new Error('Provide a private output directory')
await fs.mkdir(output, { recursive: true, mode: 0o700 })

// A backend-only change never reaches this script: the runner binds the recipe
// only when the inspection diff touches frontend UI. When a UI change does, the
// manifest exposes only the scenarios that own the changed area, so unrelated
// fixture screenshots never become task attachments. No selection information
// means a manual run and keeps the complete package.
const selection = selectVisualAreas({
  requested: process.env.CUAN_UI_AREAS,
  changedFiles: process.env.CUAN_UI_CHANGED_FILES,
})
const areas = selection.areas
const mermaidCaptures = mermaidCaptureNamesForAreas(areas)
const inboxAutoscrollOnlyRun = process.env.CUAN_INBOX_AUTOSCROLL_ONLY === '1'
const inboxHeaderOnlyRun = process.env.CUAN_INBOX_HEADER_ONLY === '1'
const inboxErrorsOnlyRun = process.env.CUAN_INBOX_ERRORS_ONLY === '1'
const workflowCaptures = inboxErrorsOnlyRun
  ? ['inbox-gallery-error-3of4-390.png']
  : inboxHeaderOnlyRun
  ? [
      'chat-room-project-header-390.png',
      'chat-room-project-header-1440.png',
      'chat-room-unbound-header-390.png',
      'chat-room-unbound-header-1440.png',
    ]
  : inboxAutoscrollOnlyRun
  ? [
      'inbox-autoscroll-bottom-390.png',
      'inbox-autoscroll-scrolled-up-390.png',
      'inbox-autoscroll-bottom-1440.png',
      'inbox-autoscroll-scrolled-up-1440.png',
      'inbox-terminal-to-chat-bottom-390.png',
      'inbox-terminal-to-chat-bottom-1440.png',
    ]
  : workflowCaptureNamesForAreas(areas).filter((name) =>
  !name.startsWith('project-deployments-secret-') &&
  !name.startsWith('project-list-sort-count-') &&
  !name.startsWith('project-access-') &&
  !name.startsWith('team-members-'))
const inboxTabsOnlyRun = areas.length === 1 && areas[0] === 'inbox-tabs'
const inboxTerminalOnlyRun = areas.length === 1 && areas[0] === 'inbox-terminal'
const schedulesOnlyRun = areas.length === 1 && areas[0] === 'schedules'
const inboxActivityCaptures = captureNamesForAreas(areas).filter((name) =>
  name.startsWith('inbox-activity-'))
const taskCompletionCaptures = captureNamesForAreas(areas).filter((name) =>
  name.startsWith('task-completion-calm-'))
const agentPermissionCaptures = captureNamesForAreas(areas).filter((name) =>
  name.startsWith('agent-tool-permissions-'))
const projectCaptures = captureNamesForAreas(areas).filter((name) =>
  name.startsWith('project-deployments-secret-') || name.startsWith('project-list-sort-count-'))
const teamCaptures = captureNamesForAreas(areas).filter((name) => name.startsWith('team-members-'))
const agentMemoryCaptures = captureNamesForAreas(areas).filter((name) => name.startsWith('agent-memory-'))
const projectAccessCaptures = captureNamesForAreas(areas).filter((name) => name.startsWith('project-access-'))
if (mermaidCaptures.length + workflowCaptures.length + projectAccessCaptures.length > VISUAL_RECEIPT_BUDGET) {
  throw new Error(`Selected visual evidence exceeds the native receipt budget: ${areas.join(', ')}`)
}

const temporary = await fs.mkdtemp(path.join(os.tmpdir(), 'cuan-ui-capture-'))
const captures = []
let server
try {
  if (projectAccessCaptures.length > 0) {
    const check = spawnSync(process.execPath, [
      fileURLToPath(new URL('./verify-project-resource-access.mjs', import.meta.url)), output,
    ], { cwd: fileURLToPath(new URL('../..', import.meta.url)), stdio: 'inherit', env: process.env })
    if (check.error || check.status !== 0) throw new Error('Project access component verification failed', { cause: check.error })
    captures.push(...projectAccessCaptures)
  }
  if (mermaidCaptures.length > 0) {
    // Build first, then start the browser. Keeping the compiler and Chromium
    // active together needlessly exceeds small runner memory allocations.
    const buildDirectory = path.join(temporary, 'build')
    const check = spawnSync(process.execPath, [
      fileURLToPath(new URL('./check-mermaid.mjs', import.meta.url)), buildDirectory,
    ], {
      stdio: 'inherit',
      env: { ...process.env, CUAN_DIAGRAM_BUILD_ONLY: '1', GOMAXPROCS: '2', NODE_OPTIONS: '--max-old-space-size=512' },
    })
    if (check.error || check.status !== 0) {
      throw new Error(`Real-component visual build failed (exit ${check.status}, signal ${check.signal || 'none'})`, { cause: check.error })
    }
    server = await preview({
      root: fileURLToPath(new URL('..', import.meta.url)),
      build: { outDir: buildDirectory },
      preview: { host: '127.0.0.1', port: 0, open: false },
      logLevel: 'error',
    })
    const fixturePath = (await fs.readFile(path.join(buildDirectory, 'fixture-path.txt'), 'utf8')).trim()
    const address = server.httpServer.address()
    await runMermaidChecks(`http://127.0.0.1:${address.port}${fixturePath}`, temporary, mermaidCaptures)
    for (const name of mermaidCaptures) {
      await fs.copyFile(path.join(temporary, name), path.join(output, name), fs.constants.COPYFILE_EXCL)
      captures.push(name)
    }
    // Browser workflows run after the diagram browser has closed. They render
    // actual application components with isolated API data, never Owner access.
    server.httpServer.closeAllConnections()
    await new Promise(resolve => server.httpServer.close(resolve))
    server = null
  }

  // The fixture always runs its full assertion suite so regressions outside the
  // changed area stay visible; only the selected screenshots enter the task
  // manifest below.
  const workflowDirectory = path.join(output, 'workflow')
  if (workflowCaptures.length > 0) {
    const workflow = spawnSync(process.execPath, [
      fileURLToPath(new URL('./verify-inbox-work-panel.mjs', import.meta.url)),
      workflowDirectory,
    ], { cwd: fileURLToPath(new URL('../..', import.meta.url)), stdio: 'inherit',
         env: {
           ...process.env,
           CUAN_WORKFLOW_NATIVE: '1',
           NODE_OPTIONS: '--max-old-space-size=384',
           // Bound screenshot writes to selected captures and pass narrow areas
           // so unrelated Playwright route blocks are skipped when safe.
           CUAN_UI_WANTED_CAPTURES: workflowCaptures.join(','),
           CUAN_UI_SELECTED_AREAS: selection.full ? '' : areas.join(','),
           ...(inboxTabsOnlyRun ? { CUAN_INBOX_TABS_ONLY: '1' } : {}),
           ...(inboxTerminalOnlyRun ? { CUAN_INBOX_TERMINAL_ONLY: '1' } : {}),
           ...(inboxHeaderOnlyRun ? { CUAN_INBOX_HEADER_ONLY: '1' } : {}),
           ...(inboxErrorsOnlyRun ? { CUAN_INBOX_ERRORS_ONLY: '1' } : {}),
           ...(schedulesOnlyRun ? { CUAN_SCHEDULES_ONLY: '1' } : {}),
         } })
    if (workflow.error || workflow.status !== 0)
      throw new Error('Application workflow verification failed; diagrams alone do not establish UI coverage', {cause: workflow.error})
  }
  for (const name of workflowCaptures) {
    const stat = await fs.stat(path.join(workflowDirectory, name))
    if (!stat.isFile() || stat.size === 0) throw new Error(`Missing visual evidence: ${name}`)
    captures.push('workflow/' + name)
  }

  if (inboxActivityCaptures.length > 0) {
    const activityFixture = spawnSync(process.execPath, [
      fileURLToPath(new URL('./verify-inbox-activity-visual.mjs', import.meta.url)),
      workflowDirectory,
    ], { cwd: fileURLToPath(new URL('../..', import.meta.url)), stdio: 'inherit',
         env: { ...process.env, NODE_OPTIONS: '--max-old-space-size=512' } })
    if (activityFixture.error || activityFixture.status !== 0)
      throw new Error('InboxActivity visual verification failed', { cause: activityFixture.error })
    for (const name of inboxActivityCaptures) {
      const stat = await fs.stat(path.join(workflowDirectory, name))
      if (!stat.isFile() || stat.size === 0) throw new Error(`Missing visual evidence: ${name}`)
      captures.push('workflow/' + name)
    }
  }

  if (taskCompletionCaptures.length > 0) {
    const completionFixture = spawnSync(process.execPath, [
      fileURLToPath(new URL('./verify-calm-task-card.mjs', import.meta.url)),
      workflowDirectory,
    ], { cwd: fileURLToPath(new URL('../..', import.meta.url)), stdio: 'inherit',
         env: { ...process.env, NODE_OPTIONS: '--max-old-space-size=512' } })
    if (completionFixture.error || completionFixture.status !== 0)
      throw new Error('TaskCompletionCard visual verification failed', { cause: completionFixture.error })
    for (const name of taskCompletionCaptures) {
      const stat = await fs.stat(path.join(workflowDirectory, name))
      if (!stat.isFile() || stat.size === 0) throw new Error(`Missing visual evidence: ${name}`)
      captures.push('workflow/' + name)
    }
  }

  if (agentPermissionCaptures.length > 0) {
    const permissionFixture = spawnSync(process.execPath, [
      fileURLToPath(new URL('./verify-agent-tool-permissions-ui.mjs', import.meta.url)),
      workflowDirectory,
    ], { cwd: fileURLToPath(new URL('../..', import.meta.url)), stdio: 'inherit',
         env: { ...process.env, NODE_OPTIONS: '--max-old-space-size=512' } })
    if (permissionFixture.error || permissionFixture.status !== 0)
      throw new Error('Agent connector permission verification failed', { cause: permissionFixture.error })
    for (const name of agentPermissionCaptures) {
      const stat = await fs.stat(path.join(workflowDirectory, name))
      if (!stat.isFile() || stat.size === 0) throw new Error(`Missing visual evidence: ${name}`)
      captures.push('workflow/' + name)
    }
  }

  if (projectCaptures.length > 0) {
    const projectFixture = spawnSync(process.execPath, [
      fileURLToPath(new URL('./verify-projects-ui.mjs', import.meta.url)),
      workflowDirectory,
    ], { cwd: fileURLToPath(new URL('../..', import.meta.url)), stdio: 'inherit',
         env: { ...process.env, NODE_OPTIONS: '--max-old-space-size=512' } })
    if (projectFixture.error || projectFixture.status !== 0)
      throw new Error('Project deployment visual verification failed', { cause: projectFixture.error })
    for (const name of projectCaptures) {
      const stat = await fs.stat(path.join(workflowDirectory, name))
      if (!stat.isFile() || stat.size === 0) throw new Error(`Missing visual evidence: ${name}`)
      captures.push('workflow/' + name)
    }
  }

  if (teamCaptures.length > 0) {
    const teamFixture = spawnSync(process.execPath, [
      fileURLToPath(new URL('./verify-team-members-ui.mjs', import.meta.url)),
      workflowDirectory,
    ], { cwd: fileURLToPath(new URL('../..', import.meta.url)), stdio: 'inherit',
         env: { ...process.env, NODE_OPTIONS: '--max-old-space-size=512' } })
    if (teamFixture.error || teamFixture.status !== 0)
      throw new Error('Team members visual verification failed', { cause: teamFixture.error })
    for (const name of teamCaptures) {
      const stat = await fs.stat(path.join(workflowDirectory, name))
      if (!stat.isFile() || stat.size === 0) throw new Error(`Missing visual evidence: ${name}`)
      captures.push('workflow/' + name)
    }
  }

  if (agentMemoryCaptures.length > 0) {
    const memoryFixture = spawnSync(process.execPath, [
      fileURLToPath(new URL('./verify-agent-memory-ui.mjs', import.meta.url)),
      workflowDirectory,
    ], { cwd: fileURLToPath(new URL('../..', import.meta.url)), stdio: 'inherit',
         env: { ...process.env, NODE_OPTIONS: '--max-old-space-size=512' } })
    if (memoryFixture.error || memoryFixture.status !== 0)
      throw new Error('Agent memory visual verification failed', { cause: memoryFixture.error })
    for (const name of agentMemoryCaptures) {
      const stat = await fs.stat(path.join(workflowDirectory, name))
      if (!stat.isFile() || stat.size === 0) throw new Error(`Missing visual evidence: ${name}`)
      captures.push('workflow/' + name)
    }
  }

  if (captures.length === 0) throw new Error('No visual evidence was selected for this change')
  const components = componentsForAreas(areas)
  const manifestPath = path.join(output, 'visual-evidence.json')
  const manifestTemp = path.join(output, `.visual-evidence-${process.pid}-${Date.now()}.json.tmp`)
  await fs.writeFile(manifestTemp, JSON.stringify({ components, captures }), { flag: 'wx', mode: 0o600 })
  await fs.rename(manifestTemp, manifestPath)
} finally {
  server?.httpServer?.closeAllConnections?.()
  await server?.close?.()
  await fs.rm(temporary, { recursive: true, force: true })
}

function componentsForAreas(areas) {
  // The full package keeps the established component coverage exactly.
  if (areas.length === VISUAL_AREAS.length) {
    return [
      'web/src/features/inbox/InboxView.tsx',
      'web/src/features/inbox/ComposerTasks.tsx',
      'web/src/features/inbox/InboxWorkPanel.tsx',
      'web/src/features/inbox/RoomCard.tsx',
      'web/src/components/ui/AccordionTimeline.tsx',
      'web/src/features/inbox/PromptChoiceChips.tsx',
      'web/src/features/tasks/TaskSessionPage.tsx',
      'web/src/features/tasks/TaskTerminal.tsx',
      'web/src/components/layout/AppShell.tsx',
      'web/src/components/ui/StatusDot.tsx',
      'web/src/features/inbox/ChatMarkdown.tsx',
      'web/src/components/ui/MarkdownViewer.tsx',
      'web/src/components/ui/MermaidDiagram.tsx',
      'web/src/components/dialogs/FilePreviewModal.tsx',
    ]
  }
  const components = new Set()
  for (const area of areas) {
    for (const component of COMPONENTS_BY_AREA[area] || []) components.add(component)
  }
  return [...components]
}

