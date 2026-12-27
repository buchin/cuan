import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import ts from 'typescript'

function transpile(relPath) {
  const source = fs.readFileSync(new URL(relPath, import.meta.url), 'utf8')
  return ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
  }).outputText
}

const taskProgressSrc = transpile('../src/features/inbox/task-progress.ts')
const { isTaskActive } = await import(
  'data:text/javascript;base64,' + Buffer.from(taskProgressSrc).toString('base64')
)

const taskUiSrc = transpile('../src/features/tasks/task-ui.ts')
const { activePhaseDotStatus, workDisplayStatus, taskExecutionActive } = await import(
  'data:text/javascript;base64,' + Buffer.from(taskUiSrc).toString('base64')
)

// Stub only the lightweight imports used by conversation-status.ts
const taskProgressStub = `export ${isTaskActive.toString()};`
const taskUiStub = `export const workStatus = () => 'Needs attention';`
const taskSubstageStub = `export const getRoomActiveSubstage = () => undefined;`
const taskProgressModelStub = `export const taskProgressModel = (p) => {
  const total = p.total ?? ((p.done || 0) + (p.active || 0) + (p.queued || 0) + (p.review || 0) + (p.blocked || 0));
  return total > 0 ? { total, fraction: (p.done || 0) / total, complete: (p.done || 0) >= total && !(p.active || 0) && !(p.queued || 0) && !(p.review || 0) && !(p.blocked || 0) } : null;
};`

const convRaw = fs.readFileSync(new URL('../src/features/inbox/conversation-status.ts', import.meta.url), 'utf8')
const convRewritten = convRaw
  .replace(`from '../../components/ui/TaskProgress'`, `from 'data:text/javascript;base64,${Buffer.from(taskProgressModelStub).toString('base64')}'`)
  .replace(`from '../tasks/task-ui'`, `from 'data:text/javascript;base64,${Buffer.from(taskUiStub).toString('base64')}'`)
  .replace(`from './task-progress'`, `from 'data:text/javascript;base64,${Buffer.from(taskProgressStub).toString('base64')}'`)
  .replace(`from './task-substage'`, `from 'data:text/javascript;base64,${Buffer.from(taskSubstageStub).toString('base64')}'`)

const convJs = ts.transpileModule(convRewritten, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText
const { resolveConversationStatus, pickPriorityTask } = await import(
  'data:text/javascript;base64,' + Buffer.from(convJs).toString('base64')
)

test('blocked task with active review_state === running stays active and displays purple review dot', () => {
  const task = {
    id: 'task_checking',
    status: 'blocked',
    review_state: 'running',
    latest_attempt: { status: 'failed' },
    updated_at: '2026-12-27T18:00:00Z',
  }
  assert.equal(isTaskActive(task), true, 'isTaskActive must treat review_state=running as active even when blocked')
  assert.equal(taskExecutionActive(task), true)
  assert.equal(workDisplayStatus(task), 'Checking result')
  assert.equal(activePhaseDotStatus(workDisplayStatus(task)), 'review')
  assert.equal(activePhaseDotStatus('Memeriksa hasil'), 'review')
  assert.equal(activePhaseDotStatus('Merilis'), 'deploying')
  assert.equal(pickPriorityTask([task, { id: 'older_done', status: 'done', updated_at: '2026-12-27T19:00:00Z' }]).id, 'task_checking')
})

test('resolveConversationStatus prioritizes Checking result / Memeriksa hasil over failed_tasks and active_tasks', () => {
  const blockedChecking = resolveConversationStatus({
    id: 'room-1',
    name: 'Blocked Checking',
    type: 'agent',
    task_count: 1,
    done_tasks: 0,
    active_tasks: 0,
    queued_tasks: 0,
    review_tasks: 0,
    failed_tasks: 1,
    active_substage: 'Checking result',
  })
  assert.equal(blockedChecking.status, 'review', 'active checking must outrank failed_tasks')
  assert.equal(activePhaseDotStatus(blockedChecking.substage || ''), 'review')

  const idSubstageChecking = resolveConversationStatus({
    id: 'room-2',
    name: 'ID Substage Checking',
    type: 'agent',
    task_count: 1,
    done_tasks: 0,
    active_tasks: 1,
    queued_tasks: 0,
    review_tasks: 0,
    failed_tasks: 1,
    active_substage: 'Memeriksa hasil',
  })
  assert.equal(idSubstageChecking.status, 'review', 'Memeriksa hasil must outrank active_tasks and failed_tasks')

  const plainBlocked = resolveConversationStatus({
    id: 'room-3',
    name: 'Plain Blocked',
    type: 'agent',
    task_count: 1,
    done_tasks: 0,
    active_tasks: 0,
    queued_tasks: 0,
    review_tasks: 0,
    failed_tasks: 1,
    active_substage: '',
  })
  assert.equal(plainBlocked.status, 'failed', 'ordinary blocked task without active checking remains failed')
})

test('done or canceled task with stale review_state=running is not active', () => {
  assert.equal(isTaskActive({ status: 'done', review_state: 'running' }), false)
  assert.equal(isTaskActive({ status: 'cancelled', review_state: 'running' }), false)
})
