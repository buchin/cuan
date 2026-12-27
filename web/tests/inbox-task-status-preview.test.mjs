import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import ts from 'typescript'

const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)

const workPreviewSource = fs.readFileSync(path.resolve(__dirname, '../src/features/inbox/conversation-work-preview.ts'), 'utf8')
const workPreviewTranspiled = ts.transpileModule(workPreviewSource, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText
const workPreviewUrl = 'data:text/javascript;base64,' + Buffer.from(workPreviewTranspiled).toString('base64')

const { workConversationPreview } = await import(workPreviewUrl)

const substageSource = fs.readFileSync(path.resolve(__dirname, '../src/features/inbox/task-substage.ts'), 'utf8')
const substageTranspiled = ts.transpileModule(substageSource, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText
const substageUrl = 'data:text/javascript;base64,' + Buffer.from(substageTranspiled).toString('base64')

const { getRoomActiveSubstage, setRoomActiveSubstage, resolveMergedSubstage } = await import(substageUrl)

const taskProgressModelSource = fs.readFileSync(path.resolve(__dirname, '../src/components/ui/TaskProgress.tsx'), 'utf8')
const taskProgressModelTranspiled = ts.transpileModule(taskProgressModelSource, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.ReactJSX },
}).outputText
const taskProgressModelStub = `export function taskProgressModel(p) {
  if (!p) return null
  const total = typeof p.total === 'number' ? Math.max(0, p.total) : 0
  const done = Math.max(0, p.done || 0)
  return { total, done, complete: total > 0 && done >= total, fraction: total > 0 ? done / total : 0 }
}`
const taskProgressModelUrl = 'data:text/javascript;base64,' + Buffer.from(taskProgressModelStub).toString('base64')
void taskProgressModelTranspiled

const taskProgressSource = fs.readFileSync(path.resolve(__dirname, '../src/features/inbox/task-progress.ts'), 'utf8')
const taskProgressTranspiled = ts.transpileModule(taskProgressSource, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText
const taskProgressUrl = 'data:text/javascript;base64,' + Buffer.from(taskProgressTranspiled).toString('base64')

const taskUiStub = `export function workStatus(task) {
  if (task.status === 'done') return 'Completed'
  if (task.launch?.state === 'queued' || task.launch?.state === 'claimed') return 'Queued'
  const attempt = task.latest_attempt?.status || task.execution_status
  if (attempt === 'running') return 'Working'
  if (attempt === 'queued') return 'Queued'
  if (task.status === 'review') return 'Ready for review'
  if (task.status === 'blocked' || ['failed', 'interrupted'].includes(attempt || '')) return 'Needs attention'
  if (task.status === 'queued' || task.status === 'pending') return 'Queued'
  return 'Not started'
}`
const taskUiUrl = 'data:text/javascript;base64,' + Buffer.from(taskUiStub).toString('base64')

const convStatusSource = fs.readFileSync(path.resolve(__dirname, '../src/features/inbox/conversation-status.ts'), 'utf8')
  .replace("'../../components/ui/TaskProgress'", `'${taskProgressModelUrl}'`)
  .replace("'../tasks/task-ui'", `'${taskUiUrl}'`)
  .replace("'./task-progress'", `'${taskProgressUrl}'`)
  .replace("'./task-substage'", `'${substageUrl}'`)
const convStatusTranspiled = ts.transpileModule(convStatusSource, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText
const convStatusUrl = 'data:text/javascript;base64,' + Buffer.from(convStatusTranspiled).toString('base64')

const { resolveConversationStatus, resolveScopedSubstage, pickPriorityTask } = await import(convStatusUrl)

const subPanelSource = fs.readFileSync(path.resolve(__dirname, '../src/features/inbox/InboxSubPanel.tsx'), 'utf8')
const placeholderFnMatch = subPanelSource.match(/export function isFailedPreviewPlaceholder[\s\S]*?\n\}/)
if (!placeholderFnMatch) throw new Error('isFailedPreviewPlaceholder not found in InboxSubPanel.tsx')
const fnMatch = subPanelSource.match(/export function conversationPreview[\s\S]*?\n\}/)
if (!fnMatch) throw new Error('conversationPreview not found in InboxSubPanel.tsx')

const previewTranspiled = ts.transpileModule(
  `import { workConversationPreview } from '${workPreviewUrl}';\nimport { getRoomActiveSubstage, setRoomActiveSubstage } from '${substageUrl}';\nimport { resolveConversationStatus, resolveScopedSubstage } from '${convStatusUrl}';\n${placeholderFnMatch[0]}\n${fnMatch[0]}`,
  { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }
).outputText
const previewUrl = 'data:text/javascript;base64,' + Buffer.from(previewTranspiled).toString('base64')
const { conversationPreview, isFailedPreviewPlaceholder } = await import(previewUrl)

const idDict = JSON.parse(fs.readFileSync(path.resolve(__dirname, '../src/locales/id.json'), 'utf8'))
const enDict = JSON.parse(fs.readFileSync(path.resolve(__dirname, '../src/locales/en.json'), 'utf8'))
const tId = (k) => idDict[k] || k
const tEn = (k) => enDict[k] || k

test('1. conversationPreview prioritizes active running tasks as "Sedang dikerjakan"', () => {
  const queuedBoilerplate = 'The work is queued waiting for the active project task to complete. I’ll start it automatically and report progress here. [View work](/tasks/msg_123)'
  const runningContact = {
    id: 'room-1',
    conversation_id: 'room-1',
    name: 'Pindahkan Tombol New Work',
    task_count: 1,
    active_tasks: 1,
    queued_tasks: 0,
    last_message: queuedBoilerplate,
  }

  // Indonesian locale (default)
  assert.equal(
    conversationPreview(queuedBoilerplate, runningContact, tId),
    'Sedang dikerjakan',
    'Active task must dynamically display "Sedang dikerjakan" instead of stale queued notice'
  )

  // Untranslated fallback
  assert.equal(
    conversationPreview(queuedBoilerplate, runningContact),
    'Sedang dikerjakan',
    'Default t parameter must return "Sedang dikerjakan"'
  )

  // English locale
  assert.equal(
    conversationPreview(queuedBoilerplate, runningContact, tEn),
    'Working',
    'English locale must return "Working"'
  )
})

test('2. conversationPreview prioritizes queued tasks as "Menunggu antrean"', () => {
  const queuedBoilerplate = 'The work is queued waiting for the active project task to complete. I’ll start it automatically and report progress here. [View work](/tasks/msg_123)'
  const queuedContact = {
    id: 'room-2',
    conversation_id: 'room-2',
    name: 'Rotasi Dinamis Kata Status',
    task_count: 1,
    active_tasks: 0,
    queued_tasks: 1,
    last_message: queuedBoilerplate,
  }

  // Indonesian locale
  assert.equal(
    conversationPreview(queuedBoilerplate, queuedContact, tId),
    'Menunggu antrean',
    'Queued task must dynamically display "Menunggu antrean"'
  )

  // English locale
  assert.equal(
    conversationPreview(queuedBoilerplate, queuedContact, tEn),
    'Waiting in queue',
    'English locale must return "Waiting in queue"'
  )
})

test('3. conversationPreview falls back to last_message when tasks are completed or inactive', () => {
  const completedContact = {
    id: 'room-3',
    conversation_id: 'room-3',
    name: 'Website pelanggan',
    task_count: 1,
    done_tasks: 1,
    active_tasks: 0,
    queued_tasks: 0,
    last_message: 'Memeriksa tampilan mobile setelah perbaikan.',
  }

  assert.equal(
    conversationPreview(completedContact.last_message, completedContact, tId),
    'Memeriksa tampilan mobile setelah perbaikan.',
    'Completed task conversation must fall back to last_message snippet'
  )

  const idleContact = {
    id: 'room-4',
    conversation_id: 'room-4',
    name: 'fahmi putra',
    task_count: 0,
    active_tasks: 0,
    queued_tasks: 0,
    last_message: 'Biar kami aktifkan',
  }

  assert.equal(
    conversationPreview(idleContact.last_message, idleContact, tId),
    'Biar kami aktifkan',
    'Taskless contact must fall back to last_message'
  )
})

test('conversationPreview ignores the empty-message placeholder for failed tasks but keeps real failure reasons', () => {
  const failedContact = {
    id: 'room-failed-empty',
    conversation_id: 'room-failed-empty',
    name: 'Failed task without chat messages',
    task_count: 1,
    failed_tasks: 1,
  }

  for (const placeholder of ['No messages yet.', 'No messages yet', 'NO MESSAGES YET.']) {
    assert.equal(isFailedPreviewPlaceholder(placeholder), true)
    assert.equal(
      conversationPreview(placeholder, failedContact, tId),
      'Pekerjaan tertahan',
      `Failed-task placeholder ${JSON.stringify(placeholder)} must use the blocked fallback`,
    )
  }

  assert.equal(isFailedPreviewPlaceholder('Build failed: dependency could not be resolved.'), false)
  assert.equal(
    conversationPreview('Build failed: dependency could not be resolved.', failedContact, tId),
    'Build failed: dependency could not be resolved.',
    'A real failure reason must remain visible',
  )
})

test('4. workConversationPreview recognizes queued launch notices with task link', () => {
  const queuedLinkMsg = 'The work is queued waiting for the active project task to complete. I’ll start it automatically and report progress here. [View work](/tasks/msg_123)'
  
  assert.equal(
    workConversationPreview(queuedLinkMsg, { task_count: 1, active_tasks: 1 }),
    'Work is in progress.'
  )
  assert.equal(
    workConversationPreview(queuedLinkMsg, { task_count: 1, queued_tasks: 1 }),
    'Work is waiting to start.'
  )
  assert.equal(
    workConversationPreview(queuedLinkMsg, { task_count: 1, done_tasks: 1 }),
    'Work completed and verified.'
  )
})

test('5. Locales contain complete consistent translations for status preview', () => {
  assert.equal(idDict['Sedang dikerjakan'], 'Sedang dikerjakan')
  assert.equal(idDict['Menunggu antrean'], 'Menunggu antrean')
  assert.equal(idDict['Work is in progress.'], 'Sedang dikerjakan')
  assert.equal(idDict['Work is waiting to start.'], 'Menunggu antrean')

  assert.equal(enDict['Sedang dikerjakan'], 'Working')
  assert.equal(enDict['Menunggu antrean'], 'Waiting in queue')
})

test('6. conversationPreview displays active sub-stage matching task card (Memeriksa hasil)', () => {
  const activeCheckingContact = {
    id: 'room-checking',
    conversation_id: 'room-checking',
    name: 'Ganti Ring Avatar dengan Pulsating Dot',
    task_count: 1,
    active_tasks: 1,
    queued_tasks: 0,
    active_substage: 'Checking result',
    last_message: 'Pekerjaan sedang berjalan',
  }
  assert.equal(
    conversationPreview(activeCheckingContact.last_message, activeCheckingContact, tId),
    'Memeriksa hasil',
    'Active task with "Checking result" substage must display "Memeriksa hasil"'
  )
  assert.equal(
    conversationPreview(activeCheckingContact.last_message, activeCheckingContact, tEn),
    'Checking result',
    'Active task with "Checking result" substage must display "Checking result"'
  )
})

test('7. conversationPreview displays "Siap ditinjau" for review tasks and prevents "Files from this work session" leak', () => {
  const reviewContact = {
    id: 'room-review',
    conversation_id: 'room-review',
    name: 'Optimasi Storage',
    task_count: 1,
    active_tasks: 0,
    review_tasks: 1,
    last_message: 'Files from this work session',
  }
  assert.equal(
    conversationPreview(reviewContact.last_message, reviewContact, tId),
    'Siap ditinjau',
    'Review task must display "Siap ditinjau" instead of system files notice'
  )
  assert.equal(
    conversationPreview(reviewContact.last_message, reviewContact, tEn),
    'Ready for review',
    'Review task must display "Ready for review" in English'
  )
})

test('8. conversationPreview reflects reactive room active substage via setRoomActiveSubstage', () => {
  const reactiveContact = {
    id: 'room-reactive-1',
    conversation_id: 'room-reactive-1',
    name: 'Sinkronisasi Task',
    task_count: 1,
    active_tasks: 1,
    last_message: 'Pekerjaan sedang berlangsung',
  }
  assert.equal(conversationPreview(reactiveContact.last_message, reactiveContact, tId), 'Sedang dikerjakan')

  setRoomActiveSubstage('room-reactive-1', 'Checking result')
  assert.equal(conversationPreview(reactiveContact.last_message, reactiveContact, tId), 'Memeriksa hasil')

  setRoomActiveSubstage('room-reactive-1', undefined)
  assert.equal(conversationPreview(reactiveContact.last_message, reactiveContact, tId), 'Sedang dikerjakan')
})

test('9. conversationPreview preserves "Menunggu antrean" for Indonesian queued notices even during count lag', () => {
  const idQueuedMsg = 'Pekerjaan masuk dalam antrean menunggu giliran. [View work](/tasks/msg_456)'
  const lagContact = {
    id: 'room-lag',
    conversation_id: 'room-lag',
    name: 'Pindahkan Detail Task ke SlideDrawer',
    task_count: 1,
    active_tasks: 0,
    queued_tasks: 0,
    done_tasks: 0,
    last_message: idQueuedMsg,
  }
  assert.equal(
    conversationPreview(idQueuedMsg, lagContact, tId),
    'Menunggu antrean',
    'Indonesian queued notice must display "Menunggu antrean" even if queued_tasks has transiently dropped'
  )
})

test('10. conversationPreview normalizes "Queued" substage to "Menunggu antrean"', () => {
  const queuedSubstageContact = {
    id: 'room-substage-queued',
    conversation_id: 'room-substage-queued',
    name: 'Rapikan Task Bar',
    task_count: 1,
    active_tasks: 0,
    queued_tasks: 1,
    active_substage: 'Queued',
    last_message: 'Pekerjaan masuk dalam antrean',
  }
  assert.equal(
    conversationPreview(queuedSubstageContact.last_message, queuedSubstageContact, tId),
    'Menunggu antrean',
    '"Queued" substage must be localized to "Menunggu antrean"'
  )
})

test('11. Mixed queued + review tasks prioritize queued status and queue text consistently', () => {
  const mixedContact = {
    id: 'room-queued-and-review',
    conversation_id: 'room-queued-and-review',
    name: 'Perbaiki Validasi Respons Review Task yang Tertahan',
    task_count: 2,
    active_tasks: 0,
    queued_tasks: 1,
    review_tasks: 1,
    active_substage: 'Queued',
    last_message: 'Pekerjaan masuk dalam antrean menunggu giliran.',
  }
  const resolved = resolveConversationStatus(mixedContact)
  assert.equal(resolved.status, 'queued', 'Avatar status priority must choose queued over review')
  assert.equal(resolved.isQueued, true)
  assert.equal(
    conversationPreview(mixedContact.last_message, mixedContact, tId),
    'Menunggu antrean',
    'Preview text must match queued priority and not show review label'
  )
})

test('12. Stale queued substage never leaks into review-only conversation status', () => {
  const reviewWithStaleQueueSubstage = {
    id: 'room-review-stale-substage',
    conversation_id: 'room-review-stale-substage',
    name: 'Investigasi Penyebab Task Gagal Berulang',
    task_count: 1,
    active_tasks: 0,
    queued_tasks: 0,
    review_tasks: 1,
    active_substage: 'Queued',
    last_message: 'Files from this work session',
  }
  const resolved = resolveConversationStatus(reviewWithStaleQueueSubstage)
  assert.equal(resolved.status, 'review')
  assert.equal(resolveScopedSubstage('review', 'Queued'), undefined)
  assert.equal(resolveScopedSubstage('review', 'Dalam antrean'), undefined)
  assert.equal(resolveScopedSubstage('review', 'Menunggu antrean'), undefined)
  assert.equal(
    conversationPreview(reviewWithStaleQueueSubstage.last_message, reviewWithStaleQueueSubstage, tId),
    'Siap ditinjau',
    'Review-only conversation must display "Siap ditinjau" even if stale queued substage is present'
  )

  const reviewWithCheckingSubstage = {
    ...reviewWithStaleQueueSubstage,
    active_substage: 'Checking result',
  }
  assert.equal(
    conversationPreview(reviewWithCheckingSubstage.last_message, reviewWithCheckingSubstage, tId),
    'Memeriksa hasil'
  )
})

test('14. conversationPreview surfaces the result behind the completion envelope, not its generic opener', () => {
  const doneContact = {
    id: 'room-envelope',
    conversation_id: 'room-envelope',
    name: 'Rapikan Penanda Unread dan Navigasi Bawah',
    task_count: 1,
    done_tasks: 1,
    active_tasks: 0,
    queued_tasks: 0,
  }

  // The exact completion envelope the server emits (inbox_review_evaluation.go).
  const summary = 'Penanda belum dibaca kini titik bulat halus dan label navigasi bawah memakai Bahasa Indonesia.'
  const envelope = `Pekerjaan telah selesai dan diverifikasi.\n\n### Ringkasan Hasil\n${summary}\n\n[View work](/tasks/task_envelope)`
  assert.equal(
    conversationPreview(envelope, doneContact, tId),
    summary,
    'Completion envelope must surface the real summary without the opener, heading, or task link',
  )

  const noSummary = 'Pekerjaan telah selesai dan seluruh hasil telah diverifikasi.\n\n[View work](/tasks/task_envelope)'
  assert.equal(
    conversationPreview(noSummary, doneContact, tId),
    'Selesai',
    'A completion envelope with no summary falls back to a calm done label instead of the generic opener',
  )

  const liveInProd = 'Pekerjaan **Rapikan Navigasi** telah selesai, diverifikasi, dan kini sudah aktif berjalan di produksi.\n\n[View work](/tasks/task_envelope)'
  assert.equal(conversationPreview(liveInProd, doneContact, tId), 'Selesai', 'Live release envelope must also collapse to the calm done label')

  // A first sentence that carries information is work, not envelope boilerplate.
  const unmet = 'Pekerjaan belum selesai karena satu kriteria belum terpenuhi.'
  assert.equal(conversationPreview(unmet, doneContact, tId), unmet, 'A meaningful first sentence must never be stripped as boilerplate')
})

test('15. Locales translate the completion fallback label', () => {
  assert.equal(tId('Completed'), 'Selesai')
  assert.equal(tEn('Completed'), 'Completed')
})

test('16. Unified status priority follows active -> queued -> review -> failed -> done and pickPriorityTask matches', () => {
  assert.equal(
    resolveConversationStatus({ id: 'r1', task_count: 3, active_tasks: 1, queued_tasks: 1, review_tasks: 1 }).status,
    'active'
  )
  assert.equal(
    resolveConversationStatus({ id: 'r2', task_count: 3, active_tasks: 0, queued_tasks: 1, review_tasks: 1, failed_tasks: 1 }).status,
    'queued'
  )
  assert.equal(
    resolveConversationStatus({ id: 'r3', task_count: 2, active_tasks: 0, queued_tasks: 0, review_tasks: 1, failed_tasks: 1 }).status,
    'review'
  )
  assert.equal(
    resolveConversationStatus({ id: 'r4', task_count: 2, active_tasks: 0, queued_tasks: 0, review_tasks: 0, failed_tasks: 1, done_tasks: 1 }).status,
    'failed'
  )
  assert.equal(
    resolveConversationStatus({ id: 'r5', task_count: 1, done_tasks: 1 }).status,
    'done'
  )

  const picked = pickPriorityTask([
    { id: 't-review', status: 'review' },
    { id: 't-queued', status: 'queued' },
    { id: 't-working', status: 'doing', latest_attempt: { status: 'running' } },
  ])
  assert.equal(picked?.id, 't-working')

  const pickedQueued = pickPriorityTask([
    { id: 't-review', status: 'review' },
    { id: 't-queued', status: 'queued' },
  ])
  assert.equal(pickedQueued?.id, 't-queued')
})

test('17. conversationPreview strips Indonesian task details link from completion message', () => {
  const doneContact = {
    id: 'room-links',
    conversation_id: 'room-links',
    name: 'Publish Post Update Cuan x Tebar',
    task_count: 1,
    done_tasks: 1,
  }
  const msg = 'Pekerjaan **Publish Post** telah selesai dan diverifikasi.\n\n### Ringkasan Hasil\nSemua 5 URL post berhasil diterbitkan.\n\n[Lihat rincian pekerjaan](/tasks/task_123)'
  assert.equal(
    conversationPreview(msg, doneContact, tId),
    'Semua 5 URL post berhasil diterbitkan.',
  )
})

test('18. resolveMergedSubstage and conversationPreview treat explicit empty active_substage as authoritative clear', () => {
  // Explicit empty string from backend clears stale previous/cached substage even while active_tasks > 0
  assert.equal(
    resolveMergedSubstage({ active_tasks: 1, active_substage: '' }, { active_substage: 'Checking result' }, 'Deploying'),
    undefined,
  )
  // Explicit non-empty backend substage wins over stale client/cache
  assert.equal(
    resolveMergedSubstage({ active_tasks: 1, active_substage: 'Deploying' }, { active_substage: 'Checking result' }, 'Checking result'),
    'Deploying',
  )
  // Omitted substage clears when there is no live unfinished work
  assert.equal(
    resolveMergedSubstage({ active_tasks: 0, queued_tasks: 0, review_tasks: 0 }, { active_substage: 'Checking result' }, 'Deploying'),
    undefined,
  )
  // Omitted substage preserves optimistic client value only while work is live
  assert.equal(
    resolveMergedSubstage({ active_tasks: 1 }, { active_substage: 'Checking result' }, 'Deploying'),
    'Checking result',
  )

  setRoomActiveSubstage('room-clear-1', 'Checking result')
  assert.equal(
    conversationPreview('Pekerjaan sedang berlangsung', {
      id: 'room-clear-1',
      conversation_id: 'room-clear-1',
      name: 'Clear Substage',
      task_count: 1,
      active_tasks: 1,
      active_substage: '',
    }, tId),
    'Sedang dikerjakan',
  )
  setRoomActiveSubstage('room-clear-1', undefined)
})
