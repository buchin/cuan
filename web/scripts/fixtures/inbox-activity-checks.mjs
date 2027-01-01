// Isolated Playwright assertions for InboxActivity typing dots, bubble
// context menu, edit/delete, secret input card, and canned responses sync.
import path from 'node:path'
import assert from 'node:assert/strict'

export async function runInboxActivityChecks({
  page,
  output,
  origin,
  width,
  now,
  setupTimeoutMs,
  shouldCapture,
  verifyResolutionApproval,
  fixtureCannedResponses,
  handleApiRoute,
  browser,
  context,
  state,
}) {
  await verifyResolutionApproval()
  const activityBubble = page.locator('[data-response-state="running"].wa-message-bubble.wa-incoming[data-bubble-tail="incoming"]')
  await activityBubble.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await activityBubble.scrollIntoViewIfNeeded()
  const typingDots = activityBubble.getByTestId('inbox-activity-typing-dots')
  await typingDots.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const activityControls = page.locator('[data-testid="inbox-activity-controls"]')
  const stopReplyBtn = activityControls.getByRole('button', { name: /Hentikan respons|Stop reply/i })
  await stopReplyBtn.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const stopReplyVisibleText = (await stopReplyBtn.innerText()).trim()
  assert.equal(stopReplyVisibleText, '', `Stop button in progress bubble must be icon-only, got text "${stopReplyVisibleText}"`)
  const stopReplyAriaLabel = await stopReplyBtn.getAttribute('aria-label')
  const stopReplyTitle = await stopReplyBtn.getAttribute('title')
  assert.match(stopReplyAriaLabel || '', /^(Hentikan respons|Stop reply)$/i, `Stop button must have localized aria-label, got "${stopReplyAriaLabel}"`)
  assert.equal(stopReplyTitle, stopReplyAriaLabel, `Stop button title must match aria-label, got title="${stopReplyTitle}" aria-label="${stopReplyAriaLabel}"`)
  const stopReplyBox = await stopReplyBtn.boundingBox()
  assert.ok(stopReplyBox && stopReplyBox.width >= 44 && stopReplyBox.height >= 44, `Stop button touch target must be >= 44x44px, got ${stopReplyBox?.width}x${stopReplyBox?.height}`)
  const stopIconFill = await stopReplyBtn.locator('svg').first().evaluate(el => getComputedStyle(el).fill)
  assert.ok(stopIconFill && stopIconFill !== 'none' && stopIconFill !== 'rgba(0, 0, 0, 0)', `Stop icon must be filled (fill-current), got fill="${stopIconFill}"`)
  const detailBtn = activityControls.getByRole('button', { name: /Detail/i })
  await detailBtn.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const activityTextEl = activityBubble.getByTestId('inbox-activity-text')
  await activityTextEl.waitFor({ state: 'attached', timeout:setupTimeoutMs })
  const activityStatusClass = await activityTextEl.locator('..').getAttribute('class')
  assert.ok(activityStatusClass && activityStatusClass.includes('sr-only'), `Running activity text must stay screen-reader only (no visible words next to typing dots), got class="${activityStatusClass}"`)
  const bubbleBox = await activityBubble.boundingBox()
  const controlsBox = await activityControls.boundingBox()
  assert.ok(controlsBox && bubbleBox && controlsBox.y >= bubbleBox.y + bubbleBox.height - 1, 'Detail and Stop controls must be a separate row below the reply bubble')
  assert.ok(bubbleBox && bubbleBox.width <= 120, `Compact dots-only typing bubble width must stay <= 120px, got ${bubbleBox?.width}`)
  const dotsBox = await typingDots.boundingBox()
  assert.ok(
    dotsBox &&
      dotsBox.x >= bubbleBox.x - 1 &&
      dotsBox.x + dotsBox.width <= bubbleBox.x + bubbleBox.width + 1 &&
      dotsBox.y >= bubbleBox.y - 1 &&
      dotsBox.y + dotsBox.height <= bubbleBox.y + bubbleBox.height + 1,
    'typingDots must be contained inside assistant chat bubble',
  )
  const dotStyles = await typingDots.locator('span').evaluateAll(els =>
    els.map(el => {
      const s = getComputedStyle(el)
      return {
        borderRadius: s.borderRadius,
        width: s.width,
        height: s.height,
        animationName: s.animationName,
      }
    })
  )
  assert.equal(dotStyles.length, 3, 'TypingDots must render 3 dot spans')
  for (const d of dotStyles) {
    assert.equal(d.borderRadius, '9999px', `Typing dot must be circular (9999px), got ${d.borderRadius}`)
    assert.equal(d.width, d.height, `Typing dot must be equal width and height, got ${d.width}x${d.height}`)
  }
  await page.evaluate(() => document.documentElement.classList.remove('dark'))
  await page.waitForTimeout(100)
  await page.screenshot({ path: path.join(output, `typing-dots-${width}-light.png`) })
  await page.evaluate(() => document.documentElement.classList.add('dark'))
  await page.waitForTimeout(100)
  await page.screenshot({ path: path.join(output, `typing-dots-${width}-dark.png`) })

  // Completed reply attribution lives inside the reply bubble footer, on the
  // same row as the time and to its left — paired through reply_id=chat-1,
  // never as a separate line below the bubble or on the outgoing source.
  await page.evaluate(() => document.documentElement.classList.remove('dark'))
  const answeredRow=page.locator('[data-message-id="chat-1"]')
  const answeredBubble=answeredRow.locator('.wa-message-bubble').first()
  const answeredLabel=answeredBubble.locator('.wa-markdown-footer [data-testid="inbox-answered-by"]')
  await answeredLabel.waitFor({state:'visible',timeout:setupTimeoutMs})
  await answeredBubble.scrollIntoViewIfNeeded()
  assert.equal(await page.locator('[data-testid="inbox-answered-by"]').count(),1,'Answered-by label must appear exactly once in the agent room')
  const answeredText=(await answeredLabel.innerText()).trim()
  assert.match(answeredText,/^(Dijawab oleh|Answered by) Codex · gpt-6\.2-sol · medium$/, `Answered-by label must name the answering brain, got "${answeredText}"`)
  assert.equal(await page.locator('[data-message-id="source"] [data-testid="inbox-answered-by"]').count(),0,'Outgoing source message must never carry the answered-by label')
  const answeredBubbleBox=await answeredBubble.boundingBox()
  const answeredLabelBox=await answeredLabel.boundingBox()
  const answeredTimeBox=await answeredBubble.locator('.wa-message-meta time').boundingBox()
  assert.ok(answeredBubbleBox&&answeredLabelBox&&answeredTimeBox,'Answered bubble, label and time must all be visible before capture')
  assert.ok(
    answeredLabelBox.x>=answeredBubbleBox.x-1&&answeredLabelBox.x+answeredLabelBox.width<=answeredBubbleBox.x+answeredBubbleBox.width+1&&answeredLabelBox.y>=answeredBubbleBox.y-1&&answeredLabelBox.y+answeredLabelBox.height<=answeredBubbleBox.y+answeredBubbleBox.height+1,
    `Answered-by label must be inside the reply bubble at ${width}px (label=${JSON.stringify(answeredLabelBox)}, bubble=${JSON.stringify(answeredBubbleBox)})`,
  )
  assert.ok(answeredLabelBox.x+answeredLabelBox.width<=answeredTimeBox.x+1,`Answered-by label must sit left of the time at ${width}px (label=${JSON.stringify(answeredLabelBox)}, time=${JSON.stringify(answeredTimeBox)})`)
  assert.ok(answeredLabelBox.y<answeredTimeBox.y+answeredTimeBox.height&&answeredTimeBox.y<answeredLabelBox.y+answeredLabelBox.height,`Answered-by label and time must share one footer row at ${width}px`)
  const answeredLastParaBox=await answeredBubble.locator('.chat-markdown > p').last().boundingBox()
  assert.ok(answeredLastParaBox&&answeredTimeBox.y>=answeredLastParaBox.y+answeredLastParaBox.height-1,`Footer time must not overlap the last answer paragraph at ${width}px (para=${JSON.stringify(answeredLastParaBox)}, time=${JSON.stringify(answeredTimeBox)})`)
  assert.ok(answeredLabelBox.height<=48,`Answered-by label must stay one quiet line at ${width}px, got height=${answeredLabelBox.height}`)
  await page.screenshot({path:path.join(output,`answered-by-footer-${width}.png`)})
  await answeredLabel.click()
  const answeredDrawer=page.locator('dialog[data-slide-drawer]')
  await answeredDrawer.waitFor({state:'visible',timeout:setupTimeoutMs})
  assert.match(await answeredDrawer.getAttribute('aria-label')||'',/Detail respons|Response details/,'In-bubble answered-by label must open the response timeline')
  await answeredDrawer.getByTestId('slide-drawer-close').click()
  await answeredDrawer.waitFor({state:'hidden',timeout:setupTimeoutMs})

  // Verify message context menu UI, Edit message, Delete message, and non-owner restrictions
  await page.evaluate(() => document.documentElement.classList.remove('dark'))
  await page.goto(new URL('/inbox/work-fixture', origin).href, { waitUntil: 'domcontentloaded' })
  const userMsgRow = page.locator('[data-message-id="reply-out"]')
  await userMsgRow.waitFor({ state: 'visible', timeout: setupTimeoutMs })
  await userMsgRow.scrollIntoViewIfNeeded()

  // Open context menu on user-owned message (via right-click / contextmenu so it works identically on desktop & touch)
  await userMsgRow.locator('.wa-message-bubble').click({ button: 'right', timeout: setupTimeoutMs })
  const menuPanel = page.locator('[data-item-menu-panel][role="menu"]')
  await menuPanel.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  state.menuMetrics = await menuPanel.evaluate(el => {
    const s = getComputedStyle(el)
    const items = Array.from(el.querySelectorAll('[role="menuitem"]'))
    const firstItemRect = items[0]?.getBoundingClientRect()
    return {
      borderRadius: s.borderRadius,
      boxShadow: s.boxShadow,
      itemHeight: firstItemRect ? firstItemRect.height : 0,
      labels: items.map(i => i.textContent?.trim() || ''),
    }
  })
  assert.notEqual(state.menuMetrics.borderRadius, '0px', `Context menu must have rounded corners, got ${state.menuMetrics.borderRadius}`)
  assert.notEqual(state.menuMetrics.boxShadow, 'none', 'Context menu must have elevation shadow')
  assert.ok(state.menuMetrics.itemHeight >= 34 && state.menuMetrics.itemHeight <= 42, `Context menu item height should be compact & touch-friendly (34-42px), got ${state.menuMetrics.itemHeight}px`)
  assert.ok(state.menuMetrics.labels.includes('Edit pesan'), `User message menu must include 'Edit pesan', got ${JSON.stringify(state.menuMetrics.labels)}`)
  assert.ok(state.menuMetrics.labels.includes('Hapus pesan'), `User message menu must include 'Hapus pesan', got ${JSON.stringify(state.menuMetrics.labels)}`)
  await page.screenshot({ path: path.join(output, `message-context-menu-${width}.png`) })

  // Edit user message
  await menuPanel.getByRole('menuitem', { name: 'Edit pesan' }).click()
  const editTextarea = userMsgRow.locator('[data-message-edit-form] textarea')
  await editTextarea.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await editTextarea.fill('Sudut bubble chat diperbarui dan telah diedit.')
  await userMsgRow.locator('[data-message-edit-form]').getByRole('button', { name: /Simpan|Save/i }).click()
  await userMsgRow.getByText('Sudut bubble chat diperbarui dan telah diedit.').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await userMsgRow.getByText('(diedit)').waitFor({ state: 'visible', timeout:setupTimeoutMs })

  // Verify edit persists across reload
  await page.reload({ waitUntil: 'domcontentloaded' })
  await page.locator('[data-message-id="reply-out"]').getByText('Sudut bubble chat diperbarui dan telah diedit.').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.locator('[data-message-id="reply-out"]').getByText('(diedit)').waitFor({ state: 'visible', timeout:setupTimeoutMs })

  // Verify agent and system messages do NOT show Edit pesan / Hapus pesan
  for (const nonOwnerId of ['proposal-pending', 'room-ref']) {
    const nonOwnerRow = page.locator(`[data-message-id="${nonOwnerId}"]`)
    await nonOwnerRow.scrollIntoViewIfNeeded()
    await nonOwnerRow.locator('.wa-message-bubble').click({ button: 'right', timeout: setupTimeoutMs })
    await menuPanel.waitFor({ state: 'visible', timeout:setupTimeoutMs })
    const nonOwnerLabels = await menuPanel.locator('[role="menuitem"]').allTextContents()
    assert.ok(!nonOwnerLabels.includes('Edit pesan'), `Non-owner message ${nonOwnerId} must NOT have Edit pesan`)
    assert.ok(!nonOwnerLabels.includes('Hapus pesan'), `Non-owner message ${nonOwnerId} must NOT have Hapus pesan`)
    await page.keyboard.press('Escape')
    await menuPanel.waitFor({ state: 'hidden', timeout:setupTimeoutMs })
  }

  // Verify message reply triggers & accessibility on customer room and direct agent/bot room
  if (width === 1440) {
    for (const roomCase of [
      { id: 'work-fixture', label: 'customer' },
      { id: 'c-agent', label: 'agent' },
    ]) {
      await page.goto(new URL(`/inbox/${roomCase.id}`, origin).href, { waitUntil: 'domcontentloaded' })
      const msgRow = page.locator('[data-message-id="reply-code-block"]')
      await msgRow.waitFor({ state: 'visible', timeout: setupTimeoutMs })
      await msgRow.scrollIntoViewIfNeeded()
      const triggerBtn = msgRow.locator('[data-item-menu]').first()
      // On desktop (hover: hover, pointer: fine), trigger stays hidden until hover/focus
      const idleStyle = await triggerBtn.evaluate(el => {
        const s = getComputedStyle(el)
        return { opacity: s.opacity, pointerEvents: s.pointerEvents }
      })
      assert.equal(idleStyle.opacity, '0', `Desktop ${roomCase.label} message trigger must stay hidden when idle`)
      assert.equal(idleStyle.pointerEvents, 'none', `Desktop ${roomCase.label} message trigger must be pointer-events-none when idle`)

      await msgRow.locator('.message-actions').first().hover()
      const hoverStyle = await triggerBtn.evaluate(el => {
        const s = getComputedStyle(el)
        return { opacity: s.opacity, pointerEvents: s.pointerEvents }
      })
      assert.equal(hoverStyle.opacity, '1', `Desktop ${roomCase.label} message trigger must reveal on hover`)
      assert.equal(hoverStyle.pointerEvents, 'auto', `Desktop ${roomCase.label} message trigger must be interactive on hover`)
      if (shouldCapture(path.join(output, `message-actions-desktop-${width}-${roomCase.label}.png`))) {
        await page.screenshot({ path: path.join(output, `message-actions-desktop-${width}-${roomCase.label}.png`) })
      }

      // Active text selection must prevent right-click from opening the menu
      const selectablePara = msgRow.locator('.wa-message-bubble p').first()
      await selectablePara.evaluate(el => {
        const range = document.createRange()
        range.selectNodeContents(el)
        const sel = window.getSelection()
        sel?.removeAllRanges()
        sel?.addRange(range)
      })
      await selectablePara.dispatchEvent('contextmenu', { button: 2, bubbles: true, cancelable: true })
      assert.equal(await menuPanel.count(), 0, `Right-click with active text selection must NOT open menu in ${roomCase.label}`)
      await page.evaluate(() => window.getSelection()?.removeAllRanges())

      // Right-click without selection opens menu
      await msgRow.locator('.wa-message-bubble').click({ button: 'right', timeout: setupTimeoutMs })
      await menuPanel.waitFor({ state: 'visible', timeout: setupTimeoutMs })
      await page.keyboard.press('Escape')
      await menuPanel.waitFor({ state: 'hidden', timeout: setupTimeoutMs })

      // Shift+F10 keyboard shortcut opens menu
      await msgRow.locator('.message-actions').first().dispatchEvent('keydown', { key: 'F10', shiftKey: true, bubbles: true, cancelable: true })
      await menuPanel.waitFor({ state: 'visible', timeout: setupTimeoutMs })
      await page.keyboard.press('Escape')
      await menuPanel.waitFor({ state: 'hidden', timeout: setupTimeoutMs })
    }
    await page.goto(new URL('/inbox/work-fixture', origin).href, { waitUntil: 'domcontentloaded' })
  }

  if (width === 390) {
    const mobileTouchContext = await browser.newContext({
      viewport: { width: 390, height: 844 },
      hasTouch: true,
      isMobile: true,
    })
    await mobileTouchContext.addInitScript(() => {
      localStorage.setItem('cuan-language', 'id')
      localStorage.setItem('cuan_token', 'isolated-fixture')
    })
    const mobilePage = await mobileTouchContext.newPage()
    mobilePage.setDefaultNavigationTimeout(setupTimeoutMs)
    mobilePage.setDefaultTimeout(setupTimeoutMs)
    try {
      await mobilePage.route('**/api/**', handleApiRoute)
      for (const roomCase of [
        { id: 'work-fixture', label: 'customer' },
        { id: 'c-agent', label: 'agent' },
      ]) {
        await mobilePage.goto(new URL(`/inbox/${roomCase.id}`, origin).href, { waitUntil: 'domcontentloaded' })
        const codeRow = mobilePage.locator('[data-message-id="reply-code-block"]')
        await codeRow.waitFor({ state: 'visible', timeout: setupTimeoutMs })
        await codeRow.scrollIntoViewIfNeeded()

        // Confirm touch/coarse pointer media query is active
        const mediaInfo = await mobilePage.evaluate(() => ({
          hoverNone: matchMedia('(hover: none)').matches,
          pointerCoarse: matchMedia('(pointer: coarse)').matches,
        }))
        assert.ok(mediaInfo.hoverNone || mediaInfo.pointerCoarse, `Mobile touch context must emulate touch pointer (got ${JSON.stringify(mediaInfo)})`)

        // 1. Subtle "..." trigger must be visible and tappable on mobile (not opacity-0 / pointer-events-none)
        const triggerBtn = codeRow.locator('[data-item-menu]').first()
        const triggerStyle = await triggerBtn.evaluate(el => {
          const s = getComputedStyle(el)
          const r = el.getBoundingClientRect()
          return { opacity: parseFloat(s.opacity), pointerEvents: s.pointerEvents, width: r.width, height: r.height }
        })
        assert.ok(triggerStyle.opacity > 0.2 && triggerStyle.opacity <= 0.7, `Mobile ${roomCase.label} trigger should be subtly visible (0.2 < opacity <= 0.7), got ${triggerStyle.opacity}`)
        assert.equal(triggerStyle.pointerEvents, 'auto', `Mobile ${roomCase.label} trigger must have pointer-events: auto`)
        assert.ok(triggerStyle.width >= 40 && triggerStyle.height >= 40, `Mobile ${roomCase.label} trigger must have >=40px tap target, got ${triggerStyle.width}x${triggerStyle.height}`)

        // Tapping "..." opens menu with Quote message option
        await triggerBtn.tap()
        const mobileMenu = mobilePage.locator('[data-item-menu-panel][role="menu"]')
        await mobileMenu.waitFor({ state: 'visible', timeout: setupTimeoutMs })
        const quoteOption = mobileMenu.getByRole('menuitem', { name: /Kutip pesan|Quote message/i })
        await quoteOption.waitFor({ state: 'visible', timeout: setupTimeoutMs })
        if (shouldCapture(path.join(output, `message-actions-mobile-390-${roomCase.label}.png`))) {
          await mobilePage.screenshot({ path: path.join(output, `message-actions-mobile-390-${roomCase.label}.png`) })
        }
        await quoteOption.tap()
        const composerInput = mobilePage.locator('textarea.wa-input, textarea.calm-input').first()
        await composerInput.waitFor({ state: 'visible', timeout: setupTimeoutMs })
        const quotedValue = await composerInput.inputValue()
        assert.ok(quotedValue.includes('> '), `Tapping Quote message must insert Markdown quote in ${roomCase.label}, got: ${JSON.stringify(quotedValue)}`)
        await composerInput.fill('')

        // 2. Long-press 620ms & swipe checks using real Chromium touch input (CDP)
        const mobileCdp = await mobileTouchContext.newCDPSession(mobilePage)
        const dispatchTouchSwipe = async ({ startX, startY, dx, dy = 0, holdMs = 0 }) => {
          await mobileCdp.send('Input.dispatchTouchEvent', {
            type: 'touchStart',
            touchPoints: [{ x: Math.round(startX), y: Math.round(startY), id: 1 }],
          })
          if (holdMs > 0) await mobilePage.waitForTimeout(holdMs)
          if (dx !== 0 || dy !== 0) {
            const steps = 8
            for (let i = 1; i <= steps; i++) {
              await mobileCdp.send('Input.dispatchTouchEvent', {
                type: 'touchMove',
                touchPoints: [{
                  x: Math.round(startX + (dx * i) / steps),
                  y: Math.round(startY + (dy * i) / steps),
                  id: 1,
                }],
              })
              await mobilePage.waitForTimeout(16)
            }
          }
          await mobileCdp.send('Input.dispatchTouchEvent', {
            type: 'touchEnd',
            touchPoints: [],
          })
          await mobilePage.waitForTimeout(80)
        }

        const safeText = codeRow.locator('.wa-message-bubble p').first()
        const safeBox = await safeText.boundingBox()
        assert.ok(safeBox, 'Safe text element must have bounding box')
        await dispatchTouchSwipe({ startX: safeBox.x + safeBox.width / 2, startY: safeBox.y + safeBox.height / 2, dx: 0, holdMs: 620 })
        assert.equal(await mobileMenu.count(), 0, `620ms touch long-press on message bubble must NOT hijack native text selection in ${roomCase.label}`)

        // 3. Swipe left inside <pre> code block must NOT trigger swipe-to-reply
        const preEl = codeRow.locator('pre').first()
        await preEl.scrollIntoViewIfNeeded()
        const preBox = await preEl.boundingBox()
        assert.ok(preBox, 'Code block <pre> must have bounding box')
        await dispatchTouchSwipe({ startX: preBox.x + Math.min(180, preBox.width - 30), startY: preBox.y + preBox.height / 2, dx: -110 })
        assert.equal(await composerInput.inputValue(), '', `Swipe left inside code block must NOT trigger reply in ${roomCase.label}`)

        // 4. Swipe left inside .chat-table must NOT trigger swipe-to-reply
        const tableRow = mobilePage.locator('[data-message-id="reply-wide-table"]')
        await tableRow.scrollIntoViewIfNeeded()
        const tableEl = tableRow.locator('.chat-table').first()
        const tableBox = await tableEl.boundingBox()
        assert.ok(tableBox, 'Wide table .chat-table must have bounding box')
        await dispatchTouchSwipe({ startX: tableBox.x + Math.min(180, tableBox.width - 30), startY: tableBox.y + tableBox.height / 2, dx: -110 })
        assert.equal(await composerInput.inputValue(), '', `Swipe left inside wide table must NOT trigger reply in ${roomCase.label}`)

        // 5. Swipe left near screen edge (<=24px) must NOT trigger swipe-to-reply
        const edgeRow = mobilePage.locator('[data-message-id="chat-0"]')
        await edgeRow.scrollIntoViewIfNeeded()
        const edgeBox = await edgeRow.locator('.wa-message-bubble').first().boundingBox()
        assert.ok(edgeBox, 'Normal bubble must have bounding box')
        await dispatchTouchSwipe({ startX: 390 - 10, startY: edgeBox.y + edgeBox.height / 2, dx: -110 })
        assert.equal(await composerInput.inputValue(), '', `Swipe left from screen edge must NOT trigger reply in ${roomCase.label}`)

        // 6. Swipe left in safe bubble area MUST trigger swipe-to-reply
        await dispatchTouchSwipe({ startX: edgeBox.x + edgeBox.width * 0.6, startY: edgeBox.y + edgeBox.height / 2, dx: -110 })
        const swipedQuote = await composerInput.inputValue()
        assert.ok(swipedQuote.includes('> '), `Swipe left in safe area must insert Markdown quote in ${roomCase.label}, got: ${JSON.stringify(swipedQuote)}`)
        await composerInput.fill('')
        await mobileCdp.detach()
      }
    } finally {
      await mobileTouchContext.close()
    }
  }

  // Delete user message with confirmation and verify persistence across reload
  const userMsgAfterReload = page.locator('[data-message-id="reply-out"]')
  await userMsgAfterReload.scrollIntoViewIfNeeded()
  await userMsgAfterReload.locator('.wa-message-bubble').click({ button: 'right', timeout: setupTimeoutMs })
  await menuPanel.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await menuPanel.getByRole('menuitem', { name: 'Hapus pesan' }).click()
  const confirmDeleteBtn = page.locator('[data-confirm-delete-message]')
  await confirmDeleteBtn.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await confirmDeleteBtn.click()
  await userMsgAfterReload.waitFor({ state: 'detached', timeout:setupTimeoutMs })
  await page.reload({ waitUntil: 'domcontentloaded' })
  await page.locator('[data-message-id="proposal-pending"]').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await page.locator('[data-message-id="reply-out"]').count(), 0, 'Deleted message must remain deleted after reload')

  // Verify secret_input masked password field inside assistant bubble, submission, and zero plaintext exposure
  const secretMsgRow = page.locator('[data-message-id="secret-prompt"]')
  await secretMsgRow.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await secretMsgRow.scrollIntoViewIfNeeded()
  const secretCard = secretMsgRow.locator('[data-testid="secret-input-card"]')
  await secretCard.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const secretField = secretCard.locator('[data-testid="secret-input-field"]')
  const secretSubmit = secretCard.locator('[data-testid="secret-input-submit"]')
  assert.equal(await secretField.getAttribute('type'), 'password', 'Secret input must render as type="password"')
  assert.ok(await secretSubmit.isVisible(), 'Secret input submit button must be visible')
  const secretBubbleBox = await secretMsgRow.locator('.wa-message-bubble').boundingBox()
  const secretCardBox = await secretCard.boundingBox()
  assert.ok(
    secretBubbleBox && secretCardBox &&
      secretCardBox.x >= secretBubbleBox.x - 1 &&
      secretCardBox.x + secretCardBox.width <= secretBubbleBox.x + secretBubbleBox.width + 1,
    'SecretInputCard must be contained inside assistant chat bubble',
  )
  await page.screenshot({ path: path.join(output, `secret-input-pending-${width}.png`) })

  await secretField.fill('sk-tebar-fixture-secret-999')
  await secretCard.locator('[data-testid="secret-input-toggle"]').click()
  assert.equal(await secretField.getAttribute('type'), 'text', 'Toggle must reveal secret when clicked')
  await secretCard.locator('[data-testid="secret-input-toggle"]').click()
  assert.equal(await secretField.getAttribute('type'), 'password', 'Toggle must mask secret again')
  await secretSubmit.click()
  await secretCard.locator('[data-testid="secret-input-submitted"]').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const bodyTextAfterSecret = await page.evaluate(() => document.body.innerText)
  assert.ok(!bodyTextAfterSecret.includes('sk-tebar-fixture-secret-999'), 'Raw secret must NEVER appear in chat DOM after submit')
  await page.screenshot({ path: path.join(output, `secret-input-submitted-${width}.png`) })

  // Verify generic MCP elicitation form renders and submits through the authenticated continuation route.
  const mcpPromptRow=page.locator('[data-message-id="mcp-input-prompt"]')
  await mcpPromptRow.waitFor({state:'visible',timeout:setupTimeoutMs})
  await mcpPromptRow.scrollIntoViewIfNeeded()
  const mcpInputCard=mcpPromptRow.locator('[data-testid="mcp-input-card"]')
  await mcpInputCard.waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`mcp-input-pending-${width}.png`)})
  await mcpInputCard.locator('[data-testid="mcp-input-format"]').selectOption('Markdown')
  await mcpInputCard.locator('[data-testid="mcp-input-destination"]').fill('halaman utama')
  await mcpInputCard.locator('[data-testid="mcp-input-submit"]').click()
  await mcpInputCard.locator('[data-testid="mcp-input-submitted"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`mcp-input-submitted-${width}.png`)})

  const mcpURLRow=page.locator('[data-message-id="mcp-url-input-prompt"]')
  await mcpURLRow.waitFor({state:'visible',timeout:setupTimeoutMs})
  await mcpURLRow.evaluate(el=>el.scrollIntoView({block:'start',behavior:'instant'}))
  const mcpURLCard=mcpURLRow.locator('[data-testid="mcp-input-card"]')
  await mcpURLCard.waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`mcp-input-url-pending-${width}.png`)})
  const [providerPage]=await Promise.all([page.waitForEvent('popup'),mcpURLCard.getByRole('button',{name:'Buka situs provider'}).click()])
  await providerPage.getByText('Authorization complete.').waitFor({state:'visible',timeout:setupTimeoutMs})
  await providerPage.close()
  await mcpURLCard.getByRole('button',{name:'Saya sudah selesai'}).click()
  await mcpURLCard.locator('[data-testid="mcp-input-submit"]').click()
  await mcpURLCard.locator('[data-testid="mcp-input-submitted"]').waitFor({state:'visible',timeout:setupTimeoutMs})
  await page.screenshot({path:path.join(output,`mcp-input-url-submitted-${width}.png`)})

  // Verify DevNull Daily Ship Log proposal renders inline image preview + 1-click ApprovalCard
  const devnullRow = page.locator('[data-message-id="devnull-proposal"]')
  await devnullRow.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullRow.scrollIntoViewIfNeeded()
  const devnullImg = devnullRow.locator('img[alt="s70-desktop-inbox-mail.png"]')
  await devnullImg.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  const devnullImgReady = await devnullImg.evaluate((el) => el.complete && el.naturalWidth > 0)
  assert.ok(devnullImgReady, 'DevNull proposal image preview must load with naturalWidth > 0')
  const devnullCard = devnullRow.locator('[data-testid="approval-card"]')
  await devnullCard.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByText('Posting Daily Ship Log ke dev-null.sh').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByText('Menyetujui akan langsung memposting draft di atas ke dev-null.sh.').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByText(/open-source v1\.0/).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByRole('button', { name: 'Setuju & Posting' }).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullCard.getByRole('button', { name: /Ubah rencana|Change plan/i }).waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await devnullImg.scrollIntoViewIfNeeded()
  await devnullRow.screenshot({ path: path.join(output, `devnull-proposal-preview-${width}.png`) })

  // Verify Quick Reply (Canned Responses) Zap picker & cross-device slash autocomplete sync on mobile & desktop
  const cannedTrigger = page.locator('#compose-panel button[aria-haspopup="dialog"]')
  await cannedTrigger.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await cannedTrigger.click()
  await page.getByText('/halo').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.screenshot({ path: path.join(output, `quick-reply-popover-${width}.png`) })
  await page.keyboard.press('Escape')
  await page.getByText('/halo').waitFor({ state: 'hidden', timeout:setupTimeoutMs })

  // Simulate adding a template from another device (e.g. phone) while this tab stays open
  fixtureCannedResponses.unshift({
    id: 'canned-promo-hp',
    shortcut: 'promo-hp',
    title: 'Promo dari HP',
    content: 'Halo! Ini promo terbaru dari HP.',
    category: 'sales',
    created_at: now,
    updated_at: new Date(Date.parse(now) + 120000).toISOString(),
  })
  const quickReplyComposer = page.locator('[data-primary-composer]')
  // Type like a user: clear any preserved draft with the keyboard, then
  // real keystrokes. A synthetic fill can leave the controlled component's
  // state ahead of the DOM (observed: DOM value '/promo', no slash
  // activation fetch, no popup), and a preserved draft that already ends
  // in a slash token would suppress the activation transition entirely.
  await quickReplyComposer.click()
  await page.keyboard.press('Control+a')
  await page.keyboard.press('Backspace')
  await quickReplyComposer.pressSequentially('/promo')
  const slashMatchBtn = page.locator('#compose-panel button', { hasText: '/promo-hp' })
  await slashMatchBtn.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.screenshot({ path: path.join(output, `quick-reply-slash-${width}.png`) })
  await slashMatchBtn.click()
  assert.equal(await quickReplyComposer.inputValue(), 'Halo! Ini promo terbaru dari HP.', 'Selecting synced slash template must fill composer')
  await quickReplyComposer.fill('')

  // Simulate another template added while tab was unfocused, then tab regains focus
  fixtureCannedResponses.unshift({
    id: 'canned-followup',
    shortcut: 'followup',
    title: 'Follow Up Pelanggan',
    content: 'Apakah ada kendala lain yang bisa kami bantu?',
    category: 'support',
    created_at: now,
    updated_at: new Date(Date.parse(now) + 180000).toISOString(),
  })
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await cannedTrigger.click()
  await page.getByText('/followup').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.keyboard.press('Escape')
}
