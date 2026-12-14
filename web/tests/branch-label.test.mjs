// Internal Cuan workspace branches must never reach the UI as raw machine
// names; human-chosen branch names pass through untouched.
import test from 'node:test'
import assert from 'node:assert'
import { humanBranchLabel } from '../src/lib/branch-label.ts'

const labels = {
  'Project terminal': 'Terminal project',
  Task: 'Task',
  'Recovered work': 'Hasil pemulihan',
}
const t = (key) => labels[key] ?? key

test('terminal workspace branches get a plain label, never the raw name', () => {
  assert.equal(
    humanBranchLabel('cuan/terminal-proj_4978b0b914eaaf0d588df037977fb652', t),
    'Terminal project',
  )
  assert.equal(humanBranchLabel('cuan/terminal-7c05a8aff92790a487025ef83', t), 'Terminal project')
})

test('task and recovered workspace branches get plain labels', () => {
  assert.equal(humanBranchLabel('cuan/task-63bbb6f2946c7eb075a3da4cb2ea2432a488e0b4', t), 'Task')
  assert.equal(humanBranchLabel('cuan/recovered-6b3821a6433fdf85f8c415b9', t), 'Hasil pemulihan')
})

test('user-chosen branch names pass through untouched', () => {
  for (const branch of ['dev', 'main', 'feature/s73-sm-reliability', 'fix/login-chip']) {
    assert.equal(humanBranchLabel(branch, t), branch)
  }
})

test('empty branch stays empty so callers keep their fallbacks', () => {
  assert.equal(humanBranchLabel('', t), '')
  assert.equal(humanBranchLabel('   ', t), '')
  assert.equal(humanBranchLabel(null, t), '')
  assert.equal(humanBranchLabel(undefined, t), '')
})
