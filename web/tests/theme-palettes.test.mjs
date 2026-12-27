import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const webRoot = path.resolve(__dirname, '..')
const themeContextSrc = fs.readFileSync(path.join(webRoot, 'src/context/ThemeContext.tsx'), 'utf8')
const indexCss = fs.readFileSync(path.join(webRoot, 'src/index.css'), 'utf8')
const chatCalmCss = fs.readFileSync(path.join(webRoot, 'src/features/inbox/chat-calm.css'), 'utf8')
const settingsViewSrc = fs.readFileSync(path.join(webRoot, 'src/features/settings/SettingsView.tsx'), 'utf8')
const idLocale = JSON.parse(fs.readFileSync(path.join(webRoot, 'src/locales/id.json'), 'utf8'))
const enLocale = JSON.parse(fs.readFileSync(path.join(webRoot, 'src/locales/en.json'), 'utf8'))

const expectedPalettes = [
  { id: 'warm-paper', label: 'Warm Paper', polarity: 'light' },
  { id: 'evergreen-mist', label: 'Evergreen Mist', polarity: 'light' },
  { id: 'nordic-slate', label: 'Nordic Slate', polarity: 'light' },
  { id: 'midnight-espresso', label: 'Midnight Espresso', polarity: 'dark' },
  { id: 'catppuccin-mocha', label: 'Catppuccin Mocha', polarity: 'dark' },
  { id: 'tokyo-night', label: 'Tokyo Night', polarity: 'dark' },
  { id: 'gruvbox-dark', label: 'Gruvbox Dark', polarity: 'dark' },
  { id: 'dracula', label: 'Dracula', polarity: 'dark' },
  { id: 'solarized-light', label: 'Solarized Light', polarity: 'light' },
  { id: 'monokai', label: 'Monokai', polarity: 'dark' },
  { id: 'one-dark-pro', label: 'One Dark Pro', polarity: 'dark' },
  { id: 'nord', label: 'Nord', polarity: 'dark' },
  { id: 'rose-pine', label: 'Rose Pine', polarity: 'dark' },
  { id: 'github-light', label: 'GitHub Light', polarity: 'light' },
]

test('1. ThemeContext declares all 14 palettes with explicit polarity and data-theme sync', () => {
  for (const palette of expectedPalettes) {
    assert.ok(themeContextSrc.includes(`id: '${palette.id}'`), `ThemeContext missing ${palette.id}`)
    assert.ok(themeContextSrc.includes(`label: '${palette.label}'`), `ThemeContext missing label ${palette.label}`)
  }
  assert.ok(
    themeContextSrc.includes("root.setAttribute('data-theme', theme)"),
    'ThemeContext must apply data-theme for palette themes'
  )
  assert.ok(
    themeContextSrc.includes("root.removeAttribute('data-theme')"),
    'ThemeContext must clear data-theme for default light/dark/system'
  )
  assert.ok(
    themeContextSrc.includes("polarity: 'dark'") && themeContextSrc.includes("id: 'midnight-espresso'"),
    'Midnight Espresso must resolve with dark polarity'
  )
})

test('2. index.css and chat-calm.css define matching blocks for every palette', () => {
  for (const palette of expectedPalettes) {
    const selector = palette.polarity === 'dark'
      ? `.dark[data-theme="${palette.id}"]`
      : `[data-theme="${palette.id}"]`
    assert.ok(indexCss.includes(selector), `index.css missing ${selector}`)
    assert.ok(chatCalmCss.includes(`${selector} .wa-chat`), `chat-calm.css missing ${selector} .wa-chat`)
    assert.ok(chatCalmCss.includes(`${selector} .calm-chat`), `chat-calm.css missing ${selector} .calm-chat`)
  }
})

test('3. SettingsView exposes palette picker using shared PALETTE_THEME_OPTIONS and complete locales', () => {
  assert.ok(settingsViewSrc.includes('PALETTE_THEME_OPTIONS.map('), 'SettingsView must render PALETTE_THEME_OPTIONS')
  assert.ok(settingsViewSrc.includes('data-testid={`theme-palette-${palette.id}`}'), 'SettingsView must expose semantic testid')
  for (const key of ['Color palette', 'Optional calm themes tuned for comfortable long reading.', ...expectedPalettes.map((p) => p.label)]) {
    assert.ok(idLocale[key], `id.json missing "${key}"`)
    assert.ok(enLocale[key], `en.json missing "${key}"`)
  }
})
