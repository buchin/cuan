import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { getDistAssetsDir } from './helpers/dist-assets.mjs'

const sharedListSource = fs.readFileSync(new URL('../src/components/layout/ListControls.tsx', import.meta.url), 'utf8')
const sharedHeaderSource = fs.readFileSync(new URL('../src/components/layout/PageHeader.tsx', import.meta.url), 'utf8')
const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)

const appShellPath = path.join(__dirname, '..', 'src', 'components', 'layout', 'AppShell.tsx')
const universalSearchPath = path.join(__dirname, '..', 'src', 'components', 'layout', 'UniversalSearch.tsx')
const taskBoardViewPath = path.join(__dirname, '..', 'src', 'features', 'tasks', 'TaskBoardView.tsx')
const taskItemCardPath = path.join(__dirname, '..', 'src', 'features', 'tasks', 'TaskItemCard.tsx')
const idLocalePath = path.join(__dirname, '..', 'src', 'locales', 'id.json')

test('1. Requirement 1: Top Navigation Bar Search Icon Elimination on Tasks, Inbox, Projects, and Contacts', () => {
  const appShellSource = fs.readFileSync(appShellPath, 'utf8')
  const universalSearchSource = fs.readFileSync(universalSearchPath, 'utf8')

  // Verify AppShell conditionally hides the search icon on Tasks, Inbox, Projects, and Contacts
  assert.ok(
    appShellSource.includes("currentTab === 'tasks'") &&
    appShellSource.includes("currentTab === 'inbox'") &&
    appShellSource.includes("currentTab === 'projects'") &&
    appShellSource.includes("currentTab === 'contacts'"),
    'AppShell must hide the top nav search icon on tasks, inbox, projects, and contacts'
  )
  assert.ok(
    appShellSource.includes('UniversalSearch hideTrigger={shouldHideSearch}'),
    'AppShell must pass shouldHideSearch to UniversalSearch'
  )

  // Verify UniversalSearch supports hideTrigger prop and omits trigger button
  assert.ok(
    universalSearchSource.includes('hideTrigger = false'),
    'UniversalSearch must support hideTrigger parameter with default false'
  )
  assert.ok(
    universalSearchSource.includes('!hideTrigger &&'),
    'UniversalSearch must conditionally render the trigger button based on !hideTrigger'
  )
})

