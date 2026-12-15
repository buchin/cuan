import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const chatApiPath = path.resolve(__dirname, '../src/api/chat.ts')
const subPanelPath = path.resolve(__dirname, '../src/features/inbox/InboxSubPanel.tsx')
const inboxViewPath = path.resolve(__dirname, '../src/features/inbox/InboxView.tsx')

const chatApi = fs.readFileSync(chatApiPath, 'utf8')
const subPanel = fs.readFileSync(subPanelPath, 'utf8')
const inboxView = fs.readFileSync(inboxViewPath, 'utf8')

test('1. ChatContact exposes the bound project identity from the conversation payload', () => {
  assert.ok(chatApi.includes('project_id?: string'), 'ChatContact must accept project_id from the payload')
  assert.ok(chatApi.includes('project_name?: string'), 'ChatContact must accept project_name from the payload')
})

test('2. Inbox list renders the project name as thin text leading the second line', () => {
  const start = subPanel.indexOf('data-testid="conversation-project-name"')
  assert.ok(start !== -1, 'Inbox row must render a project name element')
  const block = subPanel.slice(start - 220, start + 320)
  assert.ok(block.includes('contact.project_name &&'), 'Project name must only render when the room is bound')
  assert.ok(block.includes('font-normal'), 'Project name must be thin text, not bold')
  assert.ok(block.includes('truncate'), 'Project name must truncate so mobile titles keep their space')
  assert.ok(!/rounded-(full|md|lg)|bg-muted|bg-secondary|bg-primary/.test(block), 'Project name must not be a badge/pill')
  const separator = subPanel.indexOf("' · '")
  assert.ok(separator !== -1, 'Project name must be followed by a subtle separator before the status/preview')
  const preview = subPanel.indexOf('conversationPreview(contact.last_message, contact, t)', start)
  assert.ok(preview > start && preview < start + 900, 'Preview must follow the project name on the same second line')
})

test('3. Chat Room header renders the project name under the assistant name only when bound', () => {
  const headerStart = inboxView.indexOf('data-testid="chat-room-project-name"')
  assert.ok(headerStart !== -1, 'Chat Room header must render a project sub-text')
  const block = inboxView.slice(headerStart - 220, headerStart + 320)
  assert.ok(block.includes('activeContact.project_name &&'), 'Header project name must only render for bound rooms')
  assert.ok(block.includes('text-xs'), 'Header project name must be a subtle sub-text')
  assert.ok(block.includes('truncate'), 'Header project name must truncate cleanly')
  const name = inboxView.indexOf('{contactDisplayName || activeContact.name}')
  assert.ok(name !== -1 && name < headerStart, 'Project sub-text must be placed after (below) the assistant name')
})

test('4. Refreshed conversation detail keeps the active header project name in sync', () => {
  assert.ok(
    inboxView.includes('activeContact.project_name !== data.contact.project_name'),
    'Header must reconcile project_name when the detail payload arrives',
  )
})
