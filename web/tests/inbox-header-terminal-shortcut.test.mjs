import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const shortcutSource = readFileSync(
  path.resolve(__dirname, '../src/features/inbox/InboxTerminalShortcut.tsx'),
  'utf8',
)
const subPanelSource = readFileSync(
  path.resolve(__dirname, '../src/features/inbox/InboxSubPanel.tsx'),
  'utf8',
)
const inboxViewSource = readFileSync(
  path.resolve(__dirname, '../src/features/inbox/InboxView.tsx'),
  'utf8',
)
const switcherSource = readFileSync(
  path.resolve(__dirname, '../src/features/tasks/terminal/ActiveTerminalSwitcher.tsx'),
  'utf8',
)
const enJson = JSON.parse(readFileSync(path.resolve(__dirname, '../src/locales/en.json'), 'utf8'))
const idJson = JSON.parse(readFileSync(path.resolve(__dirname, '../src/locales/id.json'), 'utf8'))

const switcherJs = ts.transpileModule(
  switcherSource
    .replace(/^import .*$/gm, '')
    .replace(/\bStatusDot\b|\bCheck\b|\bChevronDown\b|\bcn\b/g, 'null'),
  { compilerOptions: { module: ts.ModuleKind.ESNext, jsx: ts.JsxEmit.React } },
).outputText
const { formatTerminalDisplayTitle, formatTerminalSecondaryMeta } = await import(
  'data:text/javascript;base64,' + Buffer.from(switcherJs).toString('base64')
)

const shortcutJs = ts.transpileModule(
  shortcutSource
    .replace(/^import[\s\S]*?from\s+['"][^'"]+['"]\s*$/gm, '')
    .replace(/\bIconButton\b|\bStatusDot\b|\bTerminal\b|\bCheck\b|\bformatTerminalDisplayTitle\b|\bformatTerminalSecondaryMeta\b|\bcn\b/g, 'null'),
  { compilerOptions: { module: ts.ModuleKind.ESNext, jsx: ts.JsxEmit.React } },
).outputText
const { formatActiveTerminalsMenuLabel } = await import(
  'data:text/javascript;base64,' + Buffer.from(shortcutJs).toString('base64')
)

test('formatTerminalSecondaryMeta combines distinct room and project context without duplicating task title', () => {
  const t = (key) => (key === 'Project terminal' ? 'Terminal project' : key)

  assert.equal(formatTerminalDisplayTitle('Terminal · Website Utama', 't1'), 'Website Utama')

  assert.equal(
    formatTerminalSecondaryMeta(
      { id: 's1', task_id: 'work', title: 'Perbaiki tampilan website', project_name: 'Website', room_name: 'Website pelanggan' },
      'Perbaiki tampilan website',
      t,
      { roomName: 'Website pelanggan' },
    ),
    'Website pelanggan · Website',
  )

  assert.equal(
    formatTerminalSecondaryMeta(
      { id: 's2', task_id: 'term-website', title: 'Terminal · Website Utama', project_name: 'Website Utama', is_dedicated: true },
      'Website Utama',
      t,
    ),
    'Terminal project',
  )

  assert.equal(
    formatTerminalSecondaryMeta(
      { id: 's3', task_id: 't3', title: 'Perbaiki API checkout', project_name: 'Backend API', room_name: 'Perbaiki API checkout' },
      'Perbaiki API checkout',
      t,
    ),
    'Backend API',
  )

  // Harness + model append after project context so same-project terminals
  // on different brains stay distinguishable in the switcher list.
  assert.equal(
    formatTerminalSecondaryMeta(
      { id: 's4', task_id: 't4', title: 'Terminal · cuan', project_name: 'cuan', is_dedicated: true, harness: 'Codex', model_label: 'GPT 6.2 Sol', model_id: 'gpt-6.2-sol' },
      'cuan',
      t,
    ),
    'Terminal project · Codex · GPT 6.2 Sol',
  )

  assert.equal(
    formatTerminalSecondaryMeta(
      { id: 's5', task_id: 't5', title: 'Perbaiki API checkout', project_name: 'Backend API', harness: 'OpenCode', model_id: 'deepseek-chat' },
      'Perbaiki API checkout',
      t,
    ),
    'Backend API · OpenCode · deepseek-chat',
  )

  // No brain resolved (plain shell): unchanged quiet label.
  assert.equal(
    formatTerminalSecondaryMeta(
      { id: 's6', task_id: 't6', title: 'Terminal · cuan', project_name: 'cuan', is_dedicated: true },
      'cuan',
      t,
    ),
    'Terminal project',
  )
})

test('InboxTerminalShortcut hides at 0 terminals, omits chevrons, shows compact count >1, and opens directly at 1', () => {
  assert.ok(
    shortcutSource.includes('if (sessions.length === 0) return null'),
    'Shortcut must stay hidden when there are 0 active terminals',
  )
  assert.ok(
    !/Chevron/i.test(shortcutSource),
    'InboxTerminalShortcut must NOT render any chevron icon',
  )
  assert.ok(
    shortcutSource.includes('sessions.length > 1') && shortcutSource.includes('data-inbox-terminal-count'),
    'Shortcut must show compact count indicator only when more than 1 terminal is active',
  )
  assert.ok(
    shortcutSource.includes('if (isSingle)') && shortcutSource.includes('onSelectSession(sessions[0])'),
    'Clicking with 1 active terminal must open that terminal directly without a dropdown',
  )
  assert.ok(
    shortcutSource.includes('role="menu"') && shortcutSource.includes('role="menuitem"'),
    'Multi-terminal popover must expose accessible menu semantics',
  )
  assert.ok(
    shortcutSource.includes('aria-label={formatActiveTerminalsMenuLabel(sessions.length, t)}'),
    'Multi-terminal menu must derive aria-label from formatActiveTerminalsMenuLabel',
  )
  assert.ok(
    shortcutSource.includes('min-h-11') && shortcutSource.includes("event.key === 'Escape'"),
    'Menu items must preserve 44px touch targets and Escape dismissal',
  )
})

test('formatActiveTerminalsMenuLabel includes session count only when sessions.length > 1', () => {
  const tEn = (key) => enJson[key] ?? key
  const tId = (key) => idJson[key] ?? key

  assert.equal(formatActiveTerminalsMenuLabel(1, tEn), 'Active terminals')
  assert.equal(formatActiveTerminalsMenuLabel(1, tId), 'Terminal aktif')
  assert.equal(formatActiveTerminalsMenuLabel(2, tEn), 'Active terminals (2)')
  assert.equal(formatActiveTerminalsMenuLabel(3, tId), 'Terminal aktif (3)')
})

test('InboxSubPanel places InboxTerminalShortcut beside Search toggle and navigates to Inbox terminal panel', () => {
  const headerStart = subPanelSource.indexOf('<PageHeader')
  const headerEnd = subPanelSource.indexOf('</PageHeader>', headerStart)
  assert.ok(headerStart !== -1 && headerEnd !== -1, 'InboxSubPanel must render PageHeader')
  const headerBlock = subPanelSource.slice(headerStart, headerEnd)
  const shortcutIdx = headerBlock.indexOf('<InboxTerminalShortcut')
  const searchToggleIdx = headerBlock.indexOf('aria-controls="inbox-search-toolbar"')
  assert.ok(shortcutIdx !== -1 && searchToggleIdx !== -1 && shortcutIdx < searchToggleIdx, 'InboxTerminalShortcut must sit beside Search toggle in Inbox header')
  assert.ok(
    subPanelSource.includes("query.set('work', session.task_id)") &&
      subPanelSource.includes("query.set('work_view', 'terminal')"),
    'Selecting a terminal must open InboxWorkPanel in terminal view via URL query state',
  )
})

test('InboxView mounts InboxTerminalShortcut in relative chat header hidden on >=1200px before ConversationResolutionAction', () => {
  const headerMarker = '<PageHeader className="wa-chat-header relative border-b-0 min-[1200px]:border-b">'
  const headerStart = inboxViewSource.indexOf(headerMarker)
  assert.ok(headerStart !== -1, 'InboxView chat PageHeader must have relative positioning so z-30 popover anchors above ComposerTasks')
  const headerEnd = inboxViewSource.indexOf('</PageHeader>', headerStart)
  assert.ok(headerEnd !== -1, 'InboxView chat PageHeader must close cleanly')
  const headerBlock = inboxViewSource.slice(headerStart, headerEnd)
  const shortcutIdx = headerBlock.indexOf('<InboxTerminalShortcut')
  const resolveIdx = headerBlock.indexOf('<ConversationResolutionAction')
  assert.ok(
    shortcutIdx !== -1 && resolveIdx !== -1 && shortcutIdx < resolveIdx,
    'InboxTerminalShortcut must sit before ConversationResolutionAction in chat room header',
  )
  assert.ok(
    headerBlock.includes('activeTerminals.length > 0') && headerBlock.includes('min-[1200px]:hidden'),
    'InboxView must only mount wrapper when activeTerminals > 0 and hide duplicate on >=1200px viewports',
  )
  assert.ok(
    headerBlock.includes("handleOpenTaskDrawer(session.task_id, 'terminal')"),
    'Selecting a terminal from chat header must open InboxWorkPanel in terminal view',
  )
})

test('Localization keys exist for Inbox terminal shortcut in en and id', () => {
  assert.equal(enJson['Open active terminal'], 'Open active terminal')
  assert.equal(idJson['Open active terminal'], 'Buka terminal aktif')
  assert.equal(enJson['Active terminals'], 'Active terminals')
  assert.equal(idJson['Active terminals'], 'Terminal aktif')
})
