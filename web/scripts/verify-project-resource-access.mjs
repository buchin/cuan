import assert from 'node:assert/strict'
import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import { chromiumLaunchOptions, loadChromium } from './lib/playwright.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
process.chdir(root)
const output = path.resolve(process.argv[2] || '')
if (!process.argv[2]) throw new Error('Provide a private UI output directory')
await fs.mkdir(output, { recursive: true })
const fixture = await fs.mkdtemp(path.join(root, '.project-resource-access-'))
await fs.writeFile(path.join(fixture, 'index.html'), '<div id="root"></div><script type="module" src="./fixture.tsx"></script>')
await fs.writeFile(path.join(fixture, 'fixture.tsx'), `
import React from 'react'; import { createRoot } from 'react-dom/client'; import { BrowserRouter } from 'react-router-dom';
import { ThemeProvider } from '/src/context/ThemeContext';
import { LanguageProvider } from '/src/context/LanguageContext';
import { ProjectResourceAccess } from '/src/features/settings/ProjectResourceAccess';
import '/src/index.css';
const resources = [
  { id: 'secret:CF_API_TOKEN', category: 'secret', name: 'CF_API_TOKEN', summary: 'Shared credential stored in Cuan (isolated from task snapshots)', scope: 'shared', access_mode: 'approval', risk: 'broad_scope_credential', risk_level: 'high', authorized: false, policy_version: 3 },
  { id: 'secret:PROJECT_TOKEN', category: 'secret', name: 'PROJECT_TOKEN', summary: 'Credential stored for this project', scope: 'project', access_mode: 'approval', risk: 'sensitive_credential', risk_level: 'medium', authorized: false, policy_version: 3 },
  { id: 'tool:dns_list', category: 'tool', name: 'dns_list', summary: 'List DNS records', scope: 'project', access_mode: 'pull', risk: 'external_action', risk_level: 'medium', authorized: true, policy_version: 3 },
  { id: 'context:release-guide', category: 'context', name: 'Release guide', summary: 'Project release guidance', scope: 'project', access_mode: 'auto', risk: 'read_only', risk_level: 'low', authorized: true, size_bytes: 1840, legacy_compatibility: true, policy_version: 3 },
  { id: 'context:taste:brand', category: 'context', name: 'Brand Taste', summary: 'Brand voice, tone, and messaging preferences', scope: 'global', access_mode: 'pull', risk: 'read_only', risk_level: 'low', authorized: true, size_bytes: 920, policy_version: 3 },
];
const promptInventory = {
  secrets_keys_bytes: 25,
  tools_bytes: 24,
  skills_bytes: 1840,
  taste_bytes: 920,
  instructions_bytes: 0,
  total_auto_bytes: 1840,
  total_pull_bytes: 944,
};
const auditEvents = [
  { event_id: 'ra_1', project_id: 'default', resource_id: 'secret:CF_API_TOKEN', category: 'secret', resource_name: 'CF_API_TOKEN', operation: 'read', decision: 'deny', reason_code: 'approval_required', requested_at: '2026-12-31T04:10:00Z' },
  { event_id: 'ra_2', project_id: 'default', resource_id: 'secret:CF_API_TOKEN', category: 'secret', resource_name: 'CF_API_TOKEN', operation: 'revoke', decision: 'deny', reason_code: 'owner_revoked', requested_at: '2026-12-31T04:05:00Z' },
];
createRoot(document.getElementById('root')).render(
  <ThemeProvider>
    <LanguageProvider>
      <BrowserRouter>
      <main className="page-content mx-auto max-w-2xl px-4 py-5 sm:px-5">
        <ProjectResourceAccess
          resources={resources}
          loaded
          busy={false}
          loadError=""
          promptInventory={promptInventory}
          auditEvents={auditEvents}
          onModeChange={async (id, mode) => { window.__resourceActions.push(['mode', id, mode]) }}
          onGrant={async (id, scope) => { window.__resourceActions.push(['grant', id, scope]) }}
          onRevoke={async (id) => { window.__resourceActions.push(['revoke', id]) }}
        />
      </main>
      </BrowserRouter>
    </LanguageProvider>
  </ThemeProvider>
);
`)
let server
let browser
try {
  console.log('Starting real-component project access fixture')
  server = await createServer({ root, configFile: path.join(root, 'vite.config.ts'), optimizeDeps: { entries: [path.join(fixture, 'index.html')] }, server: { host: '127.0.0.1', port: 0 }, logLevel: 'error' })
  await server.listen()
  const address = server.httpServer.address()
  console.log('Project access fixture server ready')
  const chromium = loadChromium()
  browser = process.env.CUAN_REMOTE_BROWSER_URL
    ? await chromium.connectOverCDP(process.env.CUAN_REMOTE_BROWSER_URL)
    : await chromium.launch(chromiumLaunchOptions())
  console.log('Project access fixture browser ready')
  for (const width of [390, 1440]) {
    const context = await browser.newContext({ viewport: { width, height: width === 390 ? 844 : 1000 }, hasTouch: width === 390 })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      window.__resourceActions = []
    })
    const page = await context.newPage()
    const pageErrors = []
    page.on('pageerror', error => pageErrors.push(error.message))
    await page.goto(`http://127.0.0.1:${address.port}/${path.basename(fixture)}/index.html`)
    await page.getByRole('heading', { name: 'Akses & bahan' }).waitFor()
    assert.equal(await page.getByRole('heading', { name: 'Kunci' }).count(), 1, 'Keys group heading must be visible')
    assert.equal(await page.getByRole('heading', { name: 'Alat' }).count(), 1, 'Tools group heading must be visible')
    assert.equal(await page.getByRole('heading', { name: 'Panduan & file' }).count(), 1, 'Guides & files group heading must be visible')
    assert.equal(await page.getByTestId('resource-add-button').count(), 1, 'Add button must be visible')
    assert.equal(await page.getByRole('combobox').count(), 5, 'All resources including credentials must have access mode controls')
    assert.equal(await page.getByText('CF_API_TOKEN', { exact: true }).count(), 1, 'Shared credential metadata must be visible')
    assert.equal(await page.getByText(/Semua project/).count(), 2, 'Shared/global scope labels must be visible')
    assert.equal(await page.getByText(/Project ini/).count(), 3, 'Project scope labels must be visible')
    assert.equal(await page.getByText(/Akses luas/).count(), 1, 'Broad-scope risk indicator must be visible')
    assert.equal(await page.getByText(/Akses lama/).count(), 1, 'Legacy compatibility label must remain visible')
    assert.equal(await page.getByTestId('prompt-footprint-summary').isVisible(), width >= 640, `Prompt footprint visibility mismatch at ${width}px`)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, `Project resource view overflowed at ${width}px`)
    await page.screenshot({ path: path.join(output, `project-access-${width}.png`), fullPage: true })

    await page.getByTestId('resource-add-button').click()
    await page.getByTestId('resource-add-secret-link').waitFor()
    const drawerSubtitleTruncated = await page.getByTestId('resource-add-drawer').evaluate(el => {
      const p = el.querySelector('header p')
      return p ? p.scrollWidth > p.clientWidth + 1 : true
    })
    assert.equal(drawerSubtitleTruncated, false, `Add drawer subtitle must not truncate at ${width}px`)
    assert.equal(await page.getByTestId('drawer-prompt-footprint').isVisible(), true, 'Prompt footprint must be accessible inside the add drawer')
    assert.equal((await page.getByTestId('resource-add-secret-link').getAttribute('href')).endsWith('#project-settings-environment'), true, 'Secret add action must open the project environment editor')
    await page.getByTestId('resource-add-category').selectOption('tool')
    assert.equal(await page.getByTestId('resource-add-tool-link').getAttribute('href'), '/settings/integrations', 'Tool add action must open integrations')
    await page.getByTestId('resource-add-category').selectOption('context')
    assert.equal((await page.getByTestId('resource-add-context-link').getAttribute('href')).endsWith('#project-instructions'), true, 'Context add action must open project instructions')
    await page.getByTestId('resource-add-mode-context:release-guide').selectOption('pull')
    await page.screenshot({ path: path.join(output, `project-access-add-${width}.png`), fullPage: true })
    await page.getByTestId('resource-add-context-link').waitFor()
    await page.keyboard.press('Escape')
    await page.getByTestId('resource-add-button').waitFor()

    // Verify SlideDrawer opens with grant, revoke, and audit history.
    await page.getByTestId('resource-row-secret:CF_API_TOKEN').click()
    await page.getByTestId('resource-revoke-button').waitFor()
    assert.equal(await page.getByTestId('resource-grant-button').count(), 1, 'Grant button must be visible in drawer')
    await page.getByTestId('resource-grant-button').click()
    await page.getByTestId('resource-revoke-button').click()
    const actions = await page.evaluate(() => window.__resourceActions)
    assert.deepEqual(actions, [
      ['mode', 'context:release-guide', 'pull'],
      ['grant', 'secret:CF_API_TOKEN', 'project'],
      ['revoke', 'secret:CF_API_TOKEN'],
    ], `Expected interactive resource actions at ${width}px`)
    assert.equal(await page.getByRole('heading', { name: 'Riwayat audit' }).count(), 1, 'Audit history heading must be visible in drawer')
    assert.equal(await page.getByText('read · deny').count(), 1, 'Structured audit event must be visible in drawer')
    await page.screenshot({ path: path.join(output, `project-access-drawer-${width}.png`), fullPage: true })
    assert.deepEqual(pageErrors, [], `Project resource view raised a browser error at ${width}px`)
    await context.close()
  }
  console.log('Project access screenshots and assertions passed at 390px and 1440px')
} finally {
  await browser?.close()
  if (server) {
    server.httpServer.closeAllConnections()
    await server.close()
  }
  await fs.rm(fixture, { recursive: true, force: true })
}
