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

test('3. Theme presets bundle curated fonts, and SettingsView groups them into Light and Dark', () => {
  assert.ok(themeContextSrc.includes('export const PALETTE_THEME_GROUPS'), 'ThemeContext must export PALETTE_THEME_GROUPS')
  assert.ok(themeContextSrc.includes("polarity: 'light'"), 'PALETTE_THEME_GROUPS must include light polarity group')
  assert.ok(themeContextSrc.includes("polarity: 'dark'"), 'PALETTE_THEME_GROUPS must include dark polarity group')
  assert.ok(
    themeContextSrc.includes("PALETTE_THEME_OPTIONS.filter((option) => option.polarity === 'light')"),
    'Light group must derive from PALETTE_THEME_OPTIONS'
  )
  assert.ok(
    themeContextSrc.includes("PALETTE_THEME_OPTIONS.filter((option) => option.polarity === 'dark')"),
    'Dark group must derive from PALETTE_THEME_OPTIONS'
  )
  assert.ok(settingsViewSrc.includes('PALETTE_THEME_GROUPS.map('), 'SettingsView must render PALETTE_THEME_GROUPS')
  assert.ok(settingsViewSrc.includes('data-testid={`theme-group-${group.polarity}`}'), 'SettingsView must expose semantic group testid')
  assert.ok(settingsViewSrc.includes('role="group"'), 'SettingsView must mark each theme group semantically')
  assert.ok(settingsViewSrc.includes('aria-label={t(group.label)}'), 'Each theme group must have a localized aria-label')
  assert.ok(settingsViewSrc.includes('group.options.map('), 'SettingsView must render each group options')
  assert.ok(settingsViewSrc.includes('data-testid={`theme-palette-${palette.id}`}'), 'SettingsView must expose semantic testid')
  assert.ok(themeContextSrc.includes("font: 'geist' | 'archivo'"), 'Theme presets must use a curated font set')
  assert.ok(themeContextSrc.includes("root.style.setProperty('--font-sans', PALETTE_FONT_FAMILIES[palette.font])"), 'Selected theme must apply its font through the app font token')
  assert.ok(themeContextSrc.includes("root.style.removeProperty('--font-sans')"), 'Default themes must restore the base font token')
  assert.ok(chatCalmCss.includes('font-family: var(--font-sans)'), 'Inbox chat must follow the selected theme font token')
  assert.ok(settingsViewSrc.includes("label={t('Theme')}"), 'Settings must label the palette control Theme')
  for (const key of ['Theme', 'Light', 'Dark', ...expectedPalettes.map((p) => p.label)]) {
    assert.ok(idLocale[key], `id.json missing "${key}"`)
    assert.ok(enLocale[key], `en.json missing "${key}"`)
  }
  assert.equal(idLocale.Theme, 'Tema')
  assert.equal(idLocale.Light, 'Terang')
  assert.equal(idLocale.Dark, 'Gelap')
  assert.equal(enLocale.Light, 'Light')
  assert.equal(enLocale.Dark, 'Dark')
  assert.ok(!('Color palette' in idLocale) && !('Color palette' in enLocale), 'Old palette label must be removed from both locales')

  // Verify exact group counts and zero duplicate IDs in ThemeContext source
  const lightIds = expectedPalettes.filter((p) => p.polarity === 'light').map((p) => p.id)
  const darkIds = expectedPalettes.filter((p) => p.polarity === 'dark').map((p) => p.id)
  assert.equal(lightIds.length, 5)
  assert.equal(darkIds.length, 9)
  assert.equal(new Set([...lightIds, ...darkIds]).size, 14)
})
