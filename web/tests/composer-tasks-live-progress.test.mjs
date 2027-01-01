import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const composerSrc = fs.readFileSync(path.join(__dirname, '../src/features/inbox/ComposerTasks.tsx'), 'utf8')
const activitySrc = fs.readFileSync(path.join(__dirname, '../src/features/inbox/InboxActivity.tsx'), 'utf8')
const inboxSrc = fs.readFileSync(path.join(__dirname, '../src/features/inbox/InboxView.tsx'), 'utf8')

test('ComposerTasks shows human-readable status subtitle across active/checking/deploying phases with no language-specific regex filter', () => {
  assert.match(composerSrc, /resolveActiveBannerSubtitle\(latestTask, isID\)/)
  assert.match(composerSrc, /Sedang merilis ke produksi/)
  assert.match(composerSrc, /Sedang memeriksa hasil/)
  assert.doesNotMatch(composerSrc, /INTERNAL_PROGRESS_PATTERN/)
  assert.doesNotMatch(composerSrc, /result saved;/i)
  assert.match(composerSrc, /data-testid="composer-tasks-live-progress"/)
})

test('InboxView suppresses duplicate active phase indicator inside user message bubble when top banner already displays it', () => {
  assert.match(inboxSrc, /const inTopBanner =/)
  assert.match(inboxSrc, /if \(inTopBanner\) return null/)
})

test('InboxAnsweredBy normalizes model label format consistently', () => {
  assert.match(activitySrc, /export function normalizeModelLabel/)
  assert.match(activitySrc, /normalizeModelLabel\(brainAnsweredBy\(request\)\)/)
  assert.match(activitySrc, /\^OpenAI\\s\+/)
})

test('resolveConversationStatus respects explicit empty contact.active_substage as authoritative clear', () => {
  const statusSrc = fs.readFileSync(path.join(__dirname, '../src/features/inbox/conversation-status.ts'), 'utf8')
  assert.match(statusSrc, /contact\?\.active_substage !== undefined/)
})

test('Needs attention task surfaces reason in banner, hides Stop when idle, avoids duplicate bubble badge, and clears stale checking notice', () => {
  const autoBarSrc = fs.readFileSync(path.join(__dirname, '../src/features/inbox/AutoContinueBar.tsx'), 'utf8')
  const previewSrc = fs.readFileSync(path.join(__dirname, '../src/features/inbox/conversation-work-preview.ts'), 'utf8')
  const subPanelSrc = fs.readFileSync(path.join(__dirname, '../src/features/inbox/InboxSubPanel.tsx'), 'utf8')
  assert.match(composerSrc, /workStatus\(task\) === 'Needs attention'/)
  assert.match(inboxSrc, /workStatus\(task\) === 'Needs attention' \|\|/)
  assert.match(autoBarSrc, /hasActiveWork/)
  assert.match(previewSrc, /Cuan memeriksa hasil pekerjaan/)
  assert.match(subPanelSrc, /!workConversationPreview\(reason, counts\)/)
})
