// Isolated Playwright assertions for Inbox header and chat-header active
// terminal shortcuts (0, 1, and >1 sessions, keyboard focus, popover z-index,
// and aria-label accessibility).
import path from 'node:path'
import assert from 'node:assert/strict'

export async function runInboxTerminalChecks({
  page,
  output,
  origin,
  width,
  setupTimeoutMs,
  inboxList,
  searchToggleBtn,
  baseTask,
  room,
  setActiveTerminalSessions,
}) {
  // Condition 0: hidden when no active terminals exist
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await page.waitForTimeout(150)
  assert.equal(await inboxList.locator('[data-inbox-terminal-trigger]').count(), 0, `Inbox header terminal icon must stay hidden when 0 terminals are active (${width}px)`)
  await page.screenshot({ path: path.join(output, `inbox-terminal-0-${width}.png`) })

  // Condition 1: single active terminal -> icon beside Search toggle without chevron or count badge; click opens terminal directly
  setActiveTerminalSessions([
    { id: 'runner-sess-att-backend', task_id: 'term-backend', attempt_id: 'att-backend', title: 'Perbaiki API checkout & sinkronisasi stok', project_id: 'proj-api', project_name: 'Backend API', source_room_id: 'c-agent', room_name: 'Penyederhanaan Timeline Task Chat', agent_name: 'agent_cuan', status: 'running', is_dedicated: false },
  ])
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  const termTrigger = inboxList.locator('[data-inbox-terminal-trigger]')
  await termTrigger.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  assert.equal(await termTrigger.locator('[data-inbox-terminal-count]').count(), 0, `Single active terminal must not show multi-count badge (${width}px)`)
  assert.equal(await termTrigger.locator('svg[class*="chevron"]').count(), 0, `Inbox terminal icon must not include a chevron (${width}px)`)
  const [termBox, searchBox, inboxHeaderBox] = await Promise.all([
    termTrigger.boundingBox(),
    searchToggleBtn.boundingBox(),
    inboxList.locator('header[data-page-header]').first().boundingBox(),
  ])
  assert.ok(termBox && searchBox && inboxHeaderBox, `Header controls must have bounding boxes (${width}px)`)
  assert.ok(termBox.height >= 44 && termBox.width >= 44, `Terminal trigger must satisfy 44px touch target (${width}px)`)
  assert.ok(termBox.x + termBox.width <= searchBox.x + 1, `Terminal trigger (${termBox.x + termBox.width}) must sit beside Search toggle (${searchBox.x}) without overlap (${width}px)`)
  assert.ok(termBox.x >= inboxHeaderBox.x && searchBox.x + searchBox.width <= inboxHeaderBox.x + inboxHeaderBox.width + 1, `Header actions must fit cleanly inside Inbox header (${width}px)`)
  await page.screenshot({ path: path.join(output, `inbox-terminal-1-${width}.png`) })

  await termTrigger.click()
  const openedTerminalPanel = page.locator('[data-testid="inbox-work-panel"][data-work-view="terminal"]')
  await openedTerminalPanel.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await openedTerminalPanel.locator('[data-work-title]', { hasText: 'Perbaiki API checkout & sinkronisasi stok' }).waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await openedTerminalPanel.locator('.xterm').waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await page.screenshot({ path: path.join(output, `inbox-terminal-1-opened-${width}.png`) })
  await openedTerminalPanel.locator('[data-work-back]').first().click()
  await openedTerminalPanel.waitFor({ state: 'detached', timeout: setupTimeoutMs })

  // Condition Many: >1 active terminals -> compact count badge, no chevron, popover with task + room/project context
  const threeSessions = [
    { id: 'sess-work', task_id: 'work', attempt_id: 'attempt', title: baseTask.title, project_id: 'project', project_name: 'Website', source_room_id: room, room_name: 'Website pelanggan', agent_name: 'agent_cuan', harness: 'Codex', model_id: 'gpt-6.2-sol', model_label: 'GPT 6.2 Sol', brain_label: '@cuan', status: 'running', is_dedicated: false },
    { id: 'project-term-proj-website--term-website', task_id: 'term-website', attempt_id: 'att-website', title: 'Terminal · Website Utama', project_id: 'proj-website', project_name: 'Website Utama', agent_name: 'agent_cuan', harness: 'OpenCode', model_id: 'deepseek-chat', model_label: 'DeepSeek Chat', brain_label: '@tim5', status: 'running', is_dedicated: true },
    { id: 'runner-sess-att-backend', task_id: 'term-backend', attempt_id: 'att-backend', title: 'Perbaiki API checkout & sinkronisasi stok', project_id: 'proj-api', project_name: 'Backend API', agent_name: 'agent_cuan', harness: 'Codex', model_id: 'gpt-6.1-terra', model_label: 'GPT 6.1 Terra', brain_label: '@cuan', status: 'running', is_dedicated: false },
  ]
  setActiveTerminalSessions(threeSessions)
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  const countBadge = termTrigger.locator('[data-inbox-terminal-count]')
  await countBadge.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  assert.equal((await countBadge.innerText()).trim(), '3', `Count badge must show 3 active terminals (${width}px)`)
  assert.equal(await termTrigger.locator('svg[class*="chevron"]').count(), 0, `Multi-terminal trigger must not include a chevron (${width}px)`)
  const headerSearchBtn = inboxList.locator('header button[aria-controls="inbox-search-toolbar"]').first()
  const termRest = await termTrigger.evaluate((el) => { const s = getComputedStyle(el); const svg = el.querySelector('svg'); const r = el.getBoundingClientRect(); return { bg: s.backgroundColor, color: s.color, strokeWidth: svg ? getComputedStyle(svg).strokeWidth : '', x: r.x, width: r.width } })
  if (await headerSearchBtn.count() > 0) {
    const searchRest = await headerSearchBtn.evaluate((el) => { const s = getComputedStyle(el); const svg = el.querySelector('svg'); const r = el.getBoundingClientRect(); return { bg: s.backgroundColor, color: s.color, text: el.innerText.trim(), strokeWidth: svg ? getComputedStyle(svg).strokeWidth : '', x: r.x, width: r.width } })
    assert.equal(searchRest.text, '', `Header IconButton must stay icon-only without label (${width}px)`)
    assert.equal(searchRest.bg, 'rgba(0, 0, 0, 0)', `Header IconButton must have transparent background at rest (${width}px)`)
    assert.equal(termRest.bg, 'rgba(0, 0, 0, 0)', `Terminal IconButton must have transparent background at rest (${width}px)`)
    await headerSearchBtn.hover()
    await page.waitForTimeout(180)
    const searchHover = await headerSearchBtn.evaluate((el) => { const s = getComputedStyle(el); const svg = el.querySelector('svg'); const r = el.getBoundingClientRect(); return { bg: s.backgroundColor, color: s.color, strokeWidth: svg ? getComputedStyle(svg).strokeWidth : '', x: r.x, width: r.width } })
    const termDuringSearchHover = await termTrigger.evaluate((el) => { const r = el.getBoundingClientRect(); return { x: r.x, width: r.width } })
    assert.equal(searchHover.bg, 'rgba(0, 0, 0, 0)', `Header IconButton must not show gray background on hover (${width}px)`)
    assert.equal(searchHover.strokeWidth, searchRest.strokeWidth, `Header IconButton stroke-width must stay uniform on hover (${width}px: rest=${searchRest.strokeWidth}, hover=${searchHover.strokeWidth})`)
    assert.equal(searchHover.x, searchRest.x, `Header IconButton must not shift horizontally on hover (${width}px)`)
    assert.equal(searchHover.width, searchRest.width, `Header IconButton width must not change on hover (${width}px)`)
    assert.equal(termDuringSearchHover.x, termRest.x, `Sibling terminal icon must not shift when Search toggle is hovered (${width}px)`)
    if (width >= 1200) {
      assert.notEqual(searchHover.color, searchRest.color, `Header IconButton contrast must increase on hover (${width}px)`)
    }
    await inboxList.locator('header').screenshot({ path: path.join(output, `inbox-header-hover-${width}.png`) })
    await page.mouse.move(0, 0)

    await termTrigger.focus()
    await page.keyboard.press('Tab')
    await page.waitForTimeout(180)
    const searchFocus = await headerSearchBtn.evaluate((el) => { const s = getComputedStyle(el); const svg = el.querySelector('svg'); return { isFocused: document.activeElement === el, focusVisible: el.matches(':focus-visible'), bg: s.backgroundColor, color: s.color, strokeWidth: svg ? getComputedStyle(svg).strokeWidth : '', boxShadow: s.boxShadow, outlineStyle: s.outlineStyle } })
    assert.ok(searchFocus.isFocused && searchFocus.focusVisible, `Tab must place keyboard focus-visible on header Search IconButton (${width}px)`)
    assert.equal(searchFocus.bg, 'rgba(0, 0, 0, 0)', `Focused IconButton must not show gray background (${width}px)`)
    assert.equal(searchFocus.strokeWidth, searchRest.strokeWidth, `Focused IconButton stroke-width must stay uniform (${width}px: rest=${searchRest.strokeWidth}, focus=${searchFocus.strokeWidth})`)
    assert.notEqual(searchFocus.color, searchRest.color, `Focused IconButton contrast must increase (${width}px)`)
    assert.ok(searchFocus.boxShadow !== 'none' || searchFocus.outlineStyle !== 'none', `Focused IconButton must display visible focus ring (${width}px)`)
    await inboxList.locator('header').screenshot({ path: path.join(output, `inbox-header-focus-${width}.png`) })
    await page.evaluate(() => document.activeElement instanceof HTMLElement && document.activeElement.blur())

    await page.mouse.move(0, 0)
    await page.waitForTimeout(250)
    await page.evaluate(() => document.documentElement.classList.add('dark'))
    const darkRest = await headerSearchBtn.evaluate((el) => { const s = getComputedStyle(el); const svg = el.querySelector('svg'); return { bg: s.backgroundColor, color: s.color, strokeWidth: svg ? getComputedStyle(svg).strokeWidth : '' } })
    assert.equal(darkRest.bg, 'rgba(0, 0, 0, 0)', `Dark mode IconButton must have transparent background at rest (${width}px)`)
    assert.ok(parseFloat(darkRest.strokeWidth) < 2.6, `Dark mode IconButton stroke-width must stay at rest weight (${width}px: rest=${darkRest.strokeWidth})`)
    await headerSearchBtn.hover()
    await page.waitForTimeout(250)
    const darkHover = await headerSearchBtn.evaluate((el) => { const s = getComputedStyle(el); const svg = el.querySelector('svg'); return { bg: s.backgroundColor, color: s.color, strokeWidth: svg ? getComputedStyle(svg).strokeWidth : '' } })
    assert.equal(darkHover.bg, 'rgba(0, 0, 0, 0)', `Dark mode IconButton must not show gray background on hover (${width}px)`)
    assert.equal(darkHover.strokeWidth, darkRest.strokeWidth, `Dark mode IconButton stroke-width must stay uniform on hover (${width}px)`)
    if (width >= 1200) {
      assert.notEqual(darkHover.color, darkRest.color, `Dark mode IconButton contrast must increase on hover (${width}px)`)
    }
    await inboxList.locator('header').screenshot({ path: path.join(output, `inbox-header-hover-dark-${width}.png`) })
    await page.mouse.move(0, 0)
    await page.evaluate(() => document.documentElement.classList.remove('dark'))
  }
  await termTrigger.click()
  await page.waitForTimeout(180)
  const termActive = await termTrigger.evaluate((el) => { const s = getComputedStyle(el); const svg = el.querySelector('svg'); return { bg: s.backgroundColor, color: s.color, strokeWidth: svg ? getComputedStyle(svg).strokeWidth : '' } })
  assert.equal(termActive.bg, 'rgba(0, 0, 0, 0)', `Active terminal IconButton must stay free of gray background (${width}px)`)
  assert.equal(termActive.strokeWidth, termRest.strokeWidth, `Active terminal IconButton stroke-width must stay uniform (${width}px)`)
  assert.notEqual(termActive.color, termRest.color, `Active terminal IconButton contrast must increase (${width}px)`)
  const termMenu = inboxList.locator('[data-inbox-terminal-menu]')
  await termMenu.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  const menuAriaLabel = (await termMenu.getAttribute('aria-label')) || ''
  assert.ok(menuAriaLabel.includes('(3)'), `Terminal menu aria-label must include session count when >1 (${width}px, got=${menuAriaLabel})`)
  const menuBox = await termMenu.boundingBox()
  assert.ok(menuBox && menuBox.x >= 0 && menuBox.x + menuBox.width <= width, `Terminal popover must fit inside ${width}px viewport (got x=${menuBox?.x}, w=${menuBox?.width})`)
  assert.equal(await termMenu.locator('[role="menuitem"]').count(), 3, `Popover must list all 3 active terminals (${width}px)`)
  const workMenuItem = termMenu.locator('[data-inbox-terminal-item="work"]')
  assert.ok((await workMenuItem.innerText()).includes('Website pelanggan · Website'), `Work item must show room & project context (${width}px)`)
  assert.ok((await workMenuItem.innerText()).includes('Codex · GPT 6.2 Sol'), `Work item must show serving harness & model (${width}px)`)
  const dedicatedMenuItem = termMenu.locator('[data-inbox-terminal-item="term-website"]')
  assert.ok((await dedicatedMenuItem.innerText()).includes('Website Utama'), `Dedicated item must show project title (${width}px)`)
  assert.ok((await dedicatedMenuItem.innerText()).includes('Terminal project · OpenCode · DeepSeek Chat'), `Dedicated item must show harness & model after project-terminal context (${width}px)`)
  const backendMenuItem = termMenu.locator('[data-inbox-terminal-item="term-backend"]')
  assert.ok((await backendMenuItem.innerText()).includes('Backend API'), `Backend item must show project context (${width}px)`)
  assert.ok((await backendMenuItem.innerText()).includes('Backend API · Codex · GPT 6.1 Terra'), `Backend item must show project context followed by harness & model (${width}px)`)
  await page.screenshot({ path: path.join(output, `inbox-terminal-many-${width}.png`) })

  await dedicatedMenuItem.click()
  await termMenu.waitFor({ state: 'detached', timeout: setupTimeoutMs })
  await openedTerminalPanel.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await openedTerminalPanel.locator('[data-work-title]', { hasText: 'Website Utama' }).waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await openedTerminalPanel.locator('.xterm').waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await page.screenshot({ path: path.join(output, `inbox-terminal-many-opened-${width}.png`) })

  if (width < 1200) {
    await openedTerminalPanel.locator('[data-work-back]').first().click()
    await openedTerminalPanel.waitFor({ state: 'detached', timeout: setupTimeoutMs })
  }
  await termTrigger.click()
  await termMenu.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await termMenu.locator('[data-inbox-terminal-item="term-backend"]').click()
  await termMenu.waitFor({ state: 'detached', timeout: setupTimeoutMs })
  await openedTerminalPanel.locator('[data-work-title]', { hasText: 'Perbaiki API checkout & sinkronisasi stok' }).waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await openedTerminalPanel.locator('[data-work-back]').first().click()
  await openedTerminalPanel.waitFor({ state: 'detached', timeout: setupTimeoutMs })
  setActiveTerminalSessions([])

  // Chat room header (InboxView.tsx) contextual terminal shortcut
  await page.goto(new URL('/inbox/work-fixture', origin).href, { waitUntil: 'domcontentloaded' })
  await page.evaluate((dark) => document.documentElement.classList.toggle('dark', dark), width === 1920)
  const chatHeader = page.locator('.wa-chat-header').first()
  await chatHeader.waitFor({ state: 'visible', timeout: setupTimeoutMs })

  setActiveTerminalSessions([])
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await page.waitForTimeout(150)
  assert.equal(await chatHeader.locator('[data-inbox-terminal-trigger]').count(), 0, `Chat header terminal icon must stay absent when 0 terminals are active (${width}px)`)
  assert.equal(await page.locator('[data-inbox-terminal-trigger]:visible').count(), 0, `No terminal icon should be visible when 0 terminals are active (${width}px)`)

  setActiveTerminalSessions([
    { id: 'runner-sess-att-backend', task_id: 'term-backend', attempt_id: 'att-backend', title: 'Perbaiki API checkout & sinkronisasi stok', project_id: 'proj-api', project_name: 'Backend API', source_room_id: 'c-agent', room_name: 'Penyederhanaan Timeline Task Chat', agent_name: 'agent_cuan', status: 'running', is_dedicated: false },
  ])
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  if (width < 1200) {
    const chatTermTrigger = chatHeader.locator('[data-inbox-terminal-trigger]')
    await chatTermTrigger.waitFor({ state: 'visible', timeout: setupTimeoutMs })
    assert.equal(await chatTermTrigger.locator('[data-inbox-terminal-count]').count(), 0, `Single active terminal in chat header must not show count badge (${width}px)`)
    assert.equal(await chatTermTrigger.locator('svg[class*="chevron"]').count(), 0, `Chat header terminal icon must not include a chevron (${width}px)`)
    const [chatTermBox, chatHeaderBox] = await Promise.all([chatTermTrigger.boundingBox(), chatHeader.boundingBox()])
    assert.ok(chatTermBox && chatHeaderBox, `Chat header and terminal trigger must have bounding boxes (${width}px)`)
    assert.ok(chatTermBox.width >= 44 && chatTermBox.height >= 44, `Chat header terminal trigger must satisfy 44px touch target (${width}px)`)
    assert.ok(chatTermBox.x >= chatHeaderBox.x && chatTermBox.x + chatTermBox.width <= chatHeaderBox.x + chatHeaderBox.width + 1, `Chat header terminal trigger must fit cleanly inside header (${width}px)`)
    assert.equal(await page.locator('[data-inbox-terminal-trigger]:visible').count(), 1, `Exactly 1 terminal trigger must be visible at ${width}px`)
    const resolveBtn = chatHeader.locator('button[aria-label*="Resolve"], button[aria-label*="Selesaikan"], button[aria-label*="Reopen"], button[aria-label*="Buka kembali"]').first()
    if (await resolveBtn.count() > 0 && await resolveBtn.isVisible()) {
      const resolveBox = await resolveBtn.boundingBox()
      assert.ok(resolveBox && chatTermBox.x + chatTermBox.width <= resolveBox.x + 1, `Chat header terminal trigger must sit left of ConversationResolutionAction (${width}px)`)
    }
    await page.screenshot({ path: path.join(output, `chat-header-terminal-1-${width}.png`) })
    await chatTermTrigger.click()
    await openedTerminalPanel.waitFor({ state: 'visible', timeout: setupTimeoutMs })
    await openedTerminalPanel.locator('[data-work-title]', { hasText: 'Perbaiki API checkout & sinkronisasi stok' }).waitFor({ state: 'visible', timeout: setupTimeoutMs })
    await openedTerminalPanel.locator('[data-work-back]').first().click()
    await openedTerminalPanel.waitFor({ state: 'detached', timeout: setupTimeoutMs })
  } else {
    await page.locator('.inbox-list [data-inbox-terminal-trigger]').first().waitFor({ state: 'visible', timeout: setupTimeoutMs })
    assert.equal(await chatHeader.locator('[data-inbox-terminal-trigger]:visible').count(), 0, `Chat header duplicate terminal trigger must be hidden at ${width}px`)
    assert.equal(await page.locator('[data-inbox-terminal-trigger]:visible').count(), 1, `Exactly 1 terminal trigger must be visible on desktop (${width}px)`)
    await page.screenshot({ path: path.join(output, `chat-header-terminal-desktop-${width}.png`) })
  }

  setActiveTerminalSessions(threeSessions)
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  if (width < 1200) {
    const chatTermTrigger = chatHeader.locator('[data-inbox-terminal-trigger]')
    await chatTermTrigger.locator('[data-inbox-terminal-count]').waitFor({ state: 'visible', timeout: setupTimeoutMs })
    assert.equal((await chatTermTrigger.locator('[data-inbox-terminal-count]').innerText()).trim(), '3', `Chat header badge must show 3 active terminals (${width}px)`)
    await chatTermTrigger.click()
    const chatTermMenu = chatHeader.locator('[data-inbox-terminal-menu]')
    await chatTermMenu.waitFor({ state: 'visible', timeout: setupTimeoutMs })
    const chatMenuAriaLabel = (await chatTermMenu.getAttribute('aria-label')) || ''
    assert.ok(chatMenuAriaLabel.includes('(3)'), `Chat header terminal menu aria-label must include session count when >1 (${width}px, got=${chatMenuAriaLabel})`)
    const [chatHeaderBox, chatMenuBox, taskBannerBox] = await Promise.all([
      chatHeader.boundingBox(),
      chatTermMenu.boundingBox(),
      page.locator('[data-testid="task-banner"]').first().boundingBox().catch(() => null),
    ])
    assert.ok(chatMenuBox && chatMenuBox.x >= 0 && chatMenuBox.x + chatMenuBox.width <= width, `Chat header terminal popover must fit inside ${width}px viewport`)
    assert.ok(chatHeaderBox && chatMenuBox.y >= chatHeaderBox.y + chatHeaderBox.height - 4, `Chat header terminal popover must anchor right below chat header (${width}px)`)
    if (taskBannerBox) {
      const overlapCheck = await page.evaluate(({ menuRect, bannerRect }) => {
        const x = Math.max(menuRect.x, bannerRect.x) + Math.min(menuRect.width, bannerRect.width) / 2
        const y = Math.max(menuRect.y, bannerRect.y) + Math.max(2, Math.min(menuRect.y + menuRect.height, bannerRect.y + bannerRect.height) - Math.max(menuRect.y, bannerRect.y)) / 2
        const el = document.elementFromPoint(x, y)
        return Boolean(el && el.closest('[data-inbox-terminal-menu]'))
      }, { menuRect: chatMenuBox, bannerRect: taskBannerBox })
      assert.ok(overlapCheck, `Chat header terminal popover (z-30) must paint above ComposerTasks banner (z-10) without being covered (${width}px)`)
    }
    await page.screenshot({ path: path.join(output, `chat-header-terminal-many-${width}.png`) })
    await chatTermMenu.locator('[data-inbox-terminal-item="term-website"]').click()
    await chatTermMenu.waitFor({ state: 'detached', timeout: setupTimeoutMs })
    await openedTerminalPanel.waitFor({ state: 'visible', timeout: setupTimeoutMs })
    await openedTerminalPanel.locator('[data-work-title]', { hasText: 'Website Utama' }).waitFor({ state: 'visible', timeout: setupTimeoutMs })
    await openedTerminalPanel.locator('[data-work-back]').first().click()
    await openedTerminalPanel.waitFor({ state: 'detached', timeout: setupTimeoutMs })
  } else {
    assert.equal(await chatHeader.locator('[data-inbox-terminal-trigger]:visible').count(), 0, `Chat header duplicate terminal trigger must stay hidden with many terminals (${width}px)`)
    assert.equal(await page.locator('[data-inbox-terminal-trigger]:visible').count(), 1, `Exactly 1 terminal trigger must be visible with many terminals on desktop (${width}px)`)
  }
  setActiveTerminalSessions([])
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await page.waitForTimeout(100)
  if (width < 1200) {
    const back = page.locator('button[aria-label="Kembali ke percakapan"], button[aria-label="Back to conversations"]').first()
    if (await back.count() > 0 && await back.isVisible()) { await back.click(); await page.waitForTimeout(200) }
    await inboxList.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  }
}
