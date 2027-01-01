// Isolated Playwright assertions for task-session actor badge (@cuan, never
// retired @qa) and held publication status (no green "Selesai").
import path from 'node:path'
import assert from 'node:assert/strict'

export async function runTaskSessionActorChecks({
  page,
  output,
  origin,
  width,
  setupTimeoutMs,
}) {
  // Verify isolated task-session room header and message actor badge use the
  // generic single-assistant label, never the retired @qa persona.
  await page.goto(new URL('/inbox/c-qa-isolated', origin).href, { waitUntil: 'domcontentloaded' })
  await page.locator('[data-testid="header-task-actor-badge"]:has-text("@cuan")').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  await page.locator('[data-testid="message-task-actor-label"]:has-text("@cuan")').waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await page.locator('[data-testid="header-task-actor-badge"]:has-text("@qa")').count(),0,'Header must not display legacy @qa actor badge')
  assert.equal(await page.locator('[data-testid="message-task-actor-label"]:has-text("@qa")').count(),0,'Message actor label must not display legacy @qa')
  await page.screenshot({ path: path.join(output, `task-session-actor-${width}.png`) })

  // Verify held publication status does NOT show green "Selesai" in header or approval bubble
  await page.goto(new URL('/inbox/c-pub-held', origin).href, { waitUntil: 'domcontentloaded' })
  const pubBadge = page.locator('[data-testid="composer-tasks-badge"]')
  await pubBadge.waitFor({ state: 'visible', timeout:setupTimeoutMs })
  assert.equal(await pubBadge.getAttribute('data-status'), 'attention', 'Held publication header badge must not show done/green')
  assert.ok((await pubBadge.innerText()).includes('Rilis tertahan'), 'Held publication top banner must display Rilis tertahan')
  assert.equal(await page.locator('[data-testid="assigned-task-btn"]').count(), 0, 'Held publication status must not duplicate inside the user bubble when already shown in the top banner')
  await page.screenshot({ path: path.join(output, `publication-held-${width}.png`) })
}
