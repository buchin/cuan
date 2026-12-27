import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import { loadFixtureStyleTag } from '../scripts/lib/fixture-css.mjs'

test('loadFixtureStyleTag prefers style-*.css from dist/assets when available', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'cuan-fixture-css-'))
  try {
    const assets = path.join(dir, 'dist/assets')
    await fs.mkdir(assets, { recursive: true })
    await fs.writeFile(path.join(assets, 'other-123.css'), '.other{}')
    await fs.writeFile(path.join(assets, 'style-abc.css'), '.main{color:black}')
    const tag = await loadFixtureStyleTag(dir)
    assert.equal(tag, '<style>.main{color:black}</style>')
  } finally {
    await fs.rm(dir, { recursive: true, force: true })
  }
})

test('loadFixtureStyleTag falls back to first css file if style-*.css is absent', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'cuan-fixture-css-'))
  try {
    const assets = path.join(dir, 'dist/assets')
    await fs.mkdir(assets, { recursive: true })
    await fs.writeFile(path.join(assets, 'bundle-123.css'), '.bundle{}')
    const tag = await loadFixtureStyleTag(dir)
    assert.equal(tag, '<style>.bundle{}</style>')
  } finally {
    await fs.rm(dir, { recursive: true, force: true })
  }
})

test('loadFixtureStyleTag falls back to Vite /src/index.css link when dist/assets is missing', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'cuan-fixture-css-'))
  try {
    const tag = await loadFixtureStyleTag(dir)
    assert.equal(tag, '<link rel="stylesheet" href="/src/index.css">')
  } finally {
    await fs.rm(dir, { recursive: true, force: true })
  }
})

test('loadFixtureStyleTag falls back to /src/index.css link when dist/assets has no css files', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'cuan-fixture-css-'))
  try {
    const assets = path.join(dir, 'dist/assets')
    await fs.mkdir(assets, { recursive: true })
    await fs.writeFile(path.join(assets, 'index.js'), 'console.log(1)')
    const tag = await loadFixtureStyleTag(dir)
    assert.equal(tag, '<link rel="stylesheet" href="/src/index.css">')
  } finally {
    await fs.rm(dir, { recursive: true, force: true })
  }
})

test('all standalone CSS-loading verify scripts share loadFixtureStyleTag', async () => {
  const scriptsDir = path.resolve(path.dirname(new URL(import.meta.url).pathname), '../scripts')
  const expected = [
    'verify-add-brain-ui.mjs',
    'verify-agent-memory-ui.mjs',
    'verify-agent-settings-ui.mjs',
    'verify-agent-tool-permissions-ui.mjs',
    'verify-team-members-ui.mjs',
    'verify-team-reconnect-ui.mjs',
  ]
  for (const name of expected) {
    const src = await fs.readFile(path.join(scriptsDir, name), 'utf8')
    assert.match(src, /loadFixtureStyleTag/, `${name} must use shared loadFixtureStyleTag`)
    assert.doesNotMatch(src, /dist\/assets/, `${name} must not hardcode dist/assets lookup`)
  }
})
