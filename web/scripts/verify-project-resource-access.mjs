import assert from 'node:assert/strict'
import fs from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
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
import React from 'react'; import { createRoot } from 'react-dom/client';
import { ThemeProvider } from '/src/context/ThemeContext';
import { LanguageProvider } from '/src/context/LanguageContext';
import { ProjectResourceAccess } from '/src/features/settings/ProjectResourceAccess';
import '/src/index.css';
const resources = [
  { id: 'secret:PROJECT_TOKEN', category: 'secret', name: 'PROJECT_TOKEN', summary: 'Credential stored for this project', access_mode: 'approval', risk: 'sensitive_credential', authorized: false },
  { id: 'tool:dns_list', category: 'tool', name: 'dns_list', summary: 'List DNS records', access_mode: 'pull', risk: 'external_action', authorized: true },
  { id: 'context:release-guide', category: 'context', name: 'Release guide', summary: 'Project release guidance', access_mode: 'auto', risk: 'read_only', authorized: true, legacy_compatibility: true },
];
createRoot(document.getElementById('root')).render(<ThemeProvider><LanguageProvider><main className="page-content mx-auto max-w-2xl px-4 py-5 sm:px-5"><ProjectResourceAccess resources={resources} loaded busy={false} loadError="" onModeChange={async () => {}} /></main></LanguageProvider></ThemeProvider>);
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
    await context.addInitScript(() => localStorage.setItem('cuan-language', 'id'))
    const page = await context.newPage()
    const pageErrors = []
    page.on('pageerror', error => pageErrors.push(error.message))
    await page.goto(`http://127.0.0.1:${address.port}/${path.basename(fixture)}/index.html`)
    await page.getByRole('heading', { name: 'Akses & bahan' }).waitFor()
    assert.equal(await page.getByRole('combobox').count(), 2, 'Tool and context access controls must be visible')
    assert.equal(await page.getByText('PROJECT_TOKEN', { exact: true }).count(), 1, 'Credential metadata must be visible')
    assert.equal(await page.getByText('Lingkungan task lama').count(), 1, 'Legacy secret path must be labeled accurately')
    assert.equal(await page.getByText('Akses lama').count(), 1, 'Unconfigured tools or context must retain a visible legacy label')
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, `Project resource view overflowed at ${width}px`)
    await page.screenshot({ path: path.join(output, `project-access-${width}.png`), fullPage: true })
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
