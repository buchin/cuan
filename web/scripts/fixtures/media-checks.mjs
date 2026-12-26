// Isolated Playwright assertions for the Media menu (/media): searchable
// cross-room file inventory, detail drawer, pagination, deep-links, and mobile
// bottom-nav placement contract.
import path from 'node:path'
import assert from 'node:assert/strict'

export async function runMediaChecks({
  page,
  output,
  origin,
  width,
  setupTimeoutMs,
  shouldCapture,
}) {
  await page.goto(new URL('/media', origin).href, { waitUntil: 'domcontentloaded' })
  const mediaView = page.locator('[data-testid="media-view"]')
  await mediaView.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  const rows = page.locator('[data-testid="media-row"]')
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length >= 5, null, { timeout: setupTimeoutMs })
  assert.equal(await rows.count(), 50, 'media list first page holds 50 of 65 fixture files')
  const rowText = await page.locator('[data-testid="media-list"]').innerText()
  assert(rowText.includes('CV Mohammad Masbuchin.pdf'), 'media list shows the CV pdf')
  assert(rowText.includes('arsip-lama.pdf'), 'media list shows the orphan file without room context')
  assert(rowText.includes('Visitor #3f8a91'), 'media list shows customer room context')
  if (width === 1920 && shouldCapture(`${output}/media-list-1920.png`)) await page.screenshot({ path: path.join(output, 'media-list-1920.png') })
  if (width === 390 && shouldCapture(`${output}/media-list-390.png`)) await page.screenshot({ path: path.join(output, 'media-list-390.png') })
  // Search narrows the list via the real backend-shaped query.
  const mediaSearch = page.getByPlaceholder(/Search files|Cari file/)
  await mediaSearch.fill('cv')
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length === 1, null, { timeout: setupTimeoutMs })
  assert((await rows.first().innerText()).includes('CV Mohammad Masbuchin.pdf'), 'search narrows to the CV file')
  if (width === 1920 && shouldCapture(`${output}/media-search-1920.png`)) await page.screenshot({ path: path.join(output, 'media-search-1920.png') })
  if (width === 390 && shouldCapture(`${output}/media-search-390.png`)) await page.screenshot({ path: path.join(output, 'media-search-390.png') })
  await mediaSearch.fill('')
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length >= 50, null, { timeout: setupTimeoutMs })
  // Row touch target opens the detail drawer with preview, download and
  // the copy-public-link affordance (public_url present in fixture).
  await rows.filter({ hasText: 'CV Mohammad Masbuchin' }).first().click()
  const drawer = page.locator('[data-testid="media-detail-drawer"]')
  await drawer.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  const drawerText = await drawer.innerText()
  assert(drawerText.includes('CV Mohammad Masbuchin.pdf'), 'drawer shows the file name')
  assert(drawerText.includes('Download') || drawerText.includes('Unduh'), 'drawer offers authenticated download')
  assert(drawerText.includes('Copy public link') || drawerText.includes('Salin link publik'), 'drawer offers copy public link when public_url exists')
  if (width === 1920 && shouldCapture(`${output}/media-drawer-1920.png`)) await page.screenshot({ path: path.join(output, 'media-drawer-1920.png') })
  if (width === 390 && shouldCapture(`${output}/media-drawer-390.png`)) await page.screenshot({ path: path.join(output, 'media-drawer-390.png') })
  await page.keyboard.press('Escape')
  // No public link configured: drawer shows the calm unavailable text and
  // no copy button (public_url absent in this fixture row).
  await rows.filter({ hasText: 'arsip-lama.pdf' }).first().click()
  await drawer.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  const noPublicText = await drawer.innerText()
  assert(noPublicText.includes('Link publik tidak tersedia untuk file ini') || noPublicText.includes('Public link unavailable for this file'), 'drawer shows calm no-public-link text when public_url is absent')
  assert(!noPublicText.includes('Salin link publik') && !noPublicText.includes('Copy public link'), 'no copy-public-link button without public_url')
  if (width === 1920 && shouldCapture(`${output}/media-drawer-nopublic-1920.png`)) await page.screenshot({ path: path.join(output, 'media-drawer-nopublic-1920.png') })
  if (width === 390 && shouldCapture(`${output}/media-drawer-nopublic-390.png`)) await page.screenshot({ path: path.join(output, 'media-drawer-nopublic-390.png') })
  await page.keyboard.press('Escape')
  // Load more reaches the remaining 15 fixture files (65 total).
  await page.getByRole('button', { name: /Load more|Muat lainnya|Muat lagi/ }).click()
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length === 65, null, { timeout: setupTimeoutMs })
  // Deep-link /media?file=<id> reopens the same file's drawer.
  await page.goto(new URL('/media?file=media-pdf-1', origin).href, { waitUntil: 'domcontentloaded' })
  await page.locator('[data-testid="media-detail-drawer"]').waitFor({ state: 'visible', timeout: setupTimeoutMs })
  assert((await page.locator('[data-testid="media-detail-drawer"]').innerText()).includes('CV Mohammad Masbuchin.pdf'), 'deep-link opens the file drawer')
  await page.keyboard.press('Escape')
  // Deep-link beyond the first 50: filler files sit on page two, and the
  // drawer must still resolve the id.
  await page.goto(new URL('/media?file=media-filler-59', origin).href, { waitUntil: 'domcontentloaded' })
  await page.locator('[data-testid="media-detail-drawer"]').waitFor({ state: 'visible', timeout: setupTimeoutMs })
  assert((await page.locator('[data-testid="media-detail-drawer"]').innerText()).includes('arsip-filler-59.pdf'), 'deep-link resolves a file beyond the first 50')
  // ?q= seeds the search box and narrows the list on arrival.
  await page.goto(new URL('/media?q=cv', origin).href, { waitUntil: 'domcontentloaded' })
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length === 1, null, { timeout: setupTimeoutMs })
  assert.equal(await page.getByPlaceholder(/Search files|Cari file/).inputValue(), 'cv', '?q= seeds the media search box')
  if (width === 390) {
    // Mobile placement contract: Media lives in the menu drawer, the
    // 5-pillar bottom nav is unchanged.
    const pillars = await page.locator('.bottom-navigation > button[data-testid^="bottom-nav-"]').count()
    assert.equal(pillars, 5, 'mobile bottom nav keeps its 5 pillars on /media')
    assert.equal(await page.locator('[data-testid="bottom-nav-media"]').count(), 0, 'no media pillar in bottom nav')
  }
}
