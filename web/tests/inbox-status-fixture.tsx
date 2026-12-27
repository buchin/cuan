import React from 'react'
import { createRoot } from 'react-dom/client'
import { LanguageProvider } from '../src/context/LanguageContext'
import { ConversationItem } from '../src/features/inbox/InboxSubPanel'
import type { ChatContact } from '../src/api/chat'
import type { useArchivedItems } from '../src/hooks/useArchivedItems'
import '../src/index.css'

const now = Date.now()
const contacts: ChatContact[] = [
  { id: 'idle', conversation_id: 'idle', type: 'customer', name: 'Idle conversation', avatar: '', status: 'idle', unread_count: 0, updated_at: new Date(now).toISOString(), task_count: 0, last_message: 'Waiting for a message' },
  { id: 'zero', conversation_id: 'zero', type: 'customer', name: 'Not started', avatar: '', status: 'idle', unread_count: 0, updated_at: new Date(now).toISOString(), task_count: 2, active_tasks: 0, queued_tasks: 0, review_tasks: 0, done_tasks: 0, failed_tasks: 0, last_message: 'Work not started' },
  { id: 'failed', conversation_id: 'failed', type: 'customer', name: 'Needs attention', avatar: '', status: 'idle', unread_count: 0, updated_at: new Date(now).toISOString(), task_count: 2, failed_tasks: 1, last_message: 'A task needs attention' },
  { id: 'working', conversation_id: 'working', type: 'customer', name: 'Working now', avatar: '', status: 'idle', unread_count: 0, updated_at: new Date(now).toISOString(), task_count: 2, active_tasks: 1, active_substage: 'Working on task', last_message: 'Working on it' },
  { id: 'checking', conversation_id: 'checking', type: 'customer', name: 'Checking result', avatar: '', status: 'idle', unread_count: 0, updated_at: new Date(now).toISOString(), task_count: 1, active_tasks: 0, failed_tasks: 1, active_substage: 'Checking result', last_message: 'A result is being checked' },
]

const archive = {
  loaded: true,
  unreadCount: () => 0,
  markRead: async () => {},
} as unknown as ReturnType<typeof useArchivedItems>

function Fixture() {
  return (
    <LanguageProvider>
      <main className="min-h-screen bg-background text-foreground p-3 sm:p-6">
        <h1 className="mb-3 text-sm font-medium">Inbox conversation status</h1>
        <div className="w-full max-w-[620px] overflow-hidden rounded-xl border border-border/40 bg-background">
          {contacts.map((contact, index) => (
            <ConversationItem
              key={contact.id}
              contact={contact}
              isSelected={false}
              isLast={index === contacts.length - 1}
              now={now}
              archive={archive}
              onSelectContact={() => {}}
              language="en"
            />
          ))}
        </div>
      </main>
    </LanguageProvider>
  )
}

const rootEl = document.getElementById('root')
if (rootEl) createRoot(rootEl).render(<Fixture />)
