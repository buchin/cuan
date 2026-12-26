// Shared Playwright + Vite harness for component-scoped UI verification fixtures.
// Keeps individual fixtures (inbox-tabs, inbox-list, etc.) focused on one UI
// responsibility instead of duplicating server/browser boilerplate.
import fs from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import { createRequire } from 'node:module'
import { createServer } from 'vite'

const require = createRequire(import.meta.url)

export async function ensureOutputDir(output) {
  if (!output) {
    throw new Error('Supply a new private evidence directory')
  }
  await fs.mkdir(output, { recursive: true, mode: 0o700 })
  return output
}

export function createCaptureFilter(envValue = process.env.CUAN_UI_WANTED_CAPTURES) {
  const wanted =
    envValue !== undefined
      ? new Set(envValue.split(',').map((s) => s.trim()).filter(Boolean))
      : null
  return function shouldCapture(filePath) {
    if (!wanted || !filePath) return true
    const name = path.basename(filePath)
    return name.startsWith('failed-') || wanted.has(name)
  }
}

export function equivalentCssColor(left, right) {
  const toOklab = (value) => {
    const lab = value.match(/^oklab\(\s*([\d.e+-]+)%?\s+([\d.e+-]+)%?\s+([\d.e+-]+)%?/i)
    if (lab) return lab.slice(1, 4).map(Number)
    const lch = value.match(/^oklch\(\s*([\d.e+-]+)%?\s+([\d.e+-]+)%?\s+([\d.e+-]+)(?:deg)?/i)
    if (lch) {
      const [, l, c, h] = lch.map(Number)
      const angle = (h * Math.PI) / 180
      return [l, c * Math.cos(angle), c * Math.sin(angle)]
    }
    return null
  }
  const a = toOklab(left)
  const b = toOklab(right)
  return Boolean(a && b && a.every((value, index) => Math.abs(value - b[index]) < 0.00001))
}

export async function launchChromium(options = {}) {
  const modulePath =
    process.env.CUAN_BROWSER_MODULE ||
    path.join(os.homedir(), '.local/lib/node_modules/playwright')
  const { chromium } = require(modulePath)
  return chromium.launch({ headless: true, ...options })
}

export async function withInboxFixtureServer(configOverrides, fn) {
  const server = await createServer({
    server: { host: '127.0.0.1', port: 0, strictPort: false },
    logLevel: 'silent',
    ...configOverrides,
  })
  await server.listen()
  const address = server.httpServer.address()
  const baseURL = `http://127.0.0.1:${address.port}`
  let browser
  try {
    browser = await launchChromium()
    return await fn({ server, browser, baseURL })
  } finally {
    if (browser) await browser.close().catch(() => {})
    await server.close().catch(() => {})
  }
}
