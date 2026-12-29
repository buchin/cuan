// Real React components visual verification for Inbox Navigation Unread Badge.
import fs from 'node:fs/promises'
import path from 'node:path'
import assert from 'node:assert/strict'
import { createServer } from 'vite'
import { chromiumLaunchOptions, loadChromium } from './lib/playwright.mjs'

const chromium = loadChromium()

const output = process.argv[2] || process.env.CUAN_TASK_ARTIFACTS_DIR || '/tmp/cuan-task-agent-2304699457/artifacts/ui'
await fs.mkdir(output, { recursive: true, mode: 0o700 })

const now = '2026-11-20T10:00:00Z'
// 19 unresolved conversations (as in user report)
const mockContacts = Array.from({ length: 19 }, (_, i) => ({
  id: `conv_${i + 1}`,
  conversation_id: `conv_${i + 1}`,
  name: `Percakapan ${i + 1}`,
  type: 'agent',
  resolved: false,
  has_messages: true,
  unread_count: 0,
  status: 'online',
  last_message: 'Halo sob, update terkini terkait pekerjaan.',
  updated_at: now,
}))
const agents = [{ id: 'agent_cuan', name: '@cuan', status: 'active', enabled: true, harness: 'agy', provider: 'agy' }]

const entry = `import React, { useState, useEffect } from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter, useSearchParams } from 'react-router-dom';
import { LanguageProvider } from '/src/context/LanguageContext.tsx';
import { AuthProvider } from '/src/context/AuthContext.tsx';
import { AppShell } from '/src/components/layout/AppShell.tsx';
import { InboxSubPanel } from '/src/features/inbox/InboxSubPanel.tsx';
import { InboxView } from '/src/features/inbox/InboxView.tsx';
import { NotificationsNavigation, NotificationsView } from '/src/features/notifications/NotificationsView.tsx';
import '/src/index.css';

const baseContacts = ${JSON.stringify(mockContacts)};
const agents = ${JSON.stringify(agents)};
const noop = () => {};

function BadgeScene() {
  const [params] = useSearchParams();
  const unreadMode = params.get('mode') === 'unread';
  const notifications = params.get('screen') === 'notifications';
  const [activeContactId, setActiveContactId] = useState();
  const contacts = baseContacts.map((contact, index) => ({ ...contact, unread_count: unreadMode && index === 0 ? 2 : 0 }));

  return React.createElement(
    AppShell,
    {
      currentTab: notifications ? 'notifications' : 'inbox',
      onSelectTab: noop,
      secondaryNavigation: notifications ? React.createElement(NotificationsNavigation) : undefined,
      inboxSubPanel: notifications ? undefined : React.createElement(InboxSubPanel, {
        contacts,
        agents,
        activeContactId,
        onSelectContact: (contact) => setActiveContactId(contact.id),
        selectedTab: 'discussion',
        searchQuery: '',
        onSearchChange: noop,
        onTabChange: noop,
        onNewStudio: noop,
        onNewMessage: noop,
      }),
    },
    notifications ? React.createElement(NotificationsView) : React.createElement(InboxView, {
      contacts,
      agents,
      activeContact: contacts.find(contact => contact.id === activeContactId),
      onSelectContact: contact => setActiveContactId(contact.id),
      contactTab: 'discussion',
    })
  );
}

createRoot(document.getElementById('root')).render(
  React.createElement(
    BrowserRouter,
    null,
    React.createElement(
      LanguageProvider,
      null,
      React.createElement(
        AuthProvider,
        null,
        React.createElement(BadgeScene)
      )
    )
  )
);
`

const webRoot = path.resolve('web')
process.chdir(webRoot)

const server = await createServer({
  root: webRoot,
  envDir: path.resolve(output),
  cacheDir: path.join(path.resolve(output), 'vite-cache'),
  server: { host: '127.0.0.1', port: 0 },
  plugins: [
    {
      name: 'badge-fixture',
      enforce: 'pre',
      resolveId(id) {
        if (id === '/__badge_entry.js') return '\0badge-entry.js'
      },
      load(id) {
        if (id === '\0badge-entry.js') return entry
      },
      configureServer(s) {
        s.middlewares.use(async (req, res, next) => {
          if (req.url.startsWith('/inbox')) {
            res.setHeader('Content-Type', 'text/html')
            res.end(
              await s.transformIndexHtml(
                req.url,
                '<html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/__badge_entry.js"></script></body></html>'
              )
            )
          } else next()
        })
      },
    },
  ],
})

await server.listen()
const origin = server.resolvedUrls.local[0]
let browser

try {
  browser = await chromium.launch(chromiumLaunchOptions())

  // 1. Mobile 390px Viewport
  {
    const context = await browser.newContext({
      viewport: { width: 390, height: 844 },
      hasTouch: true,
    })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan_token', 'isolated-fixture')
    })
    const page = await context.newPage()
    let preferences = {}
    const preferencePatches = []
    await page.route('**/api/v1/item-preferences?kind=conversation', async route => {
      if (route.request().method() === 'PATCH') {
        const body = route.request().postDataJSON()
        preferencePatches.push(body)
        preferences = body.id
          ? { ...preferences, [body.id]: { read_at: body.read ? now : undefined, unread: !body.read } }
          : preferences
      }
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: preferences }) })
    })
    await page.route('**/api/v1/chat/conversations/conv_1/messages*', async route => {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
        conversation_id: 'conv_1', contact: { ...mockContacts[0], unread_count: 2 }, tasks: [], requests: [],
        messages: [{ id: 1, room_id: 'conv_1', sender_type: 'operator', author_type: 'agent', author_name: '@cuan', message: 'Fixture conversation opened', content: 'Fixture conversation opened', created_at: now }],
      }) })
    })

    // 1A. Zero Unread state (19 unresolved conversations, but all read)
    await page.goto(`${origin}inbox?mode=zero`, { waitUntil: 'networkidle' })
    await page.waitForSelector('[data-testid="bottom-nav-inbox"]')
    await page.locator('[data-testid="conversation-item"]:visible').first().waitFor()
    assert.equal(await page.getByRole('alert').count(), 0, 'Inbox archive API must load without an error')

    // Assert that bottom nav badge is completely ABSENT
    const zeroBadgeBottom = await page.$('[data-testid="inbox-unread-badge-bottom"]')
    assert.equal(zeroBadgeBottom, null, 'Bottom nav inbox badge must NOT be rendered when unread count is 0')

    await page.screenshot({ path: path.join(output, 'inbox-badge-zero-mobile-390.png') })
    console.log('✓ Captured: inbox-badge-zero-mobile-390.png (Clean zero state)')

    // 1B. Unread state (2 unread messages exist — numeric badge must stay ABSENT)
    await page.goto(`${origin}inbox?mode=unread`, { waitUntil: 'networkidle' })
    await page.waitForSelector('[data-testid="bottom-nav-inbox"]')
    await page.locator('[data-testid="conversation-item"]:visible').first().waitFor()

    const unreadBadgeBottom = await page.$('[data-testid="inbox-unread-badge-bottom"]')
    assert.equal(unreadBadgeBottom, null, 'Bottom nav inbox badge must NOT be rendered even when unread count > 0')

    await page.screenshot({ path: path.join(output, 'inbox-badge-unread-mobile-390.png') })
    console.log('✓ Captured: inbox-badge-unread-mobile-390.png (No numeric badge even with unread messages)')

    // Opening the real mobile row calls InboxView's real mark-read handler.
    const mobileRead = page.waitForResponse(response => response.url().includes('/api/v1/item-preferences?kind=conversation') && response.request().method() === 'PATCH')
    await page.locator('[data-testid="conversation-item"]:visible').first().click()
    await mobileRead
    await page.getByText('Fixture conversation opened').waitFor()
    assert.ok(preferencePatches.some(body => body.id === 'conv_1' && body.read === true), 'Opening a conversation must PATCH its read state through the application handler')
    assert.equal(await page.getByRole('alert').count(), 0, 'Inbox interaction must leave archive state loaded')
    assert.equal(await page.$('[data-testid="inbox-unread-badge-bottom"]'), null, 'Mobile nav badge must remain absent after opening a conversation')
    console.log('✓ Verified: real Inbox open and mark-as-read handler PATCH on mobile')

    await page.goto(`${origin}inbox?screen=notifications&filter=unread`, { waitUntil: 'networkidle' })
    await page.locator('a[href*="filter=unread"][aria-current="page"]').waitFor()
    await page.screenshot({ path: path.join(output, 'notifications-unread-mobile-390.png') })

    await context.close()
  }

  // 2. Desktop 1440px Viewport
  {
    const context = await browser.newContext({
      viewport: { width: 1440, height: 900 },
    })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan_token', 'isolated-fixture')
    })
    const page = await context.newPage()
    let preferences = {}
    const preferencePatches = []
    await page.route('**/api/v1/item-preferences?kind=conversation', async route => {
      if (route.request().method() === 'PATCH') {
        const body = route.request().postDataJSON()
        preferencePatches.push(body)
        preferences = body.id
          ? { ...preferences, [body.id]: { read_at: body.read ? now : undefined, unread: !body.read } }
          : preferences
      }
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: preferences }) })
    })
    await page.route('**/api/v1/chat/conversations/conv_1/messages*', async route => {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({
        conversation_id: 'conv_1', contact: { ...mockContacts[0], unread_count: 2 }, tasks: [], requests: [],
        messages: [{ id: 1, room_id: 'conv_1', sender_type: 'operator', author_type: 'agent', author_name: '@cuan', message: 'Fixture conversation opened', content: 'Fixture conversation opened', created_at: now }],
      }) })
    })

    // 2A. Zero Unread state on desktop
    await page.goto(`${origin}inbox?mode=zero`, { waitUntil: 'networkidle' })
    await page.waitForSelector('[data-nav-tone="inbox"]')
    await page.locator('.conversation-sidebar [data-conversation-row] button').first().waitFor()
    assert.equal(await page.getByRole('alert').count(), 0, 'Inbox archive API must load without an error')

    const zeroBadgeRail = await page.$('[data-testid="inbox-unread-badge-rail"]')
    assert.equal(zeroBadgeRail, null, 'Desktop rail inbox badge must NOT be rendered when unread count is 0')

    await page.screenshot({ path: path.join(output, 'inbox-badge-zero-desktop-1440.png') })
    console.log('✓ Captured: inbox-badge-zero-desktop-1440.png (Clean desktop zero state)')

    // 2B. Unread state on desktop (2 unread messages — numeric badge must stay ABSENT)
    await page.goto(`${origin}inbox?mode=unread`, { waitUntil: 'networkidle' })
    await page.waitForSelector('[data-nav-tone="inbox"]')
    await page.locator('.conversation-sidebar [data-conversation-row] button').first().waitFor()

    const unreadBadgeRail = await page.$('[data-testid="inbox-unread-badge-rail"]')
    assert.equal(unreadBadgeRail, null, 'Desktop rail inbox badge must NOT be rendered even when unread count > 0')

    await page.screenshot({ path: path.join(output, 'inbox-badge-unread-desktop-1440.png') })
    console.log('✓ Captured: inbox-badge-unread-desktop-1440.png (No numeric badge even with unread messages)')

    // 2C. Collapsed sidebar state
    await page.click('.sidebar-collapse')
    await page.waitForSelector('.nav-collapsed')
    const collapsedBadge = await page.$('[data-testid="inbox-unread-badge-rail"]')
    assert.equal(collapsedBadge, null, 'Collapsed rail must NOT show numeric badge on icon')
    await page.screenshot({ path: path.join(output, 'inbox-badge-unread-desktop-collapsed.png') })
    console.log('✓ Captured: inbox-badge-unread-desktop-collapsed.png (Clean collapsed rail icon)')

    // 2D. Expand sidebar again
    await page.click('.sidebar-collapse')
    await page.waitForSelector('.app-shell:not(.nav-collapsed)')
    const reExpandedBadge = await page.$('[data-testid="inbox-unread-badge-rail"]')
    assert.equal(reExpandedBadge, null, 'Re-expanded sidebar must NOT show numeric badge in row')

    const desktopRead = page.waitForResponse(response => response.url().includes('/api/v1/item-preferences?kind=conversation') && response.request().method() === 'PATCH')
    await page.locator('.conversation-sidebar [data-conversation-row] button').first().click()
    await desktopRead
    await page.getByText('Fixture conversation opened').waitFor()
    assert.ok(preferencePatches.some(body => body.id === 'conv_1' && body.read === true), 'Opening a conversation must PATCH its read state through the application handler')
    assert.equal(await page.getByRole('alert').count(), 0, 'Inbox interaction must leave archive state loaded')
    assert.equal(await page.$('[data-testid="inbox-unread-badge-rail"]'), null, 'Desktop nav badge must remain absent after opening a conversation')
    console.log('✓ Verified: real Inbox open and mark-as-read handler PATCH on desktop')

    await page.goto(`${origin}inbox?screen=notifications&filter=unread`, { waitUntil: 'networkidle' })
    await page.locator('a[href*="filter=unread"][aria-current="page"]').waitFor()
    await page.screenshot({ path: path.join(output, 'notifications-unread-desktop-1440.png') })

    await context.close()
  }

  console.log('ALL VISUAL & BEHAVIORAL VERIFICATIONS PASSED 100%!')
} finally {
  if (browser) await browser.close()
  await server.close()
}
