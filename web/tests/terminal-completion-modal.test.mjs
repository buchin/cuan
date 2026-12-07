import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'

const terminalSource = fs.readFileSync(
  new URL('../src/features/tasks/TaskTerminal.tsx', import.meta.url),
  'utf8',
)
const modalSource = fs.readFileSync(
  new URL('../src/features/tasks/terminal/TerminalCompletionModal.tsx', import.meta.url),
  'utf8',
)
const workPanelSource = fs.readFileSync(
  new URL('../src/features/inbox/InboxWorkPanel.tsx', import.meta.url),
  'utf8',
)
const sessionPageSource = fs.readFileSync(
  new URL('../src/features/tasks/TaskSessionPage.tsx', import.meta.url),
  'utf8',
)

test('TaskTerminal clears reconnect timers/notice and hides composer when task session ends', () => {
  assert.match(
    terminalSource,
    /reconnectNoticeTimer\.current = setTimeout\(\(\) => \{\s*if \(!disposed && isTaskActiveRef\.current\)/,
    'reconnectNoticeTimer must check isTaskActiveRef.current before setting reconnect notice',
  )
  assert.match(
    terminalSource,
    /useEffect\(\(\) => \{\s*if \(isTaskActive \|\| isDedicated\) return/,
    'TaskTerminal must clear reconnect state when isTaskActive becomes false',
  )
  assert.match(
    terminalSource,
    /showComposer && \(isTaskActive \|\| \(isDedicated && Boolean\(activeSessionId \|\| live\?\.session_id\)\)\)/,
    'TerminalComposer must not stay visible for finished non-dedicated task sessions',
  )
  assert.match(
    terminalSource,
    /isMobileKeyboardActive && isTaskActive/,
    'MobileTerminalKeyboard must not render when task session is inactive',
  )
  assert.match(
    terminalSource,
    /const showDisconnectBanner =\s*!isTaskActive &&\s*!isCancelledOrFinished/,
    'TerminalDisconnectBanner must not render when task session is finished or cancelled',
  )
})

test('TaskTerminal renders blurred terminal viewport and TerminalCompletionModal when finished', () => {
  assert.match(
    terminalSource,
    /showCompletionModal\s*=\s*!isDedicated &&\s*isCancelledOrFinished &&\s*dismissedCompletionForKey !== completionKey/,
  )
  assert.match(terminalSource, /<TerminalCompletionModal/)
  assert.match(terminalSource, /data-terminal-blurred=\{showCompletionModal \? 'true' : undefined\}/)
  assert.match(terminalSource, /data-testid="terminal-reopen-summary"/)
})

test('TerminalCompletionModal provides summary, Back, View terminal logs, and contextual actions', () => {
  assert.match(modalSource, /taskConversationSummary\(task\)/)
  assert.match(modalSource, /data-testid="terminal-completion-back"/)
  assert.match(modalSource, /data-testid="terminal-completion-view-logs"/)
  assert.match(modalSource, /data-testid="terminal-completion-open-detail"/)
  assert.match(modalSource, /data-testid="terminal-completion-pr-link"/)
  assert.match(modalSource, /'Kembali'/)
  assert.match(modalSource, /'Lihat Log Terminal'/)
})

test('InboxWorkPanel and TaskSessionPage pass task detail and onBack to TaskTerminal', () => {
  assert.match(workPanelSource, /<TaskTerminal[\s\S]*\btask=\{detail\}[\s\S]*\bonBack=\{onBack\}/)
  assert.match(sessionPageSource, /<TaskTerminal[\s\S]*\btask=\{detail\}[\s\S]*\bonBack=/)
})
