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

test('1. StudioProjectSelector: Compact pill button & modern popover structure', () => {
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
})

test('2. Studio integrates StudioProjectSelector and preserves explicit project context', () => {
  assert.ok(studioViewSource.includes('<StudioProjectSelector'))
  assert.ok(studioViewSource.includes("searchParams.get('project')"))
  assert.ok(studioViewSource.includes('project_id: selectedProjectId'))
})

test('3. StudioProjectSelector and StudioView eliminate Default redundancy and filter to active registered projects', () => {
  assert.ok(
    selectorSource.includes("p.id !== 'default'"),
    'StudioProjectSelector must filter out neutral default placeholder'
  )
  assert.ok(
    selectorSource.includes('!p.is_archived'),
    'StudioProjectSelector must filter out archived projects'
  )
  assert.ok(
    studioViewSource.includes("p.id !== 'default'"),
    'StudioView must filter out neutral default placeholder from its projects state'
  )
  assert.ok(
    studioViewSource.includes('!p.is_archived'),
    'StudioView must filter out archived projects from its projects state'
  )
})

test('4. StudioView and StudioProjectSelector allow unselecting all projects and keep Send enabled', () => {
  assert.ok(
    !studioViewSource.includes('if (next.length === 0 && projects.length > 0)'),
    'handleToggleProject must NOT force-reselect the last project when unselecting'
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
