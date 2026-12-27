import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const subPanel = fs.readFileSync(path.resolve(__dirname, '../src/features/inbox/InboxSubPanel.tsx'), 'utf8')
const indexCss = fs.readFileSync(path.resolve(__dirname, '../src/index.css'), 'utf8')

// A row with no tasks used to render no status badge at all, which left a blank
// corner under the avatar and removed the only visible way to resolve the
// conversation from the list.
test('every conversation row renders a status indicator', () => {
  assert.ok(
    !subPanel.includes('(isComplete || isWorking || hasReview || isQueued || hasTasks ||'),
    'the badge must not be gated on having tasks',
  )
  const badgeIndex = subPanel.indexOf('data-testid="workflow-status-indicator"')
  assert.ok(badgeIndex > 0, 'the status indicator must exist')
  // The element itself must be rendered unconditionally.
  const before = subPanel.slice(Math.max(0, badgeIndex - 900), badgeIndex)
  assert.ok(!before.includes('{isComplete && ('), 'the indicator must not be conditionally mounted')
})

test('idle and failed conversations get solid non-pulsing status dots', () => {
  assert.ok(subPanel.includes('status="idle"'), 'the idle state must use the shared solid status-dot contract')
  assert.ok(subPanel.includes('status="exception"'), 'the failed state must use the shared exception status-dot contract')
  assert.ok(subPanel.includes('hasTasks && fraction > 0'), 'task pie progress must only render after progress starts')
  assert.ok(!subPanel.includes('data-task-empty'), 'the old hollow empty indicator must be removed')
})

// The product deliberately squares every radius except an allowlist, so a new
// round element must join that contract instead of fighting it.
test('the quiet dot relies on the squared-radius contract', () => {
  assert.ok(indexCss.includes('.rounded-full:not([data-badge])'), 'the product-wide radius rule must still exist')
  assert.ok(indexCss.includes('.status-dot'), 'status-dot must stay an allowed round shape')
})
