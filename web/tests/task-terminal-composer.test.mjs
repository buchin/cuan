import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const rootDir = path.resolve(__dirname, '..')

test('1. TerminalComposer component exists and provides universal composer capsule', () => {
  const composerPath = path.join(
    rootDir,
    'src/features/tasks/terminal/TerminalComposer.tsx',
  )
  assert.ok(fs.existsSync(composerPath), 'TerminalComposer.tsx must exist')
  const content = fs.readFileSync(composerPath, 'utf8')

  assert.match(content, /export function TerminalComposer/, 'Must export TerminalComposer component')
  assert.match(content, /handleSend/, 'Must have handleSend logic')
  assert.match(content, /handleKeyDown/, 'Must handle keyboard navigation and submission')
})

test('2. Anti-Jitter configuration in TaskTerminal (Adopted from Fural)', () => {
  const terminalPath = path.join(
    rootDir,
    'src/features/tasks/TaskTerminal.tsx',
  )
  const content = fs.readFileSync(terminalPath, 'utf8')

  assert.match(content, /scrollOnUserInput:\s*false/, 'TaskTerminal must set scrollOnUserInput: false to prevent cursor jumping')
  assert.match(content, /reflowCursorLine:\s*true/, 'TaskTerminal must set reflowCursorLine: true for prompt stabilization')
  assert.match(content, /<TerminalComposer/, 'TaskTerminal must render universal TerminalComposer')
})

test('3. Workspace File Upload in Terminal Composer', () => {
  const composerPath = path.join(
    rootDir,
    'src/features/tasks/terminal/TerminalComposer.tsx',
  )
  const content = fs.readFileSync(composerPath, 'utf8')
  const tasksApiContent = fs.readFileSync(
    path.join(rootDir, 'src/api/tasks.ts'),
    'utf8',
  )

  assert.match(content, /Paperclip/, 'Must render Paperclip upload button')
  assert.match(content, /handleFileUpload/, 'Must have handleFileUpload handler')
  assert.match(content, /tasksApi\.uploadFiles\(/, 'Must upload files via shared tasksApi.uploadFiles helper')
  assert.match(tasksApiContent, /path\(id\)\s*\+\s*'\/files'/, 'tasksApi.uploadFiles must POST to task files endpoint')
  assert.match(content, /uploadedFiles/, 'Must track uploaded file state')
})

test('4. Interactive Slash Commands in Terminal Composer (/usage, /upload, /diff, etc.)', () => {
  const composerPath = path.join(
    rootDir,
    'src/features/tasks/terminal/TerminalComposer.tsx',
  )
  const content = fs.readFileSync(composerPath, 'utf8')

  assert.match(content, /\/usage/, 'Must support /usage slash command')
  assert.match(content, /\/upload/, 'Must support /upload slash command')
  assert.match(content, /\/diff/, 'Must support /diff slash command')
  assert.match(content, /\/files/, 'Must support /files slash command')
  assert.match(content, /\/clear/, 'Must support /clear slash command')
  assert.match(content, /\/stop/, 'Must support /stop slash command')

  // Autocomplete popup
  assert.match(content, /showSlashPopup/, 'Must support floating slash autocomplete popup')
  assert.match(content, /filteredCommands/, 'Must filter slash commands based on user query')
})

test('5. Quick Action Chips (y/n, Ctrl+C, Clear, Tab)', () => {
  const composerPath = path.join(
    rootDir,
    'src/features/tasks/terminal/TerminalComposer.tsx',
  )
  const content = fs.readFileSync(composerPath, 'utf8')

  assert.match(content, /y \(Yes\)/, 'Must render y (Yes) quick chip')
  assert.match(content, /n \(No\)/, 'Must render n (No) quick chip')
  assert.match(content, /Ctrl\+C/, 'Must render Ctrl+C stop quick chip')
  assert.match(content, /Clear/, 'Must render Clear screen quick chip')
  assert.match(content, /Tab/, 'Must render Tab autocomplete quick chip')
})

test('6. Single Unified Input on Mobile: No duplicate prompt form or floating collisions', () => {
  const mobileKbdPath = path.join(
    rootDir,
    'src/features/tasks/terminal/MobileTerminalKeyboard.tsx',
  )
  const terminalPath = path.join(
    rootDir,
    'src/features/tasks/TaskTerminal.tsx',
  )
  const mobileKbdContent = fs.readFileSync(mobileKbdPath, 'utf8')
  const terminalContent = fs.readFileSync(terminalPath, 'utf8')

  // MobileTerminalKeyboard must not render duplicate prompt bar by default
  assert.match(
    mobileKbdContent,
    /showPromptInput\s*=\s*false/,
    'MobileTerminalKeyboard must default showPromptInput to false to prevent duplicate input bars',
  )

  // TaskTerminal must not render floating bottom-right Kbd button over composer
  assert.ok(
    !terminalContent.includes('absolute bottom-3 right-3'),
    'TaskTerminal must not render overlapping floating button at bottom-3 right-3',
  )
})

test('7. Inbox-Style Upload (Camera, Photos, Files) & WhatsApp Input Styling', () => {
  const composerPath = path.join(
    rootDir,
    'src/features/tasks/terminal/TerminalComposer.tsx',
  )
  const content = fs.readFileSync(composerPath, 'utf8')

  // Inbox style classnames
  assert.match(content, /<Composer[\s>]/, 'Terminal uses shared composer frame')
  assert.match(content, /<ComposerInput/, 'Terminal uses shared text input')
  assert.match(content, /<ComposerSendButton/, 'Terminal uses shared send control')
  assert.match(content, /wa-chat/, 'Must use wa-chat palette class')

  // Attachment choices: Camera, Photos, Files
  assert.match(content, /capture="environment"/, 'Must support camera capture')
  assert.match(content, /Camera/, 'Must render Camera attachment option')
  assert.match(content, /Images/, 'Must render Photos attachment option')
  assert.match(content, /FolderOpen/, 'Must render Files attachment option')

  // Attachment Previews strip
  assert.match(content, /previewUrl/, 'Must generate previewUrl for image thumbnails')
  assert.match(content, /handleRemoveFile/, 'Must allow removing attachment items')
})

test('8. Pin Terminal Toggle & Auto-Close Prevention in TaskSessionPage', () => {
  const sessionPagePath = path.join(
    rootDir,
    'src/features/tasks/TaskSessionPage.tsx',
  )
  const headerPath = path.join(
    rootDir,
    'src/features/tasks/terminal/TerminalSessionHeader.tsx',
  )
  const content = fs.readFileSync(sessionPagePath, 'utf8')
  const headerContent = fs.readFileSync(headerPath, 'utf8')

  // Must import Pin and PinOff in shared TerminalSessionHeader
  assert.match(headerContent, /import\s*\{[^}]*\bPin\b[^}]*\}\s*from\s*'lucide-react'/, 'Must import Pin from lucide-react')
  assert.match(headerContent, /import\s*\{[^}]*\bPinOff\b[^}]*\}\s*from\s*'lucide-react'/, 'Must import PinOff from lucide-react')

  // Must have pinTerminal state without global storage leak
  assert.doesNotMatch(content, /cuan_terminal_pin/, 'A terminal pin must never leak into another task through global storage')
  assert.match(content, /pinTerminal,\s*setPinTerminal/, 'Must manage pinTerminal state')

  // Auto-close prevention when task completes
  assert.match(content, /prevActiveRef\.current\s*&&\s*!active\s*&&\s*pinTerminal/, 'Must keep terminal open when task transitions to completed if pinned')

  // Pin toggle button wired to shared header
  assert.match(content, /onTogglePin=\{handleTogglePin\}/, 'Must pass handleTogglePin toggle handler to TerminalSessionHeader')
  assert.match(headerContent, /<PinOff\b/, 'Must render PinOff icon when unpinned')
  assert.match(headerContent, /<Pin\b/, 'Must render Pin icon when pinned')

  // Pinned notification banner
  assert.match(content, /Terminal pinned · Session ended/, 'Must render pinned banner with status and saved output')
})

test('9. Composer preserves voice affordance and atomic input delivery', () => {
  const composerContent = fs.readFileSync(path.join(rootDir, 'src/features/tasks/terminal/TerminalComposer.tsx'), 'utf8')
  assert.match(composerContent, /speechSupported\s*&&\s*!text\.trim\(\)/, 'Mic yields space to Send while typing')
  assert.match(composerContent, /onSend\(toSend \+ '\\n'\)/, 'Input and newline remain atomic')
})

test('10. TerminalComposer stays a dark island under the always-dark terminal canvas', () => {
  const composerContent = fs.readFileSync(path.join(rootDir, 'src/features/tasks/terminal/TerminalComposer.tsx'), 'utf8')
  // The terminal canvas is permanently #141414. The composer must not inherit an
  // app-theme surface, or light mode paints a bright band beneath it.
  assert.match(
    composerContent,
    /wa-chat wa-composer dark relative shrink-0 select-none bg-\[#141414\] border-t border-\[#262626\]/,
    'TerminalComposer must render a dark surface in both app themes'
  )
  assert.doesNotMatch(
    composerContent,
    /bg-background border-t border-border/,
    'TerminalComposer must not fall back to the app-theme background under the dark terminal'
  )
  const calmContent = fs.readFileSync(path.join(rootDir, 'src/features/inbox/chat-calm.css'), 'utf8')
  assert.match(
    calmContent,
    /\.wa-chat\[data-terminal-composer\]\s*\{\s*--wa-bg:\s*#141414;/,
    'The dark island must also resolve the chat palette for its own root'
  )

  const attachmentDialogStart = composerContent.indexOf('Attachment Choices Dialog')
  assert.notEqual(attachmentDialogStart, -1, 'Attachment Choices Dialog section must exist')
  const attachmentDialogSection = composerContent.slice(attachmentDialogStart)
  assert.doesNotMatch(
    attachmentDialogSection,
    /text-neutral-100|text-neutral-400/,
    'Attachment dialog options must not hardcode dark-mode-only neutral text colors'
  )
  assert.match(
    attachmentDialogSection,
    /text-foreground/,
    'Attachment dialog option labels must use adaptive text-foreground'
  )
  assert.match(
    attachmentDialogSection,
    /text-muted-foreground/,
    'Attachment dialog option descriptions must use adaptive text-muted-foreground'
  )
})

test('11. Binary wire protocol & xterm.js auto-response drop guard', () => {
  const xtVersionContent = fs.readFileSync(path.join(rootDir, 'src/features/tasks/terminal/xt-version.ts'), 'utf8')
  assert.match(xtVersionContent, /encodeTerminalDataFrame/, 'Must export encodeTerminalDataFrame')
  assert.match(xtVersionContent, /isXtermJsAutoResponse/, 'Must export isXtermJsAutoResponse')

  const terminalContent = fs.readFileSync(path.join(rootDir, 'src/features/tasks/TaskTerminal.tsx'), 'utf8')
  assert.match(terminalContent, /encodeTerminalDataFrame\(data\)/, 'TaskTerminal must use binary data frame encoding')
  assert.match(terminalContent, /isXtermJsAutoResponse\(data\)/, 'TaskTerminal must drop stock xterm probe auto-responses')
})

test('12. TerminalComposer uses server-returned upload path and quotes whitespace', () => {
  const composerContent = fs.readFileSync(path.join(rootDir, 'src/features/tasks/terminal/TerminalComposer.tsx'), 'utf8')
  const tasksApiContent = fs.readFileSync(path.join(rootDir, 'src/api/tasks.ts'), 'utf8')
  assert.match(tasksApiContent, /data\?\.files/, 'tasksApi.uploadFiles must read uploaded file metadata from server response')
  assert.match(composerContent, /tasksApi\.uploadFiles\(/, 'TerminalComposer must upload files via shared tasksApi.uploadFiles helper')
  assert.match(composerContent, /serverFile\?\.abs_path\s*\|\|\s*serverFile\?\.path/, 'TerminalComposer must prefer server-returned abs_path with path fallback')
  assert.match(composerContent, /\/\\s\/\.test\(f\.path\)/, 'TerminalComposer must quote paths containing whitespace')
  assert.match(composerContent, /const quotedPath = `"\$\{target\.path\}"`/, 'handleRemoveFile must cleanly remove quoted paths with spaces')

  const terminalContent = fs.readFileSync(path.join(rootDir, 'src/features/tasks/TaskTerminal.tsx'), 'utf8')
  assert.match(terminalContent, /tasksApi\.uploadFiles\(/, 'TaskTerminal drag-drop upload must use shared tasksApi.uploadFiles helper')
  assert.match(terminalContent, /sf\.abs_path\s*\|\|\s*sf\.path/, 'TaskTerminal drag-drop upload must prefer server-returned abs_path with path fallback')
})

test('13. TerminalComposer renders Quick Reply trigger beside Mic/Send without auto-sending or conflicting with slash commands', () => {
  const composerContent = fs.readFileSync(path.join(rootDir, 'src/features/tasks/terminal/TerminalComposer.tsx'), 'utf8')
  const pickerContent = fs.readFileSync(path.join(rootDir, 'src/features/tasks/terminal/TerminalQuickRepliesPicker.tsx'), 'utf8')
  const storeContent = fs.readFileSync(path.join(rootDir, 'src/features/tasks/terminal/terminalQuickReplies.ts'), 'utf8')

  // Quick reply accessory is placed immediately before the Send/Mic ComposerSendButton
  const accessoryIdx = composerContent.indexOf('<TerminalQuickRepliesPicker')
  const sendIdx = composerContent.indexOf('<ComposerSendButton')
  assert.notEqual(accessoryIdx, -1, 'TerminalComposer must render TerminalQuickRepliesPicker')
  assert.notEqual(sendIdx, -1, 'TerminalComposer must render ComposerSendButton')
  assert.ok(accessoryIdx < sendIdx, 'TerminalQuickRepliesPicker must be placed immediately before ComposerSendButton on the right')

  // Selecting a quick reply inserts into text, resizes, focuses, and does NOT auto-send
  assert.match(composerContent, /const handleSelectQuickReply = useCallback/, 'Must define handleSelectQuickReply')
  const selectFnStart = composerContent.indexOf('const handleSelectQuickReply')
  const selectFnEnd = composerContent.indexOf('const handleKeyDown', selectFnStart)
  const selectFnBody = composerContent.slice(selectFnStart, selectFnEnd)
  assert.match(selectFnBody, /setText\(/, 'handleSelectQuickReply must update text')
  assert.match(selectFnBody, /autoResizeTextarea\(/, 'handleSelectQuickReply must auto-resize textarea')
  // Focus must happen in the same tick as the insert. Deferring it to a timeout
  // left focus on the unmounted popover button, so the composer looked inert
  // right after a successful insert; the real browser fixture caught that.
  assert.match(selectFnBody, /\.focus\(/, 'handleSelectQuickReply must focus the textarea')
  assert.doesNotMatch(selectFnBody, /setTimeout\(/, 'focus must not be deferred to a later tick')
  assert.doesNotMatch(selectFnBody, /handleSend\(|onSend\(/, 'handleSelectQuickReply must NOT auto-send')

  // Dedicated terminal storage separate from Inbox canned-responses API
  assert.match(storeContent, /cuan_terminal_quick_replies_v1/, 'Must use dedicated terminal quick replies storage key')
  assert.doesNotMatch(pickerContent, /canned-responses|chatApi/, 'Terminal quick replies must stay separate from Inbox canned responses')

  // Does not hijack `/` slash commands
  assert.doesNotMatch(pickerContent, /slashMatch|isSlashActive/, 'TerminalQuickRepliesPicker must not hijack / slash commands')
  assert.match(pickerContent, /<Zap\b/, 'TerminalQuickRepliesPicker must render Zap icon')
  assert.match(pickerContent, /ActionDialog/, 'TerminalQuickRepliesPicker must include Manage dialog')
})
