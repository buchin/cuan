// Maps the UI area a task actually changed to the visual scenarios that prove
// it. One module so the trigger, the orchestrator (verify-ui.mjs) and the
// manifest stay on the same contract. Backend-only changes never reach here.
export const VISUAL_AREAS = [
  'diagrams',
  'inbox',
  'inbox-activity',
  'inbox-tabs',
  'inbox-terminal',
  'task-completion',
  'session',
  'studio',
  'settings',
  'project-access',
  'schedules',
  'account',
  'navigation',
  'media',
  'contacts',
  'team',
  'agent-memory',
  'projects',
  'notifications',
]

// Native receipt budget: at most this many screenshots may be attached as
// visual evidence for one inspection. verify-ui.mjs enforces the same bound.
export const VISUAL_RECEIPT_BUDGET = 32

// Established full *non-diagram* package: global layout/navigation work
// keeps exactly the workflow coverage it had before area selection existed.
// Mermaid captures are deliberately absent: falling back to the full package
// must never drag diagram artefacts into unrelated tasks. They enter only
// when the diagrams area is genuinely derived from the changed files (or
// explicitly requested) — see captureNamesForAreas below.
const FULL_CAPTURE_NAMES = [
  'inbox-390.png',
  'inbox-1440.png',
  'session-running-390.png',
  'session-running-1440.png',
  'cancel-modal-390.png',
  'cancel-modal-1440.png',
  'customer-reply-card-390.png',
  'customer-reply-card-1440.png',
  'customer-reply-sent-390.png',
  'customer-reply-sent-1440.png',
  'composer-tasks-expanded-390.png',
  'composer-tasks-expanded-1440.png',
  'customer-reply-mode-internal-390.png',
  'customer-reply-mode-internal-1440.png',
  'desktop-navigation-active-inbox.png',
  'desktop-navigation-active-studio.png',
  'desktop-navigation-hover.png',
  'mobile-navigation-active-inbox.png',
  'mobile-navigation-active-studio.png',
  'mobile-navigation-hover.png',
  'mobile-390-bottom-nav-symmetrical.png',
]

// Curated evidence per area. Single lists stay below the native receipt
// budget (VISUAL_RECEIPT_BUDGET); combined selections that would exceed it
// are bounded to a relevant subset inside captureNamesForAreas below instead
// of expanding scope to unrelated areas.
const AREA_CAPTURES = {
  'project-access': [
    'project-access-390.png',
    'project-access-1440.png',
  ],
  contacts: [
    'contacts-list-390.png',
    'contacts-list-1440.png',
  ],
  team: [
    'team-members-default-390.png',
    'team-members-filtered-390.png',
    'team-members-empty-390.png',
    'team-members-default-1440.png',
    'team-members-filtered-1440.png',
    'team-members-empty-1440.png',
  ],
  'agent-memory': [
    'agent-memory-active-search-empty-390.png',
    'agent-memory-active-category-empty-390.png',
    'agent-memory-suggested-search-empty-390.png',
    'agent-memory-suggested-category-empty-390.png',
    'agent-memory-active-search-empty-1440.png',
    'agent-memory-active-category-empty-1440.png',
    'agent-memory-suggested-search-empty-1440.png',
    'agent-memory-suggested-category-empty-1440.png',
  ],
  notifications: [
    'notifications-filtered-390.png',
    'notifications-filtered-1440.png',
    'notifications-empty-390.png',
    'notifications-empty-1440.png',
  ],
  // Chat diagrams plus the file-preview diagrams that share the same
  // renderer: a preview-surface change must keep its own screenshot
  // evidence, not only the chat captures. Combined over-budget selections
  // (diagrams+inbox+session) stay within the receipt budget via the
  // bounded branch in captureNamesForAreas below.
  diagrams: [
    'mermaid-390-light.png',
    'mermaid-1440-light.png',
    'mermaid-viewer-390-light.png',
    'mermaid-invalid-390.png',
    'mermaid-filepreview-390.png',
    'mermaid-filepreview-1440.png',
    'mermaid-filepreview-viewer-390.png',
    'mermaid-filepreview-viewer-1440.png',
    'mermaid-filepreview-invalid-390.png',
    'mermaid-filepreview-invalid-1440.png',
  ],
  inbox: [
    'inbox-390.png',
    'inbox-1440.png',
    'inbox-resolution-approval-390.png',
    'inbox-resolution-approval-1440.png',
    'inbox-resolution-result-390.png',
    'inbox-resolution-result-1440.png',
    'inbox-active-390.png',
    'inbox-active-1440.png',
    'chat-room-project-header-390.png',
    'chat-room-project-header-1440.png',
    'chat-room-unbound-header-390.png',
    'chat-room-unbound-header-1440.png',
    'customer-reply-card-390.png',
    'customer-reply-card-1440.png',
    'customer-reply-sent-390.png',
    'customer-reply-sent-1440.png',
    'composer-tasks-expanded-390.png',
    'composer-tasks-expanded-1440.png',
    'customer-reply-mode-internal-390.png',
    'customer-reply-mode-internal-1440.png',
    'inbox-search-open-empty-390.png',
    'inbox-search-open-empty-1440.png',
    'inbox-search-open-typed-390.png',
    'inbox-search-open-typed-1440.png',
    'inbox-autoscroll-bottom-390.png',
    'inbox-autoscroll-bottom-1440.png',
    'inbox-autoscroll-scrolled-up-390.png',
    'inbox-autoscroll-scrolled-up-1440.png',
    'answered-by-footer-390.png',
    'answered-by-footer-1440.png',
  ],
  'inbox-activity': [
    'inbox-activity-thinking-390-dark.png',
    'inbox-activity-thinking-1440-dark.png',
    'inbox-activity-390-light.png',
    'inbox-activity-1440-light.png',
    'inbox-activity-step-390.png',
    'inbox-activity-step-1440.png',
  ],
  'inbox-tabs': [
    'inbox-active-390.png',
    'inbox-active-1440.png',
  ],
  'inbox-terminal': [
    'inbox-terminal-0-390.png',
    'inbox-terminal-0-1440.png',
    'inbox-terminal-1-390.png',
    'inbox-terminal-1-1440.png',
    'inbox-terminal-1-opened-390.png',
    'inbox-terminal-1-opened-1440.png',
    'inbox-terminal-many-390.png',
    'inbox-terminal-many-1440.png',
    'inbox-terminal-many-opened-390.png',
    'inbox-terminal-many-opened-1440.png',
  ],
  'task-completion': [
    'task-completion-calm-390.png',
    'task-completion-calm-1440.png',
  ],
  session: [
    'audit-task-peek-390.png',
    'audit-task-peek-1440.png',
    'remote-terminal-watch-390.png',
    'remote-terminal-watch-1440.png',
    'project-terminal-first-open-390.png',
    'project-terminal-first-open-1440.png',
    'session-running-390.png',
    'session-running-1440.png',
    'cancel-modal-390.png',
    'cancel-modal-1440.png',
    'terminal-reconnected-390.png',
    'terminal-reconnected-1440.png',
    'terminal-stopped-390.png',
    'terminal-stopped-1440.png',
  ],
  studio: [
    'studio-390.png',
    'studio-1440.png',
    'studio-project-dropdown-390.png',
    'studio-project-dropdown-1440.png',
    'studio-expanded-390.png',
    'studio-expanded-1440.png',
  ],
  schedules: [
    'schedules-390.png',
    'schedules-1440.png',
    'schedules-duplicated-390.png',
    'schedules-duplicated-1440.png',
    'schedules-search-empty-390.png',
    'schedules-search-empty-1440.png',
  ],
  // settings-bottom is only captured below 1200px; the desktop capture covers
  // the same page at full height.
  settings: [
    'settings-integrations-mcp-390.png',
    'settings-integrations-mcp-1440.png',
    'schedules-390.png',
    'schedules-1440.png',
    'settings-390.png',
    'settings-1440.png',
    'apps-skills-390.png',
    'apps-skills-1440.png',
    'apps-skills-mcp-connection-390.png',
    'apps-skills-mcp-context-390.png',
    'apps-skills-mcp-context-1440.png',
    'apps-skills-mcp-oauth-connection-390.png',
    'apps-skills-mcp-oauth-connection-1440.png',
    'apps-skills-mcp-stdio-390.png',
    'apps-skills-mcp-stdio-1440.png',
    'apps-skills-mcp-secret-files-390.png',
    'apps-skills-mcp-secret-files-1440.png',
    'apps-skills-install-with-mcp-390.png',
    'apps-skills-install-with-mcp-1440.png',
    'apps-skills-workspace-390.png',
    'apps-skills-workspace-1440.png',
    'settings-bottom-390.png',
    'settings-instabox-running-390.png',
    'settings-instabox-running-1440.png',
    'settings-instabox-paused-390.png',
    'settings-instabox-paused-1440.png',
    'settings-notify-light-390.png',
    'settings-notify-dark-390.png',
    'settings-notify-light-1440.png',
    'settings-notify-dark-1440.png',
    'agent-tool-permissions-mobile-390.png',
    'agent-tool-permissions-desktop-1440.png',
  ],
  account: [
    'account-390.png',
    'account-1440.png',
    'pat-summary-2-390.png',
    'pat-summary-0-390.png',
    'pat-summary-2-1440.png',
    'pat-summary-0-1440.png',
    'codex-subscription-usage-390.png',
    'codex-subscription-usage-1440.png',
    'assistant-settings-390.png',
    'assistant-settings-1440.png',
    'brain-member-390.png',
    'brain-member-1440.png',
    'assistant-settings-member-390.png',
    'assistant-settings-member-1440.png',
    'brain-identities-390.png',
    'brain-identities-1440.png',
    'brain-identities-dark-390.png',
    'brain-identities-dark-1440.png',
    'brain-identity-drawer-390.png',
    'brain-identity-drawer-1440.png',
  ],
  navigation: [
    'desktop-navigation-active-inbox.png',
    'desktop-navigation-active-studio.png',
    'desktop-navigation-hover.png',
    'mobile-navigation-active-inbox.png',
    'mobile-navigation-active-studio.png',
    'mobile-navigation-hover.png',
    'mobile-390-bottom-nav-symmetrical.png',
  ],
  // Media captures also exist at 1440 (the inbox-work-panel fixture runs all
  // three widths); only the required 390/1920 pair is curated here.
  media: [
    'media-list-390.png',
    'media-search-390.png',
    'media-drawer-390.png',
    'media-drawer-nopublic-390.png',
    'media-copied-390.png',
    'media-empty-390.png',
    'media-list-1920.png',
    'media-search-1920.png',
    'media-drawer-1920.png',
    'media-drawer-nopublic-1920.png',
    'media-copied-1920.png',
    'media-empty-1920.png',
  ],
  projects: [
    'project-list-sort-count-mobile-390.png',
    'project-list-sort-count-desktop-1440.png',
    'project-deployments-secret-hidden-mobile-390.png',
    'project-deployments-secret-hidden-desktop-1440.png',
    'project-deployments-secret-shown-mobile-390.png',
    'project-deployments-secret-shown-desktop-1440.png',
  ],
}

const FULL_SENTINELS = new Set(['all', 'full', '*'])

export function normalizeRepositoryPath(value) {
  return String(value || '')
    .trim()
    .replace(/\\/g, '/')
    .replace(/^\.\//, '')
    .replace(/^\/+/, '')
}

// Absolute and repository-relative paths both reduce to a repository path.
export function repositoryPathForVisualSelection(value) {
  const path = normalizeRepositoryPath(value)
  const web = path.indexOf('web/')
  return web >= 0 ? path.slice(web) : path
}

export function parseVisualAreas(value) {
  if (value == null) return null
  const items = String(value)
    .split(/[\s,;]+/)
    .map((item) => item.trim().toLowerCase())
    .filter(Boolean)
  if (items.length === 0) return null
  if (items.some((item) => FULL_SENTINELS.has(item))) return [...VISUAL_AREAS]
  const unknown = items.filter((item) => !VISUAL_AREAS.includes(item))
  if (unknown.length > 0) {
    throw new Error(
      `Unknown visual area: ${unknown.join(', ')}. Expected one of ${VISUAL_AREAS.join(', ')} or all.`,
    )
  }
  return VISUAL_AREAS.filter((area) => items.includes(area))
}

// Fallback areas for selections with no owned area (manual run, unknown UI
// file, global input): every area except diagrams. A fallback must never
// imply Mermaid — the diagrams area is owned only by markdown / Mermaid /
// file-preview changes, derived in changedFileAreas below.
const FULL_FALLBACK_AREAS = VISUAL_AREAS.filter((area) => area !== 'diagrams')

// Shared shell, theme and build inputs affect every screen, so no local area
// can prove them. They keep the established full non-diagram capture package.
const GLOBAL_VISUAL_FILES = new Set([
  'web/src/main.tsx',
  'web/src/app.tsx',
  'web/src/index.css',
  'web/index.html',
])

export function isGlobalVisualInput(value) {
  const path = repositoryPathForVisualSelection(value)
  if (!path) return false
  const lower = path.toLowerCase()
  if (GLOBAL_VISUAL_FILES.has(lower)) return true
  if (/^web\/(vite|tailwind|postcss)\.config\./.test(lower)) return true
  if (lower.startsWith('web/src/context/') || lower.startsWith('web/src/components/layout/')) return true
  // Shared primitives render across the whole application. Only chat markdown
  // and diagram components have a bounded surface (inbox/session), so those
  // keep a narrow selection instead.
  if (lower.startsWith('web/src/components/ui/')) {
    const base = lower.slice(lower.lastIndexOf('/') + 1)
    return !/markdown|mermaid/.test(base)
  }
  return false
}

// The Mermaid loader family owns the diagrams area on its own. The Vite
// plugin serves the lazy asset and defines __CUAN_MERMAID_URL__, its type
// declaration names that global, and the two browser-check scripts build
// and assert the real diagram surfaces. A change to any of them can break
// or alter diagram rendering in chat and file preview without touching a
// component, so it must produce the diagrams captures — previously these
// paths matched no owner (outside web/src/ or under web/scripts/) and fell
// back to the full non-diagram package with zero Mermaid evidence. The Go
// classifier (IsFrontendUIChangedFile) carries the same exact list so the
// native runner passes these files through instead of filtering them out.
const MERMAID_LOADER_FILES = new Set([
  'web/mermaid-assets.ts',
  'web/src/vite-env.d.ts',
  'web/scripts/check-mermaid.mjs',
  'web/scripts/mermaid-browser-checks.mjs',
])

function changedFileAreas(value) {
  const path = repositoryPathForVisualSelection(value)
  if (!path) return []
  const lower = path.toLowerCase()
  const base = lower.slice(lower.lastIndexOf('/') + 1)

  // Locale dictionaries provide translated copy but do not identify a screen
  // on their own. Let the changed component select its owner area instead of
  // adding a broad navigation area that can crowd out focused settings shots.
  if (lower.startsWith('web/src/locales/')) return []
  if (lower === 'web/src/api/appsskills.ts') return ['settings']
  if (lower === 'web/src/api/projects.ts') return ['projects', 'project-access']
  if (lower === 'web/src/features/settings/projectresourceaccess.tsx' || lower === 'web/src/features/settings/projectsettings.tsx') return ['project-access']
  if (lower.startsWith('web/src/features/projects/')) return ['projects']
  if (lower === 'web/src/features/team/editagentmodal.tsx') return ['settings']
  if (lower.startsWith('web/src/features/team/')) return ['team']
  if (lower === 'web/src/features/settings/appsskillsview.tsx') return ['settings']
  if (lower === 'web/src/features/settings/agentmemoryview.tsx') return ['agent-memory']
  if (lower === 'web/src/features/settings/integrationoverview.tsx') return ['settings']
  if (MERMAID_LOADER_FILES.has(lower)) return ['diagrams']
  if (lower === 'internal/server/inbox_resolution_approval.go') return ['inbox']
  if (isGlobalVisualInput(path)) return [...FULL_FALLBACK_AREAS]
  if (lower.startsWith('web/src/components/ui/') && /markdown|mermaid/.test(base)) {
    return ['diagrams', 'inbox', 'session']
  }
  // The file preview dialog renders mermaid blocks through the shared
  // diagram renderer and is opened from inbox attachments and task
  // sessions; it is not navigation chrome.
  if (lower.startsWith('web/src/components/dialogs/') && /filepreview/.test(base)) {
    return ['diagrams', 'inbox', 'session']
  }
  if (lower.startsWith('web/src/features/inbox/')) {
    if (base === 'inboxactivity.tsx') return ['inbox-activity']
    if (base === 'taskcompletioncard.tsx') return ['task-completion']
    if (base === 'conversation-workflow.ts' || base === 'conversation-status.ts') return ['inbox-tabs']
    if (base === 'inboxterminalshortcut.tsx') return ['inbox-terminal']
    if (/studio/.test(base)) return ['studio']
    if (/markdown|mermaid/.test(base)) return ['inbox', 'diagrams']
    return ['inbox']
  }
  if (lower.startsWith('web/src/features/media/')) return ['media']
  if (lower.startsWith('web/src/features/notifications/')) return ['notifications']
  if (lower.startsWith('web/src/features/contacts/')) return ['contacts']
  if (lower.startsWith('web/src/features/tasks/')) return ['session']
  if (lower === 'web/src/features/agents/agentsettingsview.tsx' || lower === 'web/src/api/accounts.ts') return ['settings']
  if (lower.startsWith('web/src/features/schedules/')) return ['schedules']
  if (lower.startsWith('web/src/features/settings/')) return ['settings', 'account']
  if (lower.startsWith('web/src/features/')) return ['navigation']
  if (lower.startsWith('web/src/')) return ['navigation']
  return []
}

function changedFilesList(value) {
  if (Array.isArray(value)) return value
  return String(value || '')
    .split(/[\s,;]+/)
    .filter(Boolean)
}

// Requested areas win; otherwise derive them from the changed files. No
// changed-file information means a manual run, which keeps the established
// full non-diagram package. Selections never expand beyond what was
// requested or derived: when a combined selection exceeds the native
// receipt budget, captureNamesForAreas bounds it to a relevant subset
// instead of falling back to every area (which used to drag diagrams and
// unrelated screens into unrelated tasks). The full fixture assertions
// still run either way; only the attached screenshot subset is bounded.
export function selectVisualAreas({ requested, changedFiles }) {
  const explicit = parseVisualAreas(requested)
  if (explicit) {
    return { areas: explicit, full: explicit.length === VISUAL_AREAS.length }
  }
  const files = changedFilesList(changedFiles)
  if (files.length === 0) return { areas: [...FULL_FALLBACK_AREAS], full: true }
  // A global input can reach every screen, so a narrow selection would claim
  // coverage the change does not have. Keep the full non-diagram package.
  if (files.some(isGlobalVisualInput)) return { areas: [...FULL_FALLBACK_AREAS], full: true }
  const selected = new Set()
  for (const file of files) {
    for (const area of changedFileAreas(file)) selected.add(area)
  }
  if (selected.size === 0) {
    // A UI-classified file that no scenario owns still deserves the complete
    // non-diagram package rather than silently skipping visual verification.
    return { areas: [...FULL_FALLBACK_AREAS], full: true }
  }
  const areas = VISUAL_AREAS.filter((area) => selected.has(area))
  return { areas, full: areas.length === VISUAL_AREAS.length }
}

export function captureNamesForAreas(areas) {
  if (!areas || areas.length === 0) return [...FULL_CAPTURE_NAMES]
  const names = []
  for (const area of areas) {
    for (const name of AREA_CAPTURES[area] || []) {
      if (!names.includes(name)) names.push(name)
    }
  }
  if (names.length <= VISUAL_RECEIPT_BUDGET) return names
  // Over budget: keep only the established full-package captures that belong
  // to the selected areas, plus the diagrams captures when diagrams was
  // genuinely requested/derived. Scope never grows to unrelated areas, and
  // Mermaid artefacts never appear unless diagrams was selected.
  const bounded = FULL_CAPTURE_NAMES.filter((name) => names.includes(name))
  if (areas.includes('session')) {
    for (const name of ['audit-task-peek-390.png', 'audit-task-peek-1440.png']) {
      if (!bounded.includes(name)) bounded.push(name)
    }
  }
  if (areas.includes('diagrams')) {
    for (const name of AREA_CAPTURES.diagrams) {
      if (!bounded.includes(name)) bounded.push(name)
    }
  }
  // Keep the task detail evidence and drop one transient hover state when
  // diagrams, inbox, session and navigation compete for the receipt budget.
  if (bounded.length > VISUAL_RECEIPT_BUDGET) {
    const navigationHover = bounded.indexOf('desktop-navigation-hover.png')
    if (navigationHover >= 0) bounded.splice(navigationHover, 1)
  }
  return bounded
}

const AGENT_TOOL_PERMISSION_CAPTURES = new Set([
  'agent-tool-permissions-mobile-390.png',
  'agent-tool-permissions-desktop-1440.png',
])

const INBOX_ACTIVITY_CAPTURES = new Set(AREA_CAPTURES['inbox-activity'])
const TASK_COMPLETION_CAPTURES = new Set(AREA_CAPTURES['task-completion'])

// Workflow captures are produced by the real-component fixture; mermaid
// captures come from the diagram browser check. Agent connector permissions,
// InboxActivity, TaskCompletionCard, and AgentMemoryView have dedicated
// lightweight fixtures.
export function workflowCaptureNamesForAreas(areas) {
  return captureNamesForAreas(areas).filter((name) =>
    !name.startsWith('mermaid-') &&
    !AGENT_TOOL_PERMISSION_CAPTURES.has(name) &&
    !INBOX_ACTIVITY_CAPTURES.has(name) &&
    !TASK_COMPLETION_CAPTURES.has(name) &&
    !name.startsWith('agent-memory-'))
}

export function mermaidCaptureNamesForAreas(areas) {
  return captureNamesForAreas(areas).filter((name) => name.startsWith('mermaid-'))
}
