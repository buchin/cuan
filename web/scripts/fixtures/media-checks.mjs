// Isolated Playwright assertions for the Media menu (/media): searchable
// cross-room file inventory, detail drawer, pagination, deep-links, and mobile
// bottom-nav placement contract.
import path from 'node:path'
import assert from 'node:assert/strict'

async function drawerIsOpen(page) {
  return page.locator('[data-testid="media-detail-drawer"]').isVisible().catch(() => false)
}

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
  assert((await mediaView.innerText()).includes('65 file'), 'visible total reports all matching files')
  assert.equal(await page.getByRole('button', { name: /Show all files|Tampilkan semua file/ }).count(), 0, 'reset is absent when no filter is active')
  const rowText = await page.locator('[data-testid="media-list"]').innerText()
  assert(rowText.includes('CV Mohammad Masbuchin.pdf'), 'media list shows the CV pdf')
  assert(rowText.includes('arsip-lama.pdf'), 'media list shows the orphan file without room context')
  assert(rowText.includes('Visitor #3f8a91'), 'media list shows customer room context')
  if (width === 1920 && shouldCapture(`${output}/media-list-1920.png`)) await page.screenshot({ path: path.join(output, 'media-list-1920.png') })
  if (width === 390 && shouldCapture(`${output}/media-list-390.png`)) await page.screenshot({ path: path.join(output, 'media-list-390.png') })
  const mediaSearch = page.getByPlaceholder(/Search files|Cari file/)
  const copyAction = page.getByRole('button', { name: /Copy public link.*CV Mohammad Masbuchin|Salin link publik.*CV Mohammad Masbuchin/ })
  assert.equal(await copyAction.count(), 1, 'public-link action appears on a row with public_url')
  await copyAction.click()
  assert((await rows.filter({ hasText: 'CV Mohammad Masbuchin' }).innerText()).includes('Link tersalin'), 'copy feedback appears on the matching row')
  assert.equal(await drawerIsOpen(page), false, 'row copy action does not open detail drawer')
  if (width === 1920 && shouldCapture(`${output}/media-copied-1920.png`)) await page.screenshot({ path: path.join(output, 'media-copied-1920.png') })
  if (width === 390 && shouldCapture(`${output}/media-copied-390.png`)) await page.screenshot({ path: path.join(output, 'media-copied-390.png') })
  await page.getByRole('button', { name: /Download arsip-lama.pdf|Unduh arsip-lama.pdf/ }).click()
  await page.locator('[data-testid="media-row"]').filter({ hasText: 'arsip-lama.pdf' }).getByRole('alert').waitFor({ state: 'visible', timeout: setupTimeoutMs })
  assert.equal(await drawerIsOpen(page), false, 'row download failure stays in the list without opening detail')
  await mediaSearch.fill('no-matching-file')
  const reset = page.getByRole('button', { name: /Show all files|Tampilkan semua file/ })
  await reset.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  assert.equal(await rows.count(), 0, 'unmatched search has no rows')
  assert((await mediaView.innerText()).includes('0 file'), 'zero matching files is also counted')
  if (width === 1920 && shouldCapture(`${output}/media-empty-1920.png`)) await page.screenshot({ path: path.join(output, 'media-empty-1920.png') })
  if (width === 390 && shouldCapture(`${output}/media-empty-390.png`)) await page.screenshot({ path: path.join(output, 'media-empty-390.png') })
  await reset.click()
  await page.waitForFunction(() => !new URL(location.href).searchParams.has('q') && document.querySelectorAll('[data-testid="media-row"]').length === 50, null, { timeout: setupTimeoutMs })
  assert.equal(await reset.count(), 0, 'reset disappears after restoring all files')
  const [download] = await Promise.all([
    page.waitForEvent('download', { timeout: setupTimeoutMs }),
    page.getByRole('button', { name: /Download CV Mohammad Masbuchin|Unduh CV Mohammad Masbuchin/ }).click(),
  ])
  assert.equal(download.suggestedFilename(), 'CV Mohammad Masbuchin.pdf', 'successful row download starts a browser download with the file name')
  assert.equal(await drawerIsOpen(page), false, 'row download action does not open detail drawer')
  // Search narrows the list via the real backend-shaped query.
  await mediaSearch.fill('cv')
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length === 1, null, { timeout: setupTimeoutMs })
  assert((await rows.first().innerText()).includes('CV Mohammad Masbuchin.pdf'), 'search narrows to the CV file')
  assert((await mediaView.innerText()).includes('1 file'), 'visible total follows the active search')
  if (width === 1920 && shouldCapture(`${output}/media-search-1920.png`)) await page.screenshot({ path: path.join(output, 'media-search-1920.png') })
  if (width === 390 && shouldCapture(`${output}/media-search-390.png`)) await page.screenshot({ path: path.join(output, 'media-search-390.png') })
  await mediaSearch.fill('')
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length >= 50, null, { timeout: setupTimeoutMs })
  await page.getByRole('tab', { name: /Images|Gambar/ }).click()
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length === 2, null, { timeout: setupTimeoutMs })
  assert((await mediaView.innerText()).includes('2 file'), 'visible total follows the active type filter')
  await page.getByRole('tab', { name: /Text|Teks/ }).click()
  const typeOnlyReset = page.getByRole('button', { name: /Show all files|Tampilkan semua file/ })
  await typeOnlyReset.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  assert.equal(await rows.count(), 0, 'active type filter can show zero files without a search query')
  assert.equal(await mediaSearch.inputValue(), '', 'type-only empty state has no search query')
  assert((await mediaView.innerText()).includes('0 file'), 'type-only empty state reports zero matches')
  await typeOnlyReset.click()
  await page.waitForFunction(() => !new URL(location.href).searchParams.has('q') && document.querySelectorAll('[data-testid="media-row"]').length === 50, null, { timeout: setupTimeoutMs })
  assert.equal(await typeOnlyReset.count(), 0, 'type-only reset returns the filter to All and hides the reset action')
  assert((await mediaView.innerText()).includes('65 file'), 'type-only reset reloads all files')
  await page.getByRole('tab', { name: /All|Semua/ }).click()
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length === 50, null, { timeout: setupTimeoutMs })
  await page.getByLabel(/Sort files|Urutkan file/).selectOption('name')
  await page.waitForTimeout(300)
  assert((await rows.first().innerText()).includes('arsip-filler-00.pdf'), 'name sort still reorders media rows')
  await page.getByLabel(/Sort files|Urutkan file/).selectOption('newest')
  await page.waitForFunction(() => document.querySelector('[data-testid="media-row"]')?.textContent?.includes('tangkapan-produk.png'), null, { timeout: setupTimeoutMs })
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
  await page.keyboard.press('Escape')
  assert.equal(await page.getByRole('button', { name: /Copy public link arsip-lama.pdf|Salin link publik arsip-lama.pdf/ }).count(), 0, 'row has no copy action without public_url')
  if (width === 1920 && shouldCapture(`${output}/media-drawer-nopublic-1920.png`)) await page.screenshot({ path: path.join(output, 'media-drawer-nopublic-1920.png') })
  if (width === 390 && shouldCapture(`${output}/media-drawer-nopublic-390.png`)) await page.screenshot({ path: path.join(output, 'media-drawer-nopublic-390.png') })
  // Load more reaches the remaining 15 fixture files (65 total).
  await page.getByRole('button', { name: /Load more|Muat lainnya|Muat lagi/ }).click()
  await page.waitForFunction(() => document.querySelectorAll('[data-testid="media-row"]').length === 65, null, { timeout: setupTimeoutMs })
  assert((await mediaView.innerText()).includes('65 file'), 'total remains accurate after loading the next page')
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
