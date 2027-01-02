import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const themeContextSrc = readFileSync(new URL('../src/context/ThemeContext.tsx', import.meta.url), 'utf8')
const indexCssSrc = readFileSync(new URL('../src/index.css', import.meta.url), 'utf8')
const chatCalmCssSrc = readFileSync(new URL('../src/features/inbox/chat-calm.css', import.meta.url), 'utf8')
const settingsViewSrc = readFileSync(new URL('../src/features/settings/SettingsView.tsx', import.meta.url), 'utf8')

test('1. ThemeContext exposes strictly two Things 3 modes (light & dark) and migrates legacy keys', () => {
  assert.ok(themeContextSrc.includes("export type Theme = 'light' | 'dark'"), 'Theme must be strictly light | dark')
  assert.ok(themeContextSrc.includes('Clean Daylight'), 'Light mode must be labeled Clean Daylight')
  assert.ok(!themeContextSrc.includes('Things 3'), 'Settings theme label must not mention third-party app names')
  assert.ok(themeContextSrc.includes('Warm Charcoal'), 'Dark mode must be labeled Warm Charcoal')
  assert.ok(themeContextSrc.includes("root.removeAttribute('data-theme')"), 'Must clear legacy data-theme attribute')
  assert.ok(themeContextSrc.includes('migrateStoredTheme'), 'Must migrate legacy stored theme keys cleanly')
})

test('2. index.css and chat-calm.css remove all legacy [data-theme] palettes and use soft Things 3 radius', () => {
  assert.ok(!indexCssSrc.includes('[data-theme="'), 'index.css must not contain legacy [data-theme] blocks')
  assert.ok(!chatCalmCssSrc.includes('[data-theme="'), 'chat-calm.css must not contain legacy [data-theme] blocks')
  assert.ok(indexCssSrc.includes('--radius: 0.625rem;'), 'Must use soft Things 3 border radius (0.625rem)')
  assert.ok(!indexCssSrc.includes('--radius: 0rem;'), 'Must remove legacy brutalist 0rem radius')
  assert.ok(!indexCssSrc.includes('border-radius: 0px !important'), 'Must not force 0px border-radius globally')
})

test('3. SettingsView renders only the two clean display mode options', () => {
  assert.ok(settingsViewSrc.includes('THEME_OPTIONS.map('), 'SettingsView must render THEME_OPTIONS')
  assert.ok(!settingsViewSrc.includes('PALETTE_THEME_GROUPS'), 'SettingsView must not reference removed PALETTE_THEME_GROUPS')
})
