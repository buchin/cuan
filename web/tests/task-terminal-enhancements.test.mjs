import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const rootDir = path.resolve(__dirname, '..')

test('1. Mobile Keyboard Logic: Sticky modifiers, repeat handles, and key definitions', async () => {
  const keyboardLogicPath = path.join(
    rootDir,
    'src/features/tasks/terminal/mobile-keyboard.ts',
  )
  assert.ok(fs.existsSync(keyboardLogicPath), 'mobile-keyboard.ts must exist')

  const {
    applyStickyModifiers,
    toggleStickyMod,
    EMPTY_STICKY_MODS,
    MOBILE_KEYBOARD_ROW1,
    MOBILE_KEYBOARD_ROW2,
  } = await import('../src/features/tasks/terminal/mobile-keyboard.ts')

  // Row 1 layout verification
  const row1Ids = MOBILE_KEYBOARD_ROW1.map((k) => k.id)
  assert.deepEqual(row1Ids, ['esc', 'tab', 'slash', 'dash', 'up', 'end', 'pgup'])

  // Row 2 layout verification
  const row2Ids = MOBILE_KEYBOARD_ROW2.map((k) => k.id)
  assert.deepEqual(row2Ids, ['ctrl', 'alt', 'shift', 'left', 'down', 'right', 'pgdn'])

  // Sticky toggle
  let mods = { ...EMPTY_STICKY_MODS }
  mods = toggleStickyMod(mods, 'ctrl')
  assert.equal(mods.ctrl, true)
  assert.equal(mods.alt, false)

  // Ctrl+C (SIGINT interrupt) mapping
  const ctrlCResult = applyStickyModifiers('c', mods)
  assert.equal(ctrlCResult.payload, '\x03', 'Ctrl+C must map to ASCII 0x03 (^C)')
  assert.equal(ctrlCResult.consumed, true)
  assert.equal(ctrlCResult.nextMods.ctrl, false, 'Modifier must be consumed after character chord')

  // Ctrl+D (EOF) mapping
  const ctrlDResult = applyStickyModifiers('d', { ctrl: true, alt: false, shift: false })
  assert.equal(ctrlDResult.payload, '\x04', 'Ctrl+D must map to ASCII 0x04 (EOT/EOF)')

  // Ctrl+V -> Browser paste action
  const ctrlVResult = applyStickyModifiers('v', { ctrl: true, alt: false, shift: false })
  assert.equal(ctrlVResult.clipboardAction, 'paste', 'Sticky Ctrl+V must trigger browser clipboard paste')
  assert.equal(ctrlVResult.payload, '', 'Sticky Ctrl+V must not send raw SYN byte')

  // Navigation under sticky mod retains modifier latch
  const navResult = applyStickyModifiers('\x1b[A', { ctrl: true, alt: false, shift: false })
  assert.equal(navResult.consumed, false, 'Navigation keys must not unlatch sticky mod')
  assert.equal(navResult.nextMods.ctrl, true)

  // Alt modifier mapping
  const altResult = applyStickyModifiers('x', { ctrl: false, alt: true, shift: false })
  assert.equal(altResult.payload, '\x1bx', 'Alt+x must prepend ESC')

  // Shift modifier mapping
  const shiftResult = applyStickyModifiers('g', { ctrl: false, alt: false, shift: true })
  assert.equal(shiftResult.payload, 'G', 'Shift+g must uppercase')
})

test('2. MobileTerminalKeyboard: Quick actions and anti-blur pointer events', () => {
  const componentPath = path.join(
    rootDir,
    'src/features/tasks/terminal/MobileTerminalKeyboard.tsx',
  )
  assert.ok(fs.existsSync(componentPath), 'MobileTerminalKeyboard.tsx must exist')
  const content = fs.readFileSync(componentPath, 'utf8')

  // Verify quick action buttons exist
  assert.match(content, /Ctrl\+C/, 'Quick Ctrl+C button must be rendered')
  assert.match(content, /Enter/, 'Enter button must be rendered')
  assert.match(content, /Copy/, 'Copy button must be rendered')
  assert.match(content, /Paste/, 'Paste button must be rendered')
  assert.match(content, /Clear/, 'Clear button must be rendered')

  // Verify anti-blur prevention for mobile soft keyboard
  assert.match(
    content,
    /onPointerDown=\{.*?preventDefault\(\)/s,
    'PointerDown must preventDefault to keep soft keyboard open',
  )
  assert.match(content, /touch-manipulation/, 'Must have touch-manipulation CSS class')
})

test('3. TerminalContextMenu: Right-click and touch power tools', () => {
  const contextMenuPath = path.join(
    rootDir,
    'src/features/tasks/terminal/TerminalContextMenu.tsx',
  )
  assert.ok(fs.existsSync(contextMenuPath), 'TerminalContextMenu.tsx must exist')
  const content = fs.readFileSync(contextMenuPath, 'utf8')

  assert.match(content, /onCopy/, 'Must have onCopy action')
  assert.match(content, /onPaste/, 'Must have onPaste action')
  assert.match(content, /onSelectAll/, 'Must have onSelectAll action')
  assert.match(content, /onInterrupt/, 'Must have onInterrupt action')
  assert.match(content, /onToggleFullscreen/, 'Must have onToggleFullscreen action')
  assert.match(content, /onClear/, 'Must have onClear action')
})

test('4. TaskTerminal: Clickable web links, soft-reconnect, and fullscreen support', () => {
  const terminalPath = path.join(
    rootDir,
    'src/features/tasks/TaskTerminal.tsx',
  )
  const content = fs.readFileSync(terminalPath, 'utf8')

  // WebLinksAddon integration
  assert.match(content, /@xterm\/addon-web-links/, 'Must import @xterm/addon-web-links')
  assert.match(content, /new WebLinksAddon\(\)/, 'Must instantiate and load WebLinksAddon')

  // Mobile accessory keyboard integration
  assert.match(content, /MobileTerminalKeyboard/, 'Must render MobileTerminalKeyboard')

  // Context menu integration
  assert.match(content, /TerminalContextMenu/, 'Must render TerminalContextMenu')

  // Fullscreen support
  assert.match(content, /isFullscreen/, 'Must have isFullscreen state')
  assert.match(content, /fixed inset-0 z-50/, 'Must support full viewport overlay')

  // Soft reconnect resilience: does not call terminal.dispose on reconnect
  assert.match(content, /isReconnecting/, 'Must manage isReconnecting state')
  assert.match(content, /t\.reset\(\)/, 'Must reset buffer cleanly on soft reconnect')
})

test('5. Localization: Indonesian dictionary contains all new terminal action strings', () => {
  const idLocalePath = path.join(rootDir, 'src/locales/id.json')
  const idLocale = JSON.parse(fs.readFileSync(idLocalePath, 'utf8'))

  const requiredKeys = [
    'Send Ctrl+C (Interrupt)',
    'Clear terminal',
    'Clear screen',
    'Fullscreen',
    'Exit fullscreen',
    'Toggle fullscreen',
    'Copy selection',
    'Copy all output',
    'Paste into terminal',
    'Select all',
    'Selected text copied.',
    'Output copied.',
    'Clipboard access denied by browser.',
  ]

  for (const key of requiredKeys) {
    assert.ok(idLocale[key], `id.json must contain translation for "${key}"`)
  }
})

test('6. Mobile-Safe Top Navbar Layout (< 360px): Single clean row and no button overlap', () => {
  const sessionPagePath = path.join(
    rootDir,
    'src/features/tasks/TaskSessionPage.tsx',
  )
  const headerPath = path.join(
    rootDir,
    'src/features/tasks/terminal/TerminalSessionHeader.tsx',
  )
  const switcherPath = path.join(
    rootDir,
    'src/features/tasks/terminal/ActiveTerminalSwitcher.tsx',
  )
  assert.ok(fs.existsSync(sessionPagePath), 'TaskSessionPage.tsx must exist')
  const content = fs.readFileSync(sessionPagePath, 'utf8')
  const headerContent = fs.readFileSync(headerPath, 'utf8')
  const switcherContent = fs.readFileSync(switcherPath, 'utf8')

  // Header must be a single compact responsive row, not stacked rows
  assert.ok(
    content.includes('<TerminalSessionHeader'),
    'TaskSessionPage must render shared TerminalSessionHeader'
  )
  assert.ok(
    headerContent.includes('dark relative flex h-10 shrink-0 items-center justify-between border-b border-[#303136] bg-[#17181c]') &&
      headerContent.includes('text-[#e8e8ea]'),
    'Terminal header must stay a compact row on the dark terminal surface'
  )
  assert.ok(
    (content.match(/border-b border-\[#303136\] bg-\[#17181c\]/g) || []).length >= 2,
    'Both TaskSessionPage headers must use the dark terminal surface'
  )

  // Secondary Row on Mobile must be eliminated to prevent vertical waste and collision
  assert.ok(
    !content.includes('Secondary Row on Mobile') && !headerContent.includes('Secondary Row on Mobile'),
    'Secondary row on mobile must be eliminated'
  )

  // Title must have min-w-0 and truncate
  assert.match(
    switcherContent,
    /<h2[\s\S]*?truncate[\s\S]*?>/,
    'Task title must truncate with min-w-0 to prevent layout blow-out'
  )

  // Terminal controls mount into the single header row on every viewport.
  // A separate, half-empty mobile toolbar row is what the owner asked to remove.
  assert.ok(
    content.includes('controlsRef={setTerminalControls}') &&
      headerContent.includes('ref={controlsRef}') &&
      (headerContent.includes('className="flex shrink-0 items-center gap-0.5"') ||
        headerContent.includes('className="flex shrink-0 items-center gap-1"')),
    'Terminal action buttons must mount into the header on mobile and desktop (no second row)'
  )
  assert.ok(
    !content.includes('<ReloadButton') && !headerContent.includes('<ReloadButton'),
    'Reload button eliminated from terminal navbar to prevent header clutter'
  )

  // Working badge and info button must be present in clean right container
  assert.match(headerContent, /\{statusBadge\}/, 'Status badge must be rendered')
  assert.match(headerContent, /aria-label="Detail"/, 'Detail/Info button must be rendered')
})

test('7. Conditional Virtual Keyboard & Expandable Accessory Drawer', () => {
  const keyboardPath = path.join(
    rootDir,
    'src/features/tasks/terminal/MobileTerminalKeyboard.tsx',
  )
  const terminalPath = path.join(
    rootDir,
    'src/features/tasks/TaskTerminal.tsx',
  )

  const keyboardContent = fs.readFileSync(keyboardPath, 'utf8')
  const terminalContent = fs.readFileSync(terminalPath, 'utf8')

  // Appearance is driven by the primary input capability, not the window width:
  // a narrowed desktop browser must not surface the bar, and the bar itself must
  // not carry a width breakpoint that would hide it on a legitimate wide touchscreen.
  assert.doesNotMatch(
    keyboardContent,
    /className=\{`sm:hidden/,
    'MobileTerminalKeyboard must not gate its own visibility on a width breakpoint'
  )
  assert.match(
    terminalContent,
    /const isTouchMobile = hasPrimaryTouchInput\(\)/,
    'TaskTerminal must decide accessory-key visibility from the primary touch capability'
  )
  assert.doesNotMatch(
    terminalContent,
    /isTouchMobile = [^\n]*max-width:\s*768px/,
    'A narrowed desktop window must not be treated as a touch device'
  )

  // Must have expandable drawer toggle (Kbd button)
  assert.match(
    keyboardContent,
    /setShowExtended/,
    'Must have showExtended state for expandable drawer'
  )
  assert.match(
    keyboardContent,
    /<span>Kbd<\/span>/,
    'Must render Kbd toggle button'
  )

  // Must have hide/close button
  assert.match(
    keyboardContent,
    /title="Hide keyboard toolbar"/,
    'Must have hide toolbar button'
  )

  // TaskTerminal must manage conditional mobile keyboard state
  assert.match(
    terminalContent,
    /isMobileKeyboardActive/,
    'TaskTerminal must manage isMobileKeyboardActive state'
  )
  assert.match(
    terminalContent,
    /\{!readOnly && isMobileKeyboardActive && isTaskActive && \(\s*<MobileTerminalKeyboard/,
    'MobileTerminalKeyboard must only render when active and writable'
  )


})

test('8. Mobile Floating Prompt Bar (Isolated Input Capture)', () => {
  const keyboardPath = path.join(
    rootDir,
    'src/features/tasks/terminal/MobileTerminalKeyboard.tsx',
  )
  const content = fs.readFileSync(keyboardPath, 'utf8')

  // Isolated floating prompt form
  assert.match(content, /handleSendPrompt/, 'Must have handleSendPrompt handler')
  assert.match(content, /promptInputRef/, 'Must have ref for isolated input capture')
  assert.match(content, /<form[^>]*onSubmit=\{handleSendPrompt\}/, 'Must render isolated prompt form')
  assert.match(content, /<input[^>]*ref=\{promptInputRef\}/, 'Must render native prompt input field')
  assert.match(content, /placeholder="Type command or input\.\.\."/, 'Must provide prompt placeholder')
  assert.match(content, /<Send className="h-3\.5 w-3\.5"/, 'Must render Send button icon')

  // History recall (Up/Down arrows)
  assert.match(content, /handlePromptKeyDown/, 'Must have keyboard event handler for command history')
  assert.match(content, /ArrowUp/, 'Must support ArrowUp command history recall')

  // HTML viewport interactive-widget setting for Android virtual keyboard
  const htmlPath = path.join(rootDir, 'index.html')
  const htmlContent = fs.readFileSync(htmlPath, 'utf8')
  assert.match(
    htmlContent,
    /interactive-widget=resizes-content/,
    'Viewport meta must include interactive-widget=resizes-content for soft keyboard resilience',
  )
})

test('9. Navigation & Deep Link Task Card Inbox: Detail vs Terminal routing', () => {
  const taskUiPath = path.join(rootDir, 'src/features/tasks/task-ui.ts')
  const cardPath = path.join(rootDir, 'src/features/tasks/TaskItemCard.tsx')
  const appPath = path.join(rootDir, 'src/App.tsx')

  const taskUiContent = fs.readFileSync(taskUiPath, 'utf8')
  const cardContent = fs.readFileSync(cardPath, 'utf8')
  const appContent = fs.readFileSync(appPath, 'utf8')

  // task-ui.ts must export taskDetailUrl and taskTerminalUrl
  assert.match(taskUiContent, /export function taskDetailUrl/, 'task-ui.ts must export taskDetailUrl')
  assert.match(taskUiContent, /export function taskTerminalUrl/, 'task-ui.ts must export taskTerminalUrl')

  // TaskItemCard must import and use taskDetailUrl and taskTerminalUrl
  assert.match(cardContent, /taskDetailUrl/, 'TaskItemCard must import taskDetailUrl')
  assert.match(cardContent, /taskTerminalUrl/, 'TaskItemCard must import taskTerminalUrl')
  assert.match(cardContent, /to=\{detailUrl\}/, 'Detail button must link to detailUrl')
  assert.match(cardContent, /to=\{terminalUrl\}/, 'Live Terminal button must link to terminalUrl')
  assert.doesNotMatch(cardContent, /to=\{terminalUrl\}[\s\S]{1,250}?onClick\(currentTask\)/, 'Live Terminal button must not intercept navigation with onClick')

  // App.tsx must support deep link task detail via activeDetailTaskId
  assert.match(appContent, /activeDetailTaskId/, 'App.tsx must define activeDetailTaskId')
  assert.match(appContent, /handleCloseSidePeek/, 'App.tsx must support smooth close back to taskReturnTo')
})

test('10. Work not found & Terminal Session Error Boundary Handling', () => {
  const sessionPagePath = path.join(rootDir, 'src/features/tasks/TaskSessionPage.tsx')
  const projectWorkViewPath = path.join(rootDir, 'src/features/projects/ProjectWorkView.tsx')

  const sessionContent = fs.readFileSync(sessionPagePath, 'utf8')
  const projectContent = fs.readFileSync(projectWorkViewPath, 'utf8')

  // TaskSessionPage must render error header and structured card on !detail (no raw unstyled p)
  assert.match(sessionContent, /AlertCircle/, 'TaskSessionPage must import AlertCircle for error boundary')
  assert.match(sessionContent, /role=\{error \? 'alert' : 'status'\}/, 'TaskSessionPage must render structured error boundary container')
  assert.match(sessionContent, /t\('Work or session not found'\)/, 'TaskSessionPage must render fallback message')

  // TaskSessionPage on !attempt must provide clear finished / ended state
  assert.match(sessionContent, /t\('Terminal session completed'\)/, 'TaskSessionPage must handle finished attempt with clear title')

  // ProjectWorkView must fetch direct task with tasksApi.get(taskId) and provide error boundary with Back button
  assert.match(projectContent, /tasksApi\.get\(taskId\)/, 'ProjectWorkView must fetch missing task by ID directly')
  assert.match(projectContent, /t\('Work or session not found'\)/, 'ProjectWorkView must render structured error state')
  assert.match(projectContent, /to=\{backURL\}/, 'ProjectWorkView must provide back button')
})

test('11. Chat timeout & interrupted reply recovery handling', () => {
  const inboxActivityPath = path.join(rootDir, 'src/features/inbox/InboxActivity.tsx')
  const inboxActivityContent = fs.readFileSync(inboxActivityPath, 'utf8')

  // Functional failed/interrupted cases live in inbox-recovery-controls.test.mjs.
  assert.match(inboxActivityContent, /inboxRecoveryControls\(q.state, q.recovery_action, accessBlocked\)/, 'Reply recovery must use the shared policy')
  assert.match(inboxActivityContent, /t\(recovering \? 'Trying again…' : 'Try again'\)/, 'Try again action must be rendered')
})

test('12. Detached / Popout Window Terminal Architecture and Sync', () => {
  const appPath = path.join(rootDir, 'src/App.tsx')
  const sessionPagePath = path.join(rootDir, 'src/features/tasks/TaskSessionPage.tsx')
  const taskTerminalPath = path.join(rootDir, 'src/features/tasks/TaskTerminal.tsx')
  const projectsWorkspacePath = path.join(rootDir, 'src/features/projects/ProjectsWorkspace.tsx')
  const projectsViewPath = path.join(rootDir, 'src/features/projects/ProjectsView.tsx')
  const idLocalePath = path.join(rootDir, 'src/locales/id.json')
  const enLocalePath = path.join(rootDir, 'src/locales/en.json')

  const appContent = fs.readFileSync(appPath, 'utf8')
  const sessionContent = fs.readFileSync(sessionPagePath, 'utf8')
  const terminalContent = fs.readFileSync(taskTerminalPath, 'utf8')
  const workspaceContent = fs.readFileSync(projectsWorkspacePath, 'utf8')
  const viewContent = fs.readFileSync(projectsViewPath, 'utf8')
  const idLocale = JSON.parse(fs.readFileSync(idLocalePath, 'utf8'))
  const enLocale = JSON.parse(fs.readFileSync(enLocalePath, 'utf8'))

  // App.tsx must support popout mode without AppShell chrome
  assert.match(appContent, /get\('popout'\)\s*===\s*'true'/, 'App.tsx must detect popout query')
  assert.match(appContent, /isPopout\s*&&\s*isTerminalSession/, 'App.tsx must gate on isPopout && isTerminalSession')

  // TaskSessionPage must adapt header and title in popout mode
  assert.match(sessionContent, /isPopout\s*:\s*propIsPopout/, 'TaskSessionPage must support isPopout prop')
  assert.match(sessionContent, /document\.title\s*=/, 'TaskSessionPage must update native window title')
  assert.match(sessionContent, /window\.close\(\)/, 'TaskSessionPage must support closing the popup window')

  // TaskTerminal must support ExternalLink popout button and broadcast sync
  assert.match(terminalContent, /handlePopout/, 'TaskTerminal must define handlePopout')
  assert.match(terminalContent, /BroadcastChannel/, 'TaskTerminal must synchronize state across windows')
  assert.match(terminalContent, /window\.open\(/, 'TaskTerminal must open popout window')

  // Project cards must support launching popout terminal
  assert.match(workspaceContent, /handleOpenProjectTerminal\([^)]*,\s*true\)/, 'ProjectsWorkspace must support opening popout terminal')
  assert.match(viewContent, /handleOpenProjectTerminal\([^)]*,\s*true\)/, 'ProjectsView must support opening popout terminal')

  // Locales must have all popout strings
  assert.ok(idLocale['Open terminal in separate window'], 'id.json must contain Open terminal in separate window')
  assert.ok(enLocale['Open terminal in separate window'], 'en.json must contain Open terminal in separate window')
  assert.ok(idLocale['Terminal aktif di jendela terpisah'], 'id.json must contain Terminal aktif di jendela terpisah')
  assert.ok(enLocale['Terminal aktif di jendela terpisah'], 'en.json must contain Terminal aktif di jendela terpisah')
})

test('13. Smooth Mobile Terminal Tap and Session Buffer Preservation', () => {
  const taskTerminalPath = path.join(rootDir, 'src/features/tasks/TaskTerminal.tsx')
  const projectsWorkspacePath = path.join(rootDir, 'src/features/projects/ProjectsWorkspace.tsx')
  const taskSessionPath = path.join(rootDir, 'src/features/tasks/TaskSessionPage.tsx')

  const terminalContent = fs.readFileSync(taskTerminalPath, 'utf8')
  const workspaceContent = fs.readFileSync(projectsWorkspacePath, 'utf8')
  const sessionContent = fs.readFileSync(taskSessionPath, 'utf8')

  // 1. ProjectsWorkspace must guard auto-open to prevent back-button loops
  assert.match(workspaceContent, /terminalAutoOpenedRef/, 'ProjectsWorkspace must use terminalAutoOpenedRef to prevent back loops')

  // 2. TaskSessionPage must not destroy TaskTerminal on attempt id update
  assert.match(sessionContent, /key=\{isDedicatedTerminal\s*\?\s*taskId\s*:\s*taskId\}/, 'TaskSessionPage must preserve TaskTerminal across attempt transitions')

  // 3. TaskTerminal must support project-term session preservation and tap-to-focus on mobile
  assert.match(terminalContent, /data\.session_id === paintedSession\.current/, 'TaskTerminal must preserve a painted session by its handshake ID')
  assert.match(terminalContent, /inputmode.*text/, 'TaskTerminal must set inputmode text on short touch tap')
})

test('14. Mobile Haptic Feedback & Nerd Font CLI Glyphs Support', () => {
  const keyboardPath = path.join(rootDir, 'src/features/tasks/terminal/MobileTerminalKeyboard.tsx')
  const terminalPath = path.join(rootDir, 'src/features/tasks/TaskTerminal.tsx')
  const cssPath = path.join(rootDir, 'src/features/tasks/task-workspace.css')
  const regularFont = path.join(rootDir, 'public/fonts/JetBrainsMonoNerdFontMono-Regular.woff2')
  const boldFont = path.join(rootDir, 'public/fonts/JetBrainsMonoNerdFontMono-Bold.woff2')

  const keyboardContent = fs.readFileSync(keyboardPath, 'utf8')
  const terminalContent = fs.readFileSync(terminalPath, 'utf8')
  const cssContent = fs.readFileSync(cssPath, 'utf8')

  // 1. MobileTerminalKeyboard must have haptic vibration helper
  assert.match(keyboardContent, /triggerHaptic/, 'MobileTerminalKeyboard must define triggerHaptic')
  assert.match(keyboardContent, /navigator\.vibrate/, 'MobileTerminalKeyboard must use navigator.vibrate')

  // 2. TaskTerminal and CSS must configure JetBrainsMono NFM
  assert.match(terminalContent, /JetBrainsMono NFM/, 'TaskTerminal must load JetBrainsMono NFM')
  assert.match(cssContent, /JetBrainsMono NFM/, 'task-workspace.css must define JetBrainsMono NFM @font-face')

  // 3. Font asset woff2 files must exist
  assert.ok(fs.existsSync(regularFont), 'JetBrainsMonoNerdFontMono-Regular.woff2 must exist in public/fonts')
  assert.ok(fs.existsSync(boldFont), 'JetBrainsMonoNerdFontMono-Bold.woff2 must exist in public/fonts')
})

test('15. Single-Tap Mobile Virtual Keyboard Focus and Non-Collapsing Composer', () => {
  const taskTerminalPath = path.join(rootDir, 'src/features/tasks/TaskTerminal.tsx')
  const content = fs.readFileSync(taskTerminalPath, 'utf8')

  // 1. Textarea must be positioned within the viewport with inputmode and enterkeyhint
  assert.match(content, /terminal\.textarea\.setAttribute\('inputmode',\s*'text'\)/, 'Must set inputmode text on xterm textarea')
  assert.match(content, /terminal\.textarea\.setAttribute\('enterkeyhint',\s*'send'\)/, 'Must set enterkeyhint send on xterm textarea')
  assert.match(content, /terminal\.textarea\.style\.position\s*=\s*'absolute'/, 'Must position textarea in viewport to avoid offscreen soft-keyboard suppression')

  // 2. onTouchEnd must synchronously invoke .focus({ preventScroll: true })
  assert.match(content, /terminal\.textarea\.focus\(\{\s*preventScroll:\s*true\s*\}\)/, 'Must call preventScroll focus on touch gesture')

  // 3. update() must keep accessory open for terminal helper focus without premature isKeyboardShrunk collapse
  assert.match(content, /isTouchMobile\s*&&\s*\(\s*isTerminalHelper\s*\|\|/, 'Must keep terminal helper active during keyboard slide-in')
  assert.ok(
    content.includes("active.id === 'terminal_composer_input'"),
    'Focusing the terminal or its command composer on a touch device must open the accessory keys naturally'
  )
  assert.ok(
    content.includes('isKeyboardShrunk && (editing || isWithinTerminal || !active || active === document.body)'),
    'Accessory keys must stay open while the soft keyboard shrinks the viewport'
  )

  // 4. TerminalComposer must not collapse with hidden sm:flex when focused on mobile
  assert.doesNotMatch(content, /isMobileKeyboardActive\s*\?\s*['"]hidden sm:flex['"]/, 'TerminalComposer must not be hidden when mobile keyboard is active')
})

test('16. Anti-Duplicate Status & Mobile Toolbar Zero-Noise: hideStatus and compact inline buttons', () => {
  const terminalPath = path.join(rootDir, 'src/features/tasks/TaskTerminal.tsx')
  const sessionPagePath = path.join(rootDir, 'src/features/tasks/TaskSessionPage.tsx')
  const terminalContent = fs.readFileSync(terminalPath, 'utf8')
  const sessionPageContent = fs.readFileSync(sessionPagePath, 'utf8')

  // 1. TaskTerminal must support hideStatus prop
  assert.match(terminalContent, /hideStatus\s*=\s*false/, 'TaskTerminal must have hideStatus default parameter')
  assert.match(terminalContent, /hideStatus\?:\s*boolean/, 'TaskTerminalProps must include optional hideStatus')

  // 2. Status indicator condition must honor hideStatus when not fullscreen
  assert.match(
    terminalContent,
    /\(isFullscreen \|\| \(!controlsTarget && !hideStatus\)\)/,
    'Status indicator must be suppressed when hideStatus is true and not fullscreen'
  )

  // 3. TaskSessionPage must pass hideStatus to TaskTerminal to eliminate duplicate Berjalan pill
  const terminalJsxStart = sessionPageContent.indexOf('<TaskTerminal')
  assert.ok(terminalJsxStart >= 0, 'TaskSessionPage must render TaskTerminal')
  const terminalOpenTag = sessionPageContent.slice(
    terminalJsxStart,
    sessionPageContent.indexOf('/>', terminalJsxStart),
  )
  assert.ok(
    /\bhideStatus\b/.test(terminalOpenTag),
    'TaskSessionPage must pass hideStatus to TaskTerminal'
  )

  // 4. Compact inline action buttons when rendered on mobile / sub-toolbar
  assert.match(
    terminalContent,
    /const isInline = !controlsTarget \|\| isFullscreen/,
    'TaskTerminal must detect inline toolbar mode'
  )
  assert.match(
    terminalContent,
    /h-8 w-8/,
    'Inline terminal action buttons must use compact h-8 w-8 sizing to avoid bulky 44px box clutter'
  )
})



