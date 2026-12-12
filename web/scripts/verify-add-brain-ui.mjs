import fs from 'node:fs/promises'
import fsSync from 'node:fs'
import path from 'node:path'
import os from 'node:os'
import { createRequire } from 'node:module'
import { createServer } from 'vite'

const require = createRequire(import.meta.url)
const playwrightPath =
  process.env.CUAN_BROWSER_MODULE ||
  ['/home/ubuntu/.local/node_modules/playwright', path.join(os.homedir(), '.local/node_modules/playwright')].find((p) => fsSync.existsSync(p)) ||
  'playwright'
const { chromium } = require(playwrightPath)

const outputDir = path.resolve(process.argv[2] || '/tmp/add-brain-ui')
await fs.mkdir(outputDir, { recursive: true })

const entry = `
import React, { useState } from 'react';
import { createRoot } from 'react-dom/client';
import { LanguageProvider } from '/src/context/LanguageContext.tsx';
import { AddBrainModal } from '/src/features/agents/AddBrainModal.tsx';
import '/src/index.css';

function Fixture() {
  const [open, setOpen] = useState(true);
  return React.createElement(
    'div',
    { className: 'min-h-screen bg-muted/20 p-8 flex flex-col items-center justify-center' },
    React.createElement(
      'button',
      {
        onClick: () => setOpen(true),
        className: 'action-primary px-4 py-2 rounded-xl text-sm font-medium mb-4'
      },
      'Buka Modal'
    ),
    React.createElement(AddBrainModal, {
      open: open,
      onClose: () => setOpen(false),
      onBrainAdded: () => {},
      existingProviders: []
    })
  );
}

createRoot(document.getElementById('root')).render(
  React.createElement(LanguageProvider, null, React.createElement(Fixture))
);
`


const webRoot = fsSync.existsSync(path.resolve('web')) ? path.resolve('web') : path.resolve('.')
const distAssets = path.join(webRoot, 'dist/assets')
const cssFiles = (await fs.readdir(distAssets)).filter((f) => f.endsWith('.css'))
const mainCss = cssFiles.find((f) => f.startsWith('style-')) || cssFiles[0]
const compiledCss = await fs.readFile(path.join(distAssets, mainCss), 'utf8')

const server = await createServer({
  root: webRoot,
  server: { host: '127.0.0.1', port: 0 },
  plugins: [
    {
      name: 'add-brain-fixture',
      enforce: 'pre',
      resolveId(id) {
        if (id === '/__add_brain_entry.jsx') return '\0add-brain-fixture-entry.jsx'
      },
      load(id) {
        if (id === '\0add-brain-fixture-entry.jsx') return entry
      },
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          if (req.url.startsWith('/api/v1/ai/providers/models')) {
            res.setHeader('Content-Type', 'application/json')
            res.end(
              JSON.stringify({
                provider: 'claude',
                models: [
                  { id: 'claude-sonnet-5-5', name: 'Claude Sonnet 5.5', input_token_limit: 200000 },
                  { id: 'claude-opus-5-5', name: 'Claude Opus 5.5', input_token_limit: 200000 },
                  { id: 'claude-fable-5-2', name: 'Claude Fable 5.2', input_token_limit: 200000 },
                  { id: 'claude-sonnet-4-6', name: 'Claude Sonnet 4.6', input_token_limit: 200000 },
                ],
              })
            )
            return
          }
          if (req.url === '/api/v1/agents/connect-cli' && req.method === 'POST') {
            let body = ''
            for await (const chunk of req) body += chunk
            const connection = JSON.parse(body)
            if (connection.provider !== 'codex' || connection.auth_type !== 'byok' || connection.custom_model) {
              res.statusCode = 400
              res.setHeader('Content-Type', 'application/json')
              res.end(JSON.stringify({ error: 'Expected Codex with automatic model routing.' }))
              return
            }
            const accepted = connection.custom_api_key === 'fixture-accepted'
            res.statusCode = accepted ? 201 : 502
            res.setHeader('Content-Type', 'application/json')
            res.end(JSON.stringify(accepted ? { status: 'success' } : { error: 'Kunci API ditolak.' }))
            return
          }
          if (req.url.startsWith('/api/v1/agents/auth-init')) {
            res.setHeader('Content-Type', 'application/json')
            res.end(
              JSON.stringify({
                status: 'success',
                harness: 'commandcode',
                session_id: 'ccauth_fixture_session',
                authenticated: false,
                verified: false,
                message: 'Open the CommandCode sign-in link to continue.',
                auth_url:
                  'https://cuan.example.com/api/v1/agents/commandcode/start?callback=https%3A%2F%2Fcuan.example.com%2Fapi%2Fv1%2Fagents%2Fcommandcode%2Fcallback%3Fsession_id%3Dccauth_fixture_session',
              })
            )
            return
          }
          if (req.url === '/' || req.url.startsWith('/?')) {
            res.setHeader('Content-Type', 'text/html')
            res.end(
              await server.transformIndexHtml(
                req.url,
                `<!DOCTYPE html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"><style>${compiledCss}</style></head><body class="bg-background text-foreground"><div id="root"></div><script type="module" src="/__add_brain_entry.jsx"></script></body></html>`
              )
            )
            return
          }
          next()
        })
      },
    },
  ],
})

await server.listen()
const origin = server.resolvedUrls.local[0]
let browser

async function verifyCodexConnection(page, viewport) {
  await page.getByRole('button', { name: 'OpenAI (Codex)', exact: true }).click()
  await page.locator('#custom-api-key').waitFor({ state: 'visible' })
  if (await page.getByRole('button', { name: /Langganan Resmi/ }).count()) {
    throw new Error('Codex offered an unsupported sign-in method')
  }
  const advanced = page.getByRole('button', { name: /Pengaturan Lanjutan/ })
  if (await page.locator('#custom-model').isVisible()) {
    throw new Error('Codex exposes manual model configuration by default')
  }
  await advanced.click()
  await page.getByPlaceholder('Otomatis', { exact: true }).waitFor({ state: 'visible' })
  if (await page.locator('#custom-model').inputValue() !== '') {
    throw new Error('Codex model is not automatic')
  }
  await advanced.click()
  const save = page.getByRole('button', { name: 'Simpan Otak AI' })
  await save.scrollIntoViewIfNeeded()
  if (!await save.isVisible()) throw new Error('Codex save action is not visible')
  await page.screenshot({ path: path.join(outputDir, `${viewport}-codex-connect.png`) })

  await page.locator('#custom-api-key').fill('fixture-rejected')
  await save.click()
  await page.getByRole('alert').filter({ hasText: 'Kunci API ditolak.' }).waitFor()
  if (await page.getByText('Codex terhubung dan siap digunakan.').count()) {
    throw new Error('Codex displayed success after its check failed')
  }
  await page.locator('#custom-api-key').fill('fixture-accepted')
  await save.click()
  await page.getByRole('status').filter({ hasText: 'Codex terhubung dan siap digunakan.' }).waitFor()
  console.log(`PASS Codex connection, rejected key, and verified retry at ${viewport}`)
}

try {
  browser = await chromium.launch({
    headless: true,
    args: ['--no-sandbox', '--disable-setuid-sandbox'],
  })

  // 1. Desktop 1280px - Subscription Mode under Claude Code
  const contextDesktop = await browser.newContext({
    viewport: { width: 1280, height: 860 },
  })
  await contextDesktop.addInitScript(() => {
    localStorage.setItem('cuan-language', 'id')
    localStorage.setItem('cuan-theme', 'light')
  })
  const pageDesktop = await contextDesktop.newPage()
  await pageDesktop.goto(origin)
  await pageDesktop.waitForSelector('[data-testid="add-brain-content"]', { timeout: 10000 })
  await pageDesktop.waitForTimeout(600)

  await pageDesktop.screenshot({
    path: path.join(outputDir, 'desktop-claude-subscription.png'),
    fullPage: false,
  })
  console.log('Saved desktop-claude-subscription.png')

  // Switch to BYOK mode under Claude Code
  const byokTabBtn = pageDesktop.locator('button:has-text("Kunci API")')
  await byokTabBtn.click()
  await pageDesktop.waitForTimeout(400)
  await pageDesktop.screenshot({
    path: path.join(outputDir, 'desktop-claude-byok.png'),
    fullPage: false,
  })
  console.log('Saved desktop-claude-byok.png')

  // Click on OpenCode engine card
  const openCodeBtn = pageDesktop.locator('button:has-text("OpenCode")')
  await openCodeBtn.click()
  await pageDesktop.waitForTimeout(400)
  await pageDesktop.screenshot({
    path: path.join(outputDir, 'desktop-opencode-byok.png'),
    fullPage: false,
  })
  console.log('Saved desktop-opencode-byok.png')

  // CommandCode subscription: the provider only accepts a localhost callback,
  // so a hosted Cuan defaults this flow to the API key it can use headlessly.
  const ccCard = pageDesktop.locator('button:has-text("CommandCode")')
  await ccCard.click()
  await pageDesktop.waitForTimeout(300)
  // With BYOK removed for CommandCode there is no method switch to click; the
  // connect form renders directly.
  await pageDesktop.waitForTimeout(200)
  await pageDesktop.screenshot({
    path: path.join(outputDir, 'desktop-commandcode-default.png'),
    fullPage: false,
  })
  console.log('Saved desktop-commandcode-default.png')
  const ccDefaultText = await pageDesktop.locator('body').innerText()
  if (!/api key commandcode/i.test(ccDefaultText)) {
    throw new Error('CommandCode subscription must default to the API key method')
  }
  console.log('PASS CommandCode subscription defaults to the API key method')
  // CommandCode has no account-free BYOK: it refuses to run without a CommandCode
  // sign-in even in local-only mode, so the tab must not be offered at all.
  if ((await pageDesktop.locator('button:has-text("Kunci API (BYOK)")').count()) !== 0) {
    throw new Error('CommandCode must not offer a BYOK tab it cannot honour')
  }
  console.log('PASS CommandCode offers no BYOK tab')
  // A user must be able to reach the key page and must not be shown developer jargon.
  if ((await pageDesktop.locator('a:has-text("Buka halaman API key CommandCode")').count()) === 0) {
    throw new Error('CommandCode API key step has no link to create a key')
  }
  console.log('PASS CommandCode API key step links to the key page')
  // "auth.json" now appears on purpose (users may paste that whole file), but the
  // user must never be asked to reason about callbacks or localhost.
  if (/localhost|callback|127\.0\.0\.1/i.test(ccDefaultText)) {
    throw new Error('CommandCode API key helper leaks developer jargon to the user')
  }
  console.log('PASS CommandCode API key helper stays user-facing')

  // The browser-login step is still reachable and must offer a link the user can
  // reopen even if the popup was blocked (the reported "nothing happens").
  await pageDesktop.locator('button:has-text("Batal")').click()
  await pageDesktop.waitForTimeout(200)
  const startButton = pageDesktop.locator('button:has-text("Masuk via Browser")')
  await startButton.click()
  await pageDesktop.waitForTimeout(500)
  await pageDesktop.screenshot({
    path: path.join(outputDir, 'desktop-commandcode-browser-step.png'),
    fullPage: false,
  })
  console.log('Saved desktop-commandcode-browser-step.png')
  const reopenLink = pageDesktop.locator('a:has-text("Buka lagi halaman login")')
  const reopenCount = await reopenLink.count()
  if (reopenCount === 0) {
    throw new Error('CommandCode browser step has no reopenable sign-in link')
  }
  console.log(`PASS CommandCode browser step offers a reopenable sign-in link (${reopenCount})`)
  const stepText = await pageDesktop.locator('body').innerText()
  if (!stepText.includes('Selesaikan login')) {
    throw new Error('CommandCode browser step did not advance to the confirm step')
  }
  console.log('PASS CommandCode browser step advanced to the confirm step')

  // Filled key state: the primary action must read as enabled (not a disabled
  // grey), since that is the state the user actually submits from.
  await pageDesktop.locator('button:has-text("Batal")').click()
  await pageDesktop.waitForTimeout(200)
  await pageDesktop.locator('button:has-text("Atau gunakan token sesi manual")').click()
  await pageDesktop.waitForTimeout(200)
  await pageDesktop.fill('#cli-token', 'user_abc123456789')
  await pageDesktop.waitForTimeout(250)
  await pageDesktop.screenshot({
    path: path.join(outputDir, 'desktop-commandcode-filled.png'),
    fullPage: false,
  })
  console.log('Saved desktop-commandcode-filled.png')
  const submitBtn = pageDesktop.locator('button:has-text("Hubungkan Akun")')
  if (!(await submitBtn.isEnabled())) {
    throw new Error('CommandCode submit stays disabled with a key entered')
  }
  console.log('PASS CommandCode submit is enabled with a key entered')

  // Smart paste: a whole auth.json must reduce to just the key.
  await pageDesktop.fill('#cli-token', '')
  await pageDesktop.evaluate(() => {
    const el = document.querySelector('#cli-token')
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value').set
    setter.call(el, JSON.stringify({ apiKey: 'user_pastedfromfile123', userName: 'someone' }))
    el.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await pageDesktop.waitForTimeout(250)
  const normalized = await pageDesktop.inputValue('#cli-token')
  if (normalized !== 'user_pastedfromfile123') {
    throw new Error(`auth.json paste was not reduced to the key: ${normalized}`)
  }
  console.log('PASS pasting a whole auth.json yields just the API key')

  // A wrong paste must be explained inline instead of failing after submit.
  await pageDesktop.fill('#cli-token', 'sk-not-a-commandcode-key')
  await pageDesktop.waitForTimeout(250)
  if ((await pageDesktop.locator('text=Sepertinya bukan API key CommandCode').count()) === 0) {
    throw new Error('invalid key paste gave no inline explanation')
  }
  console.log('PASS invalid key paste is explained inline')
  await pageDesktop.screenshot({
    path: path.join(outputDir, 'desktop-commandcode-invalid.png'),
    fullPage: false,
  })
  console.log('Saved desktop-commandcode-invalid.png')

  await verifyCodexConnection(pageDesktop, 'desktop')
  await contextDesktop.close()

  // 2. Mobile 390px
  const contextMobile = await browser.newContext({
    viewport: { width: 390, height: 844 },
    isMobile: true,
  })
  await contextMobile.addInitScript(() => {
    localStorage.setItem('cuan-language', 'id')
    localStorage.setItem('cuan-theme', 'light')
  })
  const pageMobile = await contextMobile.newPage()
  await pageMobile.goto(origin)
  await pageMobile.waitForSelector('[data-testid="add-brain-content"]', { timeout: 10000 })
  await pageMobile.waitForTimeout(600)

  await pageMobile.screenshot({
    path: path.join(outputDir, 'mobile-claude-subscription.png'),
    fullPage: false,
  })
  console.log('Saved mobile-claude-subscription.png')

  // CommandCode at 390px: default API key field must render without overflow.
  await pageMobile.locator('button:has-text("CommandCode")').click()
  await pageMobile.waitForTimeout(300)
  await pageMobile.waitForTimeout(200)
  await pageMobile.screenshot({
    path: path.join(outputDir, 'mobile-commandcode-default.png'),
    fullPage: false,
  })
  console.log('Saved mobile-commandcode-default.png')
  if (!/api key commandcode/i.test(await pageMobile.locator('body').innerText())) {
    throw new Error('mobile CommandCode subscription must default to the API key method')
  }
  console.log('PASS mobile CommandCode subscription defaults to the API key method')

  // Browser-login step at 390px: the sign-in link must remain reachable.
  await pageMobile.locator('button:has-text("Batal")').click()
  await pageMobile.waitForTimeout(200)
  await pageMobile.locator('button:has-text("Masuk via Browser")').click()
  await pageMobile.waitForTimeout(500)
  await pageMobile.screenshot({
    path: path.join(outputDir, 'mobile-commandcode-browser-step.png'),
    fullPage: false,
  })
  console.log('Saved mobile-commandcode-browser-step.png')
  if ((await pageMobile.locator('a:has-text("Buka lagi halaman login")').count()) === 0) {
    throw new Error('mobile CommandCode browser step has no reopenable sign-in link')
  }
  console.log('PASS mobile CommandCode browser step offers the reopenable sign-in link')

  await verifyCodexConnection(pageMobile, 'mobile')
  await contextMobile.close()

  // 3. Desktop Dark Mode - Subscription Mode
  const contextDark = await browser.newContext({
    viewport: { width: 1280, height: 860 },
  })
  await contextDark.addInitScript(() => {
    localStorage.setItem('cuan-language', 'id')
    localStorage.setItem('cuan-theme', 'dark')
  })
  const pageDark = await contextDark.newPage()
  await pageDark.goto(origin)
  await pageDark.waitForSelector('[data-testid="add-brain-content"]', { timeout: 10000 })
  await pageDark.evaluate(() => {
    document.documentElement.classList.add('dark')
    document.body.classList.add('dark')
  })
  await pageDark.waitForTimeout(600)

  await pageDark.screenshot({
    path: path.join(outputDir, 'desktop-subscription-dark.png'),
    fullPage: false,
  })
  console.log('Saved desktop-subscription-dark.png')

  await contextDark.close()

  console.log('All verification screenshots captured successfully.')
  console.log('ALL ADD-BRAIN UI CHECKS PASSED')
} finally {
  if (browser) await browser.close()
  await server.close()
}
