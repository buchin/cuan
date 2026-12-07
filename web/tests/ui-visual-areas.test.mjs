import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import {
  captureNamesForAreas,
  parseVisualAreas,
  selectVisualAreas,
  VISUAL_AREAS,
  workflowCaptureNamesForAreas,
} from '../scripts/ui-visual-areas.mjs'

const scripts = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', 'scripts')
const fixtureSource = fs.readFileSync(path.join(scripts, 'verify-inbox-work-panel.mjs'), 'utf8')
const mermaidSource = fs.readFileSync(path.join(scripts, 'mermaid-browser-checks.mjs'), 'utf8')

// A backend diff never reaches the visual script, and when classification hands
// it only UI paths every path must resolve to an owning area.
test('frontend paths map to their own visual area', () => {
  const cases = new Map([
    ['web/src/features/inbox/InboxView.tsx', ['inbox']],
    ['web/src/features/inbox/StudioView.tsx', ['studio']],
    ['web/src/features/inbox/ChatMarkdown.tsx', ['diagrams', 'inbox']],
    ['web/src/features/tasks/TaskSessionPage.tsx', ['session']],
    ['web/src/features/settings/SettingsView.tsx', ['settings', 'account']],
    ['web/src/components/ui/StatusDot.tsx', ['navigation']],
    ['web/src/components/layout/AppShell.tsx', ['navigation']],
    ['web/src/main.tsx', ['navigation']],
    ['web/src/index.css', ['navigation']],
  ])
  for (const [file, expected] of cases) {
    const { areas, full } = selectVisualAreas({ changedFiles: [file] })
    assert.deepEqual(areas, expected, `${file} must select ${expected.join(', ')}`)
    assert.equal(full, false, `${file} must not select the full package`)
  }
})

test('absolute repository paths and multiple files select the union', () => {
  const { areas } = selectVisualAreas({
    changedFiles: ['/opt/checkout/web/src/features/tasks/TaskTerminal.tsx', 'web/src/features/inbox/RoomCard.tsx'],
  })
  assert.deepEqual(areas, ['inbox', 'session'])
})

// The complaint this fixes: no selection must stay backward compatible, and a
// backend-only path must never silently produce a narrow (or empty) manifest.
test('no selection or non-frontend changes keep the full package', () => {
  for (const changedFiles of [undefined, '', [], 'internal/server/routes_runner.go', 'scripts/verify-ui.sh']) {
    const { areas, full } = selectVisualAreas({ changedFiles })
    assert.deepEqual(areas, VISUAL_AREAS, `${JSON.stringify(changedFiles)} must stay full`)
    assert.equal(full, true)
  }
})

test('explicit areas accept only known names', () => {
  assert.deepEqual(parseVisualAreas('inbox,navigation'), ['inbox', 'navigation'])
  assert.deepEqual(parseVisualAreas('all'), VISUAL_AREAS)
  assert.equal(parseVisualAreas(''), null)
  assert.throws(() => parseVisualAreas('inbox,nope'), /Unknown visual area: nope/)
})

// Every curated capture must be a real screenshot the fixture produces,
// otherwise a selected area would fail at runtime with "missing evidence".
test('every curated capture exists in the real fixtures', () => {
  const templateFor = (name) => {
    if (name === 'mermaid-390-light.png' || name === 'mermaid-1440-light.png') return 'mermaid-${width}-${theme}.png'
    if (name === 'mermaid-viewer-390-light.png') return 'mermaid-viewer-${width}-${theme}.png'
    if (name === 'mermaid-invalid-390.png') return 'mermaid-invalid-${width}.png'
    return name.replace(/-(390|1440)\.png$/, '-${width}.png')
  }
  for (const name of captureNamesForAreas(VISUAL_AREAS)) {
    const template = templateFor(name)
    const source = name.startsWith('mermaid-') ? mermaidSource : fixtureSource
    if (template.includes('${width}') || template.includes('${theme}')) {
      assert.ok(source.includes(template), `${name} must be captured via ${template}`)
    } else {
      assert.ok(source.includes(template), `${name} must be captured literally`)
    }
  }
})

test('selected areas stay within the native receipt budget', () => {
  assert.equal(workflowCaptureNamesForAreas(VISUAL_AREAS).length, 21)
  assert.equal(captureNamesForAreas(VISUAL_AREAS).length, 25)
  for (const area of VISUAL_AREAS) {
    const names = captureNamesForAreas([area])
    assert.ok(names.length > 0, `${area} must have evidence`)
    assert.ok(names.length <= 32, `${area} exceeds the receipt budget`)
  }
})
