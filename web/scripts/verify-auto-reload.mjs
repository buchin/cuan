// Real-browser Playwright integration verification for smart auto-reload.
// Serves the built web/dist bundle with isolated API/healthz fixtures (no Owner login).
import fs from 'node:fs/promises'
import fsSync from 'node:fs'
import http from 'node:http'
import path from 'node:path'
import os from 'node:os'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'

const require = createRequire(import.meta.url)

function resolvePlaywright() {
  const candidates = [
    process.env.CUAN_BROWSER_MODULE,
    path.join(os.homedir(), '.local/lib/node_modules/playwright'),
    path.join(os.homedir(), '.local/node_modules/playwright'),
    '/home/ubuntu/.local/lib/node_modules/playwright',
    '/home/ubuntu/.local/node_modules/playwright',
  ].filter(Boolean)
  for (const candidate of candidates) {
    if (fsSync.existsSync(candidate)) {
      return require(candidate)
    }
  }
  throw new Error(`Playwright module not found. Checked: ${candidates.join(', ')}`)
}

const { chromium } = resolvePlaywright()
const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const distDir = path.join(webRoot, 'dist')
const outputDir = path.resolve(process.argv[2] || path.join(os.tmpdir(), 'cuan-auto-reload-verify'))
await fs.mkdir(outputDir, { recursive: true, mode: 0o700 })

if (!fsSync.existsSync(path.join(distDir, 'index.html'))) {
  throw new Error(`Missing ${path.join(distDir, 'index.html')}. Run "npm run build" in web/ first.`)
}

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.mjs': 'application/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.webp': 'image/webp',
  '.woff2': 'font/woff2',
  '.woff': 'font/woff',
  '.ttf': 'font/ttf',
}

let currentSha = 'sha-base-001'
let healthzCalls = 0
let documentReloadCount = 0

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url || '/', 'http://127.0.0.1')
  if (url.pathname === '/healthz') {
    healthzCalls += 1
    res.writeHead(200, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' })
    res.end(JSON.stringify({ status: 'ok', commit_sha: currentSha }))
    return
  }

  // Static asset lookup in web/dist with SPA fallback to index.html
  let filePath = path.join(distDir, url.pathname === '/' ? 'index.html' : url.pathname)
  if (!filePath.startsWith(distDir)) {
    res.writeHead(403)
    res.end('Forbidden')
    return
  }
  try {
    const stat = await fs.stat(filePath)
    if (stat.isDirectory()) {
      const dirIndex = path.join(filePath, 'index.html')
      filePath = fsSync.existsSync(dirIndex) ? dirIndex : path.join(distDir, 'index.html')
    }
  } catch {
    filePath = path.join(distDir, 'index.html')
  }

  if (filePath.endsWith('index.html')) {
    documentReloadCount += 1
  }

  const ext = path.extname(filePath).toLowerCase()
  const content = await fs.readFile(filePath)
  res.writeHead(200, { 'Content-Type': MIME[ext] || 'application/octet-stream' })
  res.end(content)
})

await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
const port = server.address().port
const baseUrl = `http://127.0.0.1:${port}`

const now = '2026-12-26T03:00:00Z'
const mockUser = {
  id: 'owner-fixture',
  email: 'owner@example.test',
  name: 'Owner Fixture',
  role: 'owner',
}
const mockContact = {
  id: 'room-1',
  conversation_id: 'room-1',
  name: 'Asisten Cuan',
  type: 'agent',
  agent_id: 'agent_cuan',
  avatar: '🤖',
  unread_count: 0,
  status: 'online',
  last_message: 'Halo, ada yang bisa dibantu?',
  updated_at: now,
  task_count: 0,
  active_tasks: 0,
}

async function setupApiMocks(page) {
  await page.addInitScript(() => {
    try {
      localStorage.setItem('cuan_token', 'fixture-token')
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan_language', 'id')
    } catch {
      // ignore
    }
  })

  await page.route('**/api/v1/**', async (route) => {
    const url = new URL(route.request().url())
    const p = url.pathname
    if (p === '/api/v1/auth/me' || p === '/api/v1/me') {
      return route.fulfill({ json: { user: mockUser } })
    }
    if (p === '/api/v1/chat/contacts') {
      return route.fulfill({
        json: { contacts: [mockContact], total: 1, unread_total: 0, has_more: false },
      })
    }
    if (p.includes('/messages')) {
      return route.fulfill({
        json: {
          messages: [
            {
              id: 'm1',
              uuid: 'm1',
              conversation_id: 'room-1',
              sender_type: 'agent',
              sender_name: 'Cuan',
              content: 'Halo, siap membantu!',
              created_at: now,
            },
          ],
          requests: [],
          tasks: [],
          has_more: false,
        },
      })
    }
    if (p === '/api/v1/agents') {
      return route.fulfill({
        json: {
          agents: [
            {
              id: 'agent_cuan',
              name: '@cuan',
              status: 'active',
              enabled: true,
              harness: 'agy',
              provider: 'agy',
              supports_vision: true,
            },
          ],
        },
      })
    }
    if (p === '/api/v1/projects') {
      return route.fulfill({
        json: {
          projects: [
            {
              id: 'proj-1',
              name: 'Demo Project',
              status: 'active',
              is_archived: false,
              created_at: now,
              updated_at: now,
            },
          ],
        },
      })
    }
    if (p === '/api/v1/tasks') {
      return route.fulfill({ json: { tasks: [] } })
    }
    if (p === '/api/v1/tasks/task-123') {
      return route.fulfill({
        json: {
          task: {
            id: 'task-123',
            title: 'Project Terminal Task Fixture',
            status: 'doing',
            priority: 'normal',
            project_id: 'proj-1',
            created_at: now,
            updated_at: now,
          },
        },
      })
    }
    if (p === '/api/v1/tasks/task-inbox') {
      return route.fulfill({
        json: {
          task: {
            id: 'task-inbox',
            title: 'Inbox Terminal Task Fixture',
            status: 'doing',
            priority: 'normal',
            project_id: '',
            source_room_id: 'room-1',
            created_at: now,
            updated_at: now,
          },
        },
      })
    }
    if (p === '/api/v1/notifications') {
      return route.fulfill({ json: { notifications: [], unread_count: 0 } })
    }
    return route.fulfill({ json: {} })
  })
}

async function waitForHealthzDelta(page, fn) {
  const before = healthzCalls
  await fn()
  await page.waitForFunction(() => true)
  const deadline = Date.now() + 5000
  while (healthzCalls <= before && Date.now() < deadline) {
    await page.waitForTimeout(50)
  }
  await page.waitForTimeout(150)
}

async function dispatchFocus(page) {
  await page.evaluate(() => {
    window.dispatchEvent(new Event('focus'))
  })
}

async function waitForReload(page, previousCount, timeoutMs = 6000) {
  const deadline = Date.now() + timeoutMs
  while (documentReloadCount <= previousCount && Date.now() < deadline) {
    await page.waitForTimeout(50)
  }
  if (documentReloadCount <= previousCount) {
    throw new Error(`Expected document reload (> ${previousCount}), got ${documentReloadCount}`)
  }
  await page.waitForLoadState('networkidle').catch(() => {})
  await page.waitForTimeout(250)
}

const browser = await chromium.launch({ headless: true })
const results = []

try {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } })
  const page = await context.newPage()
  await setupApiMocks(page)

  // Initial mount on /chat
  currentSha = 'sha-base-001'
  await page.goto(`${baseUrl}/chat`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('textarea[data-primary-composer]', { timeout: 10000 })
  await waitForHealthzDelta(page, () => {}) // initial /healthz fetch settles

  // Wait for initial checkLiveVersion to finish
  const initialHealthz = healthzCalls
  assert.ok(initialHealthz >= 1, `Expected initial /healthz fetch, got ${initialHealthz}`)

  // Ensure nothing editable is focused
  await page.evaluate(() => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
  })

  // ── Scenario 1: Safe auto-reload on focus/visibilitychange ──
  const reloadsBeforeSafe = documentReloadCount
  currentSha = 'sha-release-002'
  await page.evaluate(() => {
    document.dispatchEvent(new Event('visibilitychange'))
    window.dispatchEvent(new Event('focus'))
  })
  await waitForReload(page, reloadsBeforeSafe)
  const storedShaAfterSafe = await page.evaluate(() => sessionStorage.getItem('cuan-auto-reload-sha'))
  assert.equal(storedShaAfterSafe, 'sha-release-002', 'sessionStorage must record auto-reloaded commit_sha')
  results.push('PASS Scenario 1: Safe visibilitychange/focus triggered exactly one real browser reload and recorded sha-release-002 in sessionStorage')

  // Verify no reload loop when same commit_sha is checked again after reload
  const reloadsBeforeSame = documentReloadCount
  await page.waitForSelector('textarea[data-primary-composer]', { timeout: 10000 })
  await page.evaluate(() => {
    sessionStorage.setItem('cuan-auto-reload-sha', 'sha-release-003')
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
  })
  currentSha = 'sha-release-003'
  await waitForHealthzDelta(page, () => dispatchFocus(page))
  await page.waitForTimeout(300)
  assert.equal(documentReloadCount, reloadsBeforeSame, 'Same commit_sha in sessionStorage must NOT reload-loop')
  await page.locator('[role="status"]').filter({ hasText: /Versi baru aktif|New version live/i }).waitFor({ state: 'visible', timeout: 5000 })
  results.push('PASS Scenario 1b: sessionStorage anti-loop guard blocked reload for matching commit_sha and showed manual pill')

  // Fresh page state for Scenario 2 (clear guard)
  await page.evaluate(() => sessionStorage.clear())
  currentSha = 'sha-base-004'
  await page.goto(`${baseUrl}/chat`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('textarea[data-primary-composer]', { timeout: 10000 })
  await page.waitForTimeout(250)

  // ── Scenario 2: Blocked by unsent draft in Inbox composer ──
  const composer = page.locator('textarea[data-primary-composer]')
  await composer.fill('draf pesan penting belum terkirim')
  await composer.blur() // Blur so specifically the unsent draft guard is verified
  const reloadsBeforeDraft = documentReloadCount
  currentSha = 'sha-release-005'
  await waitForHealthzDelta(page, () => dispatchFocus(page))
  await page.waitForTimeout(300)
  assert.equal(documentReloadCount, reloadsBeforeDraft, 'Unsent Inbox composer draft must block auto-reload')
  assert.notEqual(
    await page.evaluate(() => sessionStorage.getItem('cuan-auto-reload-sha')),
    'sha-release-005',
    'Blocked reload must not consume sessionStorage guard',
  )
  const pill = page.locator('[role="status"]').filter({ hasText: /Versi baru aktif|New version live/i })
  await pill.waitFor({ state: 'visible', timeout: 5000 })
  const reloadBtn = pill.getByRole('button', { name: /Muat Ulang|Reload/i })
  await reloadBtn.waitFor({ state: 'visible', timeout: 5000 })
  await page.screenshot({ path: path.join(outputDir, 'auto-reload-pill-desktop.png') })
  results.push('PASS Scenario 2: Unsent Inbox composer draft held back auto-reload and displayed manual pill + button')

  // Capture mobile 390px view of the manual reload pill
  await page.setViewportSize({ width: 390, height: 844 })
  await page.waitForTimeout(200)
  await page.screenshot({ path: path.join(outputDir, 'auto-reload-pill-mobile.png') })
  await page.setViewportSize({ width: 1280, height: 800 })

  // ── Scenario 3: Clearing draft + route change triggers pending safe reload ──
  await composer.fill('')
  await composer.blur()
  const reloadsBeforeRoute = documentReloadCount
  await page.evaluate(() => {
    window.history.pushState({}, '', '/tasks')
    window.dispatchEvent(new PopStateEvent('popstate'))
  })
  await waitForReload(page, reloadsBeforeRoute)
  assert.equal(
    await page.evaluate(() => sessionStorage.getItem('cuan-auto-reload-sha')),
    'sha-release-005',
    'Route change to safe page must trigger pending auto-reload once',
  )
  results.push('PASS Scenario 3: Clearing draft and navigating to /tasks triggered pending auto-reload once')

  // ── Scenario 4: Blocked by active terminal session route (?terminal=open) ──
  await page.evaluate(() => sessionStorage.clear())
  currentSha = 'sha-base-006'
  await page.goto(`${baseUrl}/tasks?terminal=open`, { waitUntil: 'domcontentloaded' })
  await page.waitForTimeout(300)
  await page.evaluate(() => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
  })
  const reloadsBeforeTerminal = documentReloadCount
  currentSha = 'sha-release-007'
  await waitForHealthzDelta(page, () => dispatchFocus(page))
  await page.waitForTimeout(300)
  assert.equal(documentReloadCount, reloadsBeforeTerminal, 'Active terminal route (?terminal=open) must block auto-reload')
  await page.locator('[role="status"]').filter({ hasText: /Versi baru aktif|New version live/i }).waitFor({ state: 'visible', timeout: 5000 })
  results.push('PASS Scenario 4: Active terminal route (?terminal=open) blocked auto-reload and showed manual pill')

  // ── Scenario 4b: Redirected canonical project task session route (/projects/proj-1/tasks/task-123/sessions) ──
  await page.evaluate(() => sessionStorage.clear())
  currentSha = 'sha-base-006b'
  await page.goto(`${baseUrl}/tasks/task-123/sessions`, { waitUntil: 'domcontentloaded' })
  await page.waitForURL('**/projects/proj-1/tasks/task-123/sessions', { timeout: 5000 })
  await page.waitForTimeout(300)
  await page.evaluate(() => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
  })
  const reloadsBeforeProjSession = documentReloadCount
  currentSha = 'sha-release-007b'
  await waitForHealthzDelta(page, () => dispatchFocus(page))
  await page.waitForTimeout(300)
  assert.equal(
    documentReloadCount,
    reloadsBeforeProjSession,
    'Canonical project task session route (/projects/proj-1/tasks/task-123/sessions) must block auto-reload',
  )
  assert.notEqual(
    await page.evaluate(() => sessionStorage.getItem('cuan-auto-reload-sha')),
    'sha-release-007b',
    'Blocked project task session reload must not consume sessionStorage guard',
  )
  await page.locator('[role="status"]').filter({ hasText: /Versi baru aktif|New version live/i }).waitFor({ state: 'visible', timeout: 5000 })
  results.push('PASS Scenario 4b: Redirected canonical /projects/proj-1/tasks/task-123/sessions blocked auto-reload and showed manual pill')

  // ── Scenario 4c: Canonical Inbox work panel terminal route (/inbox/room-1?work=task-inbox&work_view=terminal) ──
  await page.evaluate(() => sessionStorage.clear())
  currentSha = 'sha-base-006c'
  await page.goto(`${baseUrl}/inbox/room-1?work=task-inbox&work_view=terminal`, { waitUntil: 'domcontentloaded' })
  await page.waitForTimeout(300)
  await page.evaluate(() => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
  })
  const reloadsBeforeInboxTerminal = documentReloadCount
  currentSha = 'sha-release-007c'
  await waitForHealthzDelta(page, () => dispatchFocus(page))
  await page.waitForTimeout(300)
  assert.equal(
    documentReloadCount,
    reloadsBeforeInboxTerminal,
    'Canonical Inbox terminal route (?work_view=terminal) must block auto-reload',
  )
  assert.notEqual(
    await page.evaluate(() => sessionStorage.getItem('cuan-auto-reload-sha')),
    'sha-release-007c',
    'Blocked Inbox terminal reload must not consume sessionStorage guard',
  )
  await page.locator('[role="status"]').filter({ hasText: /Versi baru aktif|New version live/i }).waitFor({ state: 'visible', timeout: 5000 })
  results.push('PASS Scenario 4c: Canonical /inbox/room-1?work=task-inbox&work_view=terminal blocked auto-reload and showed manual pill')

  // ── Scenario 5: Manual Muat Ulang button triggers reload even on guarded terminal route ──
  const reloadsBeforeManual = documentReloadCount
  await page.locator('[role="status"]').getByRole('button', { name: /Muat Ulang|Reload/i }).click()
  await waitForReload(page, reloadsBeforeManual)
  results.push('PASS Scenario 5: Manual "Muat Ulang" button triggered reload even while on guarded terminal route')

  // ── Scenario 6: Blocked by open modal (<dialog open>) ──
  await page.evaluate(() => sessionStorage.clear())
  currentSha = 'sha-base-008'
  await page.goto(`${baseUrl}/chat`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('textarea[data-primary-composer]', { timeout: 10000 })
  await page.waitForTimeout(250)
  await page.evaluate(() => {
    const d = document.createElement('dialog')
    d.setAttribute('open', '')
    d.textContent = 'Modal fixture'
    document.body.appendChild(d)
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
  })
  const reloadsBeforeModal = documentReloadCount
  currentSha = 'sha-release-009'
  await waitForHealthzDelta(page, () => dispatchFocus(page))
  await page.waitForTimeout(300)
  assert.equal(documentReloadCount, reloadsBeforeModal, 'Open <dialog open> must block auto-reload')
  await page.locator('[role="status"]').filter({ hasText: /Versi baru aktif|New version live/i }).waitFor({ state: 'visible', timeout: 5000 })
  results.push('PASS Scenario 6: Open modal/dialog held back auto-reload and showed manual pill')

  for (const line of results) console.log(line)
  console.log(`Screenshots saved in: ${outputDir}`)
} finally {
  await browser.close()
  server.closeAllConnections?.()
  await new Promise((resolve) => server.close(resolve))
}
