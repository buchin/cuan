import React, { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { LanguageProvider } from '../src/context/LanguageContext'
import { InboxActivity, InboxAnsweredBy } from '../src/features/inbox/InboxActivity'
import { ItemActions } from '../src/components/ui/ItemActions'
import '../src/index.css'
import '../src/features/inbox/chat-calm.css'

export function Fixture() {
  const [hasStep, setHasStep] = useState(false)
  // Mirrors InboxView: the bubble footer label and the activity row below
  // the bubble share one controlled expanded state per request.
  const [expandedAnsweredRequestId, setExpandedAnsweredRequestId] = useState<string | null>(null)
  const now = new Date().toISOString()

  const runningRequest = {
    request_id: 'req-rotating-1',
    message_id: 'msg-user-1',
    reply_id: 'reply-1',
    agent_id: 'agent_cuan',
    state: 'running' as const,
    created_at: now,
    started_at: now,
    steps: hasStep
      ? [
          { seq: 1, kind: 'accepted', text: 'Message received.', at: now },
          { seq: 2, kind: 'runtime_tool_started', text: 'Membaca berkas konfigurasi proyek...', at: now },
        ]
      : [],
  }

  const queuedRequest = {
    request_id: 'req-queued-1',
    message_id: 'msg-user-2',
    reply_id: 'msg-user-2',
    agent_id: 'agent_cuan',
    state: 'queued' as const,
    queue_reason: 'waiting_previous_message',
    created_at: new Date(Date.now() - 5000).toISOString(),
    steps: [],
  }
  const emptyCompletedRequest = {
    ...queuedRequest,
    request_id: 'req-empty-completed-1',
    state: 'completed' as const,
    reply_id: undefined,
    steps: [{ seq: 1, kind: 'finished', text: 'Completed.', at: now }],
  }
  const failedRequest = {
    ...queuedRequest,
    request_id: 'req-failed-1',
    state: 'failed' as const,
    safe_error: 'The reply could not be completed.',
  }
  const interruptedRequest = {
    ...queuedRequest,
    request_id: 'req-interrupted-1',
    state: 'interrupted' as const,
  }

  // A finished reply keeps one quiet line naming the brain that produced it. The
  // step is written by the platform from the route that actually ran, so it is
  // the source of truth even when the model describes itself differently.
  const answeredRequest = {
    request_id: 'req-answered-1',
    message_id: 'msg-user-3',
    reply_id: 'msg-agent-3',
    agent_id: 'agent_cuan',
    state: 'completed' as const,
    created_at: new Date(Date.now() - 12000).toISOString(),
    started_at: new Date(Date.now() - 12000).toISOString(),
    steps: [
      { seq: 1, kind: 'accepted', text: 'Message received.', at: now },
      { seq: 2, kind: 'model_selected', text: 'Using model gemini-3.8-flash-medium based on the allowed model policy and available usage evidence.', at: now },
      { seq: 3, kind: 'execution_metadata', text: 'Stage analysis: harness=agy model=gemini-3.8-flash-medium chat_session_attached=true chat_session_reason=attached.', at: now },
      { seq: 4, kind: 'brain_answered', text: 'Gemini 3.8 Flash (Medium)', at: now },
      { seq: 5, kind: 'finished', text: 'Reply ready.', at: now },
    ],
  }

  // Same pairing as the answered request above, but a short reply under a
  // long brain name: the footer must truncate the label, never the time.
  const longNameAnsweredRequest = {
    ...answeredRequest,
    request_id: 'req-answered-long',
    steps: answeredRequest.steps.map((step) =>
      step.kind === 'brain_answered'
        ? { ...step, text: 'Gemini 3.8 Flash (Medium) — jalur cadangan akun kedua yang sangat panjang' }
        : step,
    ),
  }

  return (
    <LanguageProvider>
      <div className="min-h-screen bg-background text-foreground p-4 sm:p-6 flex flex-col justify-start items-center">
        <div className="w-full max-w-xl space-y-4">
          <div className="border-b border-border/40 pb-3 flex items-center justify-between">
            <span className="font-semibold text-sm">Inbox Activity Visual Verification</span>
            <button
              id="btn-toggle-step"
              className="text-xs px-2.5 py-1 rounded bg-muted hover:bg-muted/80 text-foreground cursor-pointer transition-colors"
              onClick={() => setHasStep((v) => !v)}
            >
              {hasStep ? 'Reset to Rotating' : 'Trigger Tool Step'}
            </button>
          </div>

          {/* User message matching user screenshot */}
          <div className="flex justify-end">
            <div className="wa-message-bubble wa-outgoing max-w-[85%] rounded-2xl rounded-tr-sm bg-primary text-primary-foreground px-4 py-2.5 text-sm shadow-xs">
              <p>Pindahkan + ke tengah: Inbox, Tasks, [+], Projects, Akun</p>
              <span className="block text-[10px] opacity-70 text-right mt-1">10:59 ✓</span>
            </div>
          </div>

          {/* Assistant Activity Container */}
          <div data-testid="inbox-activity-wrapper" className="max-w-[85%]">
            <InboxActivity
              request={runningRequest}
              bubble={true}
              onCancel={async () => {}}
            />
          </div>
          <div data-testid="empty-completed-activity-wrapper">
            <InboxActivity request={emptyCompletedRequest} bubble onCancel={async () => {}} />
          </div>
          <div data-testid="failed-activity-wrapper">
            <InboxActivity request={failedRequest} bubble onCancel={async () => {}} onRetry={async () => {}} />
          </div>
          <div data-testid="interrupted-activity-wrapper">
            <InboxActivity request={interruptedRequest} bubble onCancel={async () => {}} onRetry={async () => {}} onCheckStatus={async () => {}} />
          </div>

          <div className="wa-chat w-full" data-testid="message-actions-fixture">
            <div className="wa-message-row items-start flex flex-col">
              <ItemActions subtle label="Incoming message" actions={[{ label: 'Copy message', run: () => {} }]}>
                <div data-testid="incoming-action-bubble" className="wa-message-bubble wa-incoming">
                  {'Incoming text with its own message time and room for the action control. '.repeat(4)}
                  <span className="wa-message-meta"><time>10:59</time></span>
                </div>
              </ItemActions>
            </div>
            <div className="wa-message-row items-end flex flex-col">
              <ItemActions subtle label="Outgoing message" actions={[{ label: 'Copy message', run: () => {} }]}>
                <div data-testid="outgoing-action-bubble" className="wa-message-bubble wa-outgoing">
                  <div className="wa-plain-text whitespace-pre-wrap break-words font-sans">
                    <span>{'Outgoing text with delivery status and room for the action control. '.repeat(4)}</span>
                    <span className="wa-message-meta"><time>10:59</time><span aria-label="Message saved">✓</span></span>
                  </div>
                </div>
              </ItemActions>
            </div>
          </div>

          {/* Completed reply attribution inside the reply bubble footer,
              left of the time — the platform's record of who answered,
              paired to this bubble through the request's reply_id. */}
          <div data-testid="inbox-answered-by-wrapper" className="wa-chat w-full max-w-[85%]">
            <div className="flex justify-end">
              <div className="wa-message-bubble wa-outgoing max-w-[85%] rounded-2xl rounded-tr-sm bg-primary text-primary-foreground px-4 py-2.5 text-sm shadow-xs">
                <p>Model apa yang menjawab tadi?</p>
              </div>
            </div>
            <div data-testid="answered-bubble" className="wa-message-bubble wa-incoming relative min-w-0 rounded-2xl px-4 py-2.5 text-sm shadow-xs">
              <div className="chat-markdown">
                <p>Siap, ane gas-kan fase berikutnya. Percobaan sebelumnya terinterupsi dan hasilnya belum pasti, jadi task ini akan cek dulu keadaan sekarang — apa sudah ada task atau implementasi loop goal-driven dari percobaan itu — baru lanjutkan yang benar-benar belum beres tanpa bikin duplikat.</p>
              </div>
              <div className="wa-markdown-footer">
                <span className="wa-message-meta">
                  <InboxAnsweredBy
                    request={answeredRequest}
                    onExpand={() => setExpandedAnsweredRequestId(answeredRequest.request_id)}
                  />
                  <time dateTime={now}>16.58</time>
                </span>
              </div>
            </div>
            <InboxActivity
              request={answeredRequest}
              bubble={false}
              expanded={expandedAnsweredRequestId === answeredRequest.request_id}
              onExpandedChange={(next) => setExpandedAnsweredRequestId(next ? answeredRequest.request_id : null)}
              suppressAnsweredBy
            />
          </div>

          {/* Short reply, long brain name: label truncates, time stays whole */}
          <div data-testid="inbox-answered-long-wrapper" className="wa-chat w-full max-w-[85%]">
            <div data-testid="answered-long-bubble" className="wa-message-bubble wa-incoming relative min-w-0 rounded-2xl px-4 py-2.5 text-sm shadow-xs">
              <div className="chat-markdown">
                <p>Siap.</p>
              </div>
              <div className="wa-markdown-footer">
                <span className="wa-message-meta">
                  <InboxAnsweredBy
                    request={longNameAnsweredRequest}
                    onExpand={() => setExpandedAnsweredRequestId(longNameAnsweredRequest.request_id)}
                  />
                  <time dateTime={now}>16.58</time>
                </span>
              </div>
            </div>
            <InboxActivity
              request={longNameAnsweredRequest}
              bubble={false}
              expanded={expandedAnsweredRequestId === longNameAnsweredRequest.request_id}
              onExpandedChange={(next) => setExpandedAnsweredRequestId(next ? longNameAnsweredRequest.request_id : null)}
              suppressAnsweredBy
            />
          </div>

          {/* Queued Reply Status above Composer (non-bubble) */}
          <div data-testid="inbox-activity-queued-wrapper" className="w-full pt-2 border-t border-border/30 space-y-2">
            <InboxActivity
              request={queuedRequest}
              bubble={false}
              onCancel={async () => {}}
            />
            <div className="flex items-center rounded-xl border border-border/50 bg-muted/30 px-3 py-2 text-sm text-muted-foreground">
              Tulis balasan...
            </div>
          </div>
        </div>
      </div>
    </LanguageProvider>
  )
}

const rootEl = document.getElementById('root')
if (rootEl) {
  createRoot(rootEl).render(<Fixture />)
}
