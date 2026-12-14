// Real TeamView with isolated API fixtures. Reproduces the production shape
// that hid agy reconnect: the @cuan facade agent reports connection_state
// 'verified' (masked by a healthy pool brain) while its bound primary
// Antigravity account is 'unavailable'. Reconnect must still be offered for
// that broken bound account, must open the Google sign-in URL, and must
// accept the authorization code inline (opening the tab alone completes
// nothing — the CLI waits on the server for the pasted code).
// Exits non-zero if any assertion fails.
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

const outputDir = path.resolve(process.argv[2] || '/tmp/team-reconnect-ui')
await fs.mkdir(outputDir, { recursive: true })

const entry = `
import React from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import { LanguageProvider } from '/src/context/LanguageContext.tsx';
import { AuthProvider } from '/src/context/AuthContext.tsx';
import { TeamView } from '/src/features/team/TeamView.tsx';
import '/src/index.css';

function Fixture() {
  return React.createElement(
    BrowserRouter,
    null,
    React.createElement(AuthProvider, null,
      React.createElement(LanguageProvider, null,
        React.createElement(TeamView, {})
      )
    )
  );
}

createRoot(document.getElementById('root')).render(React.createElement(Fixture));
`

const webRoot = fsSync.existsSync(path.resolve('web')) ? path.resolve('web') : path.resolve('.')
const distAssets = path.join(webRoot, 'dist/assets')
const cssFiles = (await fs.readdir(distAssets)).filter((f) => f.endsWith('.css'))
const mainCss = cssFiles.find((f) => f.startsWith('style-')) || cssFiles[0]
const compiledCss = await fs.readFile(path.join(distAssets, mainCss), 'utf8')

const nowIso = () => new Date().toISOString()
const agents = [
  {
    id: 'agent_cuan', name: '@cuan', harness: 'agy', provider: 'agy', status: 'active',
    enabled: true, connection_id: 'conn_profile_pin5', connection_state: 'verified',
    last_checked_at: nowIso(), verified_at: nowIso(),
  },
]
const accounts = [
  {
    id: 'acct_pin5', label: '@pin5', provider: 'agy', legacy: false,
    credentials_present: true, state: 'unavailable',
    message: 'Could not verify the Antigravity provider connection. Credentials are saved. Verify again.',
    agent_id: 'agent_cuan', connection_id: 'conn_profile_pin5', allow_failover: false,
  },
  {
    id: 'acct_codex', label: 'Codex ChatGPT', provider: 'codex', legacy: false,
    credentials_present: true, state: 'verified', auth_mode: 'subscription', allow_failover: true,
  },
]
const authInitCalls = []
const authCodeCalls = []

async function readJsonBody(req) {
  let raw = ''
  for await (const chunk of req) raw += chunk
  try { return raw ? JSON.parse(raw) : {} } catch { return {} }
}

const server = await createServer({
  root: webRoot,
  server: { host: '127.0.0.1', port: 0 },
  plugins: [
    {
      name: 'team-reconnect-fixture',
      enforce: 'pre',
      resolveId(id) {
        if (id === '/__team_reconnect_entry.jsx') return '\0team-reconnect-fixture-entry.jsx'
      },
      load(id) {
        if (id === '\0team-reconnect-fixture-entry.jsx') return entry
      },
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          const json = (body, code = 200) => {
            res.statusCode = code
            res.setHeader('Content-Type', 'application/json')
            res.end(JSON.stringify(body))
          }
          const url = req.url || ''
          if (url === '/api/v1/auth/status') return json({ setup_required: false })
          if (url === '/api/v1/auth/me') return json({ user: { id: 'owner_admin', email: 'owner@example.com', role: 'owner' } })
          if (url === '/api/v1/team/members') return json({ members: [], invitations: [] })
          if (url === '/api/v1/provider-accounts/acct_pin5/auth-init' && req.method === 'POST') {
            authInitCalls.push(nowIso())
            return json({
              account_id: 'acct_pin5', session_id: 'sess-pin5-1',
              auth_url: 'https://accounts.google.com/o/oauth2/v2/auth?fixture=reconnect',
              expires_at: new Date(Date.now() + 5 * 60_000).toISOString(),
              authenticated: false, verified: false,
            })
          }
          if (url === '/api/v1/provider-accounts/acct_pin5/auth-code' && req.method === 'POST') {
            const body = await readJsonBody(req)
            authCodeCalls.push(body)
            if (body.code === 'fixture-eligibility-code') {
              return json({
                error: 'This Google account is not eligible for Antigravity. Your saved sign-in is valid — Google is refusing this account, not the sign-in. Verify the account with Google, or sign in with a different personal Google account. Credentials are saved.',
              }, 409)
            }
            const account = accounts.find((a) => a.id === 'acct_pin5')
            account.state = 'verified'
            account.message = 'Provider connection verified'
            return json({ account, credentials_saved: true })
          }
          if (url === '/api/v1/provider-accounts' && req.method === 'GET') return json({ accounts })
          if (url === '/api/v1/agents' && req.method === 'GET') return json({ status: 'success', agents, count: agents.length })
          if (url === '/api/v1/agents/agent_cuan/connection/verify' && req.method === 'POST') {
            return json({ connection_state: 'verified', message: 'ok', last_checked_at: nowIso(), verified_at: nowIso() })
          }
          if (url === '/api/v1/agents/agent_cuan' && (req.method === 'PATCH' || req.method === 'PUT')) {
            return json({ agent: agents[0] })
          }
          if (url.startsWith('/api/v1/agents/models')) return json({ status: 'success', provider: 'agy', models: [] })
          if (url.startsWith('/api/v1/')) return json({})
          if (url === '/' || url.startsWith('/?')) {
            res.setHeader('Content-Type', 'text/html')
            res.end(
              await server.transformIndexHtml(
                url,
                `<!DOCTYPE html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"><style>${compiledCss}</style></head><body class="bg-background text-foreground"><div id="root"></div><script type="module" src="/__team_reconnect_entry.jsx"></script></body></html>`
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

const results = []
function check(name, ok, detail = '') {
  results.push({ name, ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ' — ' + detail : ''}`)
}

await server.listen()
const origin = server.resolvedUrls.local[0]
let browser
try {
  browser = await chromium.launch({ headless: true, args: ['--no-sandbox', '--disable-setuid-sandbox'] })

  async function runReconnectFlow(width, height, mobile) {
    const context = await browser.newContext({ viewport: { width, height }, isMobile: !!mobile })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan-theme', 'light')
      localStorage.setItem('cuan_token', 'fixture-owner-token')
      window.__openedUrls = []
      window.open = (...args) => { window.__openedUrls.push(String(args[0] || '')); return null }
    })
    const page = await context.newPage()
    await page.goto(origin)
    // The actions live in the technical-details drawer, as in production:
    // open it from the primary card first.
    await page.getByRole('button', { name: /Detail Teknis/ }).first().click()
    const reconnectButton = page.getByRole('button', { name: 'Reconnect @cuan' })
    await reconnectButton.waitFor({ state: 'visible', timeout: 15000 })
    check(`Reconnect offered for broken bound account despite masked facade state at ${width}px`, true)
    await reconnectButton.scrollIntoViewIfNeeded()
    await page.waitForTimeout(300)
    await page.screenshot({ path: path.join(outputDir, `team-reconnect-available-${width}.png`), fullPage: false })

    const initsBefore = authInitCalls.length
    await reconnectButton.click()
    const codeInput = page.locator('#reconnect-code-agent_cuan')
    await codeInput.waitFor({ state: 'visible', timeout: 10000 })
    check(`Authorization code form opens after Reconnect at ${width}px`, true)
    const opened = await page.evaluate(() => window.__openedUrls || [])
    check(`Google sign-in URL opened at ${width}px`, opened.some((u) => u.includes('accounts.google.com')), JSON.stringify(opened))
    check(`auth-init called exactly once at ${width}px`, authInitCalls.length === initsBefore + 1, `${initsBefore} -> ${authInitCalls.length}`)
    await page.screenshot({ path: path.join(outputDir, `team-reconnect-code-form-${width}.png`), fullPage: false })

    // Eligibility refusal: guidance must appear inside the open form (where
    // the owner is looking), in plain language — not behind the drawer.
    await codeInput.fill('fixture-eligibility-code')
    await page.getByRole('button', { name: 'Reconnect', exact: true }).click()
    const eligibilityAlert = page.locator('#reconnect-code-agent_cuan').locator('xpath=ancestor::*[contains(@class,"rounded-lg")][1]').getByRole('alert')
    await eligibilityAlert.waitFor({ state: 'visible', timeout: 10000 })
    const eligibilityText = await eligibilityAlert.innerText()
    check(`Eligibility refusal shows plain guidance inside the form at ${width}px`,
      eligibilityText.includes('Akun Google ini belum bisa dipakai untuk Antigravity') &&
      !eligibilityText.includes('accounts.google.com') &&
      !eligibilityText.includes('restart login'), eligibilityText)
    await page.screenshot({ path: path.join(outputDir, `team-reconnect-eligibility-${width}.png`), fullPage: false })

    await codeInput.fill('fixture-auth-code')
    const codesBefore = authCodeCalls.length
    await page.getByRole('button', { name: 'Reconnect', exact: true }).click()
    await page.getByText('@cuan reconnected.', { exact: true }).waitFor({ timeout: 10000 })
    check(`Reconnect completes with notice at ${width}px`, true)
    const submitted = authCodeCalls[codesBefore]
    check(`auth-code submitted session and code at ${width}px`,
      !!submitted && submitted.session_id === 'sess-pin5-1' && submitted.code === 'fixture-auth-code',
      JSON.stringify(submitted || null))
    await page.screenshot({ path: path.join(outputDir, `team-reconnect-done-${width}.png`), fullPage: false })
    await context.close()
  }

  await runReconnectFlow(1440, 1000, false)
  // The successful submit flipped the fixture account to verified; restore
  // the broken state so the mobile pass exercises the same starting point.
  accounts.find((a) => a.id === 'acct_pin5').state = 'unavailable'
  await runReconnectFlow(390, 844, true)

  const failed = results.filter((r) => !r.ok)
  console.log(`\n${results.length - failed.length}/${results.length} checks passed`)
  if (failed.length) {
    console.log('FAILED CHECKS: ' + failed.map((r) => r.name).join('; '))
    process.exitCode = 1
  } else {
    console.log('ALL TEAM-RECONNECT UI CHECKS PASSED')
  }
} finally {
  if (browser) await browser.close()
  await server.close()
}
