import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const sectionPath = path.resolve(__dirname, '../src/features/settings/PersonalAccessTokensSection.tsx')
const localesIdPath = path.resolve(__dirname, '../src/locales/id.json')

test('1. PersonalAccessTokensSection reads total from GET /api/v1/auth/tokens with fallback', () => {
  const src = fs.readFileSync(sectionPath, 'utf8')
  assert.ok(src.includes('total?: number'), 'ListTokensResponse should declare optional total')
  assert.ok(src.includes('const [total, setTotal] = useState<number>(0)'), 'Component should track total state')
  assert.ok(src.includes("typeof res.total === 'number' ? res.total : nextTokens.length"), 'Should use server total with length fallback')
  assert.ok(src.includes('setTotal(next.length)'), 'Should sync total when tokens are created or revoked')
})

test('2. PersonalAccessTokensSection renders calm muted active token count without badges', () => {
  const src = fs.readFileSync(sectionPath, 'utf8')
  assert.ok(src.includes('data-testid="pat-active-count"'), 'Summary should expose pat-active-count test id')
  assert.ok(src.includes('text-xs text-muted-foreground tabular-nums'), 'Summary should use calm muted text styling')
  assert.ok(src.includes("t('No active tokens')"), 'Zero state should use translated No active tokens label')
  assert.ok(src.includes("t('1 active token')"), 'Singular state should use translated 1 active token label')
  assert.ok(src.includes("`${total} ${t('active tokens')}`"), 'Plural state should use translated active tokens label')
  assert.ok(!src.includes('Badge'), 'Should not introduce badge components for the token summary')
})

test('3. id.json includes Indonesian translations for active token summary', () => {
  const idLocale = JSON.parse(fs.readFileSync(localesIdPath, 'utf8'))
  assert.equal(idLocale['No active tokens'], 'Tidak ada token aktif')
  assert.equal(idLocale['1 active token'], '1 token aktif')
  assert.equal(idLocale['active tokens'], 'token aktif')
})
