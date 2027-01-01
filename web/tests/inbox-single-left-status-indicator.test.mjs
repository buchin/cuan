import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'

const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)

const subPanelPath = path.resolve(__dirname, '../src/features/inbox/InboxSubPanel.tsx')
const conversationStatusPath = path.resolve(__dirname, '../src/features/inbox/conversation-status.ts')
const cssPath = path.resolve(__dirname, '../src/features/inbox/chat-calm.css')
const indexCssPath = path.resolve(__dirname, '../src/index.css')

const subPanelSource = fs.readFileSync(subPanelPath, 'utf8')
const conversationStatusSource = fs.readFileSync(conversationStatusPath, 'utf8')
const cssSource = fs.readFileSync(cssPath, 'utf8')
const indexCssSource = fs.readFileSync(indexCssPath, 'utf8')

const compile = async (fileUrl) => {
  const source = fs.readFileSync(fileUrl, 'utf8')
  return import('data:text/javascript;base64,' + Buffer.from(ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.ESNext }
  }).outputText).toString('base64'))
}

const { taskProgressModel } = await compile(new URL('../src/components/ui/task-progress-model.ts', import.meta.url))

test('DoD 1: Indikator status percakapan dan task terintegrasi rapi pada sudut avatar di sisi kiri item Inbox', () => {
  // Indicator is unified into the avatar badge on the left of the item
  assert.ok(
    subPanelSource.includes('data-testid="workflow-status-indicator"'),
    'InboxSubPanel must contain workflow status indicator badge'
  )
  assert.ok(
    subPanelSource.includes('workflow-status-toggle absolute -bottom-0.5 -right-0.5 rounded-full bg-transparent'),
    'Workflow status indicator must be positioned at the bottom-right corner of the avatar with transparent background'
  )
})

test('DoD 2: Percakapan biasa tanpa task bersih tanpa visual noise saat idle dan centang (✓) saat resolved', () => {
  // Resolved renders CheckCircle2 (✓)
  assert.ok(
    subPanelSource.includes('<CheckCircle2 className="h-4 w-4" strokeWidth={2} />'),
    'Resolved conversation must render CheckCircle2 with strokeWidth 2'
  )
  assert.ok(
    subPanelSource.includes('isComplete ?'),
    'Workflow status indicator transitions between resolved CheckCircle2 and active states'
  )
})

test('DoD 3: Percakapan dengan task menampilkan dot status tenang tanpa ring dan centang (✓) saat semua task selesai', () => {
  // Task progress uses a plain solid StatusDot without an outer pie ring
  assert.ok(
    !subPanelSource.includes('data-testid="task-pie-progress"'),
    'Conversation with tasks must render a calm StatusDot instead of an outer pie ring'
  )
  assert.ok(
    subPanelSource.includes('hasTasks && fraction >= 1 ?') &&
      subPanelSource.includes('<CheckCircle2') &&
      subPanelSource.includes('hasTasks && fraction > 0') &&
      subPanelSource.includes('status="neutral"'),
    'Progress indicator must render CheckCircle2 at 100% and a calm neutral StatusDot otherwise'
  )
  assert.ok(
    subPanelSource.includes('resolveConversationStatus(contact)') &&
      conversationStatusSource.includes('allTasksDone = hasTasks && !hasFollowupActivity && (progModel ? progModel.complete : doneTasks >= totalTasks)') &&
      subPanelSource.includes('allTasksDone = resolvedStatus.allTasksDone'),
    'InboxSubPanel detects when all tasks are complete via resolveConversationStatus'
  )
  assert.ok(
    conversationStatusSource.includes('isComplete = isResolved || allTasksDone') &&
      subPanelSource.includes('isComplete = resolvedStatus.isComplete'),
    'When all tasks are done, indicator transitions to complete'
  )
})

test('DoD 4: Animasi pulsating lama di sisi kanan dihilangkan secara tuntas; sisi kanan bersih khusus untuk timestamp', () => {
  // No TaskProgress in the right slot
  assert.ok(
    !subPanelSource.includes('absolute right-0 top-0 z-10'),
    'Right slot TaskProgress button is completely eliminated'
  )
  assert.ok(
    !subPanelSource.includes('<TaskProgress'),
    'InboxSubPanel does not render TaskProgress component in right slot'
  )
  assert.ok(
    !subPanelSource.includes('pr-9'),
    'No artificial right padding pr-9 on sender row'
  )
  // Right side has timestamp and micro-dot only
  assert.ok(
    subPanelSource.includes('formatConversationTime(contact.last_message_at || contact.updated_at, language)'),
    'Right side contains conversation timestamp'
  )
  assert.ok(
    subPanelSource.includes('data-testid="unread-micro-dot"'),
    'Right side contains unread micro-dot for unread messages'
  )
})

test('DoD 5: Saat task berstatus working, badge avatar menampilkan pulsating dot beranimasi halus menggantikan ring pie', () => {
  // Checks StatusDot rendering on avatar badge when isWorking is true
  assert.ok(
    /isWorking\s*\|\|\s*convStatus === 'active'/.test(subPanelSource) &&
      /activePhaseDotStatus\(resolvedStatus\.substage\s*\?\?\s*''\)/.test(subPanelSource),
    'Left avatar badge renders pulsing phase-aware StatusDot when task is working'
  )
  assert.ok(
    !subPanelSource.includes('isWorking && (\n                <StatusDot'),
    'Conversation title row is clean of redundant StatusDot'
  )
  // Check CSS definition of task-subtle-pulse keyframes and duration ~2s
  assert.ok(
    cssSource.includes('@keyframes task-subtle-pulse'),
    'chat-calm.css defines @keyframes task-subtle-pulse'
  )
  assert.ok(
    cssSource.includes('.task-pulse-subtle {') &&
      cssSource.includes('animation: task-subtle-pulse 2'),
    'task-pulse-subtle uses slow breathing duration (~2s)'
  )
  assert.ok(
    indexCssSource.includes('@keyframes task-subtle-pulse'),
    'index.css defines @keyframes task-subtle-pulse'
  )
})

test('DoD 6: Begitu task selesai, pulsasi berhenti dan bertransisi menjadi pie penuh atau centang (✓) statis', () => {
  // When all tasks are done, isComplete is true -> renders CheckCircle2 without task-pulse-subtle
  assert.ok(
    subPanelSource.includes('isComplete ? (') &&
      subPanelSource.includes('<CheckCircle2 className="h-4 w-4" strokeWidth={2} />'),
    'Completed state renders CheckCircle2 statis without pulsating'
  )
})
