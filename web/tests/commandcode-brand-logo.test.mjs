import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const webRoot = path.resolve(__dirname, '..')

const brandLogoSrc = fs.readFileSync(path.join(webRoot, 'src/components/ui/BrandLogo.tsx'), 'utf8')
const agentSettingsSrc = fs.readFileSync(path.join(webRoot, 'src/features/agents/AgentSettingsView.tsx'), 'utf8')

// Mirror isCommandCodeProvider contract from BrandLogo.tsx
function isCommandCodeProvider(id) {
  const norm = id.toLowerCase().replace(/^(byok_|agent_)/, '')
  return (
    norm.includes('commandcode') ||
    norm.includes('command-code') ||
    norm.includes('command_code') ||
    norm === 'cc' ||
    /(?:^|[-_])cc(?:$|[-_])/.test(norm)
  )
}

test('BrandLogo renders official CommandCode squircle logomark instead of generic command keystroke', () => {
  assert.ok(brandLogoSrc.includes('viewBox="0 0 137 137"'), 'CommandCode logo must use official 137x137 viewBox')
  assert.ok(brandLogoSrc.includes('fillRule="evenodd"'), 'CommandCode logo must use evenodd cutout for squircle+symbol')
  assert.ok(!brandLogoSrc.includes('M18 3a3 3 0 0 0-3 3v12'), 'Generic stroke Command symbol must be removed')
  assert.ok(!brandLogoSrc.includes("norm.includes('cc')"), 'BrandLogo must not use loose substring includes("cc")')
})

test('isCommandCodeProvider matches CommandCode IDs without capturing unrelated providers containing cc', () => {
  for (const id of ['commandcode', 'CommandCode', 'byok_commandcode', 'agent_commandcode', 'command-code', 'command_code', 'cc', 'byok_cc', 'agent_cc', 'cc-pro']) {
    assert.equal(isCommandCodeProvider(id), true, `Expected ${id} to match CommandCode`)
  }
  for (const id of ['account', 'access', 'claude', 'anthropic', 'codex', 'openai', 'opencode', 'google', 'agy']) {
    assert.equal(isCommandCodeProvider(id), false, `Expected ${id} NOT to match CommandCode`)
  }
})

test('AgentSettingsView getProviderBadge uses monochrome neutral palette for CommandCode and no loose cc match', () => {
  const badgeBlock = agentSettingsSrc.slice(
    agentSettingsSrc.indexOf('function getProviderBadge('),
    agentSettingsSrc.indexOf('export function AgentSettingsView(')
  )
  assert.ok(badgeBlock.includes('isCommandCodeProvider(provider)'), 'getProviderBadge must use isCommandCodeProvider')
  assert.ok(!badgeBlock.includes("p.includes('cc')"), 'getProviderBadge must not use loose p.includes("cc")')
  assert.ok(
    badgeBlock.includes('bg-zinc-900/10 text-zinc-900 dark:bg-zinc-100/10 dark:text-zinc-100'),
    'CommandCode badge must use monochrome neutral palette for light and dark modes'
  )
  assert.ok(!badgeBlock.includes('text-amber-500'), 'CommandCode badge must not use amber color')
})
