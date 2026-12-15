import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const src = fs.readFileSync(path.resolve(__dirname, '../src/features/inbox/conversation-status.ts'), 'utf8')

function extract(name) {
  const start = src.indexOf(`export function ${name}`)
  assert.ok(start >= 0, `${name} must exist`)
  let depth = 0
  const from = src.indexOf('{', start)
  for (let i = from; i < src.length; i++) {
    if (src[i] === '{') depth++
    else if (src[i] === '}') { depth--; if (depth === 0) return src.slice(start, i + 1) }
  }
  throw new Error('unterminated ' + name)
}

const fn = extract('pickPriorityTask')
  .replace(/\(tasks: Task\[\]\)/, '(tasks)')
  .replace(/: Task \| undefined/g, '')
const body = `
  const workStatus = (t) => t.__status
  const isTaskActive = (t) => t.__status === 'Working'
  ${fn}
`
// Evaluate the real picker so the test cannot drift from the source.
const mod = await import('data:text/javascript;base64,' + Buffer.from(body).toString('base64'))

// Shape taken from room 6d5cf2b1: newest work finished, an older task is blocked.
const room = [
  { id: 'merge-deploy', __status: 'Completed', updated_at: '2026-12-03T03:49:19+08:00' },
  { id: 'logo', __status: 'Completed', updated_at: '2026-12-02T21:21:00+08:00' },
  { id: 'reconcile', __status: 'Needs attention', updated_at: '2026-12-02T13:48:41+08:00' },
  { id: 'first-task', __status: 'Completed', updated_at: '2026-11-17T14:26:00+08:00' },
]

test('a finished conversation reports its newest work, not an old blocked task', () => {
  const picked = mod.pickPriorityTask(room)
  assert.equal(picked.id, 'merge-deploy', 'must report the task that actually finished last')
})

test('live work still outranks an older attention item', () => {
  const withRunning = [
    { id: 'old-blocked', __status: 'Needs attention', updated_at: '2026-11-20T10:00:00+08:00' },
    { id: 'running', __status: 'Working', updated_at: '2026-11-19T10:00:00+08:00' },
  ]
  assert.equal(mod.pickPriorityTask(withRunning).id, 'running')
})

test('an attention item becomes the headline when nothing newer is live', () => {
  const blockedNewest = [
    { id: 'done-old', __status: 'Completed', updated_at: '2026-11-20T10:00:00+08:00' },
    { id: 'blocked-new', __status: 'Needs attention', updated_at: '2026-11-21T10:00:00+08:00' },
  ]
  assert.equal(mod.pickPriorityTask(blockedNewest).id, 'blocked-new')
})

test('review outranks a finished task', () => {
  const withReview = [
    { id: 'done', __status: 'Completed', updated_at: '2026-11-21T10:00:00+08:00' },
    { id: 'review', __status: 'Ready for review', updated_at: '2026-11-20T10:00:00+08:00' },
  ]
  assert.equal(mod.pickPriorityTask(withReview).id, 'review')
})

test('empty list stays empty', () => {
  assert.equal(mod.pickPriorityTask([]), undefined)
})
