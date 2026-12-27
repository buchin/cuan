// Real TeamView with isolated API fixtures. Reproduces the production shape
// that hid agy reconnect: the @cuan facade agent reports connection_state
// 'verified' (masked by a healthy pool brain) while its bound primary
// Antigravity account is 'unavailable'. Reconnect must still be offered for
// that broken bound account, must open the Google sign-in URL, and must
// accept the authorization code inline (opening the tab alone completes
// nothing — the CLI waits on the server for the pasted code).
//
// Also reproduces the production shape that hid Codex reconnect: a worker
// Codex/ChatGPT brain whose bound subscription account is 'login_required'
// ("ChatGPT sign-in expired or was revoked") with a stale quota_retry_at.
// Reconnect there used to fall through to a connection check that can never
// repair a revoked credential; it must instead open the device-code sign-in
// aimed at that same account and refresh it in place.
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
  [
    '/home/ubuntu/.local/lib/node_modules/playwright',
    '/home/ubuntu/.local/node_modules/playwright',
    path.join(os.homedir(), '.local/lib/node_modules/playwright'),
    path.join(os.homedir(), '.local/node_modules/playwright'),
  ].find((p) => fsSync.existsSync(p)) ||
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
  {
    // The expired ChatGPT brain from production: its own connection state is
    // login_required, not masked by the healthy facade above.
    id: 'agent_codex', name: 'Codex ChatGPT', harness: 'codex', provider: 'codex', status: 'active',
    enabled: true, connection_id: 'conn_codex_1', connection_state: 'login_required',
    auth_type: 'subscription', role: 'Codex worker',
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
    // Production expired-sign-in shape: revoked login plus a stale capacity
    // retry riding along on the same account.
    id: 'acct_codex', label: 'Codex ChatGPT', provider: 'codex', legacy: false,
    credentials_present: true, state: 'login_required', auth_mode: 'subscription', allow_failover: true,
    email: 'codex-owner@example.com',
    message: 'ChatGPT sign-in expired or was revoked. Sign in again.',
    quota_retry_at: '2026-12-19T06:49:04Z',
    agent_id: 'agent_codex', connection_id: 'conn_codex_1',
  },
]
const authInitCalls = []
const authCodeCalls = []
const codexDeviceStarts = []
let codexDeviceState = 'awaiting_authorization'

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
          // Codex device-code sign-in for the reconnect scenario: start
          // reports the one-time code, polling flips to connected when the
          // scenario says the browser authorization happened, and the bound
          // account/agent become verified in place (same ids, capacity retry
          // cleared like the real ReplaceCodexSubscription).
          if (url === '/api/v1/agents/codex/device' && req.method === 'POST') {
            const body = await readJsonBody(req)
            codexDeviceStarts.push(body)
            return json({
              id: 'login-codex-team-1', state: 'awaiting_authorization', user_code: 'ABCD-EFGHI',
              verification_url: 'https://auth.openai.com/codex/device',
              account_id: body.account_id || '', expires_at: new Date(Date.now() + 900000).toISOString(),
            })
          }
          if (url === '/api/v1/agents/codex/device' && req.method === 'GET') {
            return json({ error: 'Start a Codex sign-in from Team.' }, 404)
          }
          if (url.startsWith('/api/v1/agents/codex/device/login-codex-team-1/cancel') && req.method === 'POST') {
            return json({ id: 'login-codex-team-1', state: 'cancelled', account_id: 'acct_codex' })
          }
          if (url.startsWith('/api/v1/agents/codex/device/login-codex-team-1') && req.method === 'GET') {
            if (codexDeviceState === 'connected') {
              const found = accounts.find((a) => a.id === 'acct_codex')
              found.state = 'verified'
              found.message = 'ChatGPT sign-in verified'
              delete found.quota_retry_at
              const agent = agents.find((a) => a.id === 'agent_codex')
              agent.connection_state = 'verified'
              agent.verified_at = nowIso()
              agent.last_checked_at = nowIso()
              return json({ id: 'login-codex-team-1', state: 'connected', account_id: 'acct_codex' })
            }
            return json({
              id: 'login-codex-team-1', state: 'awaiting_authorization', user_code: 'ABCD-EFGHI',
              verification_url: 'https://auth.openai.com/codex/device', account_id: 'acct_codex',
            })
          }
          if (url === '/api/v1/provider-accounts' && req.method === 'GET') return json({ accounts })
          if (url === '/api/v1/agents' && req.method === 'GET') return json({ status: 'success', agents, count: agents.length })
          if (url.startsWith('/api/v1/agents/') && url.endsWith('/connection/verify') && req.method === 'POST') {
            // TeamView auto-checks stale agents on open. Production verify of
            // the revoked Codex credential reports login_required (not
            // verified) until the device sign-in replaces it — mirror that,
            // or the auto-check would mask the broken state the flow repairs.
            const id = url.split('/')[4]
            const codex = accounts.find((a) => a.id === 'acct_codex')
            if (id === 'agent_codex' && codex.state === 'login_required') {
              return json({ connection_state: 'login_required', message: codex.message, last_checked_at: nowIso() })
            }
            return json({ connection_state: 'verified', message: 'ok', last_checked_at: nowIso(), verified_at: nowIso() })
          }
          if (/^\/api\/v1\/agents\/(agent_cuan|agent_codex)$/.test(url) && (req.method === 'PATCH' || req.method === 'PUT')) {
            const id = url.split('/').pop()
            return json({ agent: agents.find((a) => a.id === id) || agents[0] })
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
  browser = await chromium.launch({ headless: true, executablePath: process.env.CUAN_CHROMIUM_EXECUTABLE || undefined, args: ['--no-sandbox', '--disable-setuid-sandbox'] })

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

  async function runCodexReconnectFlow(width, height, mobile) {
    const context = await browser.newContext({ viewport: { width, height }, isMobile: !!mobile })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan-theme', 'light')
      localStorage.setItem('cuan_token', 'fixture-owner-token')
    })
    const page = await context.newPage()
    await page.goto(origin)
    // The Codex brain lives in the worker pool; open it, then its technical
    // details drawer, exactly as an owner hunting for the sign-in would.
    await page.getByText(/Mesin Eksekusi Latar Belakang/).first().click()
    await page.locator('[aria-label="Worker Codex ChatGPT"]').waitFor({ state: 'visible', timeout: 15000 })
    await page.locator('[aria-label="Worker Codex ChatGPT"]').click()
    const reconnectButton = page.getByRole('button', { name: 'Reconnect Codex ChatGPT' })
    await reconnectButton.waitFor({ state: 'visible', timeout: 15000 })
    check(`Codex reconnect offered for its expired bound account at ${width}px`, true)
    const drawerTextBefore = await page.locator('body').innerText()
    check(`Expired Codex account message visible in Team drawer at ${width}px`,
      drawerTextBefore.includes('ChatGPT sign-in expired'), drawerTextBefore.slice(0, 400))
    await reconnectButton.scrollIntoViewIfNeeded()
    await page.waitForTimeout(300)
    await page.screenshot({ path: path.join(outputDir, `team-codex-reconnect-available-${width}.png`), fullPage: false })

    await reconnectButton.click()
    const signInButton = page.getByRole('button', { name: /Masuk kembali|Sign in again/ })
    await signInButton.waitFor({ state: 'visible', timeout: 10000 })
    check(`Codex device sign-in panel opens from Team Reconnect at ${width}px`, true)
    await page.screenshot({ path: path.join(outputDir, `team-codex-reconnect-panel-${width}.png`), fullPage: false })

    const startsBefore = codexDeviceStarts.length
    await signInButton.click()
    await page.locator('[data-testid="codex-device-code"]').waitFor({ state: 'visible', timeout: 10000 })
    check(`Codex sign-in shows the one-time device code in Team at ${width}px`,
      (await page.locator('[data-testid="codex-device-code"]').innerText()).includes('ABCD-EFGHI'))
    const started = codexDeviceStarts.slice(startsBefore)
    check(`Team device sign-in targets the existing Codex account at ${width}px`,
      started.some((b) => b.account_id === 'acct_codex'), JSON.stringify(started))
    await page.screenshot({ path: path.join(outputDir, `team-codex-reconnect-code-${width}.png`), fullPage: false })

    codexDeviceState = 'connected'
    const doneButton = page.getByRole('button', { name: /Selesai|Done/ })
    await doneButton.waitFor({ state: 'visible', timeout: 15000 })
    await doneButton.click()
    await page.getByText('Codex ChatGPT reconnected.', { exact: true }).waitFor({ timeout: 10000 })
    check(`Codex reconnect completes in place from Team at ${width}px`, true)
    const refreshed = accounts.find((a) => a.id === 'acct_codex')
    check(`Completed Team sign-in verified the same account and cleared its retry at ${width}px`,
      refreshed.state === 'verified' && !refreshed.quota_retry_at, JSON.stringify(refreshed))
    await page.screenshot({ path: path.join(outputDir, `team-codex-reconnect-done-${width}.png`), fullPage: false })
    await context.close()
  }

  await runReconnectFlow(1440, 1000, false)
  // The successful submit flipped the fixture account to verified; restore
  // the broken state so the mobile pass exercises the same starting point.
  accounts.find((a) => a.id === 'acct_pin5').state = 'unavailable'
  await runReconnectFlow(390, 844, true)

  await runCodexReconnectFlow(1440, 1000, false)
  // Restore the broken Codex shape so the mobile pass starts from the same
  // production state as the desktop pass.
  const codexAccount = accounts.find((a) => a.id === 'acct_codex')
  codexAccount.state = 'login_required'
  codexAccount.message = 'ChatGPT sign-in expired or was revoked. Sign in again.'
  codexAccount.quota_retry_at = '2026-12-19T06:49:04Z'
  const codexAgent = agents.find((a) => a.id === 'agent_codex')
  codexAgent.connection_state = 'login_required'
  delete codexAgent.verified_at
  codexDeviceState = 'awaiting_authorization'
  await runCodexReconnectFlow(390, 844, true)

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
