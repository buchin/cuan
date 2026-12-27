import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
export const distDir = path.resolve(__dirname, '../../dist')
export const distAssetsDir = path.join(distDir, 'assets')

const SKIP_MSG = 'web/dist not built yet; run npm run build or ./scripts/test.sh --fast'

function handleMissingDist(t, targetPath) {
  if (process.env.CUAN_REQUIRE_DIST === '1') {
    assert.fail(`Expected built frontend artifact at ${targetPath} (CUAN_REQUIRE_DIST=1)`)
  }
  if (t && typeof t.skip === 'function') {
    t.skip(SKIP_MSG)
  }
  return null
}

export function getDistAssetsDir(t) {
  if (!fs.existsSync(distAssetsDir)) {
    return handleMissingDist(t, distAssetsDir)
  }
  return distAssetsDir
}

export function readDistCss(t) {
  const dir = getDistAssetsDir(t)
  if (!dir) return null
  const cssFile = fs.readdirSync(dir).find((f) => f.endsWith('.css'))
  assert.ok(cssFile, 'Compiled CSS must exist in dist/assets')
  return fs.readFileSync(path.join(dir, cssFile), 'utf8')
}

export function getDistIndexPath(t) {
  const indexPath = path.join(distDir, 'index.html')
  if (!fs.existsSync(indexPath)) {
    return handleMissingDist(t, indexPath)
  }
  return indexPath
}
