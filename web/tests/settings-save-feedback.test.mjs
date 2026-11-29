import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const webDir = path.resolve(__dirname, '..')

const profilePath = path.join(webDir, 'src/features/settings/ProfileSettings.tsx')
const notificationPath = path.join(webDir, 'src/features/settings/NotificationSettings.tsx')
const projectPath = path.join(webDir, 'src/features/settings/ProjectSettings.tsx')
const deploymentsPath = path.join(webDir, 'src/features/projects/ProjectDeploymentsView.tsx')
const idLocalePath = path.join(webDir, 'src/locales/id.json')

test('1. ProfileSettings syncs user updates, validates inline with noValidate, and renders per-section feedback', () => {
  const src = fs.readFileSync(profilePath, 'utf8')
  assert.ok(src.includes('useEffect(() => {'), 'ProfileSettings must sync user state updates')
  assert.ok(src.includes('noValidate'), 'ProfileSettings forms must use noValidate for consistent inline validation')
  assert.ok(src.includes("renderSectionFeedback('name')"), 'ProfileSettings must render feedback near Display name form')
  assert.ok(src.includes("renderSectionFeedback('username')"), 'ProfileSettings must render feedback near Username form')
  assert.ok(src.includes("renderSectionFeedback('email')"), 'ProfileSettings must render feedback near Email form')
  assert.ok(src.includes("Display name is required."), 'ProfileSettings must validate empty display name')
  assert.ok(src.includes("Enter a valid email address."), 'ProfileSettings must validate email format')
})

test('2. NotificationSettings validates quiet hours timezone and renders inline error/success near Save button', () => {
  const src = fs.readFileSync(notificationPath, 'utf8')
  assert.ok(src.includes('noValidate'), 'NotificationSettings form must use noValidate')
  assert.ok(src.includes('!prefs.timezone.trim()'), 'NotificationSettings must validate non-whitespace timezone')
  assert.ok(src.includes('Timezone is required when quiet hours are enabled.'), 'NotificationSettings must show inline timezone error')
  assert.ok(src.includes('formError'), 'NotificationSettings must render formError near Save preferences button')
  assert.ok(src.includes('formNotice'), 'NotificationSettings must render formNotice near Save preferences button')
})

test('3. ProjectSettings validates empty project name on submit instead of silently disabling button', () => {
  const src = fs.readFileSync(projectPath, 'utf8')
  assert.ok(src.includes('baselineRef'), 'ProjectSettings must use baselineRef to avoid stale closure comparisons')
  assert.ok(src.includes('noValidate'), 'ProjectSettings form must use noValidate')
  assert.ok(src.includes("Project name is required."), 'ProjectSettings must show inline error when project name is empty')
  assert.ok(
    src.includes('disabled={busy || !dirty}'),
    'ProjectSettings Save button must remain clickable when dirty so validation error can be shown',
  )
})

test('4. ProjectDeploymentsView uses inline saveConfigError instead of blocking window.alert', () => {
  const src = fs.readFileSync(deploymentsPath, 'utf8')
  assert.ok(src.includes('saveConfigError'), 'ProjectDeploymentsView must manage inline saveConfigError')
  assert.ok(
    !src.includes("alert(e?.message || t('Gagal menyimpan konfigurasi deployment.'))"),
    'ProjectDeploymentsView must not use blocking alert() for save errors',
  )
  assert.ok(src.includes("t('Menyimpan…')"), 'ProjectDeploymentsView Save button must show saving indicator')
})

test('5. id.json includes Indonesian translations for all new validation messages', () => {
  const idLocale = JSON.parse(fs.readFileSync(idLocalePath, 'utf8'))
  const keys = [
    'Display name is required.',
    'Use 3–32 letters, numbers, dots, underscores or hyphens.',
    'Current password is required to change your username.',
    'Enter a valid email address.',
    'Current password is required to change your email address.',
    'Timezone is required when quiet hours are enabled.',
    'Project name is required.',
  ]
  for (const key of keys) {
    assert.ok(
      typeof idLocale[key] === 'string' && idLocale[key].trim().length > 0,
      `Missing id.json translation for "${key}"`,
    )
  }
})
