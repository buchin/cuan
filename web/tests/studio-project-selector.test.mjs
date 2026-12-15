import test from 'node:test'
import assert from 'node:assert'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)

const studioViewPath = path.join(__dirname, '../src/features/inbox/StudioView.tsx')
const projectSelectorPath = path.join(__dirname, '../src/features/inbox/StudioProjectSelector.tsx')

const studioViewSource = fs.readFileSync(studioViewPath, 'utf8')
const selectorSource = fs.readFileSync(projectSelectorPath, 'utf8')

test('1. StudioProjectSelector: Compact pill button & single-select listbox structure', () => {
  assert.ok(
    selectorSource.includes('studio-project-selector-pill'),
    'StudioProjectSelector must render a pill button with id studio-project-selector-pill'
  )
  assert.ok(
    selectorSource.includes('rounded-full'),
    'Pill button must have rounded-full compact styling matching StudioAgentSelector'
  )
  assert.ok(
    selectorSource.includes("t('Select project')"),
    'StudioProjectSelector must display Select project or project name'
  )
  assert.ok(
    selectorSource.includes("t('Connect new project…')"),
    'StudioProjectSelector must render Connect new project… action button in footer without duplicate plus icon'
  )
  assert.ok(
    selectorSource.includes('to="/projects"'),
    'StudioProjectSelector must link to /projects for managing projects'
  )
  assert.ok(
    selectorSource.includes('GitBranch'),
    'StudioProjectSelector must show branch badge with GitBranch icon'
  )
  assert.ok(
    !selectorSource.includes('selectedProjectIds') &&
    !selectorSource.includes('onToggleProject') &&
    !selectorSource.includes("t('Projects')}`"),
    'StudioProjectSelector must model single-select projectId without multi-select array or multi-count label'
  )
  assert.ok(
    selectorSource.includes('selectedProjectId') &&
    selectorSource.includes('onSelectProject') &&
    selectorSource.includes('closeMenu(true)'),
    'StudioProjectSelector must select a single project and close the dropdown on selection'
  )
})

test('2. Studio integrates StudioProjectSelector and preserves explicit single project context', () => {
  assert.ok(studioViewSource.includes('<StudioProjectSelector'))
  assert.ok(studioViewSource.includes("searchParams.get('project')"))
  assert.ok(studioViewSource.includes('project_id: selectedProjectId'))
  assert.ok(
    !studioViewSource.includes('selectedProjectIds') &&
    !studioViewSource.includes('project_ids:'),
    'StudioView must not store or submit multi-select project_ids'
  )
})

test('3. StudioProjectSelector and StudioView eliminate Default redundancy and filter to active registered projects', () => {
  // The filter rule lives in one shared helper (web/src/lib/system-project.ts);
  // assert that both views use it instead of re-encoding its literals here.
  // The helper's own behaviour is covered by system-project.test.mjs.
  assert.ok(
    selectorSource.includes('isSelectableProject'),
    'StudioProjectSelector must filter with the shared isSelectableProject rule'
  )
  assert.ok(
    studioViewSource.includes('isSelectableProject'),
    'StudioView must filter with the shared isSelectableProject rule'
  )
  assert.ok(
    selectorSource.includes("from '../../lib/system-project'"),
    'StudioProjectSelector must import the shared project filter'
  )
  assert.ok(
    studioViewSource.includes("from '../../lib/system-project'"),
    'StudioView must import the shared project filter'
  )
})

test('4. StudioView and StudioProjectSelector allow unselecting the active project and keep Send enabled', () => {
  assert.ok(
    studioViewSource.includes('const next = prev === id ? \'\' : id'),
    'handleSelectProject must allow unselecting the currently selected project without forcing reselection'
  )
  assert.ok(
    studioViewSource.includes('hasExplicitSelection'),
    'StudioView must preserve explicit empty selection state when projects load'
  )
  assert.ok(
    !selectorSource.includes('else if (validProjects.length > 0) {\n    pillLabel = validProjects[0].name'),
    'StudioProjectSelector must fall back to neutral Select project label instead of validProjects[0].name when nothing is selected'
  )
  assert.ok(
    selectorSource.includes("hasSelection ? 'text-foreground' : 'text-muted-foreground'"),
    'StudioProjectSelector must show muted neutral styling when no project is selected'
  )
  assert.ok(
    studioViewSource.includes('...(selectedProjectId ? { project_id: selectedProjectId } : {})'),
    'StudioView submit must omit project_id when no project is selected'
  )
})

test('5. StudioProjectSelector supports accessible listbox keyboard navigation and screen reader label', () => {
  assert.ok(
    selectorSource.includes('aria-haspopup="listbox"') &&
    selectorSource.includes('aria-expanded={isOpen}') &&
    selectorSource.includes('aria-controls={isOpen ? listboxId : undefined}') &&
    selectorSource.includes("hasSelection ? `${t('Select Project')}: ${pillLabel}` : t('Select Project')"),
    'Trigger button must expose listbox state and selected project name for screen readers'
  )
  assert.ok(
    selectorSource.includes("e.key === 'ArrowDown'") &&
    selectorSource.includes("e.key === 'ArrowUp'") &&
    selectorSource.includes("e.key === 'Home'") &&
    selectorSource.includes("e.key === 'End'") &&
    selectorSource.includes("e.key === 'Escape'") &&
    selectorSource.includes('focus-visible:ring-2'),
    'Dropdown must support ArrowDown/ArrowUp/Home/End/Escape keyboard navigation and clear focus-visible rings'
  )
})
