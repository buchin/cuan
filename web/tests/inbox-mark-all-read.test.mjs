import test from 'node:test'
import assert from 'node:assert'
import fs from 'node:fs'
import ts from 'typescript'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { getDistAssetsDir } from './helpers/dist-assets.mjs'

const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)

const archivedHookPath = path.join(__dirname, '../src/hooks/useArchivedItems.tsx')
const archivedHookSource = fs.readFileSync(archivedHookPath, 'utf8')

const policySource = fs.readFileSync(new URL('../src/features/inbox/conversation-resolution-policy.ts', import.meta.url), 'utf8')
const policyJS = ts.transpileModule(policySource, { compilerOptions: { module: ts.ModuleKind.ESNext } }).outputText
const { resolvableConversation, conversationHasUnfinishedTasks } = await import('data:text/javascript;base64,' + Buffer.from(policyJS).toString('base64'))

test('bulk resolution offers every conversation that can be closed', () => {
  // "Resolvable" now answers "can this be closed at all?" — whether it still has
  // unfinished work is reported separately, because filtering those rooms out is
  // what made stuck conversations unreachable from the bulk action.
  for (const [room, eligible] of [
    [{task_count: 0, has_messages: true}, true],
    [{task_count: 0, has_messages: false}, false],
    [{task_count: 1, done_tasks: 1}, true],
    [{task_count: 2, done_tasks: 1, canceled_tasks: 1}, true],
    [{task_count: 1, canceled_tasks: 1}, true],
    [{task_count: 1, done_tasks: 1, review_tasks: 1}, true],
    [{task_count: 1, done_tasks: 1, active_tasks: 1}, true],
    [{task_count: 1, done_tasks: 1, failed_tasks: 1}, true],
  ]) assert.equal(resolvableConversation(room), eligible)
  // Unfinished work is still detected, so the confirmation can report it.
  for (const room of [
    {task_count: 2, done_tasks: 1},
    {task_count: 1, done_tasks: 1, review_tasks: 1},
    {task_count: 1, done_tasks: 1, active_tasks: 1},
    {task_count: 1, done_tasks: 1, failed_tasks: 1},
  ]) assert.equal(conversationHasUnfinishedTasks(room), true)
  assert.equal(conversationHasUnfinishedTasks({task_count: 1, canceled_tasks: 1}), false, 'manual resolution permits canceled work')
  assert.equal(conversationHasUnfinishedTasks({task_count: 2, done_tasks: 1}), true)
})

test('2. useArchivedItems: batch mark-all API integration and event dispatch', () => {
  assert.ok(
    archivedHookSource.includes('markAllItemPreferencesRead'),
    'useArchivedItems must export markAllItemPreferencesRead'
  )
  assert.ok(
    archivedHookSource.includes('all: true, read: true') || archivedHookSource.includes('all: true'),
    'markAllItemPreferencesRead must send batch mark read payload to /api/v1/item-preferences'
  )
  assert.ok(
    archivedHookSource.includes('cuan-item-preferences'),
    'markAllItemPreferencesRead must dispatch cuan-item-preferences event for instant read-marker synchronization'
  )
  assert.ok(
    archivedHookSource.includes('markAllRead:'),
    'useArchivedItems must expose markAllRead method'
  )
})

// Replaced by rendered interaction checks in docs/evidence/accounts/model-picker-check.cjs.


test('4. Production bundle contains compiled mark-all logic', (t) => {
  const distDir = getDistAssetsDir(t)
  if (!distDir) return
  const distJsFile = fs.readdirSync(distDir).find((f) => f.startsWith('index-') && f.endsWith('.js'))
  const distJsContent = distJsFile ? fs.readFileSync(path.join(distDir, distJsFile), 'utf8') : ''
  assert.ok(distJsContent.length > 0, 'Production bundle must exist')
  assert.ok(
    distJsContent.includes('markAllItemPreferencesRead') || distJsContent.includes('cuan-item-preferences'),
    'Production bundle must retain preferences event sync'
  )
})
