import fs from 'node:fs/promises'
import path from 'node:path'
import { createServer } from 'vite'
import { chromiumLaunchOptions, loadChromium } from './lib/playwright.mjs'

const output = path.resolve(process.argv[2] || '')
if (!process.argv[2]) throw new Error('Provide a private output directory')
await fs.mkdir(output, { recursive: true })
const chromium = loadChromium()

const entry = `
import React from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { AuthProvider } from '/src/context/AuthContext.tsx';
import { LanguageProvider } from '/src/context/LanguageContext.tsx';
import { AgentMemoryView } from '/src/features/settings/AgentMemoryView.tsx';
import '/src/index.css';
createRoot(document.getElementById('root')).render(
  React.createElement(AuthProvider, null,
    React.createElement(LanguageProvider, null,
      React.createElement(MemoryRouter, null,
        React.createElement('main', { className: 'p-4 md:p-6' },
          React.createElement(AgentMemoryView, { showHeading: false })
        )
      )
    )
  )
);
`

const items = [
  { id: 'memory_brand_1', category: 'brand', topic: 'Panduan suara', content: 'Gunakan nada yang hangat dan jelas.', created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z' },
  { id: 'memory_brand_2', category: 'brand', topic: 'Gaya tulisan', content: 'Pilih kalimat yang ringkas.', created_at: '2026-12-02T00:00:00Z', updated_at: '2026-12-02T00:00:00Z' },
]
const candidates = [
  { id: 'candidate_brand_1', category: 'brand', topic: 'Panduan layanan', text: 'Jawab dengan ramah.', status: 'pending', confidence: 0.9, created_at: '2026-12-03T00:00:00Z' },
  { id: 'candidate_brand_2', category: 'brand', topic: 'Gaya ringkas', text: 'Gunakan jawaban singkat.', status: 'pending', confidence: 0.8, created_at: '2026-12-04T00:00:00Z' },
]

const webRoot = path.resolve('web')
const distAssets = path.join(webRoot, 'dist/assets')
const cssName = (await fs.readdir(distAssets)).find((name) => name.startsWith('style-') && name.endsWith('.css'))
if (!cssName) throw new Error('Build the frontend before capturing AgentMemoryView screenshots')
const compiledCss = await fs.readFile(path.join(distAssets, cssName), 'utf8')
const server = await createServer({
  root: webRoot,
  server: { host: '127.0.0.1', port: 0 },
  plugins: [{
    name: 'agent-memory-real-component-fixture',
    enforce: 'pre',
    resolveId(id) { if (id === '/__agent_memory_fixture.jsx') return '\0agent-memory-fixture-entry.jsx' },
    load(id) { if (id === '\0agent-memory-fixture-entry.jsx') return entry },
    configureServer(server) {
      server.middlewares.use(async (req, res, next) => {
        const json = (body) => {
          res.statusCode = 200
          res.setHeader('Content-Type', 'application/json')
          res.end(JSON.stringify(body))
        }
        if (req.url === '/api/v1/auth/status') return json({ setup_required: false })
        if (req.url === '/api/v1/auth/me') return json({ user: { id: 'fixture-user', email: 'fixture@example.com', role: 'owner' } })
        if (req.url === '/api/v1/taste') return json({ items, brand_items: items, technical_items: [], total: items.length, updated_at: '2026-12-04T00:00:00Z' })
        if (req.url?.startsWith('/api/v1/taste/candidates')) return json({ candidates, items: candidates, total: candidates.length })
        if (req.url === '/api/v1/taste/quota') return json({ brand: { used: 2, max: 15, percentage: 13, can_auto_approve: true }, technical: { used: 0, max: 15, percentage: 0, can_auto_approve: true }, categories: {}, total_used: 2, total_max: 30, auto_approve_enabled: false, auto_approve_threshold: 0.8 })
        if (req.url === '/api/v1/taste/config') return json({ auto_approve_enabled: false, auto_approve_threshold: 0.8 })
        if (req.url === '/') {
          res.setHeader('Content-Type', 'text/html')
          res.end(await server.transformIndexHtml('/', `<html><head><meta name="viewport" content="width=device-width, initial-scale=1.0"><style>${compiledCss}</style></head><body><div id="root"></div><script type="module" src="/__agent_memory_fixture.jsx"></script></body></html>`))
          return
        }
        next()
      })
    },
  }],
  logLevel: 'error',
})

const checks = []
function check(name, actual, expected) {
  const ok = actual === expected
  checks.push(ok)
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}: ${String(actual)}${ok ? '' : ` (expected ${String(expected)})`}`)
  if (!ok) throw new Error(name)
}

await server.listen()
const address = server.httpServer.address()
const origin = `http://127.0.0.1:${address.port}/`
let browser
try {
  browser = await chromium.launch(chromiumLaunchOptions())
  for (const width of [390, 1440]) {
    const context = await browser.newContext({ viewport: { width, height: 1000 }, isMobile: width === 390 })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan-theme', 'light')
      localStorage.setItem('cuan_token', 'fixture-owner-token')
    })
    const page = await context.newPage()
    page.on('pageerror', (error) => console.error(`Browser error at ${width}px: ${error.message}`))
    await page.goto(origin)
    const count = page.getByTestId('memory-visible-count')
    await count.waitFor({ state: 'visible', timeout: 15000 })
    check(`Active default count at ${width}px`, await count.innerText(), '2 dari 2 preferensi')
    await page.getByRole('tab', { name: 'Semua Memori' }).waitFor({ state: 'visible' })
    await page.getByRole('tab', { name: /Aturan Kerja|Technical|Teknis/ }).click()
    check(`Active category switch updates total at ${width}px`, await count.innerText(), '0 dari 0 preferensi')
    await page.getByRole('tab', { name: 'Semua Memori' }).click()
    check(`Active category reset restores total at ${width}px`, await count.innerText(), '2 dari 2 preferensi')
    await page.getByRole('tab', { name: /Gaya Penulisan|Brand & Voice/ }).click().catch(async () => {
      await page.getByRole('tab', { name: /Brand & Voice|Merek/ }).click()
    })
    check(`Category switch refreshes count at ${width}px`, await count.innerText(), '2 dari 2 preferensi')
    await page.getByPlaceholder('Cari memori…').fill('tidak-cocok')
    check(`Active search refreshes count at ${width}px`, await count.innerText(), '0 dari 2 preferensi')
    await page.getByRole('heading', { name: 'Tidak ada preferensi yang cocok dengan filter ini' }).waitFor({ state: 'visible' })
    check(`Active search empty state has one reset action at ${width}px`, await page.locator('[data-testid="memory-clear-filters"]').count(), 1)
    await page.screenshot({ path: path.join(output, `agent-memory-active-search-empty-${width}.png`), fullPage: true })
    await page.getByPlaceholder('Cari memori…').fill('panduan')
    check(`Active matching search shows visible-to-total count at ${width}px`, await count.innerText(), '1 dari 2 preferensi')
    await page.getByPlaceholder('Cari memori…').fill('tidak-cocok')
    await page.getByTestId('memory-clear-filters').click()
    check(`Active search reset restores all memories at ${width}px`, await page.locator('[data-testid^="active-taste-card-"]').count(), 2)
    check(`Active reset clears search and category at ${width}px`, await page.getByRole('tab', { name: 'Semua Memori' }).getAttribute('aria-selected'), 'true')
    await page.getByRole('tab', { name: /Aturan Kerja|Technical|Teknis/ }).click().catch(async () => {
      await page.getByRole('tab', { name: /Technical|Teknis/ }).click()
    })
    await page.getByRole('heading', { name: 'Tidak ada preferensi yang cocok dengan filter ini' }).waitFor({ state: 'visible' })
    check(`Active category empty state shows category count at ${width}px`, await count.innerText(), '0 dari 0 preferensi')
    await page.screenshot({ path: path.join(output, `agent-memory-active-category-empty-${width}.png`), fullPage: true })
    await page.getByTestId('memory-clear-filters').click()
    check(`Active category reset restores all memories at ${width}px`, await page.locator('[data-testid^="active-taste-card-"]').count(), 2)

    await page.getByRole('tab', { name: /Preferensi disarankan|Suggested preferences/ }).click()
    await count.waitFor({ state: 'visible' })
    check(`Suggested default count at ${width}px`, await count.innerText(), '2 dari 2 preferensi')
    await page.getByRole('tab', { name: /Aturan Kerja|Technical|Teknis/ }).click()
    check(`Suggested category switch updates total at ${width}px`, await count.innerText(), '0 dari 0 preferensi')
    await page.getByRole('tab', { name: 'Semua Memori' }).click()
    check(`Suggested category reset restores total at ${width}px`, await count.innerText(), '2 dari 2 preferensi')
    await page.getByPlaceholder('Cari memori…').fill('tidak-cocok')
    check(`Suggested search refreshes count at ${width}px`, await count.innerText(), '0 dari 2 preferensi')
    await page.getByRole('heading', { name: 'Tidak ada preferensi yang cocok dengan filter ini' }).waitFor({ state: 'visible' })
    check(`Suggested search empty state has one reset action at ${width}px`, await page.locator('[data-testid="suggested-clear-filters"]').count(), 1)
    await page.screenshot({ path: path.join(output, `agent-memory-suggested-search-empty-${width}.png`), fullPage: true })
    await page.getByPlaceholder('Cari memori…').fill('panduan')
    check(`Suggested matching search shows visible-to-total count at ${width}px`, await count.innerText(), '1 dari 2 preferensi')
    await page.getByPlaceholder('Cari memori…').fill('tidak-cocok')
    await page.getByTestId('suggested-clear-filters').click()
    check(`Suggested search reset restores all candidates at ${width}px`, await page.locator('[data-testid^="candidate-card-"]').count(), 2)
    await page.getByRole('tab', { name: /Aturan Kerja|Technical|Teknis/ }).click()
    await page.getByRole('heading', { name: 'Tidak ada preferensi yang cocok dengan filter ini' }).waitFor({ state: 'visible' })
    check(`Suggested category empty state shows zero count at ${width}px`, await count.innerText(), '0 dari 0 preferensi')
    check(`Suggested category empty state has one reset action at ${width}px`, await page.locator('[data-testid="suggested-clear-filters"]').count(), 1)
    await page.screenshot({ path: path.join(output, `agent-memory-suggested-category-empty-${width}.png`), fullPage: true })
    await page.getByTestId('suggested-clear-filters').click()
    check(`Suggested category reset restores all candidates at ${width}px`, await page.locator('[data-testid^="candidate-card-"]').count(), 2)
    await context.close()
  }
} finally {
  await browser?.close()
  server.httpServer.closeAllConnections()
  await server.close()
}

console.log(`Verified ${checks.length} AgentMemoryView assertions with the real component.`)
