import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { createRequire } from 'node:module'

const require = createRequire(import.meta.url)

/**
 * Resolves the Playwright module across Ubuntu VPS, Fural Alpine sandbox, and local installs.
 */
export function resolvePlaywrightPath() {
  if (process.env.CUAN_PLAYWRIGHT_MODULE) {
    return process.env.CUAN_PLAYWRIGHT_MODULE
  }
  if (process.env.CUAN_BROWSER_MODULE) {
    return process.env.CUAN_BROWSER_MODULE
  }
  const candidates = [
    path.join(os.homedir(), '.local/lib/node_modules/playwright'),
    path.join(os.homedir(), '.local/node_modules/playwright'),
    '/home/ubuntu/.local/lib/node_modules/playwright',
    '/home/ubuntu/.local/node_modules/playwright',
  ]
  return candidates.find((candidate) => fs.existsSync(candidate)) || 'playwright'
}

export function loadChromium() {
  return require(resolvePlaywrightPath()).chromium
}

export function chromiumLaunchOptions(overrides = {}) {
  return {
    headless: true,
    executablePath: process.env.CUAN_CHROMIUM_EXECUTABLE || undefined,
    args: ['--no-sandbox', '--disable-setuid-sandbox'],
    ...overrides,
  }
}
