import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { shouldShowComposerTasksBanner, sortComposerTasks } from '../src/features/inbox/composer-tasks-order.ts'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const composerTasksPath = path.resolve(__dirname, '../src/features/inbox/ComposerTasks.tsx')
const enJsonPath = path.resolve(__dirname, '../src/locales/en.json')
const idJsonPath = path.resolve(__dirname, '../src/locales/id.json')

const composerTasksSrc = fs.readFileSync(composerTasksPath, 'utf8')
const enJson = JSON.parse(fs.readFileSync(enJsonPath, 'utf8'))
const idJson = JSON.parse(fs.readFileSync(idJsonPath, 'utf8'))

test('1. Reverse-Chronological by latest activity: reopened/re-queued older task sorts above newer done task', () => {
  assert.ok(
    composerTasksSrc.includes('sortComposerTasks(tasks)'),
    'ComposerTasks must sort tasks using sortComposerTasks'
  )

  const ordered = sortComposerTasks([
    {
      id: 'task-newer-done',
      title: 'Tambah dukungan merge PR ke main di Cuan',
      status: 'done',
      priority: 'normal',
      created_at: '2026-12-03T01:08:00Z',
      updated_at: '2026-12-03T02:02:00Z',
    },
    {
      id: 'task-older-requeued',
      title: 'Gabungkan form generator cloke.php ke folder utama cloke',
      status: 'queued',
      priority: 'normal',
      created_at: '2026-12-02T23:53:00Z',
      updated_at: '2026-12-03T07:20:00Z',
    },
    {
      id: 'task-oldest-done',
      title: 'Pasang form generator & halaman tutorial cloke ke demo VPS',
      status: 'done',
      priority: 'normal',
      created_at: '2026-12-02T22:00:00Z',
      updated_at: '2026-12-02T22:30:00Z',
    },
  ])

  assert.deepEqual(
    ordered.map(task => task.id),
    ['task-older-requeued', 'task-newer-done', 'task-oldest-done'],
    'Reopened/re-queued task with newer updated_at must appear first'
  )

  // Also verify latest_attempt timestamp elevates a retried task even if updated_at lags,
  // and missing updated_at falls back to created_at, with created_at tie-breaker when updated_at matches.
  const attemptAndFallback = sortComposerTasks([
    {
      id: 'a-same-updated-older-created',
      title: 'Older created same updated',
      status: 'done',
      priority: 'normal',
      created_at: '2026-12-03T01:00:00Z',
      updated_at: '2026-12-03T05:00:00Z',
    },
    {
      id: 'b-same-updated-newer-created',
      title: 'Newer created same updated',
      status: 'done',
      priority: 'normal',
      created_at: '2026-12-03T02:00:00Z',
      updated_at: '2026-12-03T05:00:00Z',
    },
    {
      id: 'c-retried-via-attempt',
      title: 'Retried via new attempt',
      status: 'doing',
      priority: 'normal',
      created_at: '2026-12-02T10:00:00Z',
      updated_at: '2026-12-03T03:00:00Z',
      latest_attempt: {
        id: 'att-2',
        task_id: 'c-retried-via-attempt',
        runner_id: 'r1',
        agent_name: 'agy',
        status: 'running',
        attempt_number: 2,
        created_at: '2026-12-03T06:00:00Z',
        started_at: '2026-12-03T06:05:00Z',
      },
    },
    {
      id: 'd-created-only',
      title: 'Created only fallback',
      status: 'queued',
      priority: 'normal',
      created_at: '2026-12-03T04:00:00Z',
      updated_at: '',
    },
  ])

  assert.deepEqual(
    attemptAndFallback.map(task => task.id),
    [
      'c-retried-via-attempt',
      'b-same-updated-newer-created',
      'a-same-updated-older-created',
      'd-created-only',
    ],
    'Sort must prioritize latest_attempt activity, break equal updated_at ties by created_at desc, and fall back to created_at'
  )
})

test('2. Calm header status bar trigger remains stable without layout shift', () => {
  assert.ok(
    composerTasksSrc.includes('data-testid="composer-tasks-badge"'),
    'Header status bar must maintain composer-tasks-badge trigger'
  )
  assert.ok(
    !composerTasksSrc.includes('open && "sr-only"'),
    'Header trigger remains visible and calm, opening SlideDrawer instead of inline replacement'
  )
})

test('3. Default expanded state: latest task is top item', () => {
  assert.ok(
    composerTasksSrc.includes('const latestTask = ordered[0]'),
    'latestTask must be identified as index 0 of the reverse-chronological list'
  )
})

test('4. Linear timeline connector and status dot geometry without accordion nesting', () => {
  assert.ok(
    composerTasksSrc.includes('data-timeline-connector'),
    'ComposerTasks must render data-timeline-connector for connected timeline dots'
  )
  assert.ok(
    !composerTasksSrc.includes('<AccordionTimeline'),
    'ComposerTasks must eliminate AccordionTimeline in favor of linear timeline'
  )
})

test('5. Touch accessibility and responsive targets (WCAG AA 44px min-h-11 on mobile, 32px on desktop)', () => {
  assert.ok(
    composerTasksSrc.includes('min-h-11 sm:min-h-8'),
    'Trigger must satisfy 44px touch target on mobile and 32px on desktop'
  )
})

test('6. Localization: Conversation tasks label exists in both en and id', () => {
  assert.equal(enJson['Conversation tasks'], 'Conversation tasks')
  assert.equal(idJson['Conversation tasks'], 'Task obrolan')
})

test('7. SlideDrawer Integration & Zero Layout Shift on chat area', () => {
  assert.ok(
    composerTasksSrc.includes('<SlideDrawer') || composerTasksSrc.includes('SlideDrawer'),
    'ComposerTasks must open SlideDrawer on click'
  )
  assert.ok(
    composerTasksSrc.includes('data-testid="composer-tasks-drawer"'),
    'ComposerTasks must designate drawer with data-testid composer-tasks-drawer'
  )
})

test('8. Top ComposerTasks banner is suppressed when latest task is already inline in Daftar kerja', () => {
  const olderDone = { id: 't-old', title: 'Old task', status: 'done', updated_at: '2027-01-02T08:00:00Z' }
  const active = { id: 't-active', title: 'Periksa penyebab upload EOF di VPS Nopa', status: 'doing', updated_at: '2027-01-02T09:07:00Z' }
  assert.equal(
    shouldShowComposerTasksBanner({ contactType: 'agent', tasks: [active], inlineTaskIds: new Set() }),
    false,
    'Agent rooms always suppress the top banner',
  )
  assert.equal(
    shouldShowComposerTasksBanner({ contactType: 'customer', tasks: [olderDone, active], inlineTaskIds: new Set(['t-active']) }),
    false,
    'Customer room must suppress duplicate top banner when latest active task is already rendered in inline Daftar kerja',
  )
  assert.equal(
    shouldShowComposerTasksBanner({ contactType: 'customer', tasks: [olderDone, active], inlineTaskIds: new Set(['t-old']) }),
    true,
    'Customer room must keep top banner when latest task is NOT rendered in any inline Daftar kerja card',
  )
  assert.equal(
    shouldShowComposerTasksBanner({ contactType: 'customer', tasks: [active], inlineTaskIds: new Set() }),
    true,
    'Legacy customer room without inline Daftar kerja keeps the top banner',
  )
  assert.equal(
    shouldShowComposerTasksBanner({ contactType: 'customer', tasks: [], inlineTaskIds: new Set() }),
    false,
    'Empty task list never shows the top banner',
  )
})
