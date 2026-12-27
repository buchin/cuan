import fs from 'node:fs/promises'
import fsSync from 'node:fs'
import path from 'node:path'
import os from 'node:os'
import { createRequire } from 'node:module'
import { build, createServer } from 'vite'

const require = createRequire(import.meta.url)
const playwrightPath = process.env.CUAN_BROWSER_MODULE ||
  [
    '/home/ubuntu/.local/lib/node_modules/playwright',
    '/home/ubuntu/.local/node_modules/playwright',
    path.join(os.homedir(), '.local/lib/node_modules/playwright'),
    path.join(os.homedir(), '.local/node_modules/playwright'),
  ].find((p) => fsSync.existsSync(p)) ||
  'playwright'
const { chromium } = require(playwrightPath)
const outputDir = path.resolve(process.argv[2] || '/tmp/agent-tool-permissions-ui')
await fs.mkdir(outputDir, { recursive: true })

const entry = `
import React from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import { LanguageProvider } from '/src/context/LanguageContext.tsx';
import { AuthProvider } from '/src/context/AuthContext.tsx';
import { EditAgentModal } from '/src/features/team/EditAgentModal.tsx';
import '/src/index.css';

function Fixture() {
  const agent = { id: 'agent_cuan', name: '@cuan', provider: 'agy', harness: 'agy', model_id: 'gemini-4-neon', status: 'active' };
  return React.createElement(BrowserRouter, null,
    React.createElement(AuthProvider, null,
      React.createElement(LanguageProvider, null,
        React.createElement(EditAgentModal, { agent, open: true, onClose: () => {}, onSaved: () => {} })
      )
    )
  );
}
createRoot(document.getElementById('root')).render(React.createElement(Fixture));
`

let skills = [{
  skill_id: 'skill_community-mcp', name: 'Community MCP Tools', description: 'Tools from the operator-configured MCP server.',
  icon: 'plug', category: 'automation', app_id: 'community-mcp', remote_mcp: true, enabled: true,
  tools: ['check_user_access', 'grant_user_access'],
  tool_permissions: [
    { name: 'check_user_access', description: 'Read a connected service.', enabled: true },
    { name: 'grant_user_access', description: 'Change data in a connected service.', enabled: true },
  ],
}, {
  skill_id: 'community_workflow', name: 'Community Workflow', description: 'Instructions that use an MCP server when needed.',
  icon: 'sparkles', category: 'custom', app_id: 'community-mcp', remote_mcp: false, enabled: true,
  tools: ['check_user_access', 'grant_user_access'],
}]
const permissionCalls = []

const webRoot = fsSync.existsSync(path.resolve('web')) ? path.resolve('web') : path.resolve('.')
const buildDirectory = path.join(outputDir, '.agent-tool-permissions-build')
// Tailwind resolves the project's configured content globs relative to CWD.
// The native verifier starts at the repository root, so build from web/ just
// like the documented frontend build command does.
process.chdir(webRoot)
await build({ root: webRoot, build: { outDir: buildDirectory, emptyOutDir: true }, logLevel: 'error' })
const distAssets = path.join(buildDirectory, 'assets')
const cssFiles = (await fs.readdir(distAssets)).filter((file) => file.endsWith('.css'))
const mainCss = cssFiles.find((file) => file.startsWith('style-')) || cssFiles[0]
const compiledCss = await fs.readFile(path.join(distAssets, mainCss), 'utf8')

const server = await createServer({
  root: webRoot,
  cacheDir: path.join(outputDir, '.vite-cache'),
  server: { host: '127.0.0.1', port: 0 },
  plugins: [{
    name: 'agent-tool-permissions-fixture',
    enforce: 'pre',
    resolveId(id) {
      if (id === '/__agent_tool_permissions_entry.jsx') return '\0agent-tool-permissions-entry.jsx'
    },
    load(id) {
      if (id === '\0agent-tool-permissions-entry.jsx') return entry
    },
    configureServer(vite) {
      vite.middlewares.use(async (req, res, next) => {
        const json = (body, status = 200) => {
          res.statusCode = status
          res.setHeader('Content-Type', 'application/json')
          res.end(JSON.stringify(body))
        }
        const url = req.url || ''
        if (url === '/api/v1/auth/status') return json({ setup_required: false })
        if (url === '/api/v1/auth/me') return json({ user: { id: 'owner', email: 'owner@example.com', role: 'owner' } })
        if (url === '/api/v1/agents/agent_cuan/skills' && req.method === 'GET') {
          return json({ status: 'success', agent_id: 'agent_cuan', skills, total: skills.length })
        }
        if (url === '/api/v1/agents/agent_cuan/skills' && req.method === 'PUT') {
          let raw = ''
          for await (const chunk of req) raw += chunk
          const body = JSON.parse(raw)
          permissionCalls.push(body)
          skills = skills.map((skill) => {
            const update = body.skills?.find((item) => item.skill_id === skill.skill_id)
            if (!update) return skill
            const allowed = update.allowed_tools
            return {
              ...skill,
              enabled: update.enabled,
              ...(Array.isArray(allowed) ? { tool_permissions: skill.tool_permissions.map((tool) => ({ ...tool, enabled: allowed.includes(tool.name) })) } : {}),
            }
          })
          return json({ status: 'success', agent_id: 'agent_cuan', skills, total: skills.length })
        }
        if (url === '/api/v1/agents/agent_cuan/provider') return json({ status: 'success', provider: 'default' })
        if (url === '/api/v1/agents/agent_cuan/model-config') return json({
          status: 'success', agent_id: 'agent_cuan', name: '@cuan', model_id: 'gemini-4-neon',
          fallback_model_id: '', temperature: 0.7, token_budget: 8192, system_prompt: '', role: '', supported_models: [],
        })
        if (url.startsWith('/api/v1/agents/models')) return json({ status: 'success', models: [] })
        if (url.startsWith('/api/v1/ai/providers')) return json({ status: 'success', providers: [] })
        if (url === '/' || url.startsWith('/?')) {
          res.setHeader('Content-Type', 'text/html')
          res.end(await vite.transformIndexHtml(url,
            `<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"><style>${compiledCss}</style></head><body class="bg-background text-foreground"><div id="root"></div><script type="module" src="/__agent_tool_permissions_entry.jsx"></script></body></html>`))
          return
        }
        next()
      })
    },
  }],
})

const checks = []
function check(name, ok, detail = '') {
  checks.push({ name, ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ` — ${detail}` : ''}`)
}

await server.listen()
const origin = server.resolvedUrls.local[0]
let browser
try {
  browser = await chromium.launch({ headless: true, executablePath: process.env.CUAN_CHROMIUM_EXECUTABLE || undefined, args: ['--no-sandbox', '--disable-setuid-sandbox'] })
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } })
  await page.addInitScript(() => {
    localStorage.setItem('cuan-language', 'id')
    localStorage.setItem('cuan-theme', 'light')
  })
  await page.goto(origin, { waitUntil: 'networkidle' })
  await page.getByTestId('agent-skills-section').waitFor({ state: 'visible' })
  await page.getByText('Community MCP Tools', { exact: true }).waitFor({ state: 'visible' })
  await page.getByText('Community Workflow', { exact: true }).waitFor({ state: 'visible' })
  check('The real agent skills section shows the generic connector and its linked community skill', true)
  const disclosure = page.getByText(/Izin per alat/)
  check('Only the connector row owns a per-tool permission summary', await disclosure.count() === 1 && (await disclosure.innerText()).includes('2/2'))
  await disclosure.click()
  const readSwitch = page.getByRole('switch', { name: /Izinkan check_user_access/ })
  const writeSwitch = page.getByRole('switch', { name: /Izinkan grant_user_access/ })
  check('Read and write tool permissions are visible', await readSwitch.isVisible() && await writeSwitch.isVisible())
  await writeSwitch.locator('xpath=ancestor::label').click({ position: { x: 8, y: 20 } })
  await page.waitForFunction(() => document.querySelector('[aria-label="Izinkan grant_user_access"]')?.getAttribute('aria-checked') === 'false')
  check('Disabling a write action leaves read access enabled',
    await readSwitch.getAttribute('aria-checked') === 'true' && await writeSwitch.getAttribute('aria-checked') === 'false')
  check('The API receives the exact allowlist on the connector skill row',
    permissionCalls.length === 1 && permissionCalls[0].skills?.[0]?.skill_id === 'skill_community-mcp' && JSON.stringify(permissionCalls[0].skills?.[0]?.allowed_tools) === '["check_user_access"]',
    JSON.stringify(permissionCalls))
  await writeSwitch.scrollIntoViewIfNeeded()
  await page.screenshot({ path: path.join(outputDir, 'agent-tool-permissions-desktop-1440.png'), fullPage: false })

  await page.setViewportSize({ width: 390, height: 844 })
  await writeSwitch.scrollIntoViewIfNeeded()
  check('The tool control is inside the mobile viewport before capture',
    (await writeSwitch.boundingBox()).y >= 0 && (await writeSwitch.boundingBox()).y < 844)
  await page.screenshot({ path: path.join(outputDir, 'agent-tool-permissions-mobile-390.png'), fullPage: false })
  check('The modal and permission state remain visible at mobile width',
    await page.getByTestId('agent-skills-section').isVisible() && await writeSwitch.isVisible())
  console.log(`Screenshots saved in ${outputDir}`)
} finally {
  if (browser) await browser.close()
  server.httpServer.closeAllConnections()
  await server.close()
}

if (checks.some((result) => !result.ok)) process.exitCode = 1
