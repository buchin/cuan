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

function installedChromiumExecutable(chromium) {
  const expected = chromium.executablePath()
  if (fs.existsSync(expected)) return undefined

  const browserRoot = process.env.PLAYWRIGHT_BROWSERS_PATH || path.join(os.homedir(), '.cache', 'ms-playwright')
  let entries
  try {
    entries = fs.readdirSync(browserRoot)
  } catch {
    return undefined
  }

  const revisions = entries
    .map((entry) => ({ entry, revision: Number(entry.match(/^chromium_headless_shell-(\d+)$/)?.[1]) }))
    .filter(({ revision }) => Number.isFinite(revision))
    .sort((a, b) => b.revision - a.revision)
  for (const { entry } of revisions) {
    const executable = path.join(browserRoot, entry, 'chrome-headless-shell-linux64', 'chrome-headless-shell')
    try {
      fs.accessSync(executable, fs.constants.X_OK)
      return executable
    } catch {
      // Try the next installed Chromium revision.
    }
  }
  return undefined
}

export function chromiumLaunchOptions(overrides = {}) {
  return {
    headless: true,
    executablePath: process.env.CUAN_CHROMIUM_EXECUTABLE || installedChromiumExecutable(loadChromium()),
    args: ['--no-sandbox', '--disable-setuid-sandbox'],
    ...overrides,
  }
}
