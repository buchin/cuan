// Behaviour of the shared project-picker rule. The pickers themselves only
// call isSelectableProject, so this is where hiding Default/Ops is verified.
import test from 'node:test'
import assert from 'node:assert'
import { isSelectableProject, isSystemProjectId, SYSTEM_PROJECT_IDS } from '../src/lib/system-project.ts'

test('installation-level projects are never selectable', () => {
  for (const id of SYSTEM_PROJECT_IDS) {
    assert.equal(isSystemProjectId(id), true, `${id} must be a system project`)
    assert.equal(
      isSelectableProject({ id, name: 'Owner project with a real name' }),
      false,
      `${id} must stay hidden from project pickers`
    )
  }
})

test('a project merely named Default is hidden too', () => {
  assert.equal(isSelectableProject({ id: 'proj_real', name: 'Default' }), false)
  assert.equal(isSelectableProject({ id: 'proj_real', name: 'default' }), false)
  assert.equal(isSelectableProject({ id: 'proj_real', name: 'My Default Setup' }), true)
})

test('archived projects are hidden, active registered projects are kept', () => {
  assert.equal(isSelectableProject({ id: 'proj_arch', name: 'Archived', is_archived: true }), false)
  assert.equal(isSelectableProject({ id: 'proj_cuan', name: 'cuan', is_archived: false }), true)
  assert.equal(isSelectableProject({ id: 'proj_cloke', name: 'cloke' }), true)
})

test('unknown and empty ids are not treated as system projects', () => {
  assert.equal(isSystemProjectId('proj_cuan'), false)
  assert.equal(isSystemProjectId(''), false)
  assert.equal(isSystemProjectId(undefined), false)
  assert.equal(isSystemProjectId(null), false)
})
