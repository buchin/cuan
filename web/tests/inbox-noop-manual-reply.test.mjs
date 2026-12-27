import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { isNoOpManualReply } from '../src/features/inbox/noop-manual-reply.ts'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const inboxView = fs.readFileSync(path.resolve(__dirname, '../src/features/inbox/InboxView.tsx'), 'utf8')

const completedEmpty = (requestId) => ({
  request_id: requestId,
  state: 'completed',
  steps: [{ kind: 'output', text: '  ' }],
})
const emptyManual = { author_type: 'user', sender_type: 'operator', is_internal: false }

test('InboxView suppresses repeated empty completed dispatches around customer/manual chat', () => {
  const firstManualMessage = { ...emptyManual, content: 'I will check that for you' }
  const secondManualMessage = { ...emptyManual, content: 'I have no new information yet' }
  const conversation = [
    { author_type: 'user', sender_type: 'visitor', content: 'Customer asks for an update' },
    firstManualMessage,
    secondManualMessage,
  ]
  const emptyDispatches = [completedEmpty('empty-1'), completedEmpty('empty-2')]
  const visibleMessages = conversation.map((message) => ({ ...message }))
  const visibleDispatches = [
    ...emptyDispatches.map((request, index) => ({
      request,
      message: index === 0 ? firstManualMessage : secondManualMessage,
    })),
  ].filter(({ request, message }) => !isNoOpManualReply(request, message))

  assert.equal(conversation[0].content, 'Customer asks for an update')
  assert.deepEqual(visibleMessages.slice(1).map((message) => message.content), [
    'I will check that for you',
    'I have no new information yet',
  ])
  assert.equal(visibleDispatches.length, 0, 'both empty completed activity cards must be hidden')
  assert.match(inboxView, /isNoOpManualReply\(q, msg, streamingReplies\[q\.request_id\]\)/)
})

test('a real agent reply and completed request with non-empty output stay visible', () => {
  const agentReply = { author_type: 'agent', sender_type: 'operator', is_internal: false }
  const request = completedEmpty('agent-reply')
  assert.equal(isNoOpManualReply(request, agentReply), false)
  assert.equal(isNoOpManualReply(request, emptyManual), true)
  assert.equal(
    isNoOpManualReply({ ...request, steps: [{ kind: 'output', text: 'The verified answer is ready.' }] }, emptyManual),
    false,
  )
  assert.equal(isNoOpManualReply(request, emptyManual, 'Streaming reply'), false)
})

test('queued, running, failed, and interrupted request cards are preserved', () => {
  for (const state of ['queued', 'running', 'failed', 'interrupted']) {
    assert.equal(isNoOpManualReply({ state, steps: [] }, emptyManual), false, `${state} must remain visible`)
  }
})
