import fs from 'node:fs/promises'
import path from 'node:path'
import { createServer } from 'vite'
import { chromiumLaunchOptions, loadChromium } from './lib/playwright.mjs'

const output = path.resolve(process.argv[2] || process.env.CUAN_TASK_ARTIFACTS_DIR || '')
if (!output) throw new Error('Supply an output directory')
await fs.mkdir(output, { recursive: true, mode: 0o700 })
const webRoot = path.resolve('web')
process.chdir(webRoot)
const server = await createServer({
  root: webRoot,
  server: { host: '127.0.0.1', port: 0 },
  plugins: [{
    name: 'inbox-status-fixture',
    configureServer(vite) {
      vite.middlewares.use(async (req, res, next) => {
        if (req.url === '/' || req.url.startsWith('/inbox-status-fixture')) {
          res.setHeader('Content-Type', 'text/html')
          res.end(await vite.transformIndexHtml('/', '<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/tests/inbox-status-fixture.tsx"></script></body></html>'))
        } else next()
      })
    },
  }],
})

await server.listen()
const browser = await loadChromium().launch(chromiumLaunchOptions())
try {
  for (const width of [390, 1440]) {
    const page = await browser.newPage({ viewport: { width, height: width === 390 ? 844 : 900 } })
    await page.goto(new URL('/inbox-status-fixture', server.resolvedUrls.local[0]).href, { waitUntil: 'networkidle' })
    const idleDot = page.locator('[data-conversation-row]').nth(0).locator('[data-status-dot]')
    const zeroDot = page.locator('[data-conversation-row]').nth(1).locator('[data-status-dot]')
    const failedDot = page.locator('[data-conversation-row]').nth(2).locator('[data-status-dot]')
    const workingDot = page.locator('[data-conversation-row]').nth(3).locator('[data-status-dot]')
    const checkingRow = page.locator('[data-conversation-row]').nth(4)
    const checkingDot = checkingRow.locator('[data-status-dot]')
    for (const dot of [idleDot, zeroDot, failedDot, workingDot, checkingDot]) await dot.waitFor({ state: 'visible' })
    if (await idleDot.getAttribute('data-status-dot') !== 'idle') throw new Error('No-task conversation must use the idle dot')
    if (await zeroDot.getAttribute('data-status-dot') !== 'idle') throw new Error('Zero-progress conversation must use the idle dot')
    if (await failedDot.getAttribute('data-status-dot') !== 'exception') throw new Error('Failed conversation must use the exception dot')
    if (await workingDot.getAttribute('data-status-dot') !== 'working' || !(await workingDot.evaluate((el) => el.classList.contains('animate-pulse')))) throw new Error('Working conversation must keep the pulsing blue dot')
    if (await checkingDot.getAttribute('data-status-dot') !== 'review') throw new Error('Active checking must outrank a failed task and display the purple review dot')
    if (await checkingRow.locator('[data-testid="task-pie-progress"], .task-pie-progress').count() !== 0) throw new Error('Active checking must not display a task-pie ring')
    for (const dot of [idleDot, zeroDot, failedDot]) {
      if (await dot.evaluate((el) => el.classList.contains('animate-pulse'))) throw new Error('Idle and failed dots must not pulse')
    }
    for (const theme of ['light', 'dark']) {
      await page.evaluate((dark) => document.documentElement.classList.toggle('dark', dark), theme === 'dark')
      await page.screenshot({ path: path.join(output, `inbox-status-${width}-${theme}.png`) })
    }
    await page.close()
  }
  process.stdout.write('Inbox status visual verification passed for idle, 0%, failed, working, and blocked-with-active-checking states at 390px and 1440px.\n')
} finally {
  await browser.close()
  await server.close()
}
