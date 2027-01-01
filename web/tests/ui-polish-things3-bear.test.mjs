import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const webDir = path.resolve(__dirname, '..')

const authGatePath = path.join(webDir, 'src/components/auth/AuthGate.tsx')
const loginScreenPath = path.join(webDir, 'src/components/auth/LoginScreen.tsx')
const inboxSubPanelPath = path.join(webDir, 'src/features/inbox/InboxSubPanel.tsx')
const notificationsPopoverPath = path.join(webDir, 'src/features/notifications/NotificationsPopover.tsx')
const indexCssPath = path.join(webDir, 'src/index.css')

test('2. Inbox Room List: only the title carries unread weight, with a soft round micro-dot and a calm preview', () => {
  const inboxSubPanelSrc = fs.readFileSync(inboxSubPanelPath, 'utf8')

  // Workflow status on left side: CheckCircle2 for resolved
  assert.ok(
    inboxSubPanelSrc.includes('data-testid="workflow-status-indicator"'),
    'ConversationItem must include workflow-status-indicator'
  )
  assert.ok(
    inboxSubPanelSrc.includes('<CheckCircle2'),
    'ConversationItem must render resolved with CheckCircle2 (✓)'
  )
  assert.ok(
    inboxSubPanelSrc.includes('setConversationResolved'),
    'Workflow status indicator allows toggling conversation resolution'
  )

  // Unread weight belongs to the conversation title alone; the preview line
  // stays at normal weight and muted so the row reads calm.
  assert.ok(
    inboxSubPanelSrc.includes('unread > 0 ? "font-bold text-foreground"'),
    'ConversationItem must render unread contact name in font-bold text-foreground'
  )
  assert.ok(
    /<p\s+className="text-sm line-clamp-1 leading-normal font-normal text-muted-foreground dark:text-zinc-400"[\s\S]*?>/.test(inboxSubPanelSrc),
    'ConversationItem preview must keep normal weight and muted tone regardless of unread state'
  )
  assert.ok(
    /title=\{\s*hasFailed\s*&&\s*contact\.last_message\?\.trim\(\)\s*&&\s*!isFailedPreviewPlaceholder\(contact\.last_message\)\s*\?\s*contact\.last_message\s*:\s*undefined\s*\}/.test(inboxSubPanelSrc),
    'Stopped work preview must expose the complete real blocker on hover without leaking placeholders'
  )
  assert.ok(
    !inboxSubPanelSrc.includes('font-bold text-foreground/90'),
    'ConversationItem must not bold the message snippet for unread rows'
  )
  assert.ok(
    inboxSubPanelSrc.includes('data-testid="unread-micro-dot"'),
    'ConversationItem must render unread micro-dot'
  )
  // The global radius reset squares every rounded-full element that is not
  // exempted; the unread dot opts out so it renders as a small round dot.
  assert.ok(
    inboxSubPanelSrc.includes('data-unread-dot="true"'),
    'Unread micro-dot must declare data-unread-dot so the radius reset exempts it'
  )
  assert.ok(
    inboxSubPanelSrc.includes('h-1.5 w-1.5 rounded-full bg-muted-foreground/70 shrink-0'),
    'Unread micro-dot must be a soft 6px round dot, not a solid black square'
  )
  assert.ok(
    inboxSubPanelSrc.includes('archive.markRead(id, true'),
    'Opening contact must call archive.markRead to automatically clear unread status and micro-dot'
  )
})

test('4. Navbar/Header: NotificationsPopover is removed from AppShell header', () => {
  const appShellPath = path.join(webDir, 'src/components/layout/AppShell.tsx')
  const appShellSrc = fs.readFileSync(appShellPath, 'utf8')
  assert.ok(
    !appShellSrc.includes('<NotificationsPopover'),
    'AppShell must not render NotificationsPopover in PageHeader'
  )
  assert.ok(
    !appShellSrc.includes('NotificationsPopover'),
    'AppShell must not import NotificationsPopover'
  )
})
