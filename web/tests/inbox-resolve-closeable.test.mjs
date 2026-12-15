import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const rootDir = path.resolve(__dirname, '..')
const policyPath = path.resolve(rootDir, 'src/features/inbox/conversation-resolution-policy.ts')
const subPanelPath = path.resolve(rootDir, 'src/features/inbox/InboxSubPanel.tsx')
const actionPath = path.resolve(rootDir, 'src/features/inbox/conversation-resolution.tsx')

const policy = fs.readFileSync(policyPath, 'utf8')
const subPanel = fs.readFileSync(subPanelPath, 'utf8')
const action = fs.readFileSync(actionPath, 'utf8')

function extractFunction(source, name) {
  const start = source.indexOf(`export function ${name}`)
  assert.ok(start >= 0, `${name} must be exported`)
  let depth = 0
  let i = source.indexOf('{', start)
  const from = i
  for (; i < source.length; i++) {
    if (source[i] === '{') depth++
    else if (source[i] === '}') {
      depth--
      if (depth === 0) return source.slice(start, i + 1)
    }
  }
  throw new Error(`unterminated ${name}`)
}

// Strip TypeScript annotations so the real policy functions can be evaluated;
// the test then cannot drift from the source file.
function stripTypes(source) {
  return source
    .replace(/\(contact: ChatContact\)/g, '(contact)')
    .replace(/\(t: \(key: string\) => string, unfinished: number\)/g, '(t, unfinished)')
}

// Evaluate the real policy functions so the test cannot drift from the source.
const body = `
  ${extractFunction(policy, 'contactUnfinishedTaskCount')}
  ${extractFunction(policy, 'conversationHasUnfinishedTasks')}
  ${extractFunction(policy, 'resolvableConversation')}
  ${extractFunction(policy, 'resolvePrompt')}
`
const mod = await import('data:text/javascript;base64,' + Buffer.from(stripTypes(body)).toString('base64'))

test('a room with only blocked tasks still counts as unfinished', () => {
  const blockedOnly = { active_tasks: 0, queued_tasks: 0, review_tasks: 0, failed_tasks: 2, done_tasks: 10, canceled_tasks: 0, task_count: 12 }
  assert.equal(mod.contactUnfinishedTaskCount(blockedOnly), 2)
  assert.equal(mod.conversationHasUnfinishedTasks(blockedOnly), true)
})

test('a fully finished room counts as zero unfinished', () => {
  const done = { active_tasks: 0, queued_tasks: 0, review_tasks: 0, failed_tasks: 0, done_tasks: 12, canceled_tasks: 1, task_count: 13 }
  assert.equal(mod.contactUnfinishedTaskCount(done), 0)
  assert.equal(mod.conversationHasUnfinishedTasks(done), false)
})

test('payloads without per-status counts fall back to the total difference', () => {
  const legacy = { task_count: 5, done_tasks: 3 }
  assert.equal(mod.contactUnfinishedTaskCount(legacy), 2)
})

test('a room with unfinished work is still offered for closing', () => {
  // This is the actual production defect: blocked rooms were filtered out of the
  // close offer, so they could never be closed from the bulk action.
  const blockedOnly = { has_messages: true, failed_tasks: 2, task_count: 12, done_tasks: 10 }
  assert.equal(mod.resolvableConversation(blockedOnly), true)
})

test('a conversation with no messages is not offered', () => {
  assert.equal(mod.resolvableConversation({ has_messages: false, message_count: 0, task_count: 0 }), false)
})

test('the confirmation prompt names unfinished work, not "running" tasks', () => {
  const t = (key) => key
  const prompt = mod.resolvePrompt(t, 3)
  assert.ok(prompt && prompt.includes('3'), 'prompt must state the count')
  assert.ok(/belum selesai/i.test(prompt), 'prompt must say the work is unfinished')
  assert.ok(!/sedang berjalan/i.test(prompt), 'prompt must not claim blocked work is running')
  assert.equal(mod.resolvePrompt(t, 0), null, 'no prompt when nothing is unfinished')
})

test('both resolve paths use one shared prompt and one shared count', () => {
  // Guards against the regression where the menu action counted active_tasks and
  // the toggle counted active_tasks || task_count, giving two different promises.
  assert.ok(subPanel.includes('resolvePrompt(t, contactUnfinishedTaskCount(contact))'), 'menu path must use the shared prompt')
  assert.ok(action.includes('resolvePrompt(t, contactUnfinishedTaskCount(contact))'), 'toggle path must use the shared prompt')
  assert.ok(!subPanel.includes('tugas yang sedang berjalan'), 'old "running" copy must be gone')
  assert.ok(!action.includes('tugas dalam percakapan ini'), 'old ambiguous copy must be gone')
})

test('bulk close cancels the remainder instead of skipping unfinished rooms', () => {
  assert.ok(subPanel.includes('const closeable = contacts.filter'), 'bulk action must build a closeable set')
  assert.ok(subPanel.includes('setConversationResolved(contact, true, { cancelUnfinished: true })'), 'bulk close must cancel unfinished work')
  assert.ok(!subPanel.includes('conversations with unfinished work will remain in your inbox'), 'unfinished rooms must no longer be silently skipped')
})
