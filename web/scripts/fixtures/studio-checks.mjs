// Isolated Playwright assertions for StudioView canvas, StudioProjectSelector
// single-select dropdown, auto-expand textarea, and single project_id submission.
import path from 'node:path'
import assert from 'node:assert/strict'

export async function runStudioChecks({
  page,
  output,
  origin,
  width,
  getLastStudioGoalPayload,
  resetLastStudioGoalPayload,
}) {
  await page.goto(new URL('/studio', origin).href, { waitUntil: 'domcontentloaded' })
  const studioGoal = page.locator('#studio-goal')
  await studioGoal.waitFor({ state: 'visible' })
  const initialStudioHeight = await studioGoal.evaluate((el) => el.getBoundingClientRect().height)
  assert.ok(initialStudioHeight >= 104, 'Studio goal textarea must have minimum 104px height')
  if (width === 390) {
    const bottomNav = page.locator('nav.bottom-navigation')
    await bottomNav.waitFor({ state: 'visible' })
    const activeBottomStudio = bottomNav.locator('[data-testid="bottom-nav-studio"][aria-current="page"]')
    await activeBottomStudio.waitFor({ state: 'visible' })
    const activeAccentColors = await activeBottomStudio.evaluate((el) => {
      const circle = el.querySelector('[data-action-trigger="true"]')
      const svg = circle?.querySelector('svg')
      return {
        btnColor: getComputedStyle(el).color,
        circleBg: circle ? getComputedStyle(circle).backgroundColor : null,
        svgColor: svg ? getComputedStyle(svg).color : null,
      }
    })
    assert.ok(
      activeAccentColors.circleBg &&
        activeAccentColors.circleBg !== 'rgba(0, 0, 0, 0)' &&
        activeAccentColors.circleBg !== 'transparent' &&
        !activeAccentColors.circleBg.includes('/'),
      `Active (+) circle must use opaque solid primary background, got ${activeAccentColors.circleBg}`,
    )
    assert.notEqual(activeAccentColors.svgColor, activeAccentColors.btnColor, 'Active (+) icon must contrast with solid primary circle')
    await bottomNav.screenshot({ path: path.join(output, 'mobile-navigation-active-studio.png') })
  }
  if (width >= 1200) {
    const desktopNav = page.locator('nav.primary-navigation')
    await desktopNav.waitFor({ state: 'visible' })
    const activeStudio = desktopNav.locator('.nav-action[aria-current="page"]')
    await activeStudio.waitFor({ state: 'visible' })
    assert.equal(await activeStudio.getAttribute('data-nav-tone'), 'studio', 'Active nav item must be studio')
    await desktopNav.screenshot({ path: path.join(output, 'desktop-navigation-active-studio.png') })
  }
  await page.screenshot({ path: path.join(output, `studio-${width}.png`) })

  // Verify StudioProjectSelector single-select dropdown behavior
  const projectPill = page.locator('#studio-project-selector-pill')
  await projectPill.waitFor({ state: 'visible' })
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan', 'Closed dropdown must display selected project name')
  assert.equal(await projectPill.getAttribute('aria-expanded'), 'false', 'Closed dropdown must report aria-expanded=false')
  const closedAriaLabel = await projectPill.getAttribute('aria-label')
  assert.ok(closedAriaLabel && closedAriaLabel.includes('cuan'), `Screen reader label must include selected project name, got ${closedAriaLabel}`)

  await projectPill.click()
  const projectListbox = page.locator('div[role="listbox"]')
  await projectListbox.waitFor({ state: 'visible' })
  assert.equal(await projectPill.getAttribute('aria-expanded'), 'true', 'Open dropdown must report aria-expanded=true')
  assert.equal(await projectListbox.getAttribute('aria-multiselectable'), null, 'Listbox must not be multiselectable')
  assert.equal(await projectListbox.locator('button[role="option"]:has-text("Default")').count(), 0, 'System Default project must stay hidden')
  assert.equal(await projectListbox.locator('button[role="option"][aria-selected="true"]').count(), 1, 'Exactly one project may be selected')
  assert.equal(await projectListbox.locator('button[role="option"]:has-text("Hubungkan"), button[role="option"]:has-text("Connect")').count(), 0, 'Connect new project action must stay separate from selectable options')
  assert.ok(await projectListbox.evaluate((el) => { const r = el.getBoundingClientRect(); return r.left >= 0 && r.right <= window.innerWidth }), `Project dropdown must stay inside ${width}px viewport`)
  await page.screenshot({ path: path.join(output, `studio-project-dropdown-${width}.png`) })

  // Escape closes without changing selection and restores focus to trigger
  await page.keyboard.press('Escape')
  assert.equal(await projectListbox.count(), 0, 'Escape must close project dropdown')
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan', 'Escape must not change selected project')
  assert.equal(await page.evaluate(() => document.activeElement?.id || ''), 'studio-project-selector-pill', 'Escape must return focus to trigger button')

  // Clicking outside closes without changing selection
  await projectPill.click()
  await projectListbox.waitFor({ state: 'visible' })
  await page.mouse.click(16, 16)
  assert.equal(await projectListbox.count(), 0, 'Clicking outside must close project dropdown')
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan', 'Clicking outside must not change selected project')

  // Keyboard navigation + selecting replaces previous selection and closes dropdown
  await projectPill.focus()
  await page.keyboard.press('ArrowDown')
  await projectListbox.waitFor({ state: 'visible' })
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter')
  assert.equal(await projectListbox.count(), 0, 'Selecting a project via keyboard must close dropdown')
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan-landing', 'Selecting cuan-landing must replace cuan (single-select)')

  // Clicking another option replaces previous selection and closes dropdown
  await projectPill.click()
  await projectListbox.waitFor({ state: 'visible' })
  assert.equal(await projectListbox.locator('button[role="option"][aria-selected="true"]').count(), 1, 'Only cuan-landing should be selected')
  await projectListbox.locator('button[role="option"]', { hasText: 'cuan-docs' }).click()
  assert.equal(await projectListbox.count(), 0, 'Selecting cuan-docs must close dropdown')
  assert.equal((await projectPill.textContent() || '').trim(), 'cuan-docs', 'Selecting cuan-docs must replace cuan-landing')

  await studioGoal.fill('Target pekerjaan baru:\n1. Integrasi API\n2. Penyesuaian layout\n3. Verifikasi otomatis\n4. Dokumentasi lengkap\n5. Pengujian di perangkat nyata')
  const expandedStudioHeight = await studioGoal.evaluate((el) => el.getBoundingClientRect().height)
  assert.ok(expandedStudioHeight > initialStudioHeight, 'Studio goal textarea must smoothly auto-expand when typing multiple lines')
  await page.screenshot({ path: path.join(output, `studio-expanded-${width}.png`) })

  // Submitting sends single project_id (no project_ids array)
  resetLastStudioGoalPayload()
  await page.locator('button[type="submit"]').click()
  await page.waitForFunction(() => document.querySelector('#studio-goal')?.value === '')
  const payload = getLastStudioGoalPayload()
  assert.ok(payload, 'Submitting Studio goal must POST /api/v1/studio/goals')
  assert.equal(payload.project_id, 'proj-docs', 'Submitted goal must include single selected project_id')
  assert.equal(payload.project_ids, undefined, 'Submitted goal must not include multi-select project_ids')
}
