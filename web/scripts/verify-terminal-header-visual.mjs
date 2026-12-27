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
    name: 'terminal-header-fixture',
    configureServer(vite) {
      vite.middlewares.use(async (req, res, next) => {
        if (req.url === '/' || req.url.startsWith('/terminal-header-fixture')) {
          res.setHeader('Content-Type', 'text/html')
          res.end(await vite.transformIndexHtml('/', '<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body><div id="root"></div><script type="module" src="/tests/terminal-header-fixture.tsx"></script></body></html>'))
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
    await page.goto(new URL('/terminal-header-fixture', server.resolvedUrls.local[0]).href, { waitUntil: 'networkidle' })
    const header = page.locator('header').first()
    const canvas = page.getByTestId('terminal-canvas')
    const title = header.getByText('Inbox terminal visual check')
    await header.waitFor({ state: 'visible' })
    await canvas.waitFor({ state: 'visible' })
    await title.waitFor({ state: 'visible' })
    const headerStyle = await header.evaluate((el) => ({ background: getComputedStyle(el).backgroundColor, text: getComputedStyle(el).color }))
    assertHeaderSurface(headerStyle, width)
    if (await title.evaluate((el) => getComputedStyle(el).color) === 'rgb(0, 0, 0)') throw new Error(`Terminal title is unreadable in light mode at ${width}px`)
    await page.screenshot({ path: path.join(output, `terminal-header-${width}-light.png`) })
    await page.evaluate(() => document.documentElement.classList.add('dark'))
    const darkStyle = await header.evaluate((el) => ({ background: getComputedStyle(el).backgroundColor, text: getComputedStyle(el).color }))
    assertHeaderSurface(darkStyle, width)
    await page.screenshot({ path: path.join(output, `terminal-header-${width}-dark.png`) })
    await page.close()
  }
  process.stdout.write('TerminalSessionHeader visual verification passed at 390px and 1440px in light and dark themes.\n')
} finally {
  await browser.close()
  await server.close()
}

function assertHeaderSurface(style, width) {
  if (style.background !== 'rgb(23, 24, 28)' || style.text !== 'rgb(232, 232, 234)') {
    throw new Error(`Unexpected terminal header surface at ${width}px: ${JSON.stringify(style)}`)
  }
}
