export const AUTO_RELOAD_SHA_KEY = 'cuan-auto-reload-sha'

export interface StorageLike {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
}

export interface ElementLike {
  tagName?: string
  type?: string
  value?: string
  textContent?: string | null
  isContentEditable?: boolean
  getAttribute?(name: string): string | null
}

export interface DocumentLike {
  hidden?: boolean
  activeElement?: ElementLike | null
  querySelector?(selector: string): ElementLike | null
  querySelectorAll?(selector: string): ArrayLike<ElementLike>
}

export interface LocationLike {
  pathname: string
  search: string
}

export interface AutoReloadCheckOptions {
  document?: DocumentLike | null
  location?: LocationLike | null
  sessionStorage?: StorageLike | null
  hasOpenModal?: boolean
  hasUnsentDraft?: boolean
  hasActiveWork?: boolean
}

const activeDraftKeys = new Set<string>()
const activeWorkKeys = new Set<string>()

/**
 * Registers whether a component/surface currently holds an unsent draft.
 * Passing false removes the key so unmounted views never block reloads.
 */
export function setDraftActivity(key: string, active: boolean): void {
  if (active) activeDraftKeys.add(key)
  else activeDraftKeys.delete(key)
}

/**
 * Registers whether an upload or form/message submit is currently active.
 * Passing false removes the key so unmounted views never block reloads.
 */
export function setPendingActivity(key: string, active: boolean): void {
  if (active) activeWorkKeys.add(key)
  else activeWorkKeys.delete(key)
}

export function hasRegisteredDraft(): boolean {
  return activeDraftKeys.size > 0
}

export function hasRegisteredPendingWork(): boolean {
  return activeWorkKeys.size > 0
}

export function resetAutoReloadActivity(): void {
  activeDraftKeys.clear()
  activeWorkKeys.clear()
}

export function isTerminalSessionRoute(pathname: string, search = ''): boolean {
  let params: URLSearchParams | null = null
  if (search) {
    try {
      params = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
    } catch {
      params = null
    }
  }

  const viewParam = params?.get('view') || ''
  const isDetailView = viewParam === 'detail' || viewParam === 'full'

  if (params?.get('terminal') === 'open' && !isDetailView) {
    return true
  }
  if (params?.get('work_view') === 'terminal') {
    return true
  }

  const isLegacyTaskSession = /^\/tasks\/[^/]+\/sessions(?:\/|$)/.test(pathname)
  const isProjectTaskSession = /^\/projects\/[^/]+\/tasks\/[^/]+\/sessions(?:\/|$)/.test(pathname)
  if ((isLegacyTaskSession || isProjectTaskSession) && !isDetailView) {
    return true
  }

  return false
}

const NON_EDITABLE_INPUT_TYPES = new Set([
  'button',
  'submit',
  'reset',
  'checkbox',
  'radio',
  'hidden',
  'image',
])

export function isEditableElementFocused(doc?: DocumentLike | null): boolean {
  const el = doc?.activeElement
  if (!el) return false
  const tag = (el.tagName || '').toUpperCase()
  if (tag === 'TEXTAREA' || tag === 'SELECT') return true
  if (tag === 'INPUT') {
    const inputType = (el.type || el.getAttribute?.('type') || 'text').toLowerCase()
    return !NON_EDITABLE_INPUT_TYPES.has(inputType)
  }
  if (el.isContentEditable) return true
  const editableAttr = el.getAttribute?.('contenteditable')
  return editableAttr === '' || editableAttr === 'true'
}

export function hasUnsentDraftInput(doc?: DocumentLike | null): boolean {
  if (!doc?.querySelectorAll) return false
  const textareas = doc.querySelectorAll('textarea')
  for (let i = 0; i < textareas.length; i += 1) {
    const val = textareas[i]?.value
    if (typeof val === 'string' && val.trim().length > 0) {
      return true
    }
  }
  const editables = doc.querySelectorAll('[contenteditable="true"], [contenteditable=""]')
  for (let i = 0; i < editables.length; i += 1) {
    const text = editables[i]?.textContent
    if (typeof text === 'string' && text.trim().length > 0) {
      return true
    }
  }
  return false
}

export function hasOpenModalOrDrawer(doc?: DocumentLike | null): boolean {
  if (!doc?.querySelector) return false
  return Boolean(
    doc.querySelector(
      'dialog[open], [role="dialog"][aria-modal="true"], [role="alertdialog"], [data-slide-drawer]',
    ),
  )
}

export function hasActiveUploadOrSubmit(doc?: DocumentLike | null): boolean {
  if (!doc?.querySelector) return false
  return Boolean(
    doc.querySelector('[aria-busy="true"], [data-upload-active="true"], [data-submitting="true"]'),
  )
}

export type AutoReloadBlockReason =
  | 'hidden'
  | 'terminal'
  | 'focused_input'
  | 'unsent_draft'
  | 'open_modal'
  | 'active_work'
  | 'already_reloaded'
  | 'storage_unavailable'
  | 'invalid_sha'

export function getAutoReloadBlockReason(
  commitSha: string,
  options: AutoReloadCheckOptions = {},
): AutoReloadBlockReason | null {
  const normalizedSha = typeof commitSha === 'string' ? commitSha.trim() : ''
  if (!normalizedSha) return 'invalid_sha'

  const doc = options.document ?? (typeof document !== 'undefined' ? document : null)
  const loc = options.location ?? (typeof window !== 'undefined' ? window.location : null)

  if (doc?.hidden) return 'hidden'
  if (loc && isTerminalSessionRoute(loc.pathname, loc.search)) return 'terminal'
  if (options.hasOpenModal || hasOpenModalOrDrawer(doc)) return 'open_modal'
  if (isEditableElementFocused(doc)) return 'focused_input'
  if (options.hasUnsentDraft || hasRegisteredDraft() || hasUnsentDraftInput(doc)) {
    return 'unsent_draft'
  }
  if (options.hasActiveWork || hasRegisteredPendingWork() || hasActiveUploadOrSubmit(doc)) {
    return 'active_work'
  }

  const storage =
    options.sessionStorage !== undefined
      ? options.sessionStorage
      : typeof window !== 'undefined'
        ? (() => {
            try {
              return window.sessionStorage
            } catch {
              return null
            }
          })()
        : null

  if (!storage) return 'storage_unavailable'

  try {
    if (storage.getItem(AUTO_RELOAD_SHA_KEY) === normalizedSha) {
      return 'already_reloaded'
    }
  } catch {
    return 'storage_unavailable'
  }

  return null
}

export function isSafeToAutoReload(options: AutoReloadCheckOptions = {}): boolean {
  const doc = options.document ?? (typeof document !== 'undefined' ? document : null)
  const loc = options.location ?? (typeof window !== 'undefined' ? window.location : null)

  if (doc?.hidden) return false
  if (loc && isTerminalSessionRoute(loc.pathname, loc.search)) return false
  if (options.hasOpenModal || hasOpenModalOrDrawer(doc)) return false
  if (isEditableElementFocused(doc)) return false
  if (options.hasUnsentDraft || hasRegisteredDraft() || hasUnsentDraftInput(doc)) return false
  if (options.hasActiveWork || hasRegisteredPendingWork() || hasActiveUploadOrSubmit(doc)) {
    return false
  }
  return true
}

/**
 * Checks all safety guards and the sessionStorage anti-loop guard.
 * When safe, writes `commitSha` to sessionStorage and returns true so the
 * caller may invoke `reloadApp()` exactly once for that commit.
 */
export function tryConsumeAutoReload(
  commitSha: string,
  options: AutoReloadCheckOptions = {},
): boolean {
  const normalizedSha = typeof commitSha === 'string' ? commitSha.trim() : ''
  if (getAutoReloadBlockReason(normalizedSha, options) !== null) return false

  const storage =
    options.sessionStorage !== undefined
      ? options.sessionStorage
      : typeof window !== 'undefined'
        ? (() => {
            try {
              return window.sessionStorage
            } catch {
              return null
            }
          })()
        : null

  if (!storage) return false

  try {
    storage.setItem(AUTO_RELOAD_SHA_KEY, normalizedSha)
    return true
  } catch {
    // Fail safe to the manual reload pill if sessionStorage cannot persist the guard.
    return false
  }
}
