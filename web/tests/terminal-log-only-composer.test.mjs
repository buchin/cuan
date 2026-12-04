import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'

const terminalSource = fs.readFileSync(new URL('../src/features/tasks/TaskTerminal.tsx', import.meta.url), 'utf8')
const composerSource = fs.readFileSync(new URL('../src/features/tasks/terminal/TerminalComposer.tsx', import.meta.url), 'utf8')
const sessionPageSource = fs.readFileSync(new URL('../src/features/tasks/TaskSessionPage.tsx', import.meta.url), 'utf8')

/**
 * A provider without a PTY only streams logs. Leaving the composer looking like
 * a shell prompt made keystrokes vanish. Conversely, a live PTY that is still in
 * watch mode until the first keystroke is fully writable, so it must never be
 * described as "no live terminal".
 */
test('1. Only a confirmed missing PTY tells the owner their message is a follow-up', () => {
  assert.ok(
    terminalSource.includes('readOnlyReason'),
    'TaskTerminal must pass a read-only reason to the composer when the run has no PTY',
  )
  assert.match(
    terminalSource,
    /ptyAttached === false && isTaskActive\s*\?\s*t\(/,
    'the reason must come from an affirmative "no PTY" observation, not the transient input mode',
  )
  assert.doesNotMatch(
    terminalSource,
    /!input && isTaskActive\s*\?\s*t\(/,
    'watch mode on a live socket must not be presented as a missing terminal',
  )
  assert.ok(
    terminalSource.includes('setPtyAttached(true)'),
    'a connected handshake must mark the PTY as attached so the banner stays quiet',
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

test('4. Terminal boot shows a calm loader until output or connection is ready', () => {
  assert.ok(
    terminalSource.includes('data-terminal-booting'),
    'TaskTerminal must render a boot loader over the terminal canvas',
  )
  assert.match(
    terminalSource,
    /setBooting\(false\)/,
    'the loader must clear once the handshake, first output or saved log load completes',
  )
  assert.ok(
    sessionPageSource.includes('Preparing terminal'),
    'the lazy Suspense fallback must show a spinner instead of a bare text line',
  )
})

test('5. Mobile header keeps the essentials without a manual keyboard toggle row', () => {
  assert.ok(
    !terminalSource.includes("t('Toggle mobile keyboard')"),
    'the space-consuming keyboard toggle must be gone; typing opens the keyboard naturally',
  )
  assert.doesNotMatch(
    sessionPageSource,
    /controlsTarget=\{isDesktop \? terminalControls : null\}/,
    'the terminal controls must mount into the header on every viewport, not a second mobile row',
  )
  assert.ok(
    sessionPageSource.includes('controlsTarget={terminalControls}'),
    'the header is the single place that holds terminal controls',
  )
  assert.ok(
    terminalSource.includes('data-terminal-controls'),
    'the controls expose a stable hook for the real-component visual check',
  )
})
