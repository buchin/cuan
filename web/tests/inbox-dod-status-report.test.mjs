import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const messageContentPath = path.resolve(__dirname, '../src/features/inbox/MessageContent.tsx')
const statusReportCardPath = path.resolve(__dirname, '../src/components/ui/StatusReportCard.tsx')

// Replaced by rendered interaction checks in docs/evidence/accounts/model-picker-check.cjs.


test('2. StatusReportCard exports rich DoD report interfaces and theme configurations', () => {
  const src = fs.readFileSync(statusReportCardPath, 'utf8')
  assert.ok(src.includes('export interface DoDItem'), 'Must export DoDItem interface')
  assert.ok(src.includes('export interface DoDTechnicalVerification'), 'Must export DoDTechnicalVerification')
  assert.ok(src.includes('export interface DoDReportDetails'), 'Must export DoDReportDetails')
  assert.ok(src.includes('export interface ParsedTaskReport'), 'Must export ParsedTaskReport')
  assert.ok(src.includes('parseTaskReportMessage'), 'Must export parseTaskReportMessage')
  assert.ok(src.includes('StatusReportCard'), 'Must export StatusReportCard')
})

test('3. StatusReportCard uses shadcn UI patterns and Lucide icons for rich DoD cards', () => {
  const src = fs.readFileSync(statusReportCardPath, 'utf8')
  const expectedIcons = [
    'ShieldCheck',
    'CheckCircle2',
    'Clock3',
    'AlertCircle',
    'Terminal',
    'GitCommit',
    'GitBranch',
    'Rocket',
    'ListChecks',
    'AlertTriangle',
    'CheckSquare',
  ]
  for (const icon of expectedIcons) {
    assert.ok(src.includes(icon), `StatusReportCard must use Lucide icon: ${icon}`)
  }
  assert.ok(src.includes('data-report-status='), 'Card must have data-report-status attribute for CSS targeting')
  assert.ok(src.includes('rounded-xl border'), 'Card must use shadcn rounded-xl border aesthetics')
})

test('4. StatusReportCard truncates 40-character commit hashes to 7 chars and handles explicit no-gap', () => {
  const src = fs.readFileSync(statusReportCardPath, 'utf8')
  assert.ok(
    src.includes('slice(0, 7)'),
    'StatusReportCard must truncate commit hashes to short 7 characters'
  )
  assert.ok(
    src.includes('hasExplicitNoGap'),
    'StatusReportCard must handle explicit no-gap state without rendering false empty checkbox'
  )
})

test('6. StatusReportCard heading vocabulary mirrors internal/task/report_form.go shared corpus', () => {
  const src = fs.readFileSync(statusReportCardPath, 'utf8')
  // Canonical fresh-producer headings plus the bounded historical archive
  // fallback (Rekap|Daftar|Ringkasan|Ikhtisar|Summary) — the exact corpus in
  // internal/task/report_form_test.go sharedReportCorpus, positive side.
  for (const heading of ['Task Report', 'Status Report', 'Laporan Tugas', 'Laporan Status', 'Rekap', 'Daftar', 'Ringkasan', 'Ikhtisar', 'Summary']) {
    assert.ok(src.includes(heading), `parseTaskReportMessage must accept heading: ${heading}`)
  }
  assert.ok(src.includes('Summary(?:\\s+of\\s+work)?') || src.includes('Summary(?:\\\\s+of\\\\s+work)?'), 'Summary of work archive form must be accepted')
  // Cross-reference comment keeps Go and TS heading sets in sync.
  assert.ok(src.includes('internal/task.ReportFormOf'), 'Must cross-reference the Go classifier')
})

test('5. InboxView suppresses cuan_work_review and obsolete stopped launch notifications', () => {
  const inboxViewPath = path.resolve(__dirname, '../src/features/inbox/InboxView.tsx')
  const src = fs.readFileSync(inboxViewPath, 'utf8')
  assert.ok(
    src.includes("msg.author_id === 'cuan_work_review'"),
    'InboxView must suppress cuan_work_review internal prompt'
  )
  assert.ok(
    src.includes("msgContent.includes('This pending launch has stopped')"),
    'InboxView must check and suppress obsolete stopped launch notices'
  )
})
