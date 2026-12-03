import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'

const terminalSource = fs.readFileSync(new URL('../src/features/tasks/TaskTerminal.tsx', import.meta.url), 'utf8')
const composerSource = fs.readFileSync(new URL('../src/features/tasks/terminal/TerminalComposer.tsx', import.meta.url), 'utf8')

/**
 * A provider without a PTY (every harness except the native Antigravity one) only
 * streams logs. Leaving the composer looking like a shell prompt made keystrokes
 * vanish: the owner typed, nothing appeared, and only Enter seemed to work
 * because the same keystroke also reached the steering API.
 */
test('1. A log-only run tells the owner instead of swallowing keystrokes', () => {
  assert.ok(
    terminalSource.includes('readOnlyReason'),
    'TaskTerminal must pass a read-only reason to the composer when the run has no PTY',
  )
  assert.match(
    terminalSource,
    /!input && isTaskActive\s*\?\s*t\(/,
    'the reason must be derived from live input capability, not a guess',
  )
  assert.ok(
    composerSource.includes('data-terminal-readonly-reason'),
    'the composer must render the reason where the owner types',
  )
})

test('2. The composer notice is optional so interactive terminals stay quiet', () => {
  assert.match(
    composerSource,
    /readOnlyReason\?:\s*string/,
    'the reason must be optional',
  )
  assert.match(
    composerSource,
    /\{readOnlyReason && \(/,
    'an interactive terminal must render nothing extra',
  )
})

test('3. No keystroke is silently dropped', () => {
  assert.ok(
    !terminalSource.includes("setError(t('This session has ended."),
    'a plain keystroke must not raise an alarming banner the composer already explained',
  )
})
