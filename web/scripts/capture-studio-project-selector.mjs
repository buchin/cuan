// Capture StudioProjectSelector in action on desktop and mobile (light & dark mode)
import fs from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { createServer } from 'vite'

const require = createRequire(import.meta.url)
const { chromium } = require(process.env.CUAN_BROWSER_MODULE || path.join(os.homedir(), '.local/lib/node_modules/playwright'))

const webRoot = path.resolve('web')
process.chdir(webRoot)

const outputDir = path.resolve(process.env.CUAN_TASK_ARTIFACTS_DIR || process.argv[2] || 'artifacts')
await fs.mkdir(outputDir, { recursive: true, mode: 0o700 })

const projects = [
  {
    id: 'proj-cuan',
    name: 'cuan',
    default_branch: 'main',
    git_remote: 'github.com/cuan/cuan',
    clone_status: 'synced',
    task_progress: { total: 12, completed: 8 },
  },
  {
    id: 'proj-cuan-landing',
    name: 'cuan-landing',
    default_branch: 'main',
    git_remote: 'github.com/cuan/cuan-landing',
    clone_status: 'synced',
    task_progress: { total: 4, completed: 4 },
  },
  {
    id: 'proj-cuan-docs',
    name: 'cuan-docs',
    default_branch: 'main',
    git_remote: 'github.com/cuan/cuan-docs',
    clone_status: 'connected',
    task_progress: { total: 1, completed: 0 },
  },
  {
    id: 'default',
    name: 'Default',
    default_branch: 'main',
    is_archived: true,
  },
]

const agents = [
  {
    id: 'agent_cuan',
    name: '@cuan',
    status: 'idle',
    enabled: true,
    harness: 'codex',
    provider: 'codex',
    supports_vision: true,
  },
]

const entry = `import React from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import { ThemeProvider } from '/src/context/ThemeContext.tsx';
import { LanguageProvider } from '/src/context/LanguageContext.tsx';
import { AuthProvider } from '/src/context/AuthContext.tsx';
import { AppShell } from '/src/components/layout/AppShell.tsx';
import { StudioView } from '/src/features/inbox/StudioView.tsx';
import '/src/index.css';

const projects = ${JSON.stringify(projects)};
const agents = ${JSON.stringify(agents)};
const noop = () => {};

function App() {
  return React.createElement(
    BrowserRouter,
    null,
    React.createElement(
      ThemeProvider,
      null,
      React.createElement(
        LanguageProvider,
        null,
        React.createElement(
          AuthProvider,
          null,
          React.createElement(
            'div',
            { className: 'flex h-screen w-full flex-col bg-background text-foreground' },
            React.createElement(
              AppShell,
              { currentTab: 'studio', onSelectTab: noop },
              React.createElement(
                'div',
                { className: 'flex-1 overflow-y-auto' },
                React.createElement(StudioView, {
                  onAccepted: noop,
                  onRetrySetup: noop,
                  onCreateProject: noop,
                  checkRuntime: false,
                  autoFocus: false,
                  projects: projects,
                  agentSetup: 'ready',
                  hasProject: true,
                  firstGoal: false,
                })
              )
            )
          )
        )
      )
    )
  );
}

createRoot(document.getElementById('root')).render(React.createElement(App));
`

const server = await createServer({
  root: webRoot,
  server: { host: '127.0.0.1', port: 0 },
  plugins: [
    {
      name: 'studio-fixture',
      resolveId(id) {
        if (id === '/__studio_entry.js') return '\0studio-fixture-entry.js'
      },
      load(id) {
        if (id === '\0studio-fixture-entry.js') return entry
      },
      configureServer(s) {
        s.middlewares.use(async (req, res, next) => {
          if (req.url === '/' || req.url === '/studio') {
            res.setHeader('Content-Type', 'text/html')
            res.end(
              await s.transformIndexHtml(
                req.url,
                '<!DOCTYPE html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body class="bg-background text-foreground"><div id="root"></div><script type="module" src="/__studio_entry.js"></script></body></html>'
              )
            )
          } else {
            next()
          }
        })
      },
    },
  ],
})

await server.listen()
const port = server.httpServer.address().port
const baseUrl = `http://127.0.0.1:${port}/studio`
console.log(`Fixture server listening at ${baseUrl}`)

const browser = await chromium.launch({ headless: true })

try {
  // Test desktop (1280x800)
  for (const theme of ['light', 'dark']) {
    const context = await browser.newContext({
      viewport: { width: 1280, height: 800 },
      colorScheme: theme,
    })
    await context.addInitScript(({ th }) => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan_token', 'mock-token')
      localStorage.setItem('cuan-theme', th)
      if (th === 'dark') {
        document.documentElement.classList.add('dark')
      } else {
        document.documentElement.classList.remove('dark')
      }
    }, { th: theme })

    const page = await context.newPage()
    page.on('console', (msg) => {
      if (msg.type() === 'error') console.log('Page error:', msg.text())
    })

    // Mock backend API requests ONLY
    let lastSubmittedGoalPayload = null
    await page.route('**/api/v1/**', async (route) => {
      const url = new URL(route.request().url())
      if (url.pathname.endsWith('/auth/status')) {
        return route.fulfill({ json: { setup_required: false } })
      }
      if (url.pathname.endsWith('/auth/me')) {
        return route.fulfill({
          json: { user: { id: 'user-1', name: 'Buchin', role: 'owner' } },
        })
      }
      if (url.pathname.endsWith('/projects')) {
        return route.fulfill({ json: projects })
      }
      if (url.pathname.endsWith('/agents')) {
        return route.fulfill({ json: agents })
      }
      if (url.pathname.endsWith('/studio/goals') && route.request().method() === 'POST') {
        lastSubmittedGoalPayload = JSON.parse(route.request().postData() || '{}')
        return route.fulfill({ json: { conversation_id: 'conv-general-1' } })
      }
      return route.fulfill({ json: {} })
    })

    await page.goto(baseUrl, { waitUntil: 'networkidle' })
    await page.waitForTimeout(600)

    // Verify initial state has last-selected / default project ("cuan")
    const pill = page.locator('#studio-project-selector-pill')
    await pill.waitFor({ state: 'visible' })
    const initialPillText = (await pill.textContent() || '').trim()
    assert.equal(initialPillText, 'cuan', `Expected initial project "cuan", got "${initialPillText}"`)

    // Capture initial closed state
    await page.screenshot({
      path: path.join(outputDir, `studio-01-closed-${theme}-desktop.png`),
      fullPage: false,
    })
    console.log(`Captured studio-01-closed-${theme}-desktop.png`)

    // Click project selector pill to open dropdown
    await pill.click()
    await page.waitForTimeout(300)

    // Assert that Default is NOT rendered and no duplicate plus icon in connect label
    const defaultOptionCount = await page.locator('button[role="option"]:has-text("Default")').count()
    assert.equal(defaultOptionCount, 0, 'Dropdown must NOT render Default project')
    const cuanOptionCount = await page.locator('button[role="option"]:has-text("cuan")').count()
    assert.ok(cuanOptionCount > 0, 'Dropdown must render registered cuan project')

    const connectButton = page.locator('div[role="listbox"] a[href="/projects"], div[role="listbox"] button')
    const connectText = (await connectButton.first().textContent() || '').trim()
    assert.ok(
      !connectText.startsWith('+'),
      `Connect button label must not start with duplicate +: "${connectText}"`
    )

    // Capture dropdown open state
    await page.screenshot({
      path: path.join(outputDir, `studio-02-open-${theme}-desktop.png`),
      fullPage: false,
    })
    console.log(`Captured studio-02-open-${theme}-desktop.png`)

    // In light theme, test single-select dropdown behavior: Escape, click outside, replace selection, keyboard nav, unselect, and submit
    if (theme === 'light') {
      // 1. Escape closes without changing selection and restores focus to trigger
      await page.keyboard.press('Escape')
      await page.waitForTimeout(150)
      assert.equal(await page.locator('div[role="listbox"]').count(), 0, 'Escape must close listbox')
      assert.equal(await pill.getAttribute('aria-expanded'), 'false')
      assert.equal((await pill.textContent() || '').trim(), 'cuan', 'Escape must preserve current selection')
      const focusedIdAfterEscape = await page.evaluate(() => document.activeElement?.id || '')
      assert.equal(focusedIdAfterEscape, 'studio-project-selector-pill', 'Escape must return focus to trigger button')

      // 2. Click outside closes without changing selection
      await pill.click()
      await page.waitForTimeout(150)
      assert.equal(await page.locator('div[role="listbox"]').count(), 1)
      await page.mouse.click(16, 16)
      await page.waitForTimeout(150)
      assert.equal(await page.locator('div[role="listbox"]').count(), 0, 'Clicking outside must close listbox')
      assert.equal((await pill.textContent() || '').trim(), 'cuan', 'Clicking outside must preserve current selection')

      // 3. Selecting another project replaces previous selection and closes dropdown immediately
      await pill.click()
      await page.waitForTimeout(150)
      const landingOption = page.locator('button[role="option"]', { hasText: 'cuan-landing' })
      await landingOption.click()
      await page.waitForTimeout(200)
      assert.equal(await page.locator('div[role="listbox"]').count(), 0, 'Selecting a project must close dropdown')
      assert.equal(await pill.getAttribute('aria-expanded'), 'false')
      assert.equal((await pill.textContent() || '').trim(), 'cuan-landing', 'Selecting cuan-landing must replace cuan (single-select)')
      const pillAriaLabel = await pill.getAttribute('aria-label')
      assert.ok(pillAriaLabel && pillAriaLabel.includes('cuan-landing'), `aria-label must include selected project name, got "${pillAriaLabel}"`)

      // 4. Keyboard navigation (ArrowDown + Enter) selects next project
      await pill.focus()
      await page.keyboard.press('ArrowDown')
      await page.waitForTimeout(150)
      assert.equal(await page.locator('div[role="listbox"]').count(), 1, 'ArrowDown on trigger must open listbox')
      await page.keyboard.press('ArrowDown')
      await page.keyboard.press('Enter')
      await page.waitForTimeout(200)
      assert.equal(await page.locator('div[role="listbox"]').count(), 0, 'Enter on option must close listbox')
      assert.equal((await pill.textContent() || '').trim(), 'cuan-docs', 'ArrowDown + Enter must replace selection with cuan-docs')

      // 5. Submit goal with selected project and verify single project_id payload (no project_ids)
      const goalTextarea = page.locator('#studio-goal')
      await goalTextarea.fill('Buat halaman dokumentasi')
      const sendBtn = page.locator('button[type="submit"]')
      await sendBtn.click()
      await page.waitForTimeout(300)
      assert.ok(lastSubmittedGoalPayload, 'Expected POST /api/v1/studio/goals to be called')
      assert.equal(lastSubmittedGoalPayload.project_id, 'proj-cuan-docs', 'Submit must send single project_id')
      assert.equal(lastSubmittedGoalPayload.project_ids, undefined, 'Submit must NOT send project_ids array')

      // 6. Unselect active project by clicking it again -> closes dropdown, neutral label, Send stays enabled
      lastSubmittedGoalPayload = null
      await pill.click()
      await page.waitForTimeout(150)
      assert.equal(await page.locator('button[role="option"][aria-selected="true"]').count(), 1, 'Only 1 option may be aria-selected')
      const activeOption = page.locator('button[role="option"][aria-selected="true"]').first()
      await activeOption.click()
      await page.waitForTimeout(200)

      assert.equal(await page.locator('div[role="listbox"]').count(), 0, 'Clicking active option to unselect must close dropdown')
      const unselectedPillText = (await pill.textContent() || '').trim()
      assert.equal(unselectedPillText, 'Pilih project', `Expected neutral label "Pilih project", got "${unselectedPillText}"`)

      await goalTextarea.fill('Obrolan umum tanpa project')
      assert.equal(await sendBtn.isDisabled(), false, 'Send button must remain enabled when no project is selected')

      await page.screenshot({
        path: path.join(outputDir, 'studio-03-unselected-light-desktop.png'),
        fullPage: false,
      })
      console.log('Captured studio-03-unselected-light-desktop.png')

      await sendBtn.click()
      await page.waitForTimeout(300)
      assert.ok(lastSubmittedGoalPayload, 'Expected POST /api/v1/studio/goals to be called')
      assert.equal(lastSubmittedGoalPayload.goal, 'Obrolan umum tanpa project')
      assert.equal(lastSubmittedGoalPayload.project_id, undefined, 'General chat must not send project_id')
      assert.equal(lastSubmittedGoalPayload.project_ids, undefined, 'General chat must not send project_ids')
    }

    await context.close()
  }

  // Test mobile (390x844)
  for (const theme of ['light', 'dark']) {
    const context = await browser.newContext({
      viewport: { width: 390, height: 844 },
      hasTouch: true,
      colorScheme: theme,
    })
    await context.addInitScript(({ th }) => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan_token', 'mock-token')
      localStorage.setItem('cuan-theme', th)
      if (th === 'dark') {
        document.documentElement.classList.add('dark')
      } else {
        document.documentElement.classList.remove('dark')
      }
    }, { th: theme })

    const page = await context.newPage()
    await page.route('**/api/v1/**', async (route) => {
      const url = new URL(route.request().url())
      if (url.pathname.endsWith('/auth/status')) {
        return route.fulfill({ json: { setup_required: false } })
      }
      if (url.pathname.endsWith('/auth/me')) {
        return route.fulfill({
          json: { user: { id: 'user-1', name: 'Buchin', role: 'owner' } },
        })
      }
      if (url.pathname.endsWith('/projects')) {
        return route.fulfill({ json: projects })
      }
      if (url.pathname.endsWith('/agents')) {
        return route.fulfill({ json: agents })
      }
      return route.fulfill({ json: {} })
    })

    await page.goto(baseUrl, { waitUntil: 'networkidle' })
    await page.waitForTimeout(600)

    // Capture mobile closed
    await page.screenshot({
      path: path.join(outputDir, `studio-04-closed-${theme}-mobile.png`),
      fullPage: false,
    })
    console.log(`Captured studio-04-closed-${theme}-mobile.png`)

    // Click project selector pill to open dropdown
    const pill = page.locator('#studio-project-selector-pill')
    await pill.waitFor({ state: 'visible' })
    await pill.click()
    await page.waitForTimeout(300)

    // Assert that Default is NOT rendered and no duplicate plus icon in connect label
    const defaultOptionCount = await page.locator('button[role="option"]:has-text("Default")').count()
    assert.equal(defaultOptionCount, 0, 'Mobile dropdown must NOT render Default project')
    const cuanOptionCount = await page.locator('button[role="option"]:has-text("cuan")').count()
    assert.ok(cuanOptionCount > 0, 'Mobile dropdown must render registered cuan project')

    const connectButton = page.locator('div[role="listbox"] a[href="/projects"], div[role="listbox"] button')
    const connectText = (await connectButton.first().textContent() || '').trim()
    assert.ok(
      !connectText.startsWith('+'),
      `Mobile connect button label must not start with duplicate +: "${connectText}"`
    )

    // Capture mobile dropdown open
    await page.screenshot({
      path: path.join(outputDir, `studio-05-open-${theme}-mobile.png`),
      fullPage: false,
    })
    console.log(`Captured studio-05-open-${theme}-mobile.png`)

    if (theme === 'light') {
      // Selecting cuan-landing replaces cuan and closes dropdown immediately
      const landingOption = page.locator('button[role="option"]', { hasText: 'cuan-landing' })
      await landingOption.click()
      await page.waitForTimeout(200)
      assert.equal(await page.locator('div[role="listbox"]').count(), 0, 'Mobile selecting a project must close dropdown')
      assert.equal((await pill.textContent() || '').trim(), 'cuan-landing', 'Mobile selecting cuan-landing must replace cuan')

      // Reopen and click active option to unselect
      await pill.click()
      await page.waitForTimeout(150)
      assert.equal(await page.locator('button[role="option"][aria-selected="true"]').count(), 1, 'Mobile only 1 option may be aria-selected')
      const activeOption = page.locator('button[role="option"][aria-selected="true"]').first()
      await activeOption.click()
      await page.waitForTimeout(200)
      assert.equal(await page.locator('div[role="listbox"]').count(), 0, 'Mobile unselect must close dropdown')
      assert.equal((await pill.textContent() || '').trim(), 'Pilih project', 'Mobile pill must show neutral label when unselected')
      await page.locator('#studio-goal').fill('Obrolan umum mobile')
      assert.equal(await page.locator('button[type="submit"]').isDisabled(), false, 'Mobile Send must stay enabled when no project is selected')
      await page.screenshot({
        path: path.join(outputDir, 'studio-06-unselected-light-mobile.png'),
        fullPage: false,
      })
      console.log('Captured studio-06-unselected-light-mobile.png')
    }

    await context.close()
  }
} finally {
  await browser.close()
  await server.close()
  console.log('Verification captures completed successfully.')
}
