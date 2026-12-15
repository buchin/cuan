import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const workPanelSource = readFileSync(
  new URL('../src/features/inbox/InboxWorkPanel.tsx', import.meta.url),
  'utf8',
)
const sessionPageSource = readFileSync(
  new URL('../src/features/tasks/TaskSessionPage.tsx', import.meta.url),
  'utf8',
)
const headerSource = readFileSync(
  new URL('../src/features/tasks/terminal/TerminalSessionHeader.tsx', import.meta.url),
  'utf8',
)

const helpersSource = readFileSync(
  new URL('../src/features/tasks/terminal/terminal-session-helpers.tsx', import.meta.url),
  'utf8',
)
const taskTerminalSource = readFileSync(
  new URL('../src/features/tasks/TaskTerminal.tsx', import.meta.url),
  'utf8',
)

test('Project Terminal (TaskSessionPage) and Inbox Terminal (InboxWorkPanel) share TerminalSessionHeader and session helpers as SSOT', () => {
  for (const [name, src] of [
    ['TaskSessionPage', sessionPageSource],
    ['InboxWorkPanel', workPanelSource],
  ]) {
    assert.ok(src.includes('<TerminalSessionHeader'), `${name} must render shared TerminalSessionHeader`)
    assert.ok(src.includes('<TerminalStatusBadge'), `${name} must render shared TerminalStatusBadge`)
    assert.ok(src.includes('<TerminalStopDialog'), `${name} must render shared TerminalStopDialog`)
    assert.ok(src.includes('useTerminalSessionControls'), `${name} must use shared useTerminalSessionControls`)
    assert.ok(src.includes('computeTerminalSessionStatus'), `${name} must use shared computeTerminalSessionStatus`)
    assert.ok(src.includes('hideStatus'), `${name} must pass hideStatus to TaskTerminal so status stays in shared header`)
    assert.ok(src.includes('visible={showStatusBadge}'), `${name} must pass showStatusBadge to TerminalStatusBadge`)
  }

  assert.ok(headerSource.includes('h-10'), 'TerminalSessionHeader must use the compact h-10 height')
  assert.ok(headerSource.includes('<ActiveTerminalSwitcher'), 'TerminalSessionHeader must render ActiveTerminalSwitcher')
  assert.ok(headerSource.includes('data-work-terminal-controls'), 'TerminalSessionHeader must expose data-work-terminal-controls portal target')
})

test('TerminalSessionHeader omits decorative terminal icon, hides normal running badge, and keeps right-side controls compact', () => {
  assert.ok(!headerSource.includes('<Terminal '), 'TerminalSessionHeader must not render decorative Terminal icon')
  assert.ok(
    helpersSource.includes('showStatusBadge') && helpersSource.includes('isNormalRunning'),
    'computeTerminalSessionStatus must compute showStatusBadge to hide Berjalan/Live during normal running',
  )
  assert.ok(
    headerSource.includes('h-8 w-8') && headerSource.includes('gap-0.5'),
    'TerminalSessionHeader right-side buttons must use compact h-8 w-8 sizing and tight gap-0.5 spacing',
  )
  assert.ok(
    taskTerminalSource.includes('h-8 w-8') && taskTerminalSource.includes('gap-0.5'),
    'TaskTerminal header controls must use compact h-8 w-8 sizing and tight gap-0.5 spacing',
  )
})
