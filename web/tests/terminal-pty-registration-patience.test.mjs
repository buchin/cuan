import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'

const source = fs.readFileSync(new URL('../src/features/tasks/TaskTerminal.tsx', import.meta.url), 'utf8')
const absence = source.slice(source.indexOf('const ptyAbsenceProbes'), source.indexOf('const isReconnecting'))

/**
 * The runner registers a terminal session a few seconds *after* the attempt
 * starts: workspace preparation and brain leasing come first. The client used to
 * probe once on connect and treat a 404 as final, so it dropped into the
 * read-only log view for the rest of a 60-minute run — the PTY existed by then,
 * but typing stayed dead. Production reproduced it: attempt att_85122c11 streamed
 * 1000 log lines while its terminal endpoint still answered "no live session".
 */
test('1. A missing PTY is retried while the attempt is alive', () => {
  assert.ok(absence, 'the probe counter must exist')
  assert.match(
    source,
    /const ptyAbsenceProbes = useRef\(0\)/,
    'consecutive absent probes must be counted, not inferred',
  )
  assert.match(
    source,
    /if \(ptyWaitAttempts <= 20\)/,
    'a 404 must not be treated as final on the first probe',
  )
  assert.match(
    source,
    /reconnectTimer\.current = setTimeout\(\(\) => \{[\s\S]{0,200}connectSocket\(\)/,
    'the client must keep looking for the terminal it expects',
  )
})

test('2. A live PTY clears the patience window', () => {
  assert.match(
    source,
    /ptyAbsenceProbes\.current = 0\s*\n(?:\s*set[A-Za-z]+\([^)]*\)\s*\n)*\s*setConnection\('connected'\)/,
    'once a terminal answers, later reconnects must start a fresh window',
  )
  assert.match(
    source,
    /logs\.current = \[\]\s*\n\s*following\.current = true[\s\S]{0,200}ptyAbsenceProbes\.current = 0/,
    'a fresh mount must not inherit an exhausted window',
  )
})

test('3. The log fallback still exists for a genuinely terminal-less run', () => {
  assert.match(
    source,
    /pollNextLogsRef\.current\(\)/,
    'runs that never get a PTY must still stream their logs',
  )
})
