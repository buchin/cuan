import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { isOutgoingMessage } from '../src/features/inbox/message-alignment.ts'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const inboxViewPath = path.resolve(__dirname, '../src/features/inbox/InboxView.tsx')
const chatApiPath = path.resolve(__dirname, '../src/api/chat.ts')
const widgetJsPath = path.resolve(__dirname, '../public/chat/widget.js')

test('1. ChatMessage interface declares author_id and sender_type', () => {
  const chatApiSrc = fs.readFileSync(chatApiPath, 'utf8')
  assert.ok(chatApiSrc.includes("sender_type: 'visitor' | 'operator'"), 'ChatMessage must declare sender_type')
  assert.ok(chatApiSrc.includes('author_id?: string'), 'ChatMessage must declare author_id')
})

test('2. InboxView delegates alignment to the shared message-alignment helper', () => {
  const inboxViewSrc = fs.readFileSync(inboxViewPath, 'utf8')
  assert.ok(
    inboxViewSrc.includes("from './message-alignment'"),
    'InboxView must import shared alignment helpers'
  )
  assert.ok(
    inboxViewSrc.includes('const isOutgoing = isOutgoingMessage(msg, activeContact)'),
    'InboxView must compute isOutgoing via isOutgoingMessage'
  )
  assert.ok(
    inboxViewSrc.includes("isOutgoing ? 'items-end' : 'items-start'"),
    'InboxView must align outgoing messages to end (right) and incoming to start (left)'
  )
  assert.ok(
    inboxViewSrc.includes("isOutgoing ? 'wa-outgoing' : 'wa-incoming'"),
    'InboxView must set wa-outgoing for outgoing and wa-incoming for incoming'
  )
})

test('3. Alignment behavior: operator vs visitor vs internal agent across customer and agent rooms', () => {
  const customerContact = { type: 'customer' }
  const agentContact = { type: 'agent' }

  // 1. Visitor message in customer chat
  const visitorMsg = {
    author_type: 'user',
    author_id: 'guest-uuid-123',
    author_name: 'Visitor #cbaf02',
    sender_type: 'visitor',
    is_internal: false,
  }
  assert.equal(
    isOutgoingMessage(visitorMsg, customerContact),
    false,
    'Visitor message must be incoming (left-aligned / items-start)'
  )

  // 2. Operator reply ("Yo man") in customer chat
  const operatorMsg = {
    author_type: 'user',
    author_id: 'operator_user',
    author_name: 'You',
    sender_type: 'operator',
    is_internal: false,
  }
  assert.equal(
    isOutgoingMessage(operatorMsg, customerContact),
    true,
    'Operator reply "Yo man" must be outgoing (right-aligned / items-end)'
  )

  // 3. Operator whisper mention in customer chat
  const operatorWhisperMsg = {
    author_type: 'user',
    author_id: 'operator_user',
    author_name: 'You',
    sender_type: 'operator',
    is_internal: true,
    mention_handle: '@sm',
  }
  assert.equal(
    isOutgoingMessage(operatorWhisperMsg, customerContact),
    true,
    'Operator whisper must be outgoing (right-aligned / items-end)'
  )

  // 4. Agent internal reply in customer chat
  const agentInternalReply = {
    author_type: 'agent',
    author_id: 'sm',
    author_name: '@sm',
    sender_type: 'operator',
    is_internal: true,
  }
  assert.equal(
    isOutgoingMessage(agentInternalReply, customerContact),
    false,
    'Agent internal assistant reply must stay incoming (left-aligned / items-start)'
  )

  // 5. In agent chat: owner/user is outgoing, agent is incoming
  assert.equal(
    isOutgoingMessage({ author_type: 'user', author_id: 'operator_user', sender_type: 'operator' }, agentContact),
    true,
    'Owner message in agent chat with sender_type=operator must be outgoing'
  )
  assert.equal(
    isOutgoingMessage({ author_type: 'user' }, agentContact),
    true,
    'User message in agent chat must be outgoing when sender_type is omitted'
  )
  assert.equal(
    isOutgoingMessage({ author_type: 'agent', author_id: 'agent_cuan', sender_type: 'operator' }, agentContact),
    false,
    'Agent message in agent chat must be incoming'
  )

  // 6. Legacy backend regression (room 81818e74): owner message in agent chat serialized with sender_type=visitor
  assert.equal(
    isOutgoingMessage(
      {
        author_type: 'user',
        author_id: 'operator_user',
        author_name: 'Owner',
        sender_type: 'visitor',
        is_internal: false,
      },
      agentContact,
    ),
    true,
    'Owner message (author_id=operator_user) in agent room MUST stay outgoing even with legacy sender_type=visitor'
  )

  // 7. Defensive deep-link race: external visitor message must stay incoming even while activeContact is temporarily typed as agent
  assert.equal(
    isOutgoingMessage(visitorMsg, agentContact),
    false,
    'External visitor message must NEVER align right even before a deep-link contact hydrates from agent fallback to customer'
  )
})

test('4. widget.js checks sender_type before author_type fallback', () => {
  const widgetJsSrc = fs.readFileSync(widgetJsPath, 'utf8')
  assert.ok(
    widgetJsSrc.includes("m.sender_type ? m.sender_type === 'visitor' : m.author_type === 'user'"),
    'widget.js must prioritize sender_type so operator messages are not mistaken for visitor'
  )
})
