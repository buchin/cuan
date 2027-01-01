// Visual verification of InboxActivity dynamic rotating status text
import fsSync from 'node:fs'
import fs from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
import assert from 'node:assert/strict'
import { createServer } from 'vite'
import { chromiumLaunchOptions, loadChromium } from './lib/playwright.mjs'

const chromium = loadChromium()

const outputArg = process.argv[2] || process.env.CUAN_TASK_ARTIFACTS_DIR
if (!outputArg) throw new Error('Supply an output directory')
const output = path.resolve(outputArg)
await fs.mkdir(output, { recursive: true, mode: 0o700 })

const webRoot = path.resolve('web')
process.chdir(webRoot)

const server = await createServer({
  root: webRoot,
  server: { host: '127.0.0.1', port: 0 },
  plugins: [{
    name: 'inbox-activity-html',
    configureServer(server) {
      server.middlewares.use(async (req, res, next) => {
        if (req.url === '/' || req.url.startsWith('/activity-fixture')) {
          res.setHeader('Content-Type', 'text/html')
          res.end(await server.transformIndexHtml('/', '<!DOCTYPE html><html class="dark"><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body class="bg-background text-foreground"><div id="root"></div><script type="module" src="/tests/inbox-activity-fixture.tsx"></script></body></html>'))
        } else next()
      })
    }
  }]
})

await server.listen()
const origin = server.resolvedUrls.local[0]
let browser

try {
  browser = await chromium.launch(chromiumLaunchOptions())

  // Test Mobile (390px) and Desktop (1440px)
  for (const width of [390, 1440]) {
    const isMobile = width === 390
    const context = await browser.newContext({
      viewport: { width, height: isMobile ? 844 : 900 },
      hasTouch: isMobile,
    })

    // 1. Dark Mode (Matching user's screenshot environment)
    const page = await context.newPage()
    await page.goto(new URL('/activity-fixture', origin).href, { waitUntil: 'networkidle' })
    await page.evaluate(() => document.documentElement.classList.add('dark'))

    const activityTextEl = page.locator('[data-testid="inbox-activity-text"]')
    await activityTextEl.waitFor({ state: 'attached', timeout: 5000 })
    const statusCls = await activityTextEl.locator('..').getAttribute('class')
    assert.ok(statusCls && statusCls.includes('sr-only'), `Running typing indicator must hide visible words next to dots (got class="${statusCls}")`)

    const typingDotsEl = page.locator('[data-testid="inbox-activity-typing-dots"]')
    await typingDotsEl.waitFor({ state: 'visible', timeout: 5000 })
    assert.ok(await typingDotsEl.isVisible(), 'Typing dots indicator must be visible')

    // Bubble stop button must be icon-only, filled square, >= 44x44px touch target, with localized aria-label & title
    const activityWrapper = page.locator('[data-testid="inbox-activity-wrapper"]')
    assert.equal(await page.locator('[data-testid="empty-completed-activity-wrapper"] [data-response-state]').count(), 0, 'Empty completed placeholder bubble must not render')
    assert.equal(await page.locator('[data-testid="inbox-activity-queued-wrapper"] [data-response-state="queued"]').count(), 1, 'Queued reply status must remain visible')
    assert.equal(await page.locator('[data-testid="failed-activity-wrapper"] [data-response-state="failed"]').count(), 1, 'Failed reply status must remain visible')
    assert.equal(await page.locator('[data-testid="interrupted-activity-wrapper"] [data-response-state="interrupted"]').count(), 1, 'Interrupted reply status must remain visible')
    const activityBubble = activityWrapper.locator('[data-response-state="running"]')
    const activityControls = activityWrapper.getByTestId('inbox-activity-controls')
    const activityBubbleBox = await activityBubble.boundingBox()
    const activityControlsBox = await activityControls.boundingBox()
    assert.ok(activityBubbleBox && activityControlsBox, 'Reply bubble and separate controls row must both render')
    assert.ok(activityControlsBox.y >= activityBubbleBox.y + activityBubbleBox.height - 1, 'Detail and Stop controls must sit below the reply bubble')
    const bubbleStopBtn = activityWrapper.getByRole('button', { name: /Hentikan respons|Stop reply/i })
    await bubbleStopBtn.waitFor({ state: 'visible', timeout: 5000 })
    const stopVisibleText = (await bubbleStopBtn.innerText()).trim()
    assert.equal(stopVisibleText, '', `Bubble stop button must be icon-only, got "${stopVisibleText}"`)
    const stopAria = await bubbleStopBtn.getAttribute('aria-label')
    const stopTitle = await bubbleStopBtn.getAttribute('title')
    assert.match(stopAria || '', /^(Hentikan respons|Stop reply)$/i, `Expected localized aria-label, got "${stopAria}"`)
    assert.equal(stopTitle, stopAria, `Expected title matching aria-label, got title="${stopTitle}" aria-label="${stopAria}"`)
    const stopBox = await bubbleStopBtn.boundingBox()
    assert.ok(stopBox && stopBox.width >= 44 && stopBox.height >= 44, `Stop button must be >= 44x44px, got ${stopBox?.width}x${stopBox?.height}`)
    const stopFill = await bubbleStopBtn.locator('svg').first().evaluate(el => getComputedStyle(el).fill)
    assert.ok(stopFill && stopFill !== 'none' && stopFill !== 'rgba(0, 0, 0, 0)', `Stop icon must be filled, got "${stopFill}"`)

    const incomingAction = page.getByTestId('incoming-action-bubble')
    const outgoingAction = page.getByTestId('outgoing-action-bubble')
    const incomingTrigger = incomingAction.locator('xpath=../..').locator('[data-item-menu]')
    const outgoingTrigger = outgoingAction.locator('xpath=../..').locator('[data-item-menu]')
    const incomingBox = await incomingAction.boundingBox()
    const outgoingBox = await outgoingAction.boundingBox()
    const incomingMenuBox = await incomingTrigger.boundingBox()
    const outgoingMenuBox = await outgoingTrigger.boundingBox()
    assert.ok(incomingBox && outgoingBox && incomingMenuBox && outgoingMenuBox, 'Both message bubbles and action buttons must be visible in the real ItemActions fixture')
    assert.ok(incomingMenuBox.x >= incomingBox.x + incomingBox.width - 1, `Incoming action menu must sit outside right edge: bubble=${JSON.stringify(incomingBox)} menu=${JSON.stringify(incomingMenuBox)}`)
    assert.ok(outgoingMenuBox.x + outgoingMenuBox.width <= outgoingBox.x + 1, `Outgoing action menu must sit outside left edge: bubble=${JSON.stringify(outgoingBox)} menu=${JSON.stringify(outgoingMenuBox)}`)
    if (width >= 500) {
      const paneBox = await incomingAction.locator('xpath=../../..').boundingBox()
      assert.ok(paneBox && incomingBox.width <= paneBox.width * 0.82 && outgoingBox.width <= paneBox.width * 0.82, `Bubbles must leave clear opposite-lane space in the 576px desktop pane: pane=${JSON.stringify(paneBox)} incoming=${JSON.stringify(incomingBox)} outgoing=${JSON.stringify(outgoingBox)}`)
    }
    await incomingAction.locator('xpath=../../..').hover()
    await incomingTrigger.waitFor({ state: 'visible' })
    assert.equal(await incomingTrigger.evaluate((el) => getComputedStyle(el).pointerEvents), 'auto', 'Incoming menu button must be interactive when its row is hovered')
    await outgoingAction.locator('xpath=../../..').hover()
    await outgoingTrigger.waitFor({ state: 'visible' })
    assert.equal(await outgoingTrigger.evaluate((el) => getComputedStyle(el).pointerEvents), 'auto', 'Outgoing menu button must be interactive when its row is hovered')
    const outgoingTime = outgoingAction.locator('.wa-message-meta time')
    assert.equal((await outgoingTime.innerText()).trim(), '10:59', 'Outgoing timestamp must remain visible inside the bubble')
    const outgoingBubbleBox = await outgoingAction.boundingBox()
    const outgoingMetaBox = await outgoingAction.locator('.wa-message-meta').boundingBox()
    assert.ok(outgoingBubbleBox && outgoingMetaBox, 'Outgoing bubble and timestamp/check metadata must both render')
    assert.ok(
      outgoingMetaBox.x >= outgoingBubbleBox.x - 1 &&
        outgoingMetaBox.x + outgoingMetaBox.width <= outgoingBubbleBox.x + outgoingBubbleBox.width + 1 &&
        outgoingMetaBox.y >= outgoingBubbleBox.y - 1 &&
        outgoingMetaBox.y + outgoingMetaBox.height <= outgoingBubbleBox.y + outgoingBubbleBox.height + 1,
      `Outgoing timestamp and check must stay inside the bubble at ${width}px (bubble=${JSON.stringify(outgoingBubbleBox)}, meta=${JSON.stringify(outgoingMetaBox)})`,
    )
    await page.screenshot({ path: path.join(output, `message-actions-${width}-dark.png`), fullPage: true })

    // Keep sr-only accessible status text accurate without showing words next to dots.
    const initialText = await activityTextEl.textContent()
    console.log(`[${width}px Dark] Initial sr-only text: "${initialText}"`)
    assert.equal(initialText, 'Exploring workspace…', 'Initial activity text must be Exploring workspace…')
    assert.ok(activityBubbleBox.width <= 120, `Running dots-only bubble must stay compact (<=120px), got ${activityBubbleBox.width}px`)

    const boxBefore = await typingDotsEl.boundingBox()

    // Take screenshot of Initial State (dots-only)
    const initialCaptureName = `inbox-activity-exploring-workspace-${width}-dark.png`
    await page.screenshot({ path: path.join(output, initialCaptureName) })
    await page.screenshot({ path: path.join(output, `inbox-activity-thinking-${width}-dark.png`) })
    console.log(`Saved: ${initialCaptureName}`)

    // Wait 3.8s for rotation (still sr-only, zero layout shift)
    console.log(`Waiting for rotation at ${width}px...`)
    await page.waitForTimeout(3800)

    const rotatedText = await activityTextEl.textContent()
    console.log(`[${width}px Dark] Rotated sr-only text: "${rotatedText}"`)
    assert.equal(rotatedText, 'Analyzing tasks…', 'After rotation, activity text must be Analyzing tasks…')

    const boxAfter = await typingDotsEl.boundingBox()
    // Verify zero layout shift: y position must be identical
    assert.ok(
      Math.abs(boxBefore.y - boxAfter.y) < 1.0,
      `Zero vertical layout shift: before y=${boxBefore.y}, after y=${boxAfter.y}`,
    )

    // Take screenshot of Rotated State (Analyzing tasks…)
    const rotatedCaptureName = `inbox-activity-analyzing-tasks-${width}-dark.png`
    await page.screenshot({ path: path.join(output, rotatedCaptureName) })
    await page.screenshot({ path: path.join(output, `inbox-activity-analyzing-${width}-dark.png`) })
    console.log(`Saved: ${rotatedCaptureName}`)

    // Verify queued status row above composer (mobile 390px and desktop 1440px)
    const queuedWrapper = page.locator('[data-testid="inbox-activity-queued-wrapper"]')
    await queuedWrapper.waitFor({ state: 'visible', timeout: 5000 })
    const queuedStatusEl = queuedWrapper.locator('[role="status"]')
    const queuedStatusText = (await queuedStatusEl.innerText()).trim()
    assert.equal(queuedStatusText, 'Menunggu respon pesan sebelumnya…')
    const queuedStatusBox = await queuedStatusEl.boundingBox()
    assert.ok(queuedStatusBox && queuedStatusBox.height <= 36, `Queued status text must not wrap into 3 cramped lines at ${width}px, got height=${queuedStatusBox?.height}`)

    const durationEl = queuedWrapper.locator('span.tabular-nums').first()
    const durationText = (await durationEl.innerText()).trim()
    assert.match(durationText, /^\d+s$/, `Duration must be a single unbroken unit like "5s", got "${durationText}"`)
    const durationBox = await durationEl.boundingBox()
    assert.ok(durationBox && durationBox.height <= 22, `Duration "${durationText}" must stay on a single line at ${width}px, got height=${durationBox?.height}`)

    const detailBtn = queuedWrapper.locator('button', { hasText: 'Detail' })
    const cancelBtn = queuedWrapper.locator('button', { hasText: 'Batalkan antrean' })
    assert.ok(await detailBtn.isVisible(), 'Detail button must be visible')
    assert.ok(await cancelBtn.isVisible(), 'Batalkan antrean button must be visible')
    const detailBox = await detailBtn.boundingBox()
    const cancelBox = await cancelBtn.boundingBox()
    assert.ok(detailBox && cancelBox, 'Both Detail and Batalkan antrean buttons must have bounding boxes')
    const overlaps = !(
      detailBox.x + detailBox.width <= cancelBox.x ||
      cancelBox.x + cancelBox.width <= detailBox.x ||
      detailBox.y + detailBox.height <= cancelBox.y ||
      cancelBox.y + cancelBox.height <= detailBox.y
    )
    assert.ok(!overlaps, `Detail and Batalkan antrean buttons must not overlap at ${width}px`)

    // A finished reply must name the brain that answered, in the owner's words:
    // a product name, never a routing id or a harness. The label lives
    // inside the reply bubble footer, on the same row as the time and to
    // its left — never as a separate line below the bubble.
    const answeredWrapper = page.locator('[data-testid="inbox-answered-by-wrapper"]')
    const answeredBubble = answeredWrapper.locator('[data-testid="answered-bubble"]')
    const answeredEl = answeredBubble.locator('.wa-markdown-footer [data-testid="inbox-answered-by"]')
    await answeredEl.waitFor({ state: 'visible', timeout: 5000 })
    assert.equal(
      await answeredWrapper.locator('[data-testid="inbox-answered-by"]').count(),
      1,
      'Answered-by label must appear exactly once (in the bubble footer, not duplicated below it)',
    )
    const answeredText = (await answeredEl.innerText()).trim()
    console.log(`[${width}px] Answered attribution: "${answeredText}"`)
    assert.ok(
      answeredText.includes('Gemini 3.8 Flash (Medium)'),
      `Attribution must name the model that answered, got "${answeredText}"`,
    )
    assert.match(
      answeredText,
      /^(Dijawab oleh|Answered by) /,
      `Attribution must be localized and read as a sentence, got "${answeredText}"`,
    )
    assert.ok(
      !/agy|harness|gemini-3\.8-flash-medium|acct_|byok_/i.test(answeredText),
      `Attribution must not expose routing internals, got "${answeredText}"`,
    )
    const answeredBox = await answeredEl.boundingBox()
    assert.ok(
      answeredBox && answeredBox.height <= 48,
      `Attribution must stay one quiet line at ${width}px, got height=${answeredBox?.height}`,
    )
    const answeredBubbleBox = await answeredBubble.boundingBox()
    const answeredTimeEl = answeredBubble.locator('.wa-message-meta time')
    const answeredTimeBox = await answeredTimeEl.boundingBox()
    await answeredBubble.scrollIntoViewIfNeeded()
    const answeredBubbleBoxAfterScroll = await answeredBubble.boundingBox()
    const answeredBoxAfterScroll = await answeredEl.boundingBox()
    const answeredTimeBoxAfterScroll = await answeredTimeEl.boundingBox()
    assert.ok(answeredBubbleBoxAfterScroll && answeredBoxAfterScroll && answeredTimeBoxAfterScroll, 'Answered bubble, label and time must all have boxes')
    assert.ok(
      answeredBoxAfterScroll.x >= answeredBubbleBoxAfterScroll.x - 1 &&
        answeredBoxAfterScroll.x + answeredBoxAfterScroll.width <= answeredBubbleBoxAfterScroll.x + answeredBubbleBoxAfterScroll.width + 1 &&
        answeredBoxAfterScroll.y >= answeredBubbleBoxAfterScroll.y - 1 &&
        answeredBoxAfterScroll.y + answeredBoxAfterScroll.height <= answeredBubbleBoxAfterScroll.y + answeredBubbleBoxAfterScroll.height + 1,
      `Answered-by label must be inside the reply bubble at ${width}px (label=${JSON.stringify(answeredBoxAfterScroll)}, bubble=${JSON.stringify(answeredBubbleBoxAfterScroll)})`,
    )
    assert.ok(
      answeredBoxAfterScroll.x + answeredBoxAfterScroll.width <= answeredTimeBoxAfterScroll.x + 1,
      `Answered-by label must sit left of the time on the same footer row at ${width}px (label=${JSON.stringify(answeredBoxAfterScroll)}, time=${JSON.stringify(answeredTimeBoxAfterScroll)})`,
    )
    assert.ok(
      answeredBoxAfterScroll.y < answeredTimeBoxAfterScroll.y + answeredTimeBoxAfterScroll.height &&
        answeredTimeBoxAfterScroll.y < answeredBoxAfterScroll.y + answeredBoxAfterScroll.height,
      `Answered-by label and time must share one row at ${width}px`,
    )
    const answeredLastParaBox = await answeredBubble.locator('.chat-markdown > p').last().boundingBox()
    assert.ok(
      answeredLastParaBox && answeredTimeBoxAfterScroll.y >= answeredLastParaBox.y + answeredLastParaBox.height - 1,
      `Footer time must not overlap the last answer paragraph at ${width}px (para=${JSON.stringify(answeredLastParaBox)}, time=${JSON.stringify(answeredTimeBoxAfterScroll)})`,
    )
    assert.ok(answeredBubbleBox && answeredBubbleBox.width > 0, 'Answered bubble must have a box')
    await page.screenshot({ path: path.join(output, `inbox-answered-by-${width}.png`) })
    console.log(`Saved: inbox-answered-by-${width}.png`)

    // Clicking the in-bubble label still opens the response timeline drawer.
    await answeredEl.click()
    const drawer = page.locator('dialog[data-slide-drawer]')
    await drawer.waitFor({ state: 'visible', timeout: 5000 })
    assert.equal(await drawer.getAttribute('aria-label'), 'Detail respons', 'In-bubble label must open the response-details timeline')
    await drawer.getByTestId('slide-drawer-close').click()
    await drawer.waitFor({ state: 'hidden', timeout: 5000 })

    // Short reply + long brain name: the label truncates inside the footer
    // row while the time stays whole and unwrapped.
    const longWrapper = page.locator('[data-testid="inbox-answered-long-wrapper"]')
    const longBubble = longWrapper.locator('[data-testid="answered-long-bubble"]')
    const longEl = longBubble.locator('.wa-markdown-footer [data-testid="inbox-answered-by"]')
    await longEl.waitFor({ state: 'visible', timeout: 5000 })
    await longBubble.scrollIntoViewIfNeeded()
    const longBubbleBox = await longBubble.boundingBox()
    const longBox = await longEl.boundingBox()
    const longTimeEl = longBubble.locator('.wa-message-meta time')
    const longTimeBox = await longTimeEl.boundingBox()
    assert.equal((await longTimeEl.innerText()).trim(), '16.58', 'Time must stay whole next to a long brain name')
    assert.ok(longBubbleBox && longBox && longTimeBox, 'Long-name bubble, label and time must all have boxes')
    assert.ok(
      longBox.x + longBox.width <= longTimeBox.x + 1 &&
        longTimeBox.x + longTimeBox.width <= longBubbleBox.x + longBubbleBox.width + 1 &&
        longBox.y + longBox.height <= longBubbleBox.y + longBubbleBox.height + 1,
      `Long brain name must truncate left of an intact time inside the bubble at ${width}px (label=${JSON.stringify(longBox)}, time=${JSON.stringify(longTimeBox)}, bubble=${JSON.stringify(longBubbleBox)})`,
    )
    assert.ok(longBox.height <= 48, `Long brain name must stay on one truncated line at ${width}px, got height=${longBox.height}`)
    assert.ok(longTimeBox.height <= 24, `Time must not wrap at ${width}px, got height=${longTimeBox.height}`)
    await page.screenshot({ path: path.join(output, `inbox-answered-long-${width}.png`) })
    console.log(`Saved: inbox-answered-long-${width}.png`)

    // 2. Light Mode screenshot for contrast and low visual noise
    await page.evaluate(() => document.documentElement.classList.remove('dark'))
    await page.waitForTimeout(100)
    const lightCaptureName = `inbox-activity-${width}-light.png`
    await page.screenshot({ path: path.join(output, lightCaptureName) })
    await outgoingAction.locator('xpath=../../..').hover()
    await page.screenshot({ path: path.join(output, `message-actions-${width}-light.png`), fullPage: true })
    console.log(`Saved: ${lightCaptureName}`)

    // 3. Trigger Real Tool Step
    const toggleBtn = page.locator('#btn-toggle-step')
    await toggleBtn.click()
    await page.waitForTimeout(150)

    const stepText = await activityTextEl.innerText()
    console.log(`[${width}px] Tool Step text: "${stepText}"`)
    assert.ok(
      stepText.includes('Membaca berkas konfigurasi proyek'),
      `Must display actual tool activity text, got "${stepText}"`,
    )

    const stepCaptureName = `inbox-activity-step-${width}.png`
    await page.screenshot({ path: path.join(output, stepCaptureName) })
    console.log(`Saved: ${stepCaptureName}`)

    await context.close()
  }

  console.log('Visual verification completed successfully!')
} finally {
  await browser?.close()
  await server.close()
}
