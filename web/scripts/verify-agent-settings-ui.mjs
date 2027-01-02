// Real AgentSettingsView (the "Assistant & AI brains" page) with isolated API
// fixtures. Renders the actual component, asserts the UI behaviours this change
// fixed, and captures screenshots. Exits non-zero if any assertion fails, so the
// output is machine-checkable rather than a bare build.
import fs from 'node:fs/promises'
import path from 'node:path'
import { createServer } from 'vite'
import { chromiumLaunchOptions, loadChromium } from './lib/playwright.mjs'
import { loadFixtureStyleTag, resolveWebRoot } from './lib/fixture-css.mjs'

const chromium = loadChromium()

const outputDir = path.resolve(process.argv[2] || '/tmp/agent-settings-ui')
await fs.mkdir(outputDir, { recursive: true })

const entry = `
import React from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import { LanguageProvider } from '/src/context/LanguageContext.tsx';
import { AuthProvider } from '/src/context/AuthContext.tsx';
import { AgentSettingsView } from '/src/features/agents/AgentSettingsView.tsx';
import '/src/index.css';

function Fixture() {
  return React.createElement(
    BrowserRouter,
    null,
    React.createElement(AuthProvider, null,
      React.createElement(LanguageProvider, null,
        React.createElement(AgentSettingsView, { showHeading: true })
      )
    )
  );
}

createRoot(document.getElementById('root')).render(React.createElement(Fixture));
`

const webRoot = resolveWebRoot()
const styleTag = await loadFixtureStyleTag(webRoot)

// The fixture mirrors what connect-cli + the agy account list produce: an agy
// subscription brain, and a CommandCode brain account bound to a commandcode
// agent. The agent row must NOT be listed again (dedup), and the provider must
// read as "CommandCode", not the raw provider id.
const accounts = [
  {
    // The production expired-sign-in shape: ChatGPT revoked the saved login,
    // and a stale quota_retry_at from an earlier window rides along. The
    // drawer must offer a device-code sign-in again (not the Google flow,
    // and not silence) and must not promise a capacity check for a login
    // problem. The reconnect scenario below completes the flow and flips
    // this fixture back to verified for the remaining checks.
    id: 'acct_codex', label: 'Codex ChatGPT', provider: 'codex', legacy: false,
    credentials_present: true, state: 'login_required', model_id: '', auth_mode: 'subscription',
    email: 'codex-owner@example.com',
    message: 'ChatGPT sign-in expired or was revoked. Sign in again.',
    quota_retry_at: '2026-12-19T06:49:04Z',
  },
  {
    id: 'acct_agy', label: 'Primary Google', provider: 'agy', legacy: false,
    credentials_present: true, state: 'verified', model_id: 'gemini-3.8-flash-medium',
  },
  {
    id: 'acct_tim5', label: '@tim5', provider: 'agy', legacy: false,
    credentials_present: true, state: 'quota_limited',
    message: 'Provider usage limit reached on the default route. Resets in 71h37m22s.',
    quota_retry_at: '2026-12-12T00:13:50Z',
    agent_id: 'agent_tim5', connection_id: 'conn_profile_tim5',
  },
  {
    // The production pin5 shape: agy account bound to the @cuan facade whose
    // saved credential stopped working. The AI brains page must offer an
    // inline Reconnect for it (it previously offered only Check connection,
    // which can never repair a dead credential).
    id: 'acct_pin5', label: '@pin5', provider: 'agy', legacy: false,
    credentials_present: true, state: 'unavailable',
    message: 'Could not verify the Antigravity provider connection. Credentials are saved. Verify again.',
    agent_id: 'agent_cuan', connection_id: 'conn_profile_pin5',
  },
  {
    id: 'acct_cc', label: 'CC Brain', provider: 'commandcode', legacy: false,
    credentials_present: true, state: 'verified', model_id: 'deepseek/deepseek-v4.1-flash',
    agent_id: 'agent_livecc', connection_id: 'conn_livecc',
  },
  {
    // An API-key brain: exactly the case that used to show "Google login
    // required" and could not have its key or endpoint edited.
    id: 'byok_opencode', label: 'OpenCode', provider: 'opencode', legacy: false,
    credentials_present: true, state: 'verified',
    model_id: 'apimurah/deepseek-v4.1-flash-1017',
    base_url: 'https://apimurah.com/v1', api_key_masked: 'sk-...9ayw',
    message: 'Provider connection verified using apimurah/deepseek-v4.1-flash-1017',
    allow_failover: true, allow_model_fallback: true,
  },
]
// Policy toggles are asserted to actually reach the API and change the record.
const policyState = new Map(accounts.map((a) => [a.id, { failover: !!a.allow_failover, modelFallback: !!a.allow_model_fallback }]))
const policyCalls = []

const agents = [
  { id: 'agent_cuan', name: '@cuan', provider: 'agy', harness: 'agy', status: 'active' },
  { id: 'agent_tim5', name: '@tim5', provider: 'agy', harness: 'agy', status: 'archived', enabled: false },
  { id: 'agent_livecc', name: 'CommandCode Agent', provider: 'commandcode', harness: 'commandcode', connection_id: 'conn_livecc', status: 'active', model_id: 'deepseek/deepseek-v4.1-flash' },
]
const terminalLaunches = []
const replyChecks = []
const reconnectCalls = []
const codexDeviceStarts = []
let codexDeviceState = 'awaiting_authorization'

const server = await createServer({
  root: webRoot,
  server: { host: '127.0.0.1', port: 0 },
  plugins: [
    {
      name: 'agent-settings-fixture',
      enforce: 'pre',
      resolveId(id) {
        if (id === '/__agent_settings_entry.jsx') return '\0agent-settings-fixture-entry.jsx'
      },
      load(id) {
        if (id === '\0agent-settings-fixture-entry.jsx') return entry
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
          if (url.startsWith('/api/v1/provider-accounts') && url.endsWith('/models')) {
            if (url.endsWith('/acct_codex/models')) {
              return json({ models: [
                { id: 'gpt-6.3-astra', name: 'gpt-6.3-astra', display_name: 'GPT-6.3 Astra', supported_reasoning_efforts: ['high', 'xhigh'], default_reasoning_effort: 'high' },
                { id: 'gpt-6.1-terra', name: 'gpt-6.1-terra', display_name: 'GPT-6.1 Terra', supported_reasoning_efforts: ['low', 'medium'], default_reasoning_effort: 'medium' },
              ] })
            }
            return json({ models: [
              { id: 'deepseek/deepseek-v4.1-flash', name: 'deepseek/deepseek-v4.1-flash', display_name: 'DeepSeek V4.1 Flash' },
              { id: 'google/gemini-4-neon', name: 'google/gemini-4-neon', display_name: 'Gemini 4 Neon' },
            ] })
          }
          if (url === '/api/v1/provider-accounts/acct_codex' && req.method === 'PATCH') {
            let raw = ''
            for await (const chunk of req) raw += chunk
            const account = accounts.find(({ id }) => id === 'acct_codex')
            const settings = JSON.parse(raw)
            account.model_id = settings.model_id
            account.reasoning_effort = settings.reasoning_effort
            return json({ account })
          }
          if (url === '/api/v1/provider-accounts/acct_codex/reply-check' && req.method === 'POST') {
            let raw = ''
            for await (const chunk of req) raw += chunk
            replyChecks.push(JSON.parse(raw))
            return json({ room_id: 'codex-check-room' }, 202)
          }
          if (url === '/api/v1/provider-accounts/acct_pin5/auth-init' && req.method === 'POST') {
            reconnectCalls.push({ kind: 'init' })
            return json({
              account_id: 'acct_pin5', session_id: 'sess-settings-pin5',
              auth_url: 'https://accounts.google.com/o/oauth2/v2/auth?fixture=settings-reconnect',
              authenticated: false, verified: false,
            })
          }
          if (url === '/api/v1/provider-accounts/acct_pin5/auth-code' && req.method === 'POST') {
            const body = await new Promise((resolve) => {
              let raw = ''
              req.on('data', (chunk) => { raw += chunk })
              req.on('end', () => resolve(raw ? JSON.parse(raw) : {}))
            })
            reconnectCalls.push({ kind: 'code', body })
            if (body.code === 'fixture-eligibility-code') {
              return json({
                error: 'This Google account is not eligible for Antigravity. Your saved sign-in is valid — Google is refusing this account, not the sign-in. Verify the account with Google, or sign in with a different personal Google account. Credentials are saved.',
              }, 409)
            }
            const found = accounts.find((a) => a.id === 'acct_pin5')
            found.state = 'verified'
            found.message = 'Provider connection verified'
            return json({ account: found })
          }
          if (url.startsWith('/api/v1/provider-accounts') && url.endsWith('/usage')) {
            const id = url.split('/')[4]
            if (id === 'acct_tim5') {
              return json({
                available: true,
                checked_at: new Date().toISOString(),
                models: [{ model: 'gemini-4-hydrogen-sonar', remaining_percent: 100 }],
              })
            }
            return json({ available: true, checked_at: new Date().toISOString(), models: [{ model: 'gemini-3.8-flash-medium', remaining_percent: 82 }] })
          }
          if (url.startsWith('/api/v1/provider-accounts') && url.endsWith('/verify')) {
            const id = url.split('/')[4]
            const found = accounts.find((a) => a.id === id) || accounts[0]
            if (id === 'acct_codex' && codexDeviceState === 'connected') {
              found.state = 'verified'
              found.message = 'ChatGPT sign-in verified'
              delete found.quota_retry_at
            }
            if (id === 'acct_tim5') {
              // A real Antigravity probe returns 429 while its per-model meter
              // still reads 100%. Verification must not fabricate recovery.
              found.state = 'quota_limited'
              found.message = 'Provider usage limit reached on the default route. Resets in 71h37m22s.'
              found.quota_retry_at = '2026-12-12T00:13:50Z'
            }
            return json({ account: found })
          }
          if (url.match(/\/provider-accounts\/[^/]+\/(failover|model-fallback)$/)) {
            const parts = url.split('?')[0].split('/')
            const id = parts[4]
            const kind = parts[5]
            const body = await new Promise((resolve) => {
              let raw = ''
              req.on('data', (chunk) => { raw += chunk })
              req.on('end', () => resolve(raw ? JSON.parse(raw) : {}))
            })
            const state = policyState.get(id) || { failover: false, modelFallback: false, fallbackModel: '' }
            if (kind === 'failover') state.failover = !!body.enabled
            else {
              state.modelFallback = !!body.enabled
              if (typeof body.model_id === 'string') state.fallbackModel = body.model_id
            }
            policyState.set(id, state)
            policyCalls.push({ id, kind, enabled: !!body.enabled })
            const found = accounts.find((a) => a.id === id) || accounts[0]
            return json({
              account: {
                ...found,
                allow_failover: state.failover,
                allow_model_fallback: state.modelFallback,
                fallback_model_id: state.fallbackModel || '',
              },
            })
          }
          if (url.startsWith('/api/v1/provider-accounts')) return json({ accounts: accounts.map((a) => ({ ...a, ...(policyState.get(a.id) ? { allow_failover: policyState.get(a.id).failover, allow_model_fallback: policyState.get(a.id).modelFallback } : {}) })) })
          if (url.startsWith('/api/v1/ai/providers')) return json({ status: 'success', providers: [] })
          // Codex device-code sign-in for the reconnect scenario: start
          // reports the one-time code, polling flips to connected when the
          // scenario says the browser authorization happened, and the
          // fixture account becomes verified in place (same id).
          if (url === '/api/v1/agents/codex/device' && req.method === 'POST') {
            let raw = ''
            for await (const chunk of req) raw += chunk
            const body = raw ? JSON.parse(raw) : {}
            codexDeviceStarts.push(body)
            return json({
              id: 'login-codex-1', state: 'awaiting_authorization', user_code: 'ABCD-EFGHI',
              verification_url: 'https://auth.openai.com/codex/device',
              account_id: body.account_id || '', expires_at: new Date(Date.now() + 900000).toISOString(),
            })
          }
          if (url === '/api/v1/agents/codex/device' && req.method === 'GET') {
            if (codexDeviceState === 'connected') {
              return json({ id: 'login-codex-1', state: 'connected', account_id: 'acct_codex' })
            }
            return json({ error: 'Start a Codex sign-in from Settings.' }, 404)
          }
          if (url.startsWith('/api/v1/agents/codex/device/login-codex-1') && req.method === 'GET') {
            if (codexDeviceState === 'connected') {
              const found = accounts.find((a) => a.id === 'acct_codex')
              found.state = 'verified'
              found.message = 'ChatGPT sign-in verified'
              delete found.quota_retry_at
              return json({ id: 'login-codex-1', state: 'connected', account_id: 'acct_codex' })
            }
            return json({
              id: 'login-codex-1', state: 'awaiting_authorization', user_code: 'ABCD-EFGHI',
              verification_url: 'https://auth.openai.com/codex/device', account_id: 'acct_codex',
            })
          }
          if (url.startsWith('/api/v1/agents/codex/device/login-codex-1/cancel') && req.method === 'POST') {
            return json({ id: 'login-codex-1', state: 'cancelled', account_id: 'acct_codex' })
          }
          if (url.startsWith('/api/v1/agents')) return json({ status: 'success', agents, count: agents.length })
          if (url.startsWith('/api/v1/projects')) {
            return json({ status: 'success', projects: [{ id: 'proj_cuan', name: 'cuan', is_archived: false }] })
          }
          if (url.startsWith('/api/v1/tasks') && req.method === 'GET') {
            return json({ tasks: [], total: 0 })
          }
          if (url === '/api/v1/tasks' && req.method === 'POST') {
            const body = await new Promise((resolve) => {
              let raw = ''
              req.on('data', (chunk) => { raw += chunk })
              req.on('end', () => resolve(raw ? JSON.parse(raw) : {}))
            })
            return json({ id: 'task_tim5_term', title: body.title, status: 'backlog', assignee_id: body.assignee_id }, 201)
          }
          if (url.match(/^\/api\/v1\/tasks\/[^/]+\/run-agent$/) && req.method === 'POST') {
            const body = await new Promise((resolve) => {
              let raw = ''
              req.on('data', (chunk) => { raw += chunk })
              req.on('end', () => resolve(raw ? JSON.parse(raw) : {}))
            })
            terminalLaunches.push(body)
            return json({ status: 'running', attempt: { id: 'att_tim5_live', status: 'running' } })
          }
          if (url === '/' || url.startsWith('/?')) {
            res.setHeader('Content-Type', 'text/html')
            res.end(
              await server.transformIndexHtml(
                url,
                `<!DOCTYPE html><html><head><meta name="viewport" content="width=device-width,initial-scale=1">${styleTag}</head><body class="bg-background text-foreground"><div id="root"></div><script type="module" src="/__agent_settings_entry.jsx"></script></body></html>`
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
  browser = await chromium.launch(chromiumLaunchOptions())

  async function render(width, height, mobile) {
    const context = await browser.newContext({ viewport: { width, height }, isMobile: !!mobile })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan-theme', 'light')
      localStorage.setItem('cuan_token', 'fixture-owner-token')
    })
    const page = await context.newPage()
    await page.goto(origin)
    await page.getByText('CC Brain', { exact: true }).first().waitFor({ timeout: 10000 })
    await page.waitForTimeout(400)
    return { context, page }
  }

  async function checkCodexModelPicker(page, width) {
    await page.getByText('Codex ChatGPT', { exact: true }).click()
    const picker = page.locator('dialog[open] #brain-model')
    const replyCheck = page.locator('dialog[open]').getByRole('button', { name: /Uji balasan|Test reply/i })
    await replyCheck.waitFor()
    check(`Codex has a reply check action at ${width}px`, await replyCheck.isVisible())
    await picker.locator('option[value="gpt-6.1-terra"]').waitFor({ state: 'attached' })
    const options = await picker.locator('option').allTextContents()
    check(`Codex picker renders the account catalog at ${width}px`,
      options.includes('GPT-6.3 Astra') && options.includes('GPT-6.1 Terra') && !options.includes('DeepSeek V4.1 Flash'),
      options.join(', '))
    await picker.selectOption('gpt-6.1-terra')
    check(`Codex model from the account catalog is selectable at ${width}px`, await picker.inputValue() === 'gpt-6.1-terra')
    const effort = page.locator('dialog[open] #brain-reasoning-effort')
    await effort.selectOption('low')
    check(`Codex effort uses only the selected model's options at ${width}px`,
      (await effort.locator('option').evaluateAll(options => options.map(option => option.value))).join(',') === ',low,medium')
    await picker.selectOption('gpt-6.3-astra')
    check(`Changing models clears the previous reasoning effort at ${width}px`, await effort.inputValue() === '')
    await picker.selectOption('gpt-6.1-terra')
    await effort.selectOption('low')
    await page.screenshot({ path: path.join(outputDir, `codex-model-picker-${width}.png`), fullPage: false })
  }

  // Desktop 1440
  const { context: dctx, page } = await render(1440, 900, false)
  const consoleErrors = []
  page.on('pageerror', (err) => consoleErrors.push(String(err)))
  page.on('console', (msg) => { if (msg.type() === 'error') consoleErrors.push(msg.text()) })
  const bodyText = await page.locator('body').innerText()

  check('CommandCode brain is listed on the AI brains page', bodyText.includes('CC Brain'))
  check('CommandCode provider label is humanised', bodyText.includes('CommandCode'))
  check('Bound CLI agent is not listed a second time (dedup)', !bodyText.includes('CommandCode Agent'), 'agent row hidden')
  const ccRows = await page.getByText('CC Brain', { exact: true }).count()
  const agyRows = await page.getByText('Primary Google', { exact: true }).count()
  check('Exactly one CommandCode brain row renders', ccRows === 1, `cc=${ccRows}`)
  check('Exactly one agy brain row renders', agyRows === 1, `agy=${agyRows}`)

  await page.screenshot({ path: path.join(outputDir, 'agent-settings-1440.png'), fullPage: false })
  console.log('Saved agent-settings-1440.png')
  await checkCodexModelPicker(page, 1440)
  const savedModelResponse = page.waitForResponse(response =>
    response.url().endsWith('/provider-accounts/acct_codex') && response.request().method() === 'PATCH')
  await page.locator('dialog[open]').getByRole('button', { name: /Simpan perubahan|Save changes/i }).click()
  const codexSave = await savedModelResponse
  const savedCodex = (await codexSave.json()).account
  check('Codex saves the model and effort on its account', savedCodex.model_id === 'gpt-6.1-terra' && savedCodex.reasoning_effort === 'low')
  await page.getByText(/Perubahan tersimpan|Changes saved/i).waitFor()
  await page.keyboard.press('Escape')
  await page.locator('dialog[open]').waitFor({ state: 'detached' })
  await page.getByText('Codex ChatGPT', { exact: true }).click()
  await page.locator('#brain-reasoning-effort option[value="low"]').waitFor({ state: 'attached' })
  check('Codex restores saved effort on reopening the connection', await page.locator('#brain-reasoning-effort').inputValue() === 'low')
  await page.keyboard.press('Escape')
  await page.locator('dialog[open]').waitFor({ state: 'detached' })

  // An expired ChatGPT sign-in must offer its own way back: a device-code
  // sign-in aimed at this same account. Before the fix the drawer offered
  // only Check connection (which can never repair a revoked credential),
  // hid the Google Reconnect behind a provider check Codex fails, and
  // still promised the next capacity check for a login problem.
  await page.getByText('Codex ChatGPT', { exact: true }).click()
  await page.waitForTimeout(700)
  const codexExpiredText = await page.locator('dialog[open]').innerText()
  check('Expired Codex brain explains that sign-in is needed',
    codexExpiredText.includes('ChatGPT sign-in expired'), codexExpiredText.slice(0, 300))
  check('Login-required Codex brain does not promise a capacity check',
    !codexExpiredText.includes('Pemeriksaan kapasitas berikutnya') &&
    !codexExpiredText.includes('Next capacity check'))
  const codexSignInButton = page.locator('dialog[open]').getByRole('button', { name: /Masuk kembali|Sign in again/ })
  check('Expired Codex brain offers Sign in again in its drawer', await codexSignInButton.isVisible())
  await codexSignInButton.click()
  await codexSignInButton.click()
  await page.locator('[data-testid="codex-device-code"]').waitFor({ state: 'visible', timeout: 10000 })
  check('Codex sign-in shows the one-time device code',
    (await page.locator('[data-testid="codex-device-code"]').innerText()).includes('ABCD-EFGHI'))
  check('Device sign-in start targets the existing Codex account, not a new brain',
    codexDeviceStarts.some((b) => b.account_id === 'acct_codex'), JSON.stringify(codexDeviceStarts))
  await page.screenshot({ path: path.join(outputDir, 'agent-settings-codex-signin-1440.png'), fullPage: false })
  console.log('Saved agent-settings-codex-signin-1440.png')
  codexDeviceState = 'connected'
  const codexDoneButton = page.locator('dialog[open]').getByRole('button', { name: /Selesai|Done/ })
  await codexDoneButton.waitFor({ state: 'visible', timeout: 15000 })
  await codexDoneButton.click()
  await page.getByText(/Codex ChatGPT reconnected\./).waitFor({ timeout: 10000 })
  check('Completed Codex sign-in refreshes the same brain in place',
    (await page.locator('dialog[open]').getByRole('button', { name: /Masuk kembali|Sign in again/ }).count()) === 0 &&
    !(await page.locator('dialog[open]').innerText()).includes('ChatGPT sign-in expired'))
  await page.screenshot({ path: path.join(outputDir, 'agent-settings-codex-reconnected-1440.png'), fullPage: false })
  console.log('Saved agent-settings-codex-reconnected-1440.png')
  // Reopening after a refresh must reconcile the completed device login with
  // the account snapshot before showing the drawer again.
  const codexAccount = accounts.find((account) => account.id === 'acct_codex')
  codexAccount.state = 'login_required'
  codexAccount.message = 'ChatGPT sign-in expired or was revoked. Sign in again.'
  codexDeviceState = 'connected'
  await page.keyboard.press('Escape')
  await page.locator('dialog[open]').waitFor({ state: 'detached' })
  await page.getByText('Codex ChatGPT', { exact: true }).click()
  await page.getByRole('button', { name: /Masuk kembali|Sign in again/ }).click()
  await page.getByText(/Codex ChatGPT reconnected\./).waitFor({ timeout: 10000 })
  const recoveredCodexText = await page.locator('dialog[open]').innerText()
  check('A saved sign-in is reconciled after remount without conflicting expired status',
    recoveredCodexText.includes('reconnected') &&
    !recoveredCodexText.includes('ChatGPT sign-in expired') &&
    (await page.locator('dialog[open]').getByRole('button', { name: /Masuk kembali|Sign in again/ }).count()) === 0,
    recoveredCodexText.slice(0, 300))
  await page.screenshot({ path: path.join(outputDir, 'agent-settings-codex-recovered-1440.png'), fullPage: false })
  console.log('Saved agent-settings-codex-recovered-1440.png')
  codexDeviceState = 'awaiting_authorization'
  codexAccount.state = 'verified'
  codexAccount.message = 'ChatGPT sign-in verified'
  await page.keyboard.press('Escape')
  await page.locator('dialog[open]').waitFor({ state: 'detached' })

  // Open the CommandCode brain drawer by clicking the row title.
  await page.getByText('CC Brain', { exact: true }).first().click()
  await page.waitForTimeout(700)
  const drawerText = await page.locator('body').innerText()
  const dialogOpen = await page.locator('dialog[open]').count()
  check('Brain settings drawer opens for the CommandCode brain',
    dialogOpen > 0 && /Pengaturan otak AI|Brain settings|Model pilihan|Preferred model/.test(drawerText),
    `dialogs=${dialogOpen} errors=${JSON.stringify(consoleErrors.slice(0, 3))}`)
  await page.screenshot({ path: path.join(outputDir, 'agent-settings-drawer-1440.png'), fullPage: false })
  console.log('Saved agent-settings-drawer-1440.png')

  // An API-key brain must be editable in place and must never be described in
  // Google terms. Its connection details are the whole point of the drawer.
  await page.keyboard.press('Escape')
  await page.waitForTimeout(400)
  await page.getByText('OpenCode', { exact: true }).first().click()
  await page.waitForTimeout(700)
  const byokText = await page.locator('body').innerText()
  check('A BYOK brain never mentions Google sign-in', !/google login|login google|google sign-in/i.test(byokText))
  check('A BYOK brain exposes an API key field', (await page.locator('#brain-api-key').count()) === 1)
  check('A BYOK brain exposes an editable endpoint', (await page.inputValue('#brain-base-url')) === 'https://apimurah.com/v1')
  check('The saved key is offered as a mask, not a value', (await page.inputValue('#brain-api-key')) === '', 'key field starts empty')
  const verifiedLine = /Provider connection verified using/i.test(byokText)
  check('The redundant "verified using …" line is suppressed', !verifiedLine)
  // Scope to the drawer: the identity form above has its own Save button.
  const drawerSave = page.locator('dialog[open]').getByRole('button', { name: /Simpan perubahan|Save changes/ }).first()
  check('Save is inert until something actually changes', await drawerSave.isDisabled(), 'no unsaved edit')
  await page.fill('#brain-base-url', 'https://apimurah.com/v2')
  await page.waitForTimeout(250)
  check('Editing the endpoint enables Save', !(await page.locator('dialog[open]').getByRole('button', { name: /Simpan perubahan|Save changes/ }).first().isDisabled()))
  await page.fill('#brain-base-url', 'https://apimurah.com/v1')
  await page.waitForTimeout(250)
  check('Reverting the endpoint disables Save again', await page.locator('dialog[open]').getByRole('button', { name: /Simpan perubahan|Save changes/ }).first().isDisabled())
  // The two policies used to live only under Team -> Agent details. They belong in
  // the brain drawer, they default on, and turning one off must actually persist.
  const failoverBox = page.getByRole('checkbox', { name: /Gunakan sebagai cadangan|Use as backup/ })
  const fallbackBox = page.getByRole('checkbox', { name: /Ganti model otomatis|Allow model fallback/ })
  check('Backup policy is shown in the brain drawer', (await failoverBox.count()) === 1)
  check('Model fallback policy is shown in the brain drawer', (await fallbackBox.count()) === 1)
  check('Both policies default to on for a BYOK brain',
    (await failoverBox.isChecked()) && (await fallbackBox.isChecked()))

  // A controlled checkbox only flips after the API answers, so click and wait
  // for the saved state instead of asserting the DOM immediately.
  await failoverBox.click()
  await page.waitForFunction(
    () => {
      const box = document.querySelector('input[type=checkbox]')
      return box && !box.checked
    },
    null,
    { timeout: 5000 },
  ).catch(() => {})
  check('Turning backup off reaches the API',
    policyCalls.some((c) => c.kind === 'failover' && c.enabled === false),
    JSON.stringify(policyCalls))
  check('The checkbox reflects the saved state', !(await failoverBox.isChecked()))

  await failoverBox.click()
  await page.waitForFunction(
    () => {
      const box = document.querySelector('input[type=checkbox]')
      return box && box.checked
    },
    null,
    { timeout: 5000 },
  ).catch(() => {})
  check('Turning backup back on is allowed',
    policyCalls.some((c) => c.kind === 'failover' && c.enabled === true),
    'this used to fail with 409 for every API-key brain')
  check('Backup is on again', await failoverBox.isChecked())

  // A subscription brain (CommandCode) also has no per-model quota to compare
  // against, so it needs the same explicit fallback field.
  await page.keyboard.press('Escape')
  await page.waitForTimeout(400)
  await page.getByText('CC Brain', { exact: true }).first().click()
  await page.waitForTimeout(700)
  const ccDrawer = page.locator('dialog[open]')
  check('A subscription brain offers an explicit fallback model',
    (await ccDrawer.locator('#brain-fallback-model').count()) === 1,
    'CommandCode has a model catalog with free models')
  check('A subscription brain keeps backup controls',
    (await ccDrawer.getByRole('checkbox', { name: /Gunakan sebagai cadangan|Use as backup/ }).count()) === 1)
  await page.keyboard.press('Escape')
  await page.waitForTimeout(400)
  await page.getByText('OpenCode', { exact: true }).first().click()
  await page.waitForTimeout(700)

  // An API-key brain cannot infer a fallback from a usage list, so the owner names
  // one. Until they do, switching must stay unavailable rather than pretend.
  const fallbackSelect = page.locator('#brain-fallback-model')
  check('A BYOK brain offers an explicit fallback model', (await fallbackSelect.count()) === 1)
  check('Model switching is locked until a fallback is chosen', await fallbackBox.isDisabled())

  await fallbackSelect.selectOption('deepseek/deepseek-v4.1-flash')
  await page.waitForFunction(
    () => {
      const box = document.querySelectorAll('input[type=checkbox]')[1]
      return box && !box.disabled && box.checked
    },
    null,
    { timeout: 5000 },
  ).catch(() => {})
  check('Choosing a fallback model saves it',
    policyCalls.some((c) => c.kind === 'model-fallback' && c.enabled === true),
    JSON.stringify(policyCalls.filter((c) => c.kind === 'model-fallback')))
  check('Model switching becomes usable once a fallback exists', !(await fallbackBox.isDisabled()))
  check('The saved fallback model is shown', (await fallbackSelect.inputValue()) === 'deepseek/deepseek-v4.1-flash')

  await fallbackSelect.selectOption('')
  await page.waitForFunction(
    () => {
      const box = document.querySelectorAll('input[type=checkbox]')[1]
      return box && box.disabled
    },
    null,
    { timeout: 5000 },
  ).catch(() => {})
  const dbg = await page.evaluate(() => {
    const boxes = [...document.querySelectorAll('input[type=checkbox]')]
    return {
      count: boxes.length,
      states: boxes.map((b) => ({ checked: b.checked, disabled: b.disabled })),
      fallbackValue: document.querySelector('#brain-fallback-model')?.value,
      text: document.body.innerText.includes('Model cadangan'),
    }
  })
  check('Clearing the fallback disables switching again', await fallbackBox.isDisabled(), JSON.stringify(dbg))
  await fallbackSelect.selectOption('deepseek/deepseek-v4.1-flash')
  await page.waitForTimeout(400)

  await page.screenshot({ path: path.join(outputDir, 'agent-settings-byok-drawer-1440.png'), fullPage: false })
  console.log('Saved agent-settings-byok-drawer-1440.png')
  await page.keyboard.press('Escape')
  await page.waitForTimeout(400)

  // The provider can report 100% model quota while still refusing inference
  // with an account-level 429. The drawer must show both, with the refusal
  // stated plainly instead of leaving only a 100% meter that reads available.
  await page.getByText('@tim5', { exact: true }).first().click()
  await page.waitForTimeout(700)
  const quotaDrawerText = await page.locator('body').innerText()
  check('Quota-limited agy brain still shows its provider-reported 100%',
    quotaDrawerText.includes('100% tersisa') || quotaDrawerText.includes('100% remaining'))
  check('A quota-limited brain explains the refusal beside the meters',
    quotaDrawerText.includes('Penyedia sedang menolak permintaan untuk akun ini.') &&
    quotaDrawerText.includes('bukan ketersediaan saat ini'))
  await page.screenshot({ path: path.join(outputDir, 'agent-usage-quota-limited-1440.png'), fullPage: false })
  console.log('Saved agent-usage-quota-limited-1440.png')
  await page.keyboard.press('Escape')
  await page.waitForTimeout(400)

  // Reconnect for a broken agy brain, on this page's own drawer: the button
  // appears beside Check connection, opens the Google sign-in URL, and the
  // authorization code is pasted inline (opening the tab alone completes
  // nothing — the CLI waits on the server for the code). This runs before
  // the terminal-launch step below because that step navigates away.
  await page.evaluate(() => {
    window.__openedUrls = []
    window.open = (...args) => { window.__openedUrls.push(String(args[0] || '')); return null }
  })
  // Stale-tab recovery: while this tab sits open on its load-time snapshot,
  // the account gets verified elsewhere (unlock + server probe). Opening the
  // drawer must refresh silently and drop the stale "needs checking" state
  // and Reconnect offer instead of presenting yesterday's failure as current.
  const pin5Fixture = accounts.find((a) => a.id === 'acct_pin5')
  pin5Fixture.state = 'verified'
  pin5Fixture.message = 'Provider connection verified'
  await page.getByText('@pin5', { exact: true }).first().click()
  await page.waitForFunction(
    () => ![...document.querySelectorAll('button')].some((b) => (b.getAttribute('aria-label') || '').includes('@pin5') && (b.getAttribute('aria-label') || '').includes('Sambungkan')),
    null, { timeout: 10000 })
  check('Stale tab refreshes to verified on drawer open (Reconnect offer gone)', true)
  check('Stale tab shows Connected status after silent refresh',
    (await page.locator('dialog[open]').innerText()).includes('Terhubung'))
  await page.screenshot({ path: path.join(outputDir, 'agent-settings-stale-refresh-1440.png'), fullPage: false })
  console.log('Saved agent-settings-stale-refresh-1440.png')
  await page.keyboard.press('Escape')
  await page.waitForTimeout(400)
  // Restore the broken shape (with the stale failed-attempt message owners
  // actually saw) for the reconnect flow below.
  pin5Fixture.state = 'unavailable'
  pin5Fixture.message = 'Last sign-in attempt failed: authorization failed; restart login'
  await page.getByText('@pin5', { exact: true }).first().click()
  await page.waitForTimeout(700)
  const staleMessageText = await page.locator('dialog[open]').innerText()
  check('Stale failed-attempt message renders as calm guidance, not raw error',
    staleMessageText.includes('Percobaan masuk terakhir gagal') &&
    !staleMessageText.includes('authorization failed; restart login'), staleMessageText.slice(0, 400))
  // The fixture runs in Indonesian: t('Reconnect') renders "Sambungkan Ulang".
  const reconnectButton = page.getByRole('button', { name: 'Sambungkan Ulang @pin5' })
  check('Broken agy brain offers Reconnect in its settings drawer', await reconnectButton.isVisible())
  await reconnectButton.click()
  const reconnectInput = page.locator('#brain-reconnect-code')
  await reconnectInput.waitFor({ state: 'visible', timeout: 10000 })
  check('Reconnect opens the inline authorization code form', true)
  const openedUrls = await page.evaluate(() => window.__openedUrls || [])
  check('Google sign-in URL opened from the settings drawer',
    openedUrls.some((u) => u.includes('accounts.google.com')), JSON.stringify(openedUrls))
  await page.screenshot({ path: path.join(outputDir, 'agent-settings-reconnect-code-1440.png'), fullPage: false })
  console.log('Saved agent-settings-reconnect-code-1440.png')
  // A mid-sign-in page refresh must not orphan the live server session: the
  // code form comes back for the same session without a second auth-init.
  await page.reload()
  await page.getByText('@pin5', { exact: true }).first().waitFor({ timeout: 10000 })
  await page.getByText('@pin5', { exact: true }).first().click()
  await page.waitForTimeout(700)
  const restoredInput = page.locator('#brain-reconnect-code')
  await restoredInput.waitFor({ state: 'visible', timeout: 10000 })
  check('Reconnect code form survives a page refresh', true)
  check('Refresh restore does not start a second sign-in session',
    reconnectCalls.filter((c) => c.kind === 'init').length === 1, JSON.stringify(reconnectCalls))
  // An eligibility refusal must read as guidance, never as a raw provider
  // dump: the drawer translates the canonical server message into one plain
  // sentence and keeps the form (and session) alive for another attempt.
  await restoredInput.fill('fixture-eligibility-code')
  await page.locator('dialog[open]').getByRole('button', { name: 'Sambungkan Ulang', exact: true }).click()
  await page.locator('dialog[open]').getByRole('alert').waitFor({ state: 'visible', timeout: 10000 })
  const eligibilityAlert = await page.locator('dialog[open]').getByRole('alert').innerText()
  check('Eligibility refusal shows plain-language guidance in the drawer',
    eligibilityAlert.includes('Akun Google ini belum bisa dipakai untuk Antigravity'), eligibilityAlert)
  check('Eligibility refusal hides raw provider wording and restart directives',
    !eligibilityAlert.includes('accounts.google.com') &&
    !eligibilityAlert.includes('authorization failed') &&
    !eligibilityAlert.includes('restart login'), eligibilityAlert)
  await page.screenshot({ path: path.join(outputDir, 'agent-settings-reconnect-eligibility-1440.png'), fullPage: false })
  console.log('Saved agent-settings-reconnect-eligibility-1440.png')
  await restoredInput.fill('fixture-settings-code')
  await page.locator('dialog[open]').getByRole('button', { name: 'Sambungkan Ulang', exact: true }).click()
  await page.getByText('@pin5 reconnected.', { exact: true }).waitFor({ timeout: 10000 })
  check('Settings reconnect completes with a notice', true)
  const codeCall = reconnectCalls.find((c) => c.kind === 'code' && c.body.code === 'fixture-settings-code')
  check('Settings reconnect submitted the session code to the API',
    reconnectCalls.filter((c) => c.kind === 'init').length === 1 &&
    !!codeCall && codeCall.body.session_id === 'sess-settings-pin5' && codeCall.body.code === 'fixture-settings-code',
    JSON.stringify(reconnectCalls))
  await page.screenshot({ path: path.join(outputDir, 'agent-settings-reconnect-done-1440.png'), fullPage: false })
  console.log('Saved agent-settings-reconnect-done-1440.png')
  await page.keyboard.press('Escape')
  await page.waitForTimeout(400)
  await page.getByRole('button', { name: /Uji coba terminal: @tim5/i }).click()
  await page.waitForFunction(() => window.location.pathname.includes('/sessions/att_tim5_live'), null, { timeout: 5000 }).catch(() => {})
  check('Terminal launch for archived-persona agy brain uses active agent_cuan',
    terminalLaunches.some((l) => l.agent_id === 'agent_cuan' && l.account_id === 'acct_tim5'),
    JSON.stringify(terminalLaunches))
  check('Terminal launch produces no red alert banner',
    (await page.locator('[role="alert"]').count()) === 0)
  await dctx.close()

  // Mobile 390
  const { context: mctx, page: mpage } = await render(390, 844, true)
  await mpage.screenshot({ path: path.join(outputDir, 'agent-settings-390.png'), fullPage: false })
  console.log('Saved agent-settings-390.png')

  const mobileCodex = accounts.find((a) => a.id === 'acct_codex')
  mobileCodex.state = 'login_required'
  mobileCodex.message = 'ChatGPT sign-in expired or was revoked. Sign in again.'
  codexDeviceState = 'connected'
  await mpage.reload()
  await mpage.getByText('CC Brain', { exact: true }).first().waitFor({ timeout: 10000 })
  await mpage.getByText('Codex ChatGPT', { exact: true }).click()
  const mobileRestoreButton = mpage.locator('dialog[open]').getByRole('button', { name: /Masuk kembali|Sign in again/ })
  await mobileRestoreButton.click()
  await mpage.getByText(/Codex ChatGPT reconnected\./).waitFor({ timeout: 10000 })
  const mobileRecoveredText = await mpage.locator('dialog[open]').innerText()
  check('A saved sign-in is reconciled at 390px without conflicting expired status',
    mobileRecoveredText.includes('reconnected') &&
    !mobileRecoveredText.includes('ChatGPT sign-in expired') &&
    (await mpage.locator('dialog[open]').getByRole('button', { name: /Masuk kembali|Sign in again/ }).count()) === 0,
    mobileRecoveredText.slice(0, 300))
  await mpage.screenshot({ path: path.join(outputDir, 'agent-settings-codex-recovered-390.png'), fullPage: false })
  console.log('Saved agent-settings-codex-recovered-390.png')
  await mpage.keyboard.press('Escape')
  await mpage.locator('dialog[open]').waitFor({ state: 'detached' })

  // The expired-sign-in panel at mobile width: restore the production broken
  // shape, open the device sign-in, and capture it before restoring the
  // verified fixture the model-picker checks below expect.
  mobileCodex.state = 'login_required'
  mobileCodex.message = 'ChatGPT sign-in expired or was revoked. Sign in again.'
  mobileCodex.quota_retry_at = '2026-12-19T06:49:04Z'
  codexDeviceState = 'awaiting_authorization'
  await mpage.reload()
  await mpage.getByText('CC Brain', { exact: true }).first().waitFor({ timeout: 10000 })
  await mpage.getByText('Codex ChatGPT', { exact: true }).click()
  await mpage.waitForTimeout(700)
  const mobileSignInButton = mpage.locator('dialog[open]').getByRole('button', { name: /Masuk kembali|Sign in again/ })
  check('Expired Codex brain offers Sign in again at 390px', await mobileSignInButton.isVisible())
  await mobileSignInButton.click() // opens the panel; the component's own button then starts the login
  await mobileSignInButton.click()
  await mpage.locator('[data-testid="codex-device-code"]').waitFor({ state: 'visible', timeout: 10000 })
  check('Mobile Codex sign-in shows the device code without a capacity promise',
    !(await mpage.locator('dialog[open]').innerText()).includes('Pemeriksaan kapasitas berikutnya'))
  await mpage.screenshot({ path: path.join(outputDir, 'agent-settings-codex-signin-390.png'), fullPage: false })
  console.log('Saved agent-settings-codex-signin-390.png')
  await mpage.locator('dialog[open]').getByRole('button', { name: /Tutup|Close/ }).first().click()
  await mpage.keyboard.press('Escape')
  await mpage.locator('dialog[open]').waitFor({ state: 'detached' })
  mobileCodex.state = 'verified'
  mobileCodex.message = 'ChatGPT sign-in verified'
  delete mobileCodex.quota_retry_at

  await checkCodexModelPicker(mpage, 390)
  await mpage.locator('dialog[open]').getByRole('button', { name: /Uji balasan|Test reply/i }).click()
  await mpage.waitForURL('**/inbox/codex-check-room')
  check('Reply check queues exactly once and opens Inbox', replyChecks.length === 1 && !!replyChecks[0].request_id)
  await mctx.close()

  const failed = results.filter((r) => !r.ok)
  console.log(`\n${results.length - failed.length}/${results.length} checks passed`)
  if (failed.length) {
    console.log('FAILED CHECKS: ' + failed.map((r) => r.name).join('; '))
    process.exitCode = 1
  } else {
    console.log('ALL AGENT-SETTINGS UI CHECKS PASSED')
  }
} finally {
  if (browser) await browser.close()
  await server.close()
}
