import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const webDir = path.resolve(__dirname, '..')

const terminalModeSrc = fs.readFileSync(path.join(webDir, 'src/features/inbox/terminal-mode.tsx'), 'utf8')
const studioViewSrc = fs.readFileSync(path.join(webDir, 'src/features/inbox/StudioView.tsx'), 'utf8')
const inboxViewSrc = fs.readFileSync(path.join(webDir, 'src/features/inbox/InboxView.tsx'), 'utf8')
const workPanelSrc = fs.readFileSync(path.join(webDir, 'src/features/inbox/InboxWorkPanel.tsx'), 'utf8')

test('TerminalModeSwitch renders an unboxed accessible role="switch" control', () => {
  assert.ok(terminalModeSrc.includes('role="switch"'))
  assert.ok(terminalModeSrc.includes('aria-checked={checked}'))
  assert.ok(terminalModeSrc.includes('data-testid={showChatLabel ? \'inbox-pane-mode-switch\' : \'studio-terminal-mode-switch\'}'))
  assert.ok(terminalModeSrc.includes('cuan-terminal-rooms'))
})

test('StudioView places TerminalModeSwitch in toolbar and bypasses studio/goals when ON', () => {
  assert.ok(studioViewSrc.includes('<TerminalModeSwitch'))
  assert.ok(studioViewSrc.includes("'/api/v1/chat/conversations'"))
  assert.ok(studioViewSrc.includes('tasksApi.create('))
  assert.ok(studioViewSrc.includes('tasksApi.runAgent('))
  assert.ok(studioViewSrc.includes('`Terminal · ${roomTitle}`'))
  assert.ok(studioViewSrc.includes("runner_id: 'local_terminal'"))
  assert.ok(studioViewSrc.includes('prompt: trimmedGoal'))
  assert.ok(studioViewSrc.includes('markTerminalModeRoom(conversationId, true)'))
  assert.ok(studioViewSrc.includes('?mode=terminal'))
  assert.ok(!studioViewSrc.includes('maxLength={6000}'), 'stale maxLength=6000 should be removed')
})

test('InboxView swaps right pane inline to embedded InboxWorkPanel when Terminal mode is ON', () => {
  assert.ok(inboxViewSrc.includes('showChatLabel'))
  assert.ok(inboxViewSrc.includes('<InboxWorkPanel\n                embedded'))
  assert.ok(workPanelSrc.includes('embedded?: boolean'))
  assert.ok(workPanelSrc.includes("data-testid={embedded ? 'inbox-inline-terminal' : 'inbox-work-panel'}"))
  assert.ok(workPanelSrc.includes('!embedded && !wide ? ('))
  assert.ok(workPanelSrc.includes('!embedded && wide ? ('))
})
