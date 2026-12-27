import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const pickerPath = path.join(__dirname, '../src/features/tasks/terminal/TerminalQuickRepliesPicker.tsx')
const storePath = path.join(__dirname, '../src/features/tasks/terminal/terminalQuickReplies.ts')
const serverPath = path.join(__dirname, '../../internal/server/terminal_quick_replies.go')

const pickerSource = fs.readFileSync(pickerPath, 'utf8')
const storeSource = fs.readFileSync(storePath, 'utf8')
const serverSource = fs.readFileSync(serverPath, 'utf8')

test('TerminalQuickRepliesPicker syncs from server on mount, popover/dialog open, focus, visibility, and local mutations', () => {
  assert.match(storeSource, /export const TERMINAL_QUICK_REPLIES_CHANGED_EVENT = 'cuan-terminal-quick-replies-changed'/)
  assert.match(pickerSource, /syncTerminalQuickRepliesWithServer/)
  assert.match(pickerSource, /window\.addEventListener\('focus', handleRefresh\)/)
  assert.match(pickerSource, /document\.addEventListener\('visibilitychange', handleRefresh\)/)
  assert.match(pickerSource, /window\.addEventListener\(TERMINAL_QUICK_REPLIES_CHANGED_EVENT, handleRefresh\)/)
  const notifyMatches = pickerSource.match(/notifyTerminalQuickRepliesChanged\(\)/g) || []
  assert.equal(notifyMatches.length, 2, 'Should notify peers after save and delete')
  assert.match(pickerSource, /createTerminalQuickReply/)
  assert.match(pickerSource, /updateTerminalQuickReply/)
  assert.match(pickerSource, /deleteTerminalQuickReply/)
})

test('terminalQuickReplies store migrates existing localStorage templates once and uses dedicated API', () => {
  assert.match(storeSource, /\/api\/v1\/terminal\/quick-replies/)
  assert.match(storeSource, /TERMINAL_QUICK_REPLIES_MIGRATED_KEY/)
  assert.match(storeSource, /pendingUploads/)
  assert.doesNotMatch(storeSource, /canned-responses|chatApi/)
})

test('Backend terminal quick-replies list disables HTTP caching for cross-device freshness', () => {
  assert.match(serverSource, /w\.Header\(\)\.Set\("Cache-Control", "no-store"\)/)
  assert.match(serverSource, /ON CONFLICT \(id\) DO NOTHING/)
})
