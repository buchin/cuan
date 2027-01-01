import fs from 'node:fs/promises'
import path from 'node:path'
import assert from 'node:assert/strict'
import { createServer } from 'vite'
import { chromiumLaunchOptions, loadChromium } from './lib/playwright.mjs'

const output = process.argv[2]
assert.ok(output, 'Pass an output directory for screenshots')
await fs.mkdir(output, { recursive: true, mode: 0o700 })
const projects = [
  { id: 'proj_a', name: 'project-a', default_branch: 'dev' },
  { id: 'proj_b', name: 'project-b', default_branch: 'main' },
]
const requests = new Map()
const commits = (id) => ({
  project_id: id,
  branch: id === 'proj_a' ? 'dev' : 'main',
  total: 1,
  commits: [{
    sha: id === 'proj_a' ? 'aaaaaaa111111111111111111111111111111111' : 'bbbbbbb222222222222222222222222222222222',
    short_sha: id === 'proj_a' ? 'aaaaaaa' : 'bbbbbbb',
    author_name: 'Fixture', author_email: 'fixture@example.test',
    date: new Date().toISOString(), relative_date: 'Baru saja',
    message: id === 'proj_a' ? 'commit project A' : 'commit project B terbaru',
  }],
})
const entry = `import React, {useState} from 'react';
import {createRoot} from 'react-dom/client';
import {BrowserRouter} from 'react-router-dom';
import {LanguageProvider} from '/src/context/LanguageContext.tsx';
import {AuthProvider} from '/src/context/AuthContext.tsx';
import {ProjectActivityView} from '/src/features/projects/ProjectActivityView.tsx';
import '/src/index.css';
const projects = ${JSON.stringify(projects)};
function AppFixture() {
 const [index, setIndex] = useState(0);
 return React.createElement('div', {style:{height:'100dvh'}},
   React.createElement('button', {onClick:()=>setIndex(i=>1-i), 'data-testid':'switch-project'}, 'Switch project'),
   React.createElement(ProjectActivityView, {key:projects[index].id, project:projects[index]}));
}
createRoot(document.getElementById('root')).render(React.createElement(BrowserRouter,null,
 React.createElement(LanguageProvider,null,React.createElement(AuthProvider,null,React.createElement(AppFixture)))));
`
const webRoot = path.resolve('web')
process.chdir(webRoot)
const server = await createServer({
  root: webRoot,
  cacheDir: path.join(path.resolve(output), 'vite-cache'),
  server: { host: '127.0.0.1', port: 0 },
  plugins: [{
    name: 'project-activity-transition-fixture', enforce: 'pre',
    resolveId(id) { return id === '/__entry.jsx' ? '\0activity-transition-entry.jsx' : null },
    load(id) { return id === '\0activity-transition-entry.jsx' ? entry : null },
    configureServer(server) {
      server.middlewares.use(async (req, res, next) => {
        if (req.url.startsWith('/activity-fixture')) {
          res.setHeader('Content-Type', 'text/html')
          res.end(await server.transformIndexHtml(req.url, '<html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body class="dark"><div id="root"></div><script type="module" src="/__entry.jsx"></script></body></html>'))
          return
        }
        const match = req.url.match(/\/api\/v1\/projects\/(proj_[ab])\/git-log/)
        if (match) {
          const id = match[1]
          const count = (requests.get(id) || 0) + 1
          requests.set(id, count)
          const body = commits(id)
          // Hold the first project's initial response until after project B is active.
          if (id === 'proj_a' && count === 1) await new Promise((resolve) => setTimeout(resolve, 900))
          // Keep one project B refresh response slower than the following focus refresh.
          if (id === 'proj_b') {
            body.commits[0].message = `commit project B response ${count}`
            if (count % 2 === 0) await new Promise((resolve) => setTimeout(resolve, 900))
          }
          res.setHeader('Content-Type', 'application/json')
          res.end(JSON.stringify(body))
          return
        }
        if (/\/api\/v1\/projects\/proj_[ab]\/deployments/.test(req.url)) {
          res.setHeader('Content-Type', 'application/json')
          res.end(JSON.stringify({ live_sha: null, deployments: [], total: 0 }))
          return
        }
        if (/\/api\/v1\/projects\/proj_[ab]\/commits\//.test(req.url)) {
          const sha = decodeURIComponent(req.url.split('/').pop())
          res.setHeader('Content-Type', 'application/json')
          res.end(JSON.stringify({
            sha, short_sha: sha.slice(0, 7), author_name: 'Fixture', author_email: 'fixture@example.test',
            date: new Date().toISOString(), relative_date: 'Baru saja', message: `detail ${sha.slice(0, 7)}`,
            files: [], patch_preview: '', stats_summary: '1 file changed',
          }))
          return
        }
        next()
      })
    },
  }],
})
await server.listen()
const origin = server.resolvedUrls.local[0]
const browser = await loadChromium().launch(chromiumLaunchOptions())
try {
  for (const width of [1440, 390]) {
    const context = await browser.newContext({ viewport: { width, height: width === 390 ? 844 : 900 }, hasTouch: width === 390 })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan-theme', 'dark')
      localStorage.setItem('cuan_token', 'isolated-fixture')
    })
    const page = await context.newPage()
    await page.goto(new URL('/activity-fixture', origin).href, { waitUntil: 'domcontentloaded' })
    await page.getByTestId('switch-project').waitFor({ state: 'visible' })
    await page.getByTestId('switch-project').click()
    await page.getByText('commit project B response').waitFor({ state: 'visible' })
    assert.equal(await page.getByText('commit project A').count(), 0, 'Late project A log must not appear under project B')
    assert.ok((await page.locator('body').innerText()).includes('main'), 'Project B default branch must be selected')
    assert.ok(requests.has('proj_b'), 'Project B log request must be sent')

    // Trigger an overlapping silent focus reload while the manual refresh is pending.
    await page.getByRole('button', { name: 'Muat ulang' }).click()
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    await page.waitForTimeout(100)
    const latestMessage = `commit project B response ${requests.get('proj_b')}`
    await page.getByText(latestMessage).waitFor({ state: 'visible' })
    await new Promise((resolve) => setTimeout(resolve, 1000))
    assert.equal(await page.getByText(latestMessage).count(), 1, 'Newest refresh response must remain visible after the slower response finishes')

    await page.getByText(latestMessage).click()
    await page.getByText('Commit bbbbbbb').waitFor({ state: 'visible' })
    await page.getByTestId('switch-project').evaluate((button) => button.click())
    await page.getByText('commit project A').waitFor({ state: 'visible' })
    assert.equal(await page.getByText('commit project B response').count(), 0, 'Project B data must clear after switching back')
    assert.equal(await page.getByText('Commit bbbbbbb').count(), 0, 'Project B commit detail must close after switching projects')
    assert.ok((await page.locator('body').innerText()).includes('dev'), 'Project A default branch must be restored')

    const screenshot = path.join(output, width === 390 ? 'activity-transitions-mobile-390.png' : 'activity-transitions-desktop-1440.png')
    await page.screenshot({ path: screenshot })
    console.log(`Saved screenshot: ${screenshot}`)
    await context.close()
  }
  console.log('PASS: delayed project switch and overlapping refresh responses remain scoped to the active project')
} finally {
  await browser.close()
  await server.close()
}
