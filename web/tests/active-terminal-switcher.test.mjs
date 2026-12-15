import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const switcherSource = readFileSync(
  new URL('../src/features/tasks/terminal/ActiveTerminalSwitcher.tsx', import.meta.url),
  'utf8',
)
const sessionPageSource = readFileSync(
  new URL('../src/features/tasks/TaskSessionPage.tsx', import.meta.url),
  'utf8',
)

test('ActiveTerminalSwitcher hides trigger when no other active terminals exist and renders clean popover otherwise', () => {
  assert.ok(
    switcherSource.includes('sessions.some((s) => s.task_id !== currentTaskId)'),
    'Switcher must stay hidden when no other active terminals exist',
  )
  assert.ok(
    switcherSource.includes('data-terminal-switcher-trigger'),
    'Switcher must expose trigger attribute',
  )
  assert.ok(
    switcherSource.includes('ChevronDown'),
    'Switcher must use ChevronDown icon on the terminal title',
  )
  assert.ok(
    switcherSource.includes('role="menuitemradio"') && switcherSource.includes('aria-checked={isCurrent}'),
    'Switcher menu items must expose current-session checked state',
  )
  assert.ok(
    switcherSource.includes("event.key === 'Escape'"),
    'Switcher must support Escape dismissal',
  )
})

test('TaskSessionPage wires ActiveTerminalSwitcher and preserves popout mode when switching', () => {
  assert.ok(
    sessionPageSource.includes('tasksApi.activeTerminals()'),
    'TaskSessionPage must fetch active terminals from tasksApi.activeTerminals()',
  )
  assert.ok(
    sessionPageSource.includes("if (isPopout) {\n        nextParams.set('popout', 'true')\n      }"),
    'Switching terminals in popout mode must preserve popout=true',
  )
})
