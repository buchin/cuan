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
  }

  assert.ok(headerSource.includes('h-10'), 'TerminalSessionHeader must use the compact h-10 height')
  assert.ok(headerSource.includes('<ActiveTerminalSwitcher'), 'TerminalSessionHeader must render ActiveTerminalSwitcher')
  assert.ok(headerSource.includes('data-work-terminal-controls'), 'TerminalSessionHeader must expose data-work-terminal-controls portal target')
})
