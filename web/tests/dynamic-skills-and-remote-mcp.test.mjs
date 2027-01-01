import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const webDir = path.resolve(__dirname, '..')

const appsSkillsApiPath = path.join(webDir, 'src/api/appsSkills.ts')
const appsSkillsViewPath = path.join(webDir, 'src/features/settings/AppsSkillsView.tsx')
const appDetailDrawerPath = path.join(webDir, 'src/features/settings/AppDetailDrawer.tsx')
const idLocalePath = path.join(webDir, 'src/locales/id.json')

test('Dynamic Skills & Remote MCP: API Client Contracts', () => {
  assert.ok(fs.existsSync(appsSkillsApiPath), 'appsSkills.ts must exist')
  const apiSrc = fs.readFileSync(appsSkillsApiPath, 'utf8')

  // Check App & Skill interfaces have custom and remote fields
  assert.ok(apiSrc.includes('base_url?: string'), 'App interface must support base_url')
  assert.ok(apiSrc.includes('transport?: string'), 'App interface must support transport')
  assert.ok(apiSrc.includes('is_custom?: boolean'), 'App interface must support is_custom')
  assert.ok(apiSrc.includes('source_url?: string'), 'Skill interface must support source_url')
  assert.ok(apiSrc.includes('content?: string'), 'Skill interface must support content')

  // Check new API client methods
  assert.ok(apiSrc.includes('installSkill('), 'Must provide installSkill method')
  assert.ok(apiSrc.includes('uninstallSkill('), 'Must provide uninstallSkill method')
  assert.ok(apiSrc.includes('connectRemoteApp('), 'Must provide connectRemoteApp method')
  assert.ok(apiSrc.includes('unregisterRemoteApp('), 'Must provide unregisterRemoteApp method')
})

test('Dynamic Skills & Remote MCP: Settings UI Modals & Actions', () => {
  assert.ok(fs.existsSync(appsSkillsViewPath), 'AppsSkillsView.tsx must exist')
  assert.ok(fs.existsSync(appDetailDrawerPath), 'AppDetailDrawer.tsx must exist')
  const viewSrc = fs.readFileSync(appsSkillsViewPath, 'utf8')
  const drawerSrc = fs.readFileSync(appDetailDrawerPath, 'utf8')

  // Button test IDs
  assert.ok(viewSrc.includes('data-testid="add-remote-mcp-btn"'), 'Must have Add Remote MCP button')
  assert.ok(viewSrc.includes('data-testid="install-skill-btn"'), 'Must have Install Skill button')
  assert.ok(viewSrc.includes('data-testid="submit-remote-mcp-btn"'), 'Must have Submit Remote MCP button')
  assert.ok(viewSrc.includes('data-testid="remote-mcp-modal-error"'), 'Must render inline error inside Remote MCP modal')
  assert.ok(viewSrc.includes('data-testid={`edit-mcp-btn-${app.id}`}'), 'Must have Edit button for connected custom MCP')
  assert.ok(viewSrc.includes('data-testid={`reconnect-mcp-btn-${app.id}`}'), 'Must have Reconnect button for disconnected/error custom MCP')
  assert.ok(viewSrc.includes('data-testid={`app-error-${app.id}`}'), 'Must display app.error on error cards')
  assert.ok(viewSrc.includes('confirmTestId="confirm-remove-mcp-btn"'), 'Must have Confirm Remove MCP button')
  assert.ok(viewSrc.includes('data-testid="submit-install-skill-btn"'), 'Must have Submit Install Skill button')
  assert.ok(viewSrc.includes('confirmTestId="confirm-uninstall-skill-btn"'), 'Must have Confirm Uninstall Skill button')
  assert.ok(drawerSrc.includes('data-testid={confirmTestId}'), 'ConfirmDestructiveDialog must forward confirmTestId')

  // Custom indicators & Progressive Disclosure SlideDrawer
  assert.ok(drawerSrc.includes("t('Custom MCP')"), 'Must display Custom MCP label in detail drawer')
  assert.ok(viewSrc.includes("t('Custom Skill')"), 'Must display Custom Skill badge')
  assert.ok(viewSrc.includes('data-testid={`app-capabilities-btn-${app.id}`}'), 'Must render compact capabilities summary trigger on app card')
  assert.ok(viewSrc.includes('<AppDetailDrawer '), 'Must render AppDetailDrawer component')
  assert.ok(drawerSrc.includes('data-testid="app-detail-drawer"'), 'Must render SlideDrawer for app & capabilities details')
  assert.ok(drawerSrc.includes('data-testid="app-detail-capabilities-list"'), 'Must render full capabilities list inside SlideDrawer')
  assert.ok(!viewSrc.includes('app.capabilities.map('), 'Must NOT dump all capability pills directly inside main app card')

  // Mode switcher for Skill installer
  assert.ok(viewSrc.includes("setInstallSkillMode('url')"), 'Must support URL installation mode')
  assert.ok(viewSrc.includes("setInstallSkillMode('content')"), 'Must support Direct Content mode')
})

test('Dynamic Skills & Remote MCP: Advanced connection settings are progressively disclosed', () => {
  const viewSrc = fs.readFileSync(appsSkillsViewPath, 'utf8')
  const advancedStart = viewSrc.indexOf('{remoteMCPAdvancedOpen && (')
  const advancedEnd = viewSrc.indexOf('data-testid="submit-remote-mcp-btn"', advancedStart)
  assert.ok(advancedStart >= 0 && advancedEnd > advancedStart, 'Advanced MCP settings must have a conditional disclosure region')

  const primaryFields = viewSrc.slice(viewSrc.indexOf('data-testid="remote-mcp-modal-content"'), advancedStart)
  const advancedFields = viewSrc.slice(advancedStart, advancedEnd)
  assert.match(primaryFields, /id="remote-mcp-url"/, 'The endpoint URL must stay visible in the simple setup')
  assert.match(primaryFields, /id="remote-mcp-project"/, 'Project scope must stay visible in the simple setup')
  assert.match(primaryFields, /aria-expanded=\{remoteMCPAdvancedOpen\}/, 'The advanced disclosure must expose its state accessibly')
  assert.match(advancedFields, /id="remote-mcp-transport"/, 'Transport selection must live in advanced settings')
  assert.match(advancedFields, /id="remote-mcp-private-network"/, 'Private network permission must live in advanced settings')
  assert.match(advancedFields, /Allow private network access/, 'Private network permission must be clearly labeled')
  assert.match(advancedFields, /id="remote-mcp-apikey"/, 'Credential entry must live in advanced settings')
})

test('Dynamic Skills & Remote MCP: Indonesian Localization Completeness', () => {
  assert.ok(fs.existsSync(idLocalePath), 'id.json must exist')
  const idLocale = JSON.parse(fs.readFileSync(idLocalePath, 'utf8'))

  const requiredKeys = [
    'Connect tools',
    'Connect tools from another service',
    'Service name',
    'Server URL',
    'Transport Protocol',
    'Connect service',
    'Remove Connector',
    'Unregister Remote MCP?',
    'Install New Skill',
    'Install Custom Skill',
    'From URL / Git',
    'Direct Markdown',
    'Skill URL (Git or SKILL.md)',
    'Skill Name',
    'Install Skill',
    'Uninstall Skill',
    'Uninstall Skill?',
    'Custom MCP',
    'Custom Skill',
    'Edit tool connection',
    'Save & Reconnect',
    'Reconnect',
    'Leave blank to keep existing key',
    '{count} capabilities',
    'Connection Details',
    'Connector Type',
    'No capabilities listed yet.',
  ]

  for (const key of requiredKeys) {
    assert.ok(idLocale[key], `id.json must contain translation for "${key}"`)
  }
})
