import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const sharedListSource = fs.readFileSync(new URL('../src/components/layout/ListControls.tsx', import.meta.url), 'utf8')
const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)
const repoRoot = path.resolve(__dirname, '../..')
const webDir = path.resolve(__dirname, '..')

const taskTerminalPath = path.join(webDir, 'src/features/tasks/TaskTerminal.tsx')
const taskBoardViewPath = path.join(webDir, 'src/features/tasks/TaskBoardView.tsx')
const taskItemCardPath = path.join(webDir, 'src/features/tasks/TaskItemCard.tsx')
const createTaskModalPath = path.join(webDir, 'src/features/tasks/CreateTaskModal.tsx')
const projectsViewPath = path.join(webDir, 'src/features/projects/ProjectsView.tsx')
const contactsViewPath = path.join(webDir, 'src/features/contacts/ContactsView.tsx')
const contactMemoryPanelPath = path.join(webDir, 'src/features/contacts/ContactMemoryPanel.tsx')
const appUpdateCardPath = path.join(webDir, 'src/features/settings/AppUpdateCard.tsx')
const scheduledJobsCardPath = path.join(webDir, 'src/features/settings/ScheduledJobsCard.tsx')
const installAppCardPath = path.join(webDir, 'src/features/settings/InstallAppCard.tsx')
const profileSettingsPath = path.join(webDir, 'src/features/settings/ProfileSettings.tsx')
const agyAdapterPath = path.join(repoRoot, 'internal/agent/agy_adapter.go')
const runnerPath = path.join(repoRoot, 'internal/runner/runner.go')
const idLocalePath = path.join(webDir, 'src/locales/id.json')

test('1. S62-T3: Live Terminal Streaming & Incremental Poller in TaskTerminal.tsx & agy_adapter.go', () => {
  assert.ok(fs.existsSync(taskTerminalPath), 'TaskTerminal.tsx must exist')
  assert.ok(fs.existsSync(agyAdapterPath), 'agy_adapter.go must exist')
  assert.ok(fs.existsSync(runnerPath), 'runner.go must exist')

  const terminalSource = fs.readFileSync(taskTerminalPath, 'utf8')
  const adapterSource = fs.readFileSync(agyAdapterPath, 'utf8')
  const runnerFiles = [runnerPath, path.join(repoRoot, 'internal/runner/run_attempt.go')]
  const runnerSource = runnerFiles.filter(fs.existsSync).map(p => fs.readFileSync(p, 'utf8')).join('\n')

  // agy_adapter.go and runner.go streaming configuration
  assert.ok(
    adapterSource.includes('outputFormat = "stream-json"'),
    'agy_adapter.go must default to stream-json output format',
  )
  assert.ok(
    adapterSource.includes('{"event":"result"'),
    'agy_adapter.go must parse stream-json result events',
  )
  assert.ok(
    runnerSource.includes('OutputFormat: "stream-json"'),
    'runner.go must specify stream-json output format for real-time chunk streaming',
  )

  // TaskTerminal.tsx incremental poller
  assert.ok(
    terminalSource.includes('pollTimerRef'),
    'TaskTerminal.tsx must declare pollTimerRef for cleanup safety',
  )
  assert.ok(
    terminalSource.includes('pollNextLogs'),
    'TaskTerminal.tsx must define pollNextLogs incremental poller function',
  )
  assert.ok(
    terminalSource.includes('setConnection(\'streaming\')'),
    'TaskTerminal.tsx must set streaming connection state when attempt is active',
  )
  assert.ok(
    terminalSource.includes('streaming: t(\'Streaming live logs…\')'),
    'TaskTerminal.tsx must map streaming status label',
  )
  assert.ok(
    terminalSource.includes('connection === \'streaming\''),
    'TaskTerminal.tsx status indicator must pulse during streaming',
  )
})

test('5. S62-T3: Indonesian Localization Completeness for Live Terminal Streaming', () => {
  const idLocaleSource = fs.readFileSync(idLocalePath, 'utf8')
  const idLocale = JSON.parse(idLocaleSource)

  assert.ok(
    idLocale['Streaming live logs…'] === 'Mengalirkan log langsung…',
    'id.json must contain translation for "Streaming live logs…"',
  )
})
