import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const srcRoot = path.resolve(__dirname, '../src/features/inbox')

// The workflow policy is the only place that decides which tab a conversation
// lives in, so it is evaluated from source rather than restated here.
const taskProgressModelStub = `export function taskProgressModel(p) {
  if (!p) return null
  const total = typeof p.total === 'number' ? Math.max(0, p.total) : 0
  const done = Math.max(0, p.done || 0)
  return { total, done, complete: total > 0 && done >= total, fraction: total > 0 ? done / total : 0 }
}`
const taskUiStub = `export function workStatus(task) {
  if (task.status === 'done') return 'Completed'
  const attempt = task.latest_attempt?.status || task.execution_status
  if (attempt === 'running') return 'Working'
  if (task.status === 'review') return 'Ready for review'
  if (task.status === 'blocked') return 'Needs attention'
  return 'Not started'
}`
const dataUrl = source =>
  'data:text/javascript;base64,' + Buffer.from(ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
  }).outputText).toString('base64')

const taskProgressUrl = dataUrl(taskProgressModelStub)
const taskUiUrl = dataUrl(taskUiStub)

const conversationStatusSource = fs.readFileSync(path.join(srcRoot, 'conversation-status.ts'), 'utf8')
  .replace("'../../components/ui/TaskProgress'", `'${taskProgressUrl}'`)
  .replace("'../tasks/task-ui'", `'${taskUiUrl}'`)
  .replace("'./task-progress'", `'${dataUrl('export function isTaskActive(){return false}')}'`)
  .replace("'./task-substage'", `'${dataUrl('export function getRoomActiveSubstage(){return undefined}')}'`)
const conversationStatusUrl = dataUrl(conversationStatusSource)

const workflowSource = fs.readFileSync(path.join(srcRoot, 'conversation-workflow.ts'), 'utf8')
  .replace("'./conversation-status'", `'${conversationStatusUrl}'`)
const { conversationWorkflowTab, parseInboxWorkflowTab, buildInboxTabSearch, inboxTabOnlySearch } = await import(dataUrl(workflowSource))

test('a new chat with no running work waits in Diskusi', () => {
  assert.equal(conversationWorkflowTab({ id: 'r', type: 'customer', name: 'Pelanggan', last_message: 'Tanya harga' }), 'discussion')
})

test('stopped work stays in Diskusi so the owner can pick it up', () => {
  assert.equal(conversationWorkflowTab({ id: 'r', task_count: 1, failed_tasks: 1 }), 'discussion')
})

test('queued, running and review work move to Dikerjakan', () => {
  assert.equal(conversationWorkflowTab({ id: 'q', task_count: 1, queued_tasks: 1 }), 'working')
  assert.equal(conversationWorkflowTab({ id: 'w', task_count: 1, active_tasks: 1 }), 'working')
  assert.equal(conversationWorkflowTab({ id: 'rv', task_count: 1, review_tasks: 1 }), 'working')
})

test('an in-flight release is Dikerjakan even before the task aggregate catches up', () => {
  assert.equal(conversationWorkflowTab({ id: 'd', task_count: 1, active_substage: 'Deploying' }), 'working')
  assert.equal(conversationWorkflowTab({ id: 'rd', task_count: 1, active_substage: 'Menunggu rilis' }), 'working')
  assert.equal(conversationWorkflowTab({ id: 'rp', task_count: 1, active_substage: 'Release pending' }), 'working')
})

test('finished work and owner-closed chats land in Selesai', () => {
  assert.equal(conversationWorkflowTab({ id: 'f', task_count: 1, done_tasks: 1 }), 'done')
  assert.equal(conversationWorkflowTab({ id: 'c', task_count: 0, resolved: true }), 'done')
})

test('a taskless chat the owner closed stays out of the active discussions', () => {
  const chat = { id: 'c', type: 'customer', name: 'fahmi', task_count: 0, last_message: 'Biar kami aktifkan' }
  assert.equal(conversationWorkflowTab(chat), 'discussion')
  assert.equal(conversationWorkflowTab({ ...chat, resolved: true }), 'done')
})

test('a completed conversation with new user feedback or pending proposal reopens to Diskusi', () => {
  const doneChat = { id: 'r-done', type: 'agent', name: 'Navbar', task_count: 1, done_tasks: 1, last_message: 'Pekerjaan telah selesai dan diverifikasi.' }
  assert.equal(conversationWorkflowTab(doneChat), 'done')
  assert.equal(conversationWorkflowTab({ ...doneChat, has_followup_activity: true }), 'discussion')
  assert.equal(conversationWorkflowTab({ ...doneChat, has_followup_activity: true, resolved: true }), 'done')
})

test('parseInboxWorkflowTab maps valid tab query params and falls back safely to discussion', () => {
  assert.equal(parseInboxWorkflowTab(''), 'discussion')
  assert.equal(parseInboxWorkflowTab('?tab='), 'discussion')
  assert.equal(parseInboxWorkflowTab('?tab=discussion'), 'discussion')
  assert.equal(parseInboxWorkflowTab('?tab=working'), 'working')
  assert.equal(parseInboxWorkflowTab('?tab=done'), 'done')
  assert.equal(parseInboxWorkflowTab('?tab=WORKING'), 'working')
  assert.equal(parseInboxWorkflowTab('?tab=unknown'), 'discussion')
  assert.equal(parseInboxWorkflowTab('?work=t1&tab=invalid'), 'discussion')
})

test('buildInboxTabSearch updates tab while preserving other query params and clearing default', () => {
  assert.equal(buildInboxTabSearch('', 'working'), 'tab=working')
  assert.equal(buildInboxTabSearch('', 'done'), 'tab=done')
  assert.equal(buildInboxTabSearch('?tab=working', 'discussion'), '')
  assert.equal(buildInboxTabSearch('?tab=discussion&work=t1', 'discussion'), 'work=t1')
  assert.equal(buildInboxTabSearch('?work=t1&work_view=terminal&message=m1', 'working'), 'work=t1&work_view=terminal&message=m1&tab=working')
  assert.equal(buildInboxTabSearch('?tab=working&work=t1&work_view=details', 'done'), 'tab=done&work=t1&work_view=details')
  assert.equal(buildInboxTabSearch('?tab=done&work=t1&work_view=details', 'discussion'), 'work=t1&work_view=details')
})

test('inboxTabOnlySearch omits default discussion tab and formats non-default tabs', () => {
  assert.equal(inboxTabOnlySearch('discussion'), '')
  assert.equal(inboxTabOnlySearch('working'), '?tab=working')
  assert.equal(inboxTabOnlySearch('done'), '?tab=done')
})
