import fs from 'node:fs/promises'
import path from 'node:path'
import assert from 'node:assert/strict'
import { createServer } from 'vite'
import { chromiumLaunchOptions, loadChromium } from './lib/playwright.mjs'

const chromium = loadChromium()
const output = process.argv[2] || process.env.CUAN_TASK_ARTIFACTS_DIR
if (!output) throw Error('Supply an output directory')
await fs.mkdir(output, { recursive: true, mode: 0o700 })

const projects = [
  {
    id: 'proj_1',
    name: 'barukopi.id',
    repo_url: '',
    project_type: 'custom',
    task_progress: { total: 0, done: 0 },
    created_at: new Date(Date.now() - 3600000 * 3).toISOString(),
    updated_at: new Date(Date.now() - 3600000 * 3).toISOString(),
    is_archived: false,
  },
  {
    id: 'proj_2',
    name: 'cuan-landing',
    repo_url: 'https://github.com/buchin/cuan-landing',
    project_type: 'custom',
    task_progress: { total: 1, done: 1 },
    created_at: new Date(Date.now() - 600000).toISOString(),
    updated_at: new Date(Date.now() - 600000).toISOString(),
    is_archived: false,
  },
  {
    id: 'proj_3',
    name: 'reuploadr',
    repo_url: 'https://github.com/buchin/reuploadr',
    project_type: 'custom',
    task_progress: { total: 2, done: 2 },
    created_at: new Date(Date.now() - 3600000 * 2).toISOString(),
    updated_at: new Date(Date.now() - 3600000 * 2).toISOString(),
    is_archived: false,
  },
  {
    id: 'proj_4',
    name: 'laravel-mcp-bridge',
    repo_url: 'https://github.com/buchin/laravel-mcp-bridge',
    project_type: 'custom',
    task_progress: { total: 0, done: 0 },
    created_at: new Date(Date.now() - 3600000 * 4).toISOString(),
    updated_at: new Date(Date.now() - 3600000 * 4).toISOString(),
    is_archived: false,
  },
  {
    id: 'proj_5',
    name: 'dracin',
    repo_url: 'https://github.com/buchin/dracin',
    project_type: 'custom',
    task_progress: { total: 3, done: 3 },
    created_at: new Date(Date.now() - 3600000 * 5).toISOString(),
    updated_at: new Date(Date.now() - 3600000 * 5).toISOString(),
    is_archived: false,
  },
  {
    id: 'proj_6',
    name: 'nerd',
    repo_url: 'https://github.com/buchin/nerd',
    project_type: 'custom',
    task_progress: { total: 1, done: 1 },
    created_at: new Date(Date.now() - 3600000 * 6).toISOString(),
    updated_at: new Date(Date.now() - 3600000 * 6).toISOString(),
    is_archived: false,
  },
  {
    id: 'proj_7',
    name: 'dojo',
    repo_url: 'https://github.com/buchin/dojo',
    project_type: 'custom',
    task_progress: { total: 5, done: 2, active: 1 },
    created_at: new Date(Date.now() - 3600000 * 8).toISOString(),
    updated_at: new Date(Date.now() - 3600000 * 8).toISOString(),
    metadata: { cuan_settings: { goal: 'Dojo platform for digital goods, member...' } },
    is_archived: false,
  },
  {
    id: 'proj_8',
    name: 'archived-notes',
    repo_url: '',
    project_type: 'custom',
    task_progress: { total: 0, done: 0 },
    created_at: new Date(Date.now() - 3600000 * 12).toISOString(),
    updated_at: new Date(Date.now() - 3600000 * 12).toISOString(),
    is_archived: true,
  },
]

const entry = `import React from 'react';
import {createRoot} from 'react-dom/client';
import {BrowserRouter} from 'react-router-dom';
import {LanguageProvider} from '/src/context/LanguageContext.tsx';
import {AuthProvider} from '/src/context/AuthContext.tsx';
import {AppShell} from '/src/components/layout/AppShell.tsx';
import {ProjectsWorkspace} from '/src/features/projects/ProjectsWorkspace.tsx';
import '/src/index.css';

const projects = ${JSON.stringify(projects)};
const noop = () => {};

function AppFixture() {
  return React.createElement(AppShell, {
    currentTab: 'projects',
    onSelectTab: noop,
    contentHeader: true,
    projectWorkspace: true,
  }, React.createElement(ProjectsWorkspace, {
    projects,
    loading: false,
    error: '',
    onRetry: noop,
  }));
}

createRoot(document.getElementById('root')).render(
  React.createElement(BrowserRouter, null,
    React.createElement(LanguageProvider, null,
      React.createElement(AuthProvider, null,
        React.createElement(AppFixture)
      )
    )
  )
);
`

// Second isolated entry rendering the real activity view directly: the
// workspace list fixture never passes a selected project prop, so the
// detail pane (and its branch pill) cannot be reached through it.
const activityEntry = `import React from 'react';
import {createRoot} from 'react-dom/client';
import {BrowserRouter} from 'react-router-dom';
import {LanguageProvider} from '/src/context/LanguageContext.tsx';
import {AuthProvider} from '/src/context/AuthContext.tsx';
import {ProjectActivityView} from '/src/features/projects/ProjectActivityView.tsx';
import '/src/index.css';

function AppFixture() {
  return React.createElement('div', { style: { height: '100dvh' } },
    React.createElement(ProjectActivityView, {
      project: { id: 'proj_2', name: 'cuan-landing', default_branch: 'dev' },
    }));
}

createRoot(document.getElementById('root')).render(
  React.createElement(BrowserRouter, null,
    React.createElement(LanguageProvider, null,
      React.createElement(AuthProvider, null,
        React.createElement(AppFixture)
      )
    )
  )
);
`

// Render the real deployment settings drawer and exercise the explicit,
// on-demand reveal flow. Routine history data deliberately has no secret.
const deploymentsEntry = `import React from 'react';
import {createRoot} from 'react-dom/client';
import {BrowserRouter} from 'react-router-dom';
import {LanguageProvider} from '/src/context/LanguageContext.tsx';
import {AuthProvider} from '/src/context/AuthContext.tsx';
import {ProjectDeploymentsView} from '/src/features/projects/ProjectDeploymentsView.tsx';
import '/src/index.css';

function AppFixture() {
  return React.createElement('div', { style: { height: '100dvh' } },
    React.createElement(ProjectDeploymentsView, {
      project: { id: 'proj_deployments_fixture', name: 'dojo', default_branch: 'dev' },
    }));
}

createRoot(document.getElementById('root')).render(
  React.createElement(BrowserRouter, null,
    React.createElement(LanguageProvider, null,
      React.createElement(AuthProvider, null,
        React.createElement(AppFixture)
      )
    )
  )
);
`

const webRoot = path.resolve('web')
process.chdir(webRoot)
const server = await createServer({
  root: webRoot,
  envDir: path.resolve(output),
  cacheDir: path.join(path.resolve(output), 'vite-projects-cache'),
  server: { host: '127.0.0.1', port: 0 },
  plugins: [{
    name: 'projects-fixture',
    enforce: 'pre',
    resolveId(id) {
      if (id === '/__projects_entry.jsx') return '\0projects-fixture-entry.jsx'
      if (id === '/__activity_entry.jsx') return '\0activity-fixture-entry.jsx'
      if (id === '/__deployments_entry.jsx') return '\0deployments-fixture-entry.jsx'
    },
    load(id) {
      if (id === '\0projects-fixture-entry.jsx') return entry
      if (id === '\0activity-fixture-entry.jsx') return activityEntry
      if (id === '\0deployments-fixture-entry.jsx') return deploymentsEntry
    },
    configureServer(server) {
      server.middlewares.use(async (req, res, next) => {
        if (req.url.startsWith('/projects') || req.url.startsWith('/activity-fixture') || req.url.startsWith('/deployments-fixture')) {
          const script = req.url.startsWith('/activity-fixture') ? '/__activity_entry.jsx' : req.url.startsWith('/deployments-fixture') ? '/__deployments_entry.jsx' : '/__projects_entry.jsx'
          res.setHeader('Content-Type', 'text/html')
          res.end(await server.transformIndexHtml(req.url, `<html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body class="dark"><div id="root"></div><script type="module" src="${script}"></script></body></html>`))
        } else next()
      })
    }
  }]
})

await server.listen()
const origin = server.resolvedUrls.local[0]
let browser

try {
  for (const width of [390, 1440]) {
    browser = await chromium.launch(chromiumLaunchOptions())
    const context = await browser.newContext({
      viewport: { width, height: width === 390 ? 844 : 900 },
      hasTouch: width === 390,
    })
    await context.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan-theme', 'dark')
      localStorage.setItem('cuan_token', 'isolated-fixture')
    })
    const page = await context.newPage()
    const errors = []
    page.on('pageerror', err => errors.push(err.stack || err.message))

    await page.goto(new URL('/projects', origin).href, { waitUntil: 'domcontentloaded' })
    await page.waitForSelector('[data-project-row]', { state: 'visible' })

    const rows = page.locator('[data-project-row]')
    const rowCount = await rows.count()
    assert.equal(rowCount, 7, 'Expected 7 project rows')
    const visibleCount = page.getByTestId('visible-project-count')
    assert.equal(await visibleCount.innerText(), '7 project', 'Count must be visible before searching')
    const sort = page.getByRole('combobox', { name: 'Urutkan project' })
    const projectNames = async () => rows.locator('.project-list-row').evaluateAll(items => items.map(item => item.innerText.split('\n')[0]))
    assert.equal(await sort.inputValue(), 'active', 'Most active must remain the default sort')
    assert.deepEqual(await projectNames(), ['dojo', 'cuan-landing', 'reuploadr', 'barukopi.id', 'laravel-mcp-bridge', 'dracin', 'nerd'], 'Default sort must prioritize active work, then recency and name')
    await sort.selectOption('updated')
    assert.deepEqual(await projectNames(), ['cuan-landing', 'reuploadr', 'barukopi.id', 'laravel-mcp-bridge', 'dracin', 'nerd', 'dojo'], 'Updated sort must order by update time and then name')
    await sort.selectOption('name')
    assert.deepEqual(await projectNames(), ['barukopi.id', 'cuan-landing', 'dojo', 'dracin', 'laravel-mcp-bridge', 'nerd', 'reuploadr'], 'Name sort must order all projects A–Z')
    await sort.selectOption('active')

    // 1. Verify no repetitive 'GitHub terhubung' or 'GitHub connected'
    const fullText = await page.locator('aside[aria-label="Daftar project"]').innerText()
    assert.ok(!fullText.includes('GitHub terhubung'), 'Must cut repetitive "GitHub terhubung"')
    assert.ok(!fullText.includes('GitHub connected'), 'Must cut repetitive "GitHub connected"')
    assert.ok(!fullText.includes('No repository needed'), 'Must cut repetitive "No repository needed"')

    // 2. Verify alignment: all project title text elements must have the EXACT SAME x position
    const titleXs = []
    for (let i = 0; i < rowCount; i++) {
      const row = rows.nth(i)
      const titleEl = row.locator('.project-list-row [data-list-row-content] span.truncate').first()
      const box = await titleEl.boundingBox()
      assert.ok(box, `Title element box must exist for row ${i}`)
      titleXs.push(Math.round(box.x))
    }
    const firstX = titleXs[0]
    for (let i = 1; i < titleXs.length; i++) {
      assert.equal(
        titleXs[i],
        firstX,
        `Row ${i} title X (${titleXs[i]}) does not match Row 0 title X (${firstX}). Names must be perfectly aligned straight left!`
      )
    }

    // 3. Verify consistent second line: concise Indonesian relative timestamp without "Diperbarui" prefix or truncation
    for (let i = 0; i < rowCount; i++) {
      const row = rows.nth(i)
      const descEl = row.locator('.project-list-row [data-list-row-content] span.text-xs.text-muted-foreground').first()
      const descText = await descEl.innerText()
      console.log(`Row ${i} description: "${descText}"`)
      assert.ok(
        descText === 'Baru saja' || /\d+\s+(mnt|jam|hari)\s+lalu$/.test(descText),
        `Row ${i} description ("${descText}") must be a concise Indonesian relative timestamp`
      )
    }

    // 4. Verify ProjectIcon: no heavy bg-muted class
    const icons = page.locator('.project-list-row [role="img"]')
    for (let i = 0; i < rowCount; i++) {
      const classAttr = await icons.nth(i).getAttribute('class')
      assert.ok(!classAttr.includes('bg-muted'), `Icon at row ${i} must not have heavy "bg-muted"`)
    }

    // Capture default collapsed screenshot
    const screenshotName = width === 390 ? 'project-list-sort-count-mobile-390.png' : 'project-list-sort-count-desktop-1440.png'
    const screenshotPath = path.join(output, screenshotName)
    await page.screenshot({ path: screenshotPath })
    console.log(`Saved screenshot: ${screenshotPath}`)

    // 5. Verify collapsible search toggle, inner clear button, and Esc close behavior
    const searchToggle = page.locator('aside[aria-label="Daftar project"] button[aria-controls="projects-search-toolbar"]')
    assert.equal(await searchToggle.count(), 1, 'Projects header must render Search toggle button')
    assert.equal(await searchToggle.getAttribute('aria-expanded'), 'false', 'Search must be collapsed by default')
    assert.equal(await page.locator('#projects-search-toolbar').count(), 0, 'Search toolbar must not be rendered when collapsed')

    // Open search via header toggle
    await searchToggle.click()
    assert.equal(await searchToggle.getAttribute('aria-expanded'), 'true', 'Search toggle must set aria-expanded=true when open')
    const searchInput = page.locator('#projects-search-toolbar input')
    await searchInput.waitFor({ state: 'visible' })
    assert.equal(await page.locator('#projects-search-toolbar button').count(), 0, 'Must not render redundant outer close or clear button when input is empty')

    // Type query -> filters rows and shows inner clear button
    await searchInput.fill('dojo')
    assert.equal(await page.locator('[data-project-row]').count(), 1, 'Typing "dojo" must filter to 1 project')
    assert.equal(await visibleCount.innerText(), '1 project', 'Count must follow the search filter')
    const innerClearBtn = page.locator('#projects-search-toolbar [data-list-search] button')
    assert.equal(await innerClearBtn.count(), 1, 'Inner clear button must appear inside input when text is entered')

    // Capture search-open screenshot
    const searchOpenName = width === 390 ? 'projects-search-open-mobile-390.png' : 'projects-search-open-desktop-1440.png'
    const searchOpenPath = path.join(output, searchOpenName)
    await page.screenshot({ path: searchOpenPath })
    console.log(`Saved screenshot: ${searchOpenPath}`)

    // Clear query via inner clear button -> restores all 7 rows and hides clear button
    await innerClearBtn.click()
    assert.equal(await searchInput.inputValue(), '', 'Inner clear button must clear search input')
    assert.equal(await page.locator('[data-project-row]').count(), 7, 'Clearing search must restore all 7 projects')
    assert.equal(await visibleCount.innerText(), '7 project', 'Clearing search must restore the full active count')
    assert.equal(await innerClearBtn.count(), 0, 'Inner clear button must hide when input is empty')

    // Tab filtering and the visible count must include archived projects only on the archive tab.
    await page.getByRole('tab', { name: /Arsip/ }).click()
    assert.equal(await page.locator('[data-project-row]').count(), 1, 'Archive tab must show the archived project')
    assert.equal(await visibleCount.innerText(), '1 project', 'Count must follow the archive tab')
    assert.equal((await rows.first().innerText()).split('\n')[0], 'archived-notes')
    await page.getByRole('tab', { name: /Aktif/ }).click()
    assert.equal(await visibleCount.innerText(), '7 project', 'Active tab must restore the active count')

    // Type query again and press Escape -> closes toolbar, keeps consistent filtered list, keeps active dot indicator
    await searchInput.fill('dojo')
    assert.equal(await page.locator('[data-project-row]').count(), 1, 'Typing "dojo" again must filter to 1 project')
    await searchInput.press('Escape')
    assert.equal(await searchToggle.getAttribute('aria-expanded'), 'false', 'Pressing Escape must close search toolbar')
    assert.equal(await page.locator('#projects-search-toolbar').count(), 0, 'Search toolbar must unmount after Escape')
    assert.equal(await page.locator('[data-project-row]').count(), 1, 'Filtered list must remain consistent when search bar is closed')
    assert.equal(await searchToggle.locator('span.bg-primary').count(), 1, 'Search toggle must keep active dot indicator when filter is active')

    // Reopen and clear, then close via toggle button
    await searchToggle.click()
    await page.locator('#projects-search-toolbar [data-list-search] button').click()
    await searchToggle.click()
    assert.equal(await searchToggle.getAttribute('aria-expanded'), 'false', 'Clicking search toggle must close search toolbar')
    assert.equal(await page.locator('[data-project-row]').count(), 7, 'All 7 projects restored after clearing and closing')
    assert.equal(await searchToggle.locator('span.bg-primary').count(), 0, 'Active dot indicator must disappear when query is empty')

    // 6. Activity branch pill must humanize internal workspace branch names.
    // The git-log API legitimately returns the machine name
    // (cuan/terminal-proj_<hash>); the UI must show a plain label instead of
    // leaking the raw internal branch to non-technical users.
    await page.route('**/api/v1/projects/*/git-log*', async (route) => {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          project_id: 'proj_2',
          branch: 'cuan/terminal-proj_4978b0b914eaaf0d588df037977fb652',
          total: 1,
          commits: [{
            sha: 'e8c0eca6174bf1b90a023c9aeb4b384ec64fe7f6',
            short_sha: 'e8c0eca6',
            message: 'Stop project-terminal orphan processes from saturating the host',
            author_name: 'Cuan Dev',
            date: new Date().toISOString(),
            relative_date: 'Baru saja',
          }],
        }),
      })
    })
    await page.route('**/api/v1/projects/*/deployments*', async (route) => {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          live_sha: 'e8c0eca6174bf1b90a023c9aeb4b384ec64fe7f6',
          deployments: [],
          total: 0,
          branch: 'dev',
        }),
      })
    })
    const revealSecret = 'fixture-signing-secret-never-from-history'
    let revealRequests = 0
    await page.route('**/api/v1/projects/*/deployment-webhook-secret/reveal', async (route) => {
      revealRequests++
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ webhook_secret: revealSecret }),
      })
    })
    await page.goto(new URL('/deployments-fixture', origin).href, { waitUntil: 'domcontentloaded' })
    await page.waitForSelector('#deployments-webhook-btn', { state: 'visible' })
    await page.locator('#deployments-webhook-btn').click()
    await page.locator('#deployment-webhook-secret-reveal').waitFor({ state: 'visible' })
    const secretInput = page.locator('[data-testid="deployment-webhook-secret"]')
    assert.equal(await secretInput.inputValue(), '', 'Signing secret must be empty before explicit reveal')
    assert.equal(revealRequests, 0, 'Opening settings must not request the signing secret')
    assert.equal(await secretInput.getAttribute('placeholder'), 'Tampilkan untuk melihat kunci penandatanganan', 'Fixture must show the reveal guidance')
    await secretInput.scrollIntoViewIfNeeded()
    const deploymentName = width === 390 ? 'project-deployments-secret-hidden-mobile-390.png' : 'project-deployments-secret-hidden-desktop-1440.png'
    const deploymentPath = path.join(output, deploymentName)
    await page.screenshot({ path: deploymentPath })
    console.log(`Saved screenshot: ${deploymentPath}`)

    await page.locator('#deployment-webhook-secret-reveal').click()
    await page.waitForFunction((expected) => document.querySelector('[data-testid="deployment-webhook-secret"]')?.value === expected, revealSecret)
    assert.equal(revealRequests, 1, 'Explicit reveal must request the secret exactly once')
    const hideButton = page.getByRole('button', { name: 'Sembunyikan' }).last()
    await hideButton.waitFor({ state: 'visible' })
    assert.equal(await secretInput.inputValue(), revealSecret, 'Explicit reveal must show the returned signing secret')
    const shownName = width === 390 ? 'project-deployments-secret-shown-mobile-390.png' : 'project-deployments-secret-shown-desktop-1440.png'
    const shownPath = path.join(output, shownName)
    await page.screenshot({ path: shownPath })
    console.log(`Saved screenshot: ${shownPath}`)
    await hideButton.click()
    assert.equal(await secretInput.inputValue(), '', 'Hide must clear the secret from the drawer')
    assert.equal(revealRequests, 1, 'Hide must not trigger another request')

    await page.goto(new URL('/activity-fixture', origin).href, { waitUntil: 'domcontentloaded' })
    await page.waitForSelector('text=Terminal project', { state: 'visible' })
    const activityText = await page.locator('body').innerText()
    assert.ok(!activityText.includes('cuan/terminal-proj_'), 'Activity branch pill must not leak the raw internal branch name')
    assert.ok(activityText.includes('Stop project-terminal orphan'), 'Mocked commit must render in the activity list')
    const activityName = width === 390 ? 'project-activity-branch-mobile-390.png' : 'project-activity-branch-desktop-1440.png'
    const activityPath = path.join(output, activityName)
    await page.screenshot({ path: activityPath })
    console.log(`Saved screenshot: ${activityPath}`)

    await context.close()
    await browser.close()
    browser = null
  }
  console.log('PASS: Project list, activity branch and explicit deployment-secret reveal verified successfully!')
} finally {
  if (browser) await browser.close()
  await server.close()
}
