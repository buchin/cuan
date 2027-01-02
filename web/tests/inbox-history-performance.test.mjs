import test from 'node:test'
import assert from 'node:assert/strict'
import { performance } from 'node:perf_hooks'
import { latestInboxCompletionReportAt } from '../src/features/inbox/message-performance.ts'

const isCompletionReport = (message) =>
  ['Definition of Done', 'Evaluasi', 'Work marked completed', 'Pekerjaan ditandai selesai']
    .some((phrase) => message.content?.includes(phrase))

test('completion report index preserves stopped-launch suppression on large histories', (t) => {
  const base = Date.parse('2026-01-01T00:00:00.000Z')
  const messages = Array.from({ length: 20_000 }, (_, i) => ({
    created_at: new Date(base + i * 1000).toISOString(),
    content: i % 79 === 0
      ? 'Work marked completed after checking the task'
      : i % 97 === 0
        ? 'This pending launch has stopped'
        : `Conversation update ${i}`,
  }))

  const startedAt = performance.now()
  const latest = latestInboxCompletionReportAt(messages)
  const indexElapsedMs = performance.now() - startedAt
  const stoppedLaunches = messages.filter((message) => message.content.includes('This pending launch has stopped'))
  const expected = messages
    .filter(isCompletionReport)
    .reduce((max, message) => Math.max(max, Date.parse(message.created_at)), Number.NEGATIVE_INFINITY)

  assert.equal(latest, expected)
  for (const message of stoppedLaunches) {
    const oldScan = messages.some((candidate) =>
      Date.parse(candidate.created_at) >= Date.parse(message.created_at) && isCompletionReport(candidate),
    )
    assert.equal(latest >= Date.parse(message.created_at), oldScan)
  }

  // This input would make the former per-notification full-history scans
  // examine hundreds of thousands of messages. The indexed path scans once.
  t.diagnostic(`20,000 messages, ${stoppedLaunches.length} stopped launches, indexed scan ${indexElapsedMs.toFixed(2)}ms`)
})

test('completion report index handles invalid dates and preserves inclusive timestamp matching', () => {
  const latest = latestInboxCompletionReportAt([
    { created_at: 'invalid', content: 'Definition of Done' },
    { created_at: '2026-01-01T00:00:00.000Z', content: 'Definition of Done' },
  ])
  assert.equal(latest, Date.parse('2026-01-01T00:00:00.000Z'))
  assert.equal(latest >= Date.parse('2026-01-01T00:00:00.000Z'), true)
})
