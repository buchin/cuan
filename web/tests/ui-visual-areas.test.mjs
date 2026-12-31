import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'
import {
  captureNamesForAreas,
  mermaidCaptureNamesForAreas,
  parseVisualAreas,
  selectVisualAreas,
  VISUAL_AREAS,
  workflowCaptureNamesForAreas,
} from '../scripts/ui-visual-areas.mjs'

const NON_DIAGRAM_AREAS = VISUAL_AREAS.filter((area) => area !== 'diagrams')

const scripts = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', 'scripts')
const fixtureSource = fs.readFileSync(path.join(scripts, 'verify-inbox-work-panel.mjs'), 'utf8')
const fixturesDir = path.join(scripts, 'fixtures')
const allFixtureSources = [
  fixtureSource,
  ...fs.readdirSync(fixturesDir).filter((f) => f.endsWith('.mjs')).map((f) => fs.readFileSync(path.join(fixturesDir, f), 'utf8')),
].join('\n')
const projectsFixtureSource = fs.readFileSync(path.join(scripts, 'verify-projects-ui.mjs'), 'utf8')
const teamFixtureSource = fs.readFileSync(path.join(scripts, 'verify-team-members-ui.mjs'), 'utf8')
const mermaidSource = fs.readFileSync(path.join(scripts, 'mermaid-browser-checks.mjs'), 'utf8')

// A backend diff never reaches the visual script, and when classification hands
// it only UI paths every local path must resolve to an owning area.
test('frontend feature paths map to their own visual area', () => {
  const cases = new Map([
    ['web/src/features/inbox/InboxView.tsx', ['inbox']],
    ['web/src/features/inbox/StudioView.tsx', ['studio']],
    ['web/src/features/inbox/ChatMarkdown.tsx', ['diagrams', 'inbox']],
    ['web/src/features/tasks/TaskSessionPage.tsx', ['session']],
    ['web/src/features/projects/ProjectDeploymentsView.tsx', ['projects']],
    ['web/src/api/projects.ts', ['project-access', 'projects']],
    ['web/src/features/settings/SettingsView.tsx', ['settings', 'account']],
    ['web/src/features/contacts/ContactsView.tsx', ['contacts']],
    ['web/src/features/team/TeamMembersView.tsx', ['team']],
  ])
  for (const [file, expected] of cases) {
    const { areas, full } = selectVisualAreas({ changedFiles: [file] })
    assert.deepEqual(areas, expected, `${file} must select ${expected.join(', ')}`)
    assert.equal(full, false, `${file} must not select the full package`)
  }
  assert.deepEqual(workflowCaptureNamesForAreas(['contacts']), ['contacts-list-390.png', 'contacts-list-1440.png'])
  assert.deepEqual(captureNamesForAreas(['team']), [
    'team-members-default-390.png', 'team-members-filtered-390.png', 'team-members-empty-390.png',
    'team-members-default-1440.png', 'team-members-filtered-1440.png', 'team-members-empty-1440.png',
  ])
  assert.ok(teamFixtureSource.includes('TeamMembersView'))
  assert.ok(teamFixtureSource.includes('meta name="viewport"'))
})

test('Apps & Skills keeps its localized OAuth screen captures in the settings area', () => {
  const { areas } = selectVisualAreas({ changedFiles: [
    'web/src/features/settings/AppsSkillsView.tsx',
    'web/src/api/appsSkills.ts',
    'web/src/locales/en.json',
    'web/src/locales/id.json',
  ] })
  assert.deepEqual(areas, ['settings'])
  const captures = workflowCaptureNamesForAreas(areas)
  assert.ok(captures.includes('apps-skills-390.png'))
  assert.ok(captures.includes('apps-skills-1440.png'))
  assert.ok(captures.includes('apps-skills-workspace-390.png'))
  assert.ok(captures.length <= 32)
  assert.ok(allFixtureSources.includes('apps_skills_google_sheets_oauth_setup_state'))
  assert.ok(allFixtureSources.includes('apps_skills_google_drive_oauth_setup_state'))
  assert.ok(allFixtureSources.includes('apps_skills_google_tasks_oauth_setup_state'))
  assert.ok(allFixtureSources.includes('apps_skills_google_gmail_oauth_setup_state'))
  assert.ok(allFixtureSources.includes('apps_skills_google_calendar_oauth_setup_state'))
  assert.ok(allFixtureSources.includes('apps_skills_google_docs_oauth_setup_state'))
  assert.ok(allFixtureSources.includes('apps_skills_google_chat_oauth_setup_state'))
})

test('integration overview keeps generic MCP discovery in settings screenshots', () => {
  const { areas } = selectVisualAreas({ changedFiles: [
    'web/src/features/settings/IntegrationOverview.tsx',
    'web/src/locales/en.json',
    'web/src/locales/id.json',
  ] })
  assert.deepEqual(areas, ['settings'])
  const captures = workflowCaptureNamesForAreas(areas)
  assert.ok(captures.includes('settings-integrations-mcp-390.png'))
  assert.ok(captures.includes('settings-integrations-mcp-1440.png'))
  assert.ok(allFixtureSources.includes('settings-integrations-mcp-${width}.png'))
})

// The shared markdown/diagram surfaces own diagrams+inbox+session, whose
// union (34 captures) exceeds the receipt budget now that the inbox area
// carries the answered-by-footer pair. Over-budget selections must stay
// scoped to the derived areas (bounded inside captureNamesForAreas) and
// keep their Mermaid captures — never expand to every area, and never drop
// the diagram evidence these surfaces exist to prove.
test('shared markdown surfaces stay scoped and keep mermaid over budget', () => {
  for (const file of [
    'web/src/components/ui/MarkdownRenderer.tsx',
    'web/src/components/dialogs/FilePreviewModal.tsx',
  ]) {
    const { areas, full } = selectVisualAreas({ changedFiles: [file] })
    assert.deepEqual(areas, ['diagrams', 'inbox', 'session'], `${file} must stay scoped to its own areas`)
    assert.equal(full, false, `${file} must not expand to the full package`)
    const captures = captureNamesForAreas(areas)
    assert.ok(captures.length <= 32, `${file} captures must fit the receipt budget`)
    assert.ok(mermaidCaptureNamesForAreas(areas).length > 0, `${file} must keep mermaid evidence`)
    assert.ok(captures.includes('mermaid-filepreview-390.png'), `${file} must keep file-preview mermaid evidence`)
    for (const unrelated of ['studio-390.png', 'settings-390.png', 'account-390.png', 'desktop-navigation-hover.png']) {
      assert.ok(!captures.includes(unrelated), `${file} must not capture unrelated ${unrelated}`)
    }
  }
})

// Shell, theme, context and shared primitives are rendered on every screen.
// Narrowing them to one area would claim coverage the change does not have,
// so they keep the full package — but the full package is non-diagram:
// a fallback must never drag Mermaid artefacts into unrelated tasks.
test('global shell, theme and shared component changes select the full non-diagram package', () => {
  for (const file of [
    'web/src/components/layout/AppShell.tsx',
    'web/src/components/ui/StatusDot.tsx',
    'web/src/components/ui/button.tsx',
    'web/src/context/ThemeContext.tsx',
    'web/src/main.tsx',
    'web/src/App.tsx',
    'web/src/index.css',
    'web/index.html',
    'web/vite.config.ts',
    'web/tailwind.config.js',
  ]) {
    const { areas, full } = selectVisualAreas({ changedFiles: [file] })
    assert.deepEqual(areas, NON_DIAGRAM_AREAS, `${file} must select every non-diagram area`)
    assert.equal(full, true, `${file} must select the full package`)
    assert.deepEqual(mermaidCaptureNamesForAreas(areas), [], `${file} must not select mermaid captures`)
  }
})

test('a global input keeps the full package even beside local changes', () => {
  const { areas, full } = selectVisualAreas({
    changedFiles: ['web/src/features/inbox/InboxView.tsx', 'web/src/components/layout/AppShell.tsx'],
  })
  assert.deepEqual(areas, NON_DIAGRAM_AREAS)
  assert.equal(full, true)
  assert.deepEqual(mermaidCaptureNamesForAreas(areas), [])
})

test('absolute repository paths and multiple files select the union', () => {
  const { areas } = selectVisualAreas({
    changedFiles: ['/opt/checkout/web/src/features/tasks/TaskTerminal.tsx', 'web/src/features/inbox/RoomCard.tsx'],
  })
  assert.deepEqual(areas, ['inbox', 'session'])
})

// The complaint this fixes: no selection must stay backward compatible, and a
// backend-only path must never silently produce a narrow (or empty) manifest.
// The fallback full package is non-diagram: unknown scope never implies
// Mermaid checks.
test('no selection or non-frontend changes keep the full non-diagram package', () => {
  for (const changedFiles of [undefined, '', [], 'internal/server/routes_runner.go', 'scripts/verify-ui.sh']) {
    const { areas, full } = selectVisualAreas({ changedFiles })
    assert.deepEqual(areas, NON_DIAGRAM_AREAS, `${JSON.stringify(changedFiles)} must stay full`)
    assert.equal(full, true)
    assert.deepEqual(mermaidCaptureNamesForAreas(areas), [], `${JSON.stringify(changedFiles)} must not run mermaid`)
  }
})

// Mermaid runs only for markdown / diagram / file-preview work: every
// selection that did not derive or request the diagrams area must produce
// zero mermaid captures, and the diagrams area itself must produce them.
test('only diagram selections produce mermaid captures', () => {
  for (const area of NON_DIAGRAM_AREAS) {
    assert.deepEqual(mermaidCaptureNamesForAreas([area]), [], `${area} alone must not capture mermaid`)
  }
  assert.ok(mermaidCaptureNamesForAreas(['diagrams']).length > 0, 'diagrams alone must capture mermaid')
  const derived = selectVisualAreas({ changedFiles: ['web/src/features/inbox/ChatMarkdown.tsx'] })
  assert.deepEqual(derived.areas, ['diagrams', 'inbox'])
  assert.ok(mermaidCaptureNamesForAreas(derived.areas).length > 0)
  const sponsorLike = selectVisualAreas({ changedFiles: ['web/src/features/projects/SponsorPage.tsx'] })
  assert.deepEqual(mermaidCaptureNamesForAreas(sponsorLike.areas), [], 'unrelated feature work must not capture mermaid')
})

// The Mermaid loader family owns diagrams on its own: the Vite plugin that
// serves the lazy asset and defines __CUAN_MERMAID_URL__, the declaration of
// that global, and the browser-check scripts that build/assert the diagram
// surfaces. None of them is a component, so they used to fall back to the
// full non-diagram package (21 captures, 0 Mermaid) — a loader-only change
// got no diagram evidence at all. Each must now derive exactly the diagrams
// area: chat + file-preview captures, no workflow captures dragged in.
test('mermaid loader script family maps to the diagrams area', () => {
  for (const file of [
    'web/mermaid-assets.ts',
    'web/src/vite-env.d.ts',
    'web/scripts/check-mermaid.mjs',
    'web/scripts/mermaid-browser-checks.mjs',
  ]) {
    const { areas, full } = selectVisualAreas({ changedFiles: [file] })
    assert.deepEqual(areas, ['diagrams'], `${file} must select only diagrams`)
    assert.equal(full, false, `${file} must not select the full package`)
    const mermaids = mermaidCaptureNamesForAreas(areas)
    assert.ok(mermaids.includes('mermaid-390-light.png'), `${file} must keep chat diagram evidence`)
    assert.ok(mermaids.includes('mermaid-filepreview-390.png'), `${file} must keep file-preview diagram evidence`)
    assert.ok(mermaids.includes('mermaid-invalid-390.png'), `${file} must keep invalid-syntax fallback evidence`)
    assert.deepEqual(workflowCaptureNamesForAreas(areas), [], `${file} must not drag workflow captures`)
    assert.ok(captureNamesForAreas(areas).length <= 32, `${file} captures must fit the receipt budget`)
  }
  // The boundary the other way: ordinary inbox work still derives no Mermaid.
  const inbox = selectVisualAreas({ changedFiles: ['web/src/features/inbox/InboxView.tsx'] })
  assert.deepEqual(mermaidCaptureNamesForAreas(inbox.areas), [], 'InboxView must stay at 0 mermaid captures')
})

test('native Inbox archive approval selects before and after evidence', () => {
  const { areas, full } = selectVisualAreas({ changedFiles: [
    'internal/server/inbox_resolution_approval.go',
    'web/scripts/verify-inbox-work-panel.mjs',
  ] })
  assert.deepEqual(areas, ['inbox'])
  assert.equal(full, false)
  for (const width of [390, 1440]) {
    assert.ok(workflowCaptureNamesForAreas(areas).includes(`inbox-resolution-approval-${width}.png`))
    assert.ok(workflowCaptureNamesForAreas(areas).includes(`inbox-resolution-result-${width}.png`))
  }
})

test('InboxActivity routes to its lightweight fixture without launching the full inbox workflow', () => {
  const { areas, full } = selectVisualAreas({ changedFiles: ['web/src/features/inbox/InboxActivity.tsx'] })
  assert.deepEqual(areas, ['inbox-activity'])
  assert.equal(full, false)
  assert.deepEqual(workflowCaptureNamesForAreas(areas), [])
  assert.ok(captureNamesForAreas(areas).includes('inbox-activity-thinking-390-dark.png'))
  assert.ok(captureNamesForAreas(areas).includes('inbox-activity-thinking-1440-dark.png'))
  assert.ok(captureNamesForAreas(areas).includes('inbox-activity-390-light.png'))
  assert.ok(captureNamesForAreas(areas).includes('inbox-activity-1440-light.png'))
  assert.ok(captureNamesForAreas(areas).length <= 32)
})

test('TaskCompletionCard routes to its lightweight fixture without launching the full inbox workflow', () => {
  const { areas, full } = selectVisualAreas({ changedFiles: ['web/src/features/inbox/TaskCompletionCard.tsx'] })
  assert.deepEqual(areas, ['task-completion'])
  assert.equal(full, false)
  assert.deepEqual(workflowCaptureNamesForAreas(areas), [])
  assert.deepEqual(captureNamesForAreas(areas), ['task-completion-calm-390.png', 'task-completion-calm-1440.png'])
})

test('conversation-workflow and conversation-status route to inbox-tabs fast path', () => {
  for (const file of [
    'web/src/features/inbox/conversation-workflow.ts',
    'web/src/features/inbox/conversation-status.ts',
  ]) {
    const { areas, full } = selectVisualAreas({ changedFiles: [file] })
    assert.deepEqual(areas, ['inbox-tabs'], `${file} must select inbox-tabs`)
    assert.equal(full, false)
    assert.deepEqual(captureNamesForAreas(areas), ['inbox-active-390.png', 'inbox-active-1440.png'])
  }
  const verifyUiSrc = fs.readFileSync(new URL('../scripts/verify-ui.mjs', import.meta.url), 'utf8')
  assert.ok(verifyUiSrc.includes('CUAN_INBOX_TABS_ONLY'), 'verify-ui.mjs must pass CUAN_INBOX_TABS_ONLY for inbox-tabs-only runs')
})

test('SchedulesView routes to its scoped schedules fast path with duplicate and empty-search captures', () => {
  const { areas, full } = selectVisualAreas({ changedFiles: ['web/src/features/schedules/SchedulesView.tsx'] })
  assert.deepEqual(areas, ['schedules'])
  assert.equal(full, false)
  assert.deepEqual(captureNamesForAreas(areas), [
    'schedules-390.png',
    'schedules-1440.png',
    'schedules-duplicated-390.png',
    'schedules-duplicated-1440.png',
    'schedules-search-empty-390.png',
    'schedules-search-empty-1440.png',
  ])
  const verifyUiSrc = fs.readFileSync(new URL('../scripts/verify-ui.mjs', import.meta.url), 'utf8')
  assert.ok(verifyUiSrc.includes('CUAN_SCHEDULES_ONLY'), 'verify-ui.mjs must pass CUAN_SCHEDULES_ONLY for schedules-only runs')
})

test('explicit areas accept only known names', () => {
  assert.deepEqual(parseVisualAreas('inbox,navigation'), ['inbox', 'navigation'])
  assert.deepEqual(parseVisualAreas('all'), VISUAL_AREAS)
  assert.equal(parseVisualAreas(''), null)
  assert.throws(() => parseVisualAreas('inbox,nope'), /Unknown visual area: nope/)
})

// Every curated capture must be a real screenshot the fixture produces,
// otherwise a selected area would fail at runtime with "missing evidence".
test('every curated capture exists in the real fixtures', () => {
  const templateFor = (name) => {
    if (name === 'mermaid-390-light.png' || name === 'mermaid-1440-light.png') return 'mermaid-${width}-${theme}.png'
    if (name === 'mermaid-viewer-390-light.png') return 'mermaid-viewer-${width}-${theme}.png'
    if (name === 'mermaid-invalid-390.png') return 'mermaid-invalid-${width}.png'
    return name.replace(/-(390|1440)\.png$/, '-${width}.png')
  }
  for (const name of captureNamesForAreas(VISUAL_AREAS)) {
    const template = templateFor(name)
    const source = name.startsWith('mermaid-')
      ? mermaidSource
      : name.startsWith('project-deployments-secret-') ? projectsFixtureSource : allFixtureSources
    if (template.includes('${width}') || template.includes('${theme}')) {
      assert.ok(source.includes(template), `${name} must be captured via ${template}`)
    } else {
      assert.ok(source.includes(template), `${name} must be captured literally`)
    }
  }
})

test('selected areas stay within the native receipt budget', () => {
  // Explicitly requesting every area (diagrams included) is a genuine
  // diagram request: the bounded full package plus the diagrams captures.
  assert.equal(workflowCaptureNamesForAreas(VISUAL_AREAS).length, 22)
  // 21 baseline workflow + 2 task-detail captures + 10 diagram captures;
  // one low-priority hover state is dropped to stay within the 32-image cap.
  assert.equal(captureNamesForAreas(VISUAL_AREAS).length, 32)
  assert.equal(captureNamesForAreas(NON_DIAGRAM_AREAS).length, 23)
  assert.equal(mermaidCaptureNamesForAreas(NON_DIAGRAM_AREAS).length, 0)
  for (const area of VISUAL_AREAS) {
    const names = captureNamesForAreas([area])
    assert.ok(names.length > 0, `${area} must have evidence`)
    assert.ok(names.length <= 32, `${area} exceeds the receipt budget`)
  }
})

// Regression: the Mermaid unification touched the file preview dialog, the
// shared markdown renderer and chat markdown together. Their union
// (diagrams+inbox+session, plus navigation from the dialog catch-all)
// produced more captures than the receipt budget and verify-ui rejected
// the whole run before capturing anything. Any selectable combination must
// fit the budget by bounding to its own scope, never by expanding to every
// area — scope expansion is what made unrelated tasks produce mermaid and
// full-page screenshot artefacts.
test('combined area selections never exceed the native receipt budget', () => {
  for (let mask = 1; mask < 1 << VISUAL_AREAS.length; mask++) {
    const requested = VISUAL_AREAS.filter((_, index) => mask & (1 << index))
    const { areas } = selectVisualAreas({ requested: requested.join(',') })
    assert.ok(
      captureNamesForAreas(areas).length <= 32,
      `${requested.join(', ')} must select within the receipt budget`,
    )
  }

  const unifiedMermaidFiles = [
    'web/src/components/dialogs/FilePreviewModal.tsx',
    'web/src/components/ui/MarkdownRenderer.tsx',
    'web/src/features/inbox/ChatMarkdown.tsx',
    'web/src/features/inbox/chat-markdown.css',
  ]
  // The inbox area grew by the answered-by-footer pair (26 captures), so the
  // diagrams+inbox+session union (34) exceeds the receipt budget and is
  // bounded within its own scope (full-package subset + diagrams) instead
  // of expanding to every area or failing the run.
  const { areas, full } = selectVisualAreas({ changedFiles: unifiedMermaidFiles })
  assert.deepEqual(areas, ['diagrams', 'inbox', 'session'])
  assert.equal(full, false)
  assert.ok(captureNamesForAreas(areas).length <= 32)
  assert.ok(mermaidCaptureNamesForAreas(areas).length > 0)
})

test('InboxTerminalShortcut routes to inbox-terminal instead of all 32 inbox captures', () => {
  const selection = selectVisualAreas({ changedFiles: ['web/src/features/inbox/InboxTerminalShortcut.tsx'] })
  assert.deepEqual(selection.areas, ['inbox-terminal'])
  const captures = captureNamesForAreas(selection.areas)
  assert.equal(captures.length, 10)
  assert.ok(captures.every((name) => name.startsWith('inbox-terminal-')))
})

test('verify-ui scopes Playwright blocks via CUAN_UI_SELECTED_AREAS only for narrow non-navigation runs', () => {
  const verifyUiSource = fs.readFileSync(path.join(scripts, 'verify-ui.mjs'), 'utf8')
  assert.ok(
    verifyUiSource.includes("CUAN_UI_SELECTED_AREAS: selection.full ? '' : areas.join(',')"),
    'verify-ui must clear CUAN_UI_SELECTED_AREAS on full selections and forward narrow areas',
  )
  assert.ok(
    verifyUiSource.includes("CUAN_INBOX_TERMINAL_ONLY: '1'") &&
      fixtureSource.includes("const inboxTerminalOnly=process.env.CUAN_INBOX_TERMINAL_ONLY==='1'"),
    'verify-ui and verify-inbox-work-panel must support the CUAN_INBOX_TERMINAL_ONLY fast path',
  )
  assert.ok(
    fixtureSource.includes("rawSelectedAreas.includes('navigation')"),
    'verify-inbox-work-panel must still run full checks when navigation chrome is selected',
  )
  assert.ok(
    fixtureSource.includes("wantsArea('settings')") && fixtureSource.includes("wantsArea('account')"),
    'verify-inbox-work-panel must gate settings and account blocks independently',
  )
})

test('web/scripts and fixture modules have no undeclared identifier errors (TS2304/TS2552)', () => {
  const files = [
    ...fs.readdirSync(scripts).filter((f) => f.endsWith('.mjs')).map((f) => path.join(scripts, f)),
    ...fs.readdirSync(fixturesDir).filter((f) => f.endsWith('.mjs')).map((f) => path.join(fixturesDir, f)),
  ]
  const program = ts.createProgram(files, {
    allowJs: true,
    checkJs: true,
    noEmit: true,
    target: ts.ScriptTarget.ESNext,
    module: ts.ModuleKind.ESNext,
    moduleResolution: ts.ModuleResolutionKind.Bundler,
  })
  const undeclared = ts.getPreEmitDiagnostics(program)
    .filter((d) => d.code === 2304 || d.code === 2552)
    .map((d) => {
      const { line, character } = d.file.getLineAndCharacterOfPosition(d.start)
      return `${path.relative(scripts, d.file.fileName)}:${line + 1}:${character + 1} TS${d.code}: ${ts.flattenDiagnosticMessageText(d.messageText, ' ')}`
    })
  assert.deepEqual(undeclared, [], `Found undeclared identifiers in web/scripts:\n${undeclared.join('\n')}`)
})
