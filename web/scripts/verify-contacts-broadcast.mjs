import fs from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { createServer } from 'vite'

const require = createRequire(import.meta.url)
const { chromium } = require(
  process.env.CUAN_BROWSER_MODULE ||
    path.join(os.homedir(), '.local/lib/node_modules/playwright'),
)

const outputDir = process.argv[2]
if (!outputDir) throw Error('Supply an output directory for visual artifacts')
await fs.mkdir(outputDir, { recursive: true, mode: 0o700 })

const now = '2026-11-19T03:30:00Z'
const mockContacts = [
  {
    id: 'c1-alice',
    name: 'Alice Smith',
    email: 'alice@example.com',
    product: 'Live chat',
    conversation_id: 'conv-1',
    tags: ['backer', 'vip'],
    updated_at: now,
  },
  {
    id: 'c2-bob',
    name: 'Bob Jones',
    email: 'bob@example.com',
    product: 'Live chat',
    conversation_id: 'conv-2',
    tags: ['leads'],
    updated_at: now,
  },
  {
    id: 'c3-charlie',
    name: 'Charlie Doe',
    email: 'charlie@example.com',
    product: 'Manual',
    is_manual: true,
    conversation_id: 'conv-3',
    tags: ['backer'],
    updated_at: now,
  },
]

const mockTags = [
  { tag: 'backer', count: 2 },
  { tag: 'leads', count: 1 },
  { tag: 'vip', count: 1 },
]

const audienceResult = {
  total_unique: 3,
  crm_count: 2,
  custom_count: 2,
  recipients: [
    {
      email: 'alice@example.com',
      name: 'Alice Smith',
      source: 'both',
      contact_id: 'c1-alice',
      tags: ['backer', 'vip'],
    },
    {
      email: 'charlie@example.com',
      name: 'Charlie Doe',
      source: 'crm',
      contact_id: 'c3-charlie',
      tags: ['backer'],
    },
    {
      email: 'david@investor.test',
      name: 'David Investor',
      source: 'custom',
    },
  ],
}

const mockBroadcastSessions = [
  {
    id: 'bc-session-1',
    idempotency_key: 'bc-key-1',
    subject: 'Pembaruan Fitur Terkini & Komunitas',
    content: 'Halo semuanya,\n\nTerima kasih telah mendukung kami. Berikut rangkuman pembaruan penting rilis terbaru.\n\nSalam,\nTim Cuan',
    tags: ['backer', 'vip'],
    custom_emails: ['david@investor.test'],
    total_recipients: 3,
    sent_count: 3,
    failed_count: 0,
    status: 'success',
    message: 'Berhasil mengirim broadcast ke 3 penerima',
    created_at: now,
    updated_at: now,
  },
  {
    id: 'bc-session-2',
    idempotency_key: 'bc-key-2',
    subject: 'Pemberitahuan Maintenance Server',
    content: 'Halo pengguna,\n\nAkan dilakukan pemeliharaan sistem pada hari Minggu pukul 02:00 WIB.\n\nTerima kasih atas pengertiannya.',
    tags: ['leads'],
    custom_emails: ['external@partner.test'],
    total_recipients: 2,
    sent_count: 1,
    failed_count: 1,
    status: 'partial',
    message: 'Terkirim ke 1 penerima, 1 gagal',
    created_at: '2026-11-18T10:15:00Z',
    updated_at: '2026-11-18T10:15:00Z',
  },
]

const mockSessionLogs = {
  'bc-session-1': [
    {
      id: 'log-1',
      broadcast_id: 'bc-session-1',
      email: 'alice@example.com',
      name: 'Alice Smith',
      source: 'both',
      status: 'sent',
      sent_at: now,
    },
    {
      id: 'log-2',
      broadcast_id: 'bc-session-1',
      email: 'charlie@example.com',
      name: 'Charlie Doe',
      source: 'crm',
      status: 'sent',
      sent_at: now,
    },
    {
      id: 'log-3',
      broadcast_id: 'bc-session-1',
      email: 'david@investor.test',
      name: 'David Investor',
      source: 'custom',
      status: 'sent',
      sent_at: now,
    },
  ],
  'bc-session-2': [
    {
      id: 'log-21',
      broadcast_id: 'bc-session-2',
      email: 'bob@example.com',
      name: 'Bob Jones',
      source: 'crm',
      status: 'sent',
      sent_at: '2026-11-18T10:15:00Z',
    },
    {
      id: 'log-22',
      broadcast_id: 'bc-session-2',
      email: 'external@partner.test',
      name: 'external@partner.test',
      source: 'custom',
      status: 'failed',
      error_message: '550 5.1.1 Recipient mailbox not found',
      sent_at: '2026-11-18T10:15:00Z',
    },
  ],
}

const entry = `import React from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import { LanguageProvider } from '/src/context/LanguageContext.tsx';
import { AuthProvider } from '/src/context/AuthContext.tsx';
import { AppShell } from '/src/components/layout/AppShell.tsx';
import { ContactsView } from '/src/features/contacts/ContactsView.tsx';
import '/src/index.css';

const noop = () => {};

function App() {
  return React.createElement(
    BrowserRouter,
    null,
    React.createElement(
      LanguageProvider,
      null,
      React.createElement(
        AuthProvider,
        null,
        React.createElement(
          AppShell,
          { currentTab: 'contacts', onSelectTab: noop },
          React.createElement(ContactsView, { onNewContact: noop })
        )
      )
    )
  );
}

createRoot(document.getElementById('root')).render(React.createElement(App));`

const webRoot = path.resolve('web')
process.chdir(webRoot)

const server = await createServer({
  root: webRoot,
  cacheDir: path.join(os.tmpdir(), 'cuan-broadcast-vite-cache'),
  server: {
    host: '127.0.0.1',
    port: 0,
    fs: { allow: [webRoot, path.resolve('..'), '/opt/cuan/data'] },
  },
  plugins: [
    {
      name: 'contacts-broadcast-fixture',
      enforce: 'pre',
      resolveId(id) {
        if (id === '/__broadcast_entry.jsx') return '\0broadcast-entry.jsx'
      },
      load(id) {
        if (id === '\0broadcast-entry.jsx') return entry
      },
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          if (req.url.startsWith('/contacts')) {
            res.setHeader('Content-Type', 'text/html')
            res.end(
              await server.transformIndexHtml(
                req.url,
                '<html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/__broadcast_entry.jsx"></script></body></html>',
              ),
            )
          } else {
            next()
          }
        })
      },
    },
  ],
})

await server.listen()
const origin = server.resolvedUrls.local[0]

let browser
try {
  browser = await chromium.launch({
    headless: true,
    executablePath: process.env.CUAN_CHROMIUM_EXECUTABLE,
    args:
      process.env.CUAN_BROWSER_NO_SANDBOX === '1' ? ['--no-sandbox'] : [],
  })

  for (const width of [1440, 390]) {
    const isMobile = width === 390
    const context = await browser.newContext({
      viewport: { width, height: isMobile ? 844 : 960 },
      hasTouch: isMobile,
    })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan_token', 'isolated-fixture-token')
      localStorage.setItem('theme', 'dark')
    })

    const page = await context.newPage()
    const errors = []
    page.on('pageerror', (err) => errors.push(err.stack || err.message))

    let lastBroadcastSendPayload = null

    await page.route('**/api/**', async (route) => {
      const url = new URL(route.request().url())
      const pathname = url.pathname
      if (!pathname.startsWith('/api/')) return route.continue()

      if (pathname.endsWith('/auth/status')) {
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ setup_required: false }) })
      }
      if (pathname.endsWith('/auth/me')) {
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ user: { id: 'owner', email: 'owner@example.test', name: 'Owner', role: 'owner' } }) })
      }
      if (pathname === '/api/v1/contacts/broadcast/tags') {
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ tags: mockTags }) })
      }
      if (pathname === '/api/v1/contacts/broadcast/audience') {
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(audienceResult) })
      }
      if (pathname === '/api/v1/contacts/broadcast/send') {
        lastBroadcastSendPayload = JSON.parse(route.request().postData())
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            status: 'success',
            total_recipients: 3,
            sent_count: 3,
            failed_count: 0,
            idempotency_key: lastBroadcastSendPayload.idempotency_key,
            already_sent: false,
            message: 'Berhasil mengirim broadcast ke 3 penerima',
          }),
        })
      }
      if (pathname === '/api/v1/contacts/broadcast/history') {
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ broadcasts: mockBroadcastSessions }),
        })
      }
      if (pathname.startsWith('/api/v1/contacts/broadcast/history/')) {
        const id = pathname.split('/').pop()
        const session = mockBroadcastSessions.find((s) => s.id === id) || mockBroadcastSessions[0]
        const logs = mockSessionLogs[session.id] || mockSessionLogs['bc-session-1']
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ broadcast: session, logs }),
        })
      }
      if (pathname === '/api/v1/contacts') {
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ contacts: mockContacts }) })
      }
      if (pathname === '/api/v1/contacts/search') {
        const q = (url.searchParams.get('q') || '').trim().toLowerCase()
        const tagFilter = url.searchParams.get('tag') || ''
        const sourceFilter = url.searchParams.get('source') || ''
        const matched = mockContacts.filter((c) => {
          const src = c.is_manual ? 'Added manually' : c.product.trim() || 'Live chat'
          if (tagFilter && !c.tags.includes(tagFilter)) return false
          if (sourceFilter && src !== sourceFilter) return false
          if (!q) return true
          return (
            c.name.toLowerCase().includes(q) ||
            c.email.toLowerCase().includes(q)
          )
        })
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ contacts: matched, has_more: false }),
        })
      }
      if (pathname.endsWith('/archive')) {
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: [] }) })
      }
      if (pathname.includes('/preferences') || pathname.includes('/item-preferences')) {
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: {} }) })
      }
      if (pathname.endsWith('/notifications')) {
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items: [] }) })
      }
      return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({}) })
    })

    // --- Phase 0 Visual & Behavioral Verification: Collapsible Contacts Search ---
    await page.goto(new URL('/contacts', origin).href, {
      waitUntil: 'domcontentloaded',
    })
    await page.getByText('Alice Smith').waitFor({ state: 'visible', timeout: 15000 })

    const searchToggle = page.locator('button[aria-controls="contacts-search-toolbar"]')
    await searchToggle.waitFor({ state: 'visible', timeout: 5000 })
    assert.equal(await searchToggle.getAttribute('aria-expanded'), 'false', 'search must be collapsed initially')
    assert.equal(await page.locator('#contacts-search-toolbar').count(), 0, 'search toolbar must not render when collapsed')
    assert.equal(await page.locator('button[aria-controls="contact-filters"]').count(), 0, 'filter button must be hidden when search is collapsed')

    // Verify top header has Search, Broadcast, and New Contact controls without permanent count or duplicate header
    assert.equal(await page.locator('header[data-page-header]:visible').count(), 1, 'must render exactly one visible PageHeader')
    await page.locator('header[data-page-header] button[aria-label="Broadcast"]').waitFor({ state: 'visible', timeout: 5000 })
    await page.locator('header[data-page-header] button[aria-label="Kontak baru"]').waitFor({ state: 'visible', timeout: 5000 })
    const countStatus = page.locator('[role="status"][aria-label="Kontak"]')
    assert.equal(await countStatus.count(), 0, 'contact count must NOT be rendered in default collapsed state')

    const collapsedScreenshotPath = path.join(
      outputDir,
      `contacts-collapsed-${isMobile ? 'mobile-390' : 'desktop-1440'}.png`,
    )
    await page.screenshot({ path: collapsedScreenshotPath, fullPage: false })
    console.log(`Saved screenshot: ${collapsedScreenshotPath}`)

    // Open search via toggle button
    await searchToggle.click()
    assert.equal(await searchToggle.getAttribute('aria-expanded'), 'true', 'search toggle must set aria-expanded=true')
    const searchToolbar = page.locator('#contacts-search-toolbar')
    await searchToolbar.waitFor({ state: 'visible', timeout: 5000 })
    const searchInput = searchToolbar.locator('input[type="search"]')
    await searchInput.waitFor({ state: 'visible', timeout: 5000 })
    const filtersToggle = searchToolbar.locator('button[aria-controls="contact-filters"]')
    await filtersToggle.waitFor({ state: 'visible', timeout: 5000 })

    // Verify generous input width even with Filter icon beside it (320px desktop sidebar / 390px mobile)
    const inputBox = await searchInput.boundingBox()
    const minInputWidth = isMobile ? 220 : 160
    assert.ok(inputBox && inputBox.width >= minInputWidth, `search input must have generous width, got ${inputBox?.width}`)

    // Clear button must not appear when input is empty, and count must stay hidden when query/filter are empty
    assert.equal(await searchToolbar.getByRole('button', { name: 'Hapus pencarian' }).count(), 0, 'clear button must stay hidden when query is empty')
    assert.equal(await countStatus.count(), 0, 'contact count must remain hidden when query and filters are empty')

    const searchOpenScreenshotPath = path.join(
      outputDir,
      `contacts-search-open-${isMobile ? 'mobile-390' : 'desktop-1440'}.png`,
    )
    await page.screenshot({ path: searchOpenScreenshotPath, fullPage: false })
    console.log(`Saved screenshot: ${searchOpenScreenshotPath}`)

    // Type query and verify clear button + filtered count + active indicator dot
    await searchInput.fill('Alice')
    await page.waitForFunction(() => document.querySelector('[role="status"][aria-label="Kontak"]')?.textContent?.trim() === '1')
    const clearBtn = searchToolbar.getByRole('button', { name: 'Hapus pencarian' })
    await clearBtn.waitFor({ state: 'visible', timeout: 5000 })

    // Close via Escape while preserving query, count, and active dot on Search icon
    await searchInput.press('Escape')
    await searchToolbar.waitFor({ state: 'detached', timeout: 5000 })
    assert.equal(await searchToggle.getAttribute('aria-expanded'), 'false', 'Escape must collapse search toolbar')
    assert.equal((await countStatus.textContent())?.trim(), '1', 'filtered count must persist after closing search')
    assert.equal(await searchToggle.locator('span.bg-primary').count(), 1, 'Search icon must show active dot when query persists')

    // Re-open via toggle, verify query persisted, then clear via X button
    await searchToggle.click()
    await searchToolbar.waitFor({ state: 'visible', timeout: 5000 })
    assert.equal(await searchInput.inputValue(), 'Alice', 'query must persist across close/re-open')
    await searchToolbar.getByRole('button', { name: 'Hapus pencarian' }).click()
    assert.equal(await searchInput.inputValue(), '', 'clear button must empty query')
    await page.waitForFunction(() => !document.querySelector('[role="status"][aria-label="Kontak"]'))

    // Combine search with tag filter & verify Archive option inside Filter menu
    await filtersToggle.click()
    const tagSelect = page.locator('#contact-filters select[aria-label="Filter berdasarkan tag"]')
    await tagSelect.waitFor({ state: 'visible', timeout: 5000 })
    const archiveToggle = page.locator('#contact-filters').getByRole('button', { name: 'Kontak diarsipkan' })
    await archiveToggle.waitFor({ state: 'visible', timeout: 5000 })
    assert.equal(await archiveToggle.getAttribute('aria-pressed'), 'false', 'archive filter must start inactive')

    // Toggle archive filter on and back off
    await archiveToggle.click()
    assert.equal(await archiveToggle.getAttribute('aria-pressed'), 'true', 'archive filter must toggle active')
    await page.waitForFunction(() => document.querySelector('[role="status"][aria-label="Kontak"]')?.textContent?.trim() === '0')
    assert.equal(await searchToggle.locator('span.bg-primary').count(), 1, 'Search icon must show active dot when archive filter is active')
    await archiveToggle.click()
    assert.equal(await archiveToggle.getAttribute('aria-pressed'), 'false', 'archive filter must toggle inactive')

    await tagSelect.selectOption('backer')
    await page.waitForFunction(() => document.querySelector('[role="status"][aria-label="Kontak"]')?.textContent?.trim() === '2')
    await searchInput.fill('Alice')
    await page.waitForFunction(() => document.querySelector('[role="status"][aria-label="Kontak"]')?.textContent?.trim() === '1')
    await searchToggle.click()
    await searchToolbar.waitFor({ state: 'detached', timeout: 5000 })
    assert.equal((await countStatus.textContent())?.trim(), '1', 'combined tag + query count must persist when search closes')
    assert.equal(await searchToggle.locator('span.bg-primary').count(), 1, 'Search icon must show active dot when tag filter + query are active')

    // Re-open search and reset filters before broadcast flow
    await searchToggle.click()
    await page.locator('#contact-filters').getByRole('button', { name: 'Hapus filter' }).click()
    await page.waitForFunction(() => !document.querySelector('[role="status"][aria-label="Kontak"]'))

    // Navigate to /contacts?view=broadcast to open the broadcast panel
    await page.goto(new URL('/contacts?view=broadcast', origin).href, {
      waitUntil: 'domcontentloaded',
    })

    // Wait for the Broadcast Email heading to appear
    const broadcastHeading = page.getByRole('heading', { name: 'Broadcast Email' })
    await broadcastHeading.waitFor({ state: 'visible', timeout: 15000 })

    // Verify tag chips are visible
    const backerTag = page.getByRole('checkbox', { name: /backer/i })
    await backerTag.waitFor({ state: 'visible', timeout: 10000 })

    // Click tag chip to select #backer
    await backerTag.click()

    // Type in custom email
    const customTextarea = page.locator('#custom-emails-textarea')
    await customTextarea.waitFor({ state: 'visible', timeout: 5000 })
    await customTextarea.fill('david@investor.test')

    // Wait for recipient preview to load in the broadcast panel
    const broadcastPanel = page.getByRole('complementary', { name: 'Broadcast Email' })
    await broadcastPanel.getByText('Daftar Penerima Unik').waitFor({ state: 'visible', timeout: 10000 })
    await broadcastPanel.getByText(/penerima unik/).waitFor({ state: 'visible', timeout: 10000 })
    await broadcastPanel.getByText('alice@example.com').waitFor({ state: 'visible', timeout: 10000 })

    // Fill message subject and content (Phase 2 composer)
    const subjectInput = page.locator('#broadcast-subject-input')
    await subjectInput.waitFor({ state: 'visible', timeout: 5000 })
    await subjectInput.fill('Pembaruan Fitur Terkini & Komunitas')

    const contentTextarea = page.locator('#broadcast-content-textarea')
    await contentTextarea.waitFor({ state: 'visible', timeout: 5000 })
    await contentTextarea.fill('Halo semuanya,\n\nTerima kasih telah mendukung kami. Berikut rangkuman pembaruan penting rilis terbaru.\n\nSalam,\nTim Cuan')

    // Verify RFC 8058 standard notice is visible
    await broadcastPanel.getByText(/List-Unsubscribe \(RFC 8058\)/).waitFor({ state: 'visible', timeout: 5000 })

    // Capture pre-send screenshot showing composer and preview
    const preScreenshotPath = path.join(
      outputDir,
      `broadcast-${isMobile ? 'mobile-390' : 'desktop-1440'}.png`,
    )
    await page.screenshot({ path: preScreenshotPath, fullPage: false })
    console.log(`Saved screenshot: ${preScreenshotPath}`)

    // Click 1-tap Send Broadcast button
    const sendButton = page.locator('#send-broadcast-button')
    await sendButton.waitFor({ state: 'visible', timeout: 5000 })
    await sendButton.click()

    // Wait for delivery success status indicator
    await broadcastPanel.getByText(/Sukses terkirim ke 3 penerima/).waitFor({ state: 'visible', timeout: 10000 })

    // Verify sent payload captured by mock
    assert.ok(lastBroadcastSendPayload, 'broadcast send payload must be captured')
    assert.equal(lastBroadcastSendPayload.subject, 'Pembaruan Fitur Terkini & Komunitas')
    assert.ok(lastBroadcastSendPayload.idempotency_key, 'idempotency_key must be present')
    assert.ok(lastBroadcastSendPayload.tags.includes('backer'), 'tags must include backer')

    // Capture post-send screenshot showing success state
    const sentScreenshotPath = path.join(
      outputDir,
      `broadcast-sent-${isMobile ? 'mobile-390' : 'desktop-1440'}.png`,
    )
    await page.screenshot({ path: sentScreenshotPath, fullPage: false })
    console.log(`Saved screenshot: ${sentScreenshotPath}`)

    // --- Phase 3 Visual Verification: Broadcast History & SlideDrawer Logs ---
    // 1. Switch to Riwayat Pengiriman tab
    const historyTab = page.locator('#broadcast-tab-history')
    await historyTab.waitFor({ state: 'visible', timeout: 5000 })
    await historyTab.click()

    // 2. Wait for the history panel and sessions to load
    const historyPanel = page.locator('#broadcast-panel-history')
    await historyPanel.waitFor({ state: 'visible', timeout: 5000 })
    await historyPanel.getByText('Daftar Riwayat Pengiriman').waitFor({ state: 'visible', timeout: 5000 })
    await historyPanel.getByText('Pemberitahuan Maintenance Server').waitFor({ state: 'visible', timeout: 5000 })

    // Capture history list screenshot (desktop & mobile)
    const historyScreenshotPath = path.join(
      outputDir,
      `broadcast-history-${isMobile ? 'mobile-390' : 'desktop-1440'}.png`,
    )
    await page.screenshot({ path: historyScreenshotPath, fullPage: false })
    console.log(`Saved screenshot: ${historyScreenshotPath}`)

    // 3. Open SlideDrawer for session details (DoD 4)
    // Click session card "Pemberitahuan Maintenance Server" (partial delivery session)
    const sessionCard = historyPanel.getByText('Pemberitahuan Maintenance Server')
    await sessionCard.click()

    // 4. Wait for SlideDrawer dialog to appear
    const detailDrawer = page.locator('[data-testid="broadcast-history-detail-drawer"]')
    await detailDrawer.waitFor({ state: 'visible', timeout: 10000 })

    // Assert session detail elements inside SlideDrawer
    await detailDrawer.getByText('Total Penerima').waitFor({ state: 'visible', timeout: 5000 })
    await detailDrawer.getByText('Status Tiap Penerima').waitFor({ state: 'visible', timeout: 5000 })
    await detailDrawer.getByText('Bob Jones').waitFor({ state: 'visible', timeout: 5000 })
    await detailDrawer.getByText('external@partner.test').waitFor({ state: 'visible', timeout: 5000 })
    await detailDrawer.getByText('550 5.1.1 Recipient mailbox not found').waitFor({ state: 'visible', timeout: 5000 })

    // Capture SlideDrawer screenshot (desktop & mobile)
    const drawerScreenshotPath = path.join(
      outputDir,
      `broadcast-drawer-${isMobile ? 'mobile-390' : 'desktop-1440'}.png`,
    )
    await page.screenshot({ path: drawerScreenshotPath, fullPage: false })
    console.log(`Saved screenshot: ${drawerScreenshotPath}`)

    assert.equal(errors.length, 0, `Page errors encountered: ${errors.join(', ')}`)
    await context.close()
  }
} finally {
  await browser?.close()
  await server.close()
}
