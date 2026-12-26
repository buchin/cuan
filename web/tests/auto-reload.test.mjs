import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import ts from 'typescript'

function loadTsModule(relPath) {
  const source = fs.readFileSync(new URL(relPath, import.meta.url), 'utf8')
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: {
      module: ts.ModuleKind.ESNext,
      target: ts.ScriptTarget.ES2020,
    },
  })
  return import('data:text/javascript;base64,' + Buffer.from(outputText).toString('base64'))
}

const {
  AUTO_RELOAD_SHA_KEY,
  isTerminalSessionRoute,
  isEditableElementFocused,
  hasUnsentDraftInput,
  hasOpenModalOrDrawer,
  hasActiveUploadOrSubmit,
  getAutoReloadBlockReason,
  isSafeToAutoReload,
  tryConsumeAutoReload,
  setDraftActivity,
  setPendingActivity,
  resetAutoReloadActivity,
} = await loadTsModule('../src/lib/auto-reload.ts')

function createMemoryStorage(initial = {}) {
  const map = new Map(Object.entries(initial))
  return {
    getItem: (k) => (map.has(k) ? map.get(k) : null),
    setItem: (k, v) => {
      map.set(k, String(v))
    },
    dump: () => Object.fromEntries(map.entries()),
  }
}

function createDoc({
  hidden = false,
  activeElement = null,
  selectors = {},
  textareas = [],
  editables = [],
} = {}) {
  return {
    hidden,
    activeElement,
    querySelector(selector) {
      for (const [key, value] of Object.entries(selectors)) {
        if (value && selector.includes(key)) return { tagName: 'DIV' }
      }
      return null
    },
    querySelectorAll(selector) {
      if (selector === 'textarea') return textareas
      if (selector.includes('contenteditable')) return editables
      return []
    },
  }
}

test('auto-reload triggers once for a new commit_sha when safe and blocks reload loops via sessionStorage', () => {
  resetAutoReloadActivity()
  const storage = createMemoryStorage()
  const doc = createDoc()
  const loc = { pathname: '/chat', search: '' }

  assert.equal(isSafeToAutoReload({ document: doc, location: loc }), true)
  assert.equal(
    getAutoReloadBlockReason('sha-new-1', { document: doc, location: loc, sessionStorage: storage }),
    null,
  )

  const first = tryConsumeAutoReload('sha-new-1', {
    document: doc,
    location: loc,
    sessionStorage: storage,
  })
  assert.equal(first, true)
  assert.equal(storage.getItem(AUTO_RELOAD_SHA_KEY), 'sha-new-1')

  // Same commit must not trigger a reload loop
  assert.equal(
    getAutoReloadBlockReason('sha-new-1', { document: doc, location: loc, sessionStorage: storage }),
    'already_reloaded',
  )
  assert.equal(
    tryConsumeAutoReload('sha-new-1', { document: doc, location: loc, sessionStorage: storage }),
    false,
  )

  // A subsequent newer commit is allowed once
  assert.equal(
    tryConsumeAutoReload('sha-new-2', { document: doc, location: loc, sessionStorage: storage }),
    true,
  )
  assert.equal(storage.getItem(AUTO_RELOAD_SHA_KEY), 'sha-new-2')
})

test('auto-reload fails safe when sessionStorage is missing or throws', () => {
  resetAutoReloadActivity()
  const doc = createDoc()
  const loc = { pathname: '/chat', search: '' }

  assert.equal(
    getAutoReloadBlockReason('', { document: doc, location: loc, sessionStorage: createMemoryStorage() }),
    'invalid_sha',
  )
  assert.equal(
    getAutoReloadBlockReason('   ', { document: doc, location: loc, sessionStorage: createMemoryStorage() }),
    'invalid_sha',
  )
  assert.equal(
    tryConsumeAutoReload('   ', { document: doc, location: loc, sessionStorage: createMemoryStorage() }),
    false,
  )

  assert.equal(
    tryConsumeAutoReload('sha-1', { document: doc, location: loc, sessionStorage: null }),
    false,
  )
  assert.equal(
    getAutoReloadBlockReason('sha-1', { document: doc, location: loc, sessionStorage: null }),
    'storage_unavailable',
  )

  const throwingRead = {
    getItem() {
      throw new Error('SecurityError')
    },
    setItem() {},
  }
  assert.equal(
    tryConsumeAutoReload('sha-1', { document: doc, location: loc, sessionStorage: throwingRead }),
    false,
  )

  const throwingWrite = {
    getItem: () => null,
    setItem() {
      throw new Error('QuotaExceededError')
    },
  }
  assert.equal(
    tryConsumeAutoReload('sha-1', { document: doc, location: loc, sessionStorage: throwingWrite }),
    false,
  )
})

test('isTerminalSessionRoute detects legacy, project task, and inbox work_view=terminal routes while honoring view=detail|full', () => {
  // Legacy /tasks/:id/sessions routes
  assert.equal(isTerminalSessionRoute('/tasks/abc-123/sessions', ''), true)
  assert.equal(isTerminalSessionRoute('/tasks/abc-123/sessions/start', ''), true)
  assert.equal(isTerminalSessionRoute('/tasks/abc-123/sessions/', ''), true)
  assert.equal(isTerminalSessionRoute('/tasks/abc-123/sessions', '?view=detail'), false)
  assert.equal(isTerminalSessionRoute('/tasks/abc-123/sessions', '?view=full'), false)
  assert.equal(isTerminalSessionRoute('/tasks/abc-123/sessions-log', ''), false)
  assert.equal(isTerminalSessionRoute('/tasks//sessions', ''), false)

  // Canonical project task session routes (/projects/:projectId/tasks/:taskId/sessions)
  assert.equal(isTerminalSessionRoute('/projects/proj-1/tasks/task-123/sessions', ''), true)
  assert.equal(isTerminalSessionRoute('/projects/proj-1/tasks/task-123/sessions/sess-1', ''), true)
  assert.equal(isTerminalSessionRoute('/projects/proj-1/tasks/task-123/sessions/', ''), true)
  assert.equal(isTerminalSessionRoute('/projects/proj-1/tasks/task-123/sessions', '?view=detail'), false)
  assert.equal(isTerminalSessionRoute('/projects/proj-1/tasks/task-123/sessions', '?view=full'), false)
  assert.equal(isTerminalSessionRoute('/projects/proj-1/tasks/task-123/sessions-log', ''), false)
  assert.equal(isTerminalSessionRoute('/projects//tasks/task-123/sessions', ''), false)

  // Query param terminal routes
  assert.equal(isTerminalSessionRoute('/tasks', '?terminal=open'), true)
  assert.equal(isTerminalSessionRoute('/tasks/abc-123', '?tab=detail&terminal=open'), true)
  assert.equal(isTerminalSessionRoute('/projects/proj-1/tasks/task-123', '?terminal=open'), true)
  assert.equal(isTerminalSessionRoute('/projects/proj-1/tasks/task-123', '?terminal=open&view=detail'), false)
  assert.equal(isTerminalSessionRoute('/tasks', '?terminal=closed'), false)

  // Canonical inbox work panel terminal route
  assert.equal(isTerminalSessionRoute('/inbox/room-1', '?work=task-123&work_view=terminal'), true)
  assert.equal(isTerminalSessionRoute('/inbox/room-1', '?work=task-123&work_view=details'), false)

  assert.equal(isTerminalSessionRoute('/tasks/abc-123', ''), false)
  assert.equal(isTerminalSessionRoute('/chat', ''), false)
})

test('blocks auto-reload when tab is hidden or on an active terminal route', () => {
  resetAutoReloadActivity()
  const storage = createMemoryStorage()

  assert.equal(
    getAutoReloadBlockReason('sha-1', {
      document: createDoc({ hidden: true }),
      location: { pathname: '/chat', search: '' },
      sessionStorage: storage,
    }),
    'hidden',
  )

  assert.equal(
    tryConsumeAutoReload('sha-1', {
      document: createDoc(),
      location: { pathname: '/tasks/t1/sessions', search: '' },
      sessionStorage: storage,
    }),
    false,
  )
  assert.equal(
    getAutoReloadBlockReason('sha-1', {
      document: createDoc(),
      location: { pathname: '/tasks', search: '?terminal=open' },
      sessionStorage: storage,
    }),
    'terminal',
  )
  // Guard must not be consumed while blocked
  assert.equal(storage.getItem(AUTO_RELOAD_SHA_KEY), null)
})

test('blocks auto-reload for focused editable elements and allows non-editable controls', () => {
  resetAutoReloadActivity()
  assert.equal(isEditableElementFocused(createDoc({ activeElement: { tagName: 'TEXTAREA' } })), true)
  assert.equal(isEditableElementFocused(createDoc({ activeElement: { tagName: 'SELECT' } })), true)
  assert.equal(
    isEditableElementFocused(createDoc({ activeElement: { tagName: 'INPUT', type: 'text' } })),
    true,
  )
  assert.equal(
    isEditableElementFocused(createDoc({ activeElement: { tagName: 'INPUT', type: 'search' } })),
    true,
  )
  assert.equal(
    isEditableElementFocused(createDoc({ activeElement: { tagName: 'DIV', isContentEditable: true } })),
    true,
  )
  assert.equal(
    isEditableElementFocused(createDoc({ activeElement: { tagName: 'INPUT', type: 'button' } })),
    false,
  )
  assert.equal(
    isEditableElementFocused(createDoc({ activeElement: { tagName: 'INPUT', type: 'checkbox' } })),
    false,
  )
  assert.equal(isEditableElementFocused(createDoc({ activeElement: { tagName: 'BODY' } })), false)
})

test('blocks auto-reload for unsent drafts in DOM or registered Inbox state', () => {
  resetAutoReloadActivity()
  const storage = createMemoryStorage()
  const loc = { pathname: '/chat', search: '' }

  assert.equal(hasUnsentDraftInput(createDoc({ textareas: [{ value: '   ' }] })), false)
  assert.equal(hasUnsentDraftInput(createDoc({ textareas: [{ value: 'Halo' }] })), true)
  assert.equal(
    hasUnsentDraftInput(createDoc({ editables: [{ textContent: 'draf balasan' }] })),
    true,
  )

  setDraftActivity('inbox-composer', true)
  assert.equal(
    getAutoReloadBlockReason('sha-1', { document: createDoc(), location: loc, sessionStorage: storage }),
    'unsent_draft',
  )
  assert.equal(
    tryConsumeAutoReload('sha-1', { document: createDoc(), location: loc, sessionStorage: storage }),
    false,
  )

  setDraftActivity('inbox-composer', false)
  assert.equal(
    getAutoReloadBlockReason('sha-1', { document: createDoc(), location: loc, sessionStorage: storage }),
    null,
  )
})

test('blocks auto-reload when modal, dialog, or drawer is open', () => {
  resetAutoReloadActivity()
  const storage = createMemoryStorage()
  const loc = { pathname: '/chat', search: '' }

  assert.equal(hasOpenModalOrDrawer(createDoc({ selectors: { 'dialog[open]': true } })), true)
  assert.equal(
    hasOpenModalOrDrawer(createDoc({ selectors: { '[role="dialog"][aria-modal="true"]': true } })),
    true,
  )
  assert.equal(hasOpenModalOrDrawer(createDoc({ selectors: { '[data-slide-drawer]': true } })), true)
  assert.equal(hasOpenModalOrDrawer(createDoc()), false)

  assert.equal(
    getAutoReloadBlockReason('sha-1', {
      document: createDoc(),
      location: loc,
      sessionStorage: storage,
      hasOpenModal: true,
    }),
    'open_modal',
  )
})

test('blocks auto-reload during active upload or submit and resumes once cleared', () => {
  resetAutoReloadActivity()
  const storage = createMemoryStorage()
  const loc = { pathname: '/chat', search: '' }

  assert.equal(hasActiveUploadOrSubmit(createDoc({ selectors: { '[aria-busy="true"]': true } })), true)
  assert.equal(
    hasActiveUploadOrSubmit(createDoc({ selectors: { '[data-upload-active="true"]': true } })),
    true,
  )

  setPendingActivity('upload:cuan-inbox-attachments:r1', true)
  assert.equal(
    getAutoReloadBlockReason('sha-1', { document: createDoc(), location: loc, sessionStorage: storage }),
    'active_work',
  )
  setPendingActivity('upload:cuan-inbox-attachments:r1', false)

  setPendingActivity('inbox-send', true)
  assert.equal(
    getAutoReloadBlockReason('sha-1', { document: createDoc(), location: loc, sessionStorage: storage }),
    'active_work',
  )
  setPendingActivity('inbox-send', false)

  assert.equal(
    tryConsumeAutoReload('sha-1', { document: createDoc(), location: loc, sessionStorage: storage }),
    true,
  )
})

test('App.tsx wires /healthz smart auto-reload triggers while keeping manual reload pill', () => {
  const appSource = fs.readFileSync(new URL('../src/App.tsx', import.meta.url), 'utf8')
  assert.match(appSource, /fetch\('\/healthz'\)/)
  assert.match(appSource, /tryConsumeAutoReload\(/)
  assert.match(appSource, /visibilitychange/)
  assert.match(appSource, /addEventListener\('focus'/)
  assert.match(appSource, /location\.pathname,\s*location\.search/)
  assert.match(appSource, /reloadApp\(\)/)
  assert.match(appSource, /Versi baru aktif/)
  assert.match(appSource, /Muat Ulang/)
})
