import fs from 'node:fs/promises'
import fsSync from 'node:fs'
import path from 'node:path'

/**
 * Resolves the web/ package root whether invoked from repository root or web/.
 */
export function resolveWebRoot() {
  return fsSync.existsSync(path.resolve('web')) ? path.resolve('web') : path.resolve('.')
}

/**
 * Returns the HTML head tag for fixture styles.
 * Uses the prebuilt stylesheet in dist/assets when available (fast and exact),
 * and falls back to Vite's native /src/index.css transform when dist/assets is
 * absent (for example in read-only verifier snapshots), preventing ENOENT
 * failures and unnecessary /tmp rebuilds.
 */
export async function loadFixtureStyleTag(webRoot, options = {}) {
  const distAssetsDir = options.distAssetsDir ?? path.join(webRoot, 'dist/assets')
  try {
    const cssFiles = (await fs.readdir(distAssetsDir)).filter((name) => name.endsWith('.css'))
    const mainCss = cssFiles.find((name) => name.startsWith('style-')) || cssFiles[0]
    if (mainCss) {
      const compiledCss = await fs.readFile(path.join(distAssetsDir, mainCss), 'utf8')
      return `<style>${compiledCss}</style>`
    }
  } catch (err) {
    if (err?.code !== 'ENOENT') throw err
  }
  return '<link rel="stylesheet" href="/src/index.css">'
}
