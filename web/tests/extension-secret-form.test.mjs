import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const webRoot = join(here, '..')
const repoRoot = join(webRoot, '..')
const readWeb = (p) => readFileSync(join(webRoot, p), 'utf8')
const readRepo = (p) => readFileSync(join(repoRoot, p), 'utf8')

test('real extension settings form renders secret ConfigField as a masked password input', () => {
  const form = readWeb('src/features/settings/ExtensionsSettingsCard.tsx')

  // A secret field is rendered as a masked password input, never as visible text.
  assert.match(form, /isSecret \? 'password'/)
  assert.match(form, /extension-secret-input-/)
  assert.match(form, /autoComplete/)

  // The stored value is never rendered: the field starts from empty local state
  // and the API mask is only a placeholder, not a bound value.
  assert.match(form, /SECRET_PLACEHOLDER = '\*\*\*\*\*\*\*\*'/)
  assert.match(form, /placeholder=\{isSecret \? SECRET_PLACEHOLDER/)
  assert.doesNotMatch(form, /value=\{[^}]*mask/i)

  // The form submits to the real extension configuration endpoint.
  assert.match(form, /\/api\/v1\/extensions\//)
  assert.match(form, /method: 'PUT'/)
})

test('extension config form is mounted in the apps-skills settings section', () => {
  const view = readWeb('src/features/settings/SettingsView.tsx')
  assert.match(view, /import \{ ExtensionsSettingsCard \}/)
  assert.match(view, /<ExtensionsSettingsCard \/>/)
})

test('production stdio launch path maps decrypted extension secrets via BuildSecretEnv', () => {
  const bridge = readRepo('internal/server/extension_secret.go')
  assert.match(bridge, /func \(s \*Server\) ExtensionStdioEnv/)
  assert.match(bridge, /sdk\.BuildSecretEnv/)

  const handler = readRepo('internal/server/apps_skills_handlers.go')
  assert.match(handler, /ExtensionStdioEnv\(/)
  assert.match(handler, /req\.ExtensionID/)
  // Secrets are merged into the child process env for stdio, not argv.
  assert.match(handler, /transport == mcp\.TransportStdio/)
  assert.match(handler, /cfg\.Env\[k\] = v/)
})
