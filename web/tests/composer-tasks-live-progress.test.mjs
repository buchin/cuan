import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const src = fs.readFileSync(path.join(__dirname, '../src/features/inbox/ComposerTasks.tsx'), 'utf8')

test('ComposerTasks renders calm single-line live progress only for active tasks', () => {
  assert.match(src, /taskExecutionActive\(latestTask\)\s*\?\s*formatCalmLiveProgress\(latestTask\.latest_progress\)/)
  assert.match(src, /data-testid="composer-tasks-live-progress"/)
  assert.match(src, /text-\[11px\] font-normal text-muted-foreground/)
  assert.match(src, /export function formatCalmLiveProgress/)
})
