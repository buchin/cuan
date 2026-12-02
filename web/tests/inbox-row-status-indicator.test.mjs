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

test('a conversation without tasks gets a quiet empty dot', () => {
  assert.ok(subPanel.includes('data-task-empty'), 'the empty state needs its own marker for tests and styling')
  assert.ok(subPanel.includes("data-status-dot=\"empty\""), 'the empty dot must use the shared status-dot contract')
  assert.ok(!subPanel.includes('rounded-full border-[1.5px]'), 'must not rely on a radius class this product squares')
})

// The product deliberately squares every radius except an allowlist, so a new
// round element must join that contract instead of fighting it.
test('the quiet dot relies on the squared-radius contract', () => {
  assert.ok(indexCss.includes('.rounded-full:not([data-badge])'), 'the product-wide radius rule must still exist')
  assert.ok(indexCss.includes('.status-dot'), 'status-dot must stay an allowed round shape')
})
