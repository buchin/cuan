import { apiFetch } from '../../../api/client'

export interface TerminalQuickReply {
  id: string
  title: string
  content: string
  shortcut?: string
}

export const TERMINAL_QUICK_REPLIES_STORAGE_KEY = 'cuan_terminal_quick_replies_v1'
export const TERMINAL_QUICK_REPLIES_MIGRATED_KEY = 'cuan_terminal_quick_replies_migrated_v1'
export const TERMINAL_QUICK_REPLIES_CHANGED_EVENT = 'cuan-terminal-quick-replies-changed'

export const DEFAULT_TERMINAL_QUICK_REPLIES: TerminalQuickReply[] = [
  {
    id: 'term-qr-continue',
    shortcut: 'lanjut',
    title: 'Lanjutkan',
    content: 'Lanjutkan langkah berikutnya dan verifikasi hasilnya.',
  },
  {
    id: 'term-qr-status',
    shortcut: 'status',
    title: 'Cek status',
    content: 'Jelaskan status progres saat ini dan kendala yang ada.',
  },
  {
    id: 'term-qr-test',
    shortcut: 'test',
    title: 'Jalankan test',
    content: 'Jalankan test terkait dan tampilkan hasilnya.',
  },
  {
    id: 'term-qr-fix',
    shortcut: 'fix',
    title: 'Perbaiki error',
    content: 'Analisis akar masalah error terakhir dan perbaiki.',
  },
]

const DEFAULT_QUICK_REPLY_IDS = new Set(DEFAULT_TERMINAL_QUICK_REPLIES.map((item) => item.id))

function normalizeQuickReply(raw: unknown): TerminalQuickReply | null {
  if (!raw || typeof raw !== 'object') return null
  const item = raw as Record<string, unknown>
  const id = typeof item.id === 'string' ? item.id.trim() : ''
  const title = typeof item.title === 'string' ? item.title.trim() : ''
  const content = typeof item.content === 'string' ? item.content.trim() : ''
  const shortcut =
    typeof item.shortcut === 'string' ? item.shortcut.trim().replace(/^\/+/, '') : undefined
  if (!id || !title || !content) return null
  return shortcut ? { id, title, content, shortcut } : { id, title, content }
}

function readRawStoredQuickReplies(): TerminalQuickReply[] | null {
  try {
    const raw = localStorage.getItem(TERMINAL_QUICK_REPLIES_STORAGE_KEY)
    if (raw === null) return null
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return null
    return parsed
      .map(normalizeQuickReply)
      .filter((item): item is TerminalQuickReply => item !== null)
  } catch {
    return null
  }
}

export function loadTerminalQuickReplies(): TerminalQuickReply[] {
  return readRawStoredQuickReplies() ?? DEFAULT_TERMINAL_QUICK_REPLIES
}

export function saveTerminalQuickReplies(items: TerminalQuickReply[]): void {
  try {
    localStorage.setItem(TERMINAL_QUICK_REPLIES_STORAGE_KEY, JSON.stringify(items))
  } catch {
    // ignore storage errors (e.g. private mode quota)
  }
}

export function notifyTerminalQuickRepliesChanged(): void {
  if (typeof window === 'undefined') return
  window.dispatchEvent(new CustomEvent(TERMINAL_QUICK_REPLIES_CHANGED_EVENT))
}

function isMigratedToServer(): boolean {
  try {
    return localStorage.getItem(TERMINAL_QUICK_REPLIES_MIGRATED_KEY) === '1'
  } catch {
    return true
  }
}

function markMigratedToServer(): void {
  try {
    localStorage.setItem(TERMINAL_QUICK_REPLIES_MIGRATED_KEY, '1')
  } catch {
    // ignore storage errors
  }
}

function itemFingerprint(item: Pick<TerminalQuickReply, 'title' | 'content'>): string {
  return `${item.title.trim().toLowerCase()}\0${item.content.trim().toLowerCase()}`
}

export async function fetchTerminalQuickReplies(): Promise<TerminalQuickReply[]> {
  const res = await apiFetch<{ quick_replies?: unknown[]; total?: number }>(
    '/api/v1/terminal/quick-replies',
  )
  const items = (Array.isArray(res?.quick_replies) ? res.quick_replies : [])
    .map(normalizeQuickReply)
    .filter((item): item is TerminalQuickReply => item !== null)
  saveTerminalQuickReplies(items)
  return items
}

export async function createTerminalQuickReply(input: {
  id?: string
  title: string
  content: string
  shortcut?: string
}): Promise<TerminalQuickReply> {
  const created = await apiFetch<TerminalQuickReply>('/api/v1/terminal/quick-replies', {
    method: 'POST',
    body: JSON.stringify(input),
  })
  const normalized = normalizeQuickReply(created)
  if (!normalized) {
    throw new Error('Invalid quick reply response from server.')
  }
  return normalized
}

export async function updateTerminalQuickReply(
  id: string,
  input: { title: string; content: string; shortcut?: string },
): Promise<TerminalQuickReply> {
  const updated = await apiFetch<TerminalQuickReply>(
    `/api/v1/terminal/quick-replies/${encodeURIComponent(id)}`,
    {
      method: 'PUT',
      body: JSON.stringify(input),
    },
  )
  const normalized = normalizeQuickReply(updated)
  if (!normalized) {
    throw new Error('Invalid quick reply response from server.')
  }
  return normalized
}

export async function deleteTerminalQuickReply(id: string): Promise<void> {
  await apiFetch<{ ok: boolean }>(`/api/v1/terminal/quick-replies/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  })
}

let inFlightMigration: Promise<TerminalQuickReply[]> | null = null

/**
 * Fetches the authoritative server list and, once per browser profile, uploads
 * any custom quick replies that previously existed only in localStorage so the
 * owner's existing templates seamlessly sync to all other devices.
 */
export async function syncTerminalQuickRepliesWithServer(): Promise<TerminalQuickReply[]> {
  if (inFlightMigration) {
    return inFlightMigration
  }
  const task = (async () => {
    const localSnapshot = !isMigratedToServer() ? readRawStoredQuickReplies() : null
    const serverItems = await fetchTerminalQuickReplies()

    if (!localSnapshot) {
      if (!isMigratedToServer()) markMigratedToServer()
      return serverItems
    }

    const existingIds = new Set(serverItems.map((item) => item.id))
    const existingFingerprints = new Set(serverItems.map(itemFingerprint))
    const pendingUploads = localSnapshot.filter(
      (item) =>
        !DEFAULT_QUICK_REPLY_IDS.has(item.id) &&
        !existingIds.has(item.id) &&
        !existingFingerprints.has(itemFingerprint(item)),
    )

    if (pendingUploads.length === 0) {
      markMigratedToServer()
      return serverItems
    }

    let allUploaded = true
    for (const item of pendingUploads) {
      try {
        await createTerminalQuickReply({
          id: item.id,
          title: item.title,
          content: item.content,
          shortcut: item.shortcut || '',
        })
      } catch {
        allUploaded = false
      }
    }
    if (allUploaded) {
      markMigratedToServer()
    }
    return fetchTerminalQuickReplies()
  })()

  inFlightMigration = task
  try {
    return await task
  } finally {
    if (inFlightMigration === task) {
      inFlightMigration = null
    }
  }
}

export function filterTerminalQuickReplies(
  items: TerminalQuickReply[],
  query: string,
): TerminalQuickReply[] {
  const q = query.trim().toLowerCase()
  if (!q) return items
  return items.filter(
    (item) =>
      item.title.toLowerCase().includes(q) ||
      item.content.toLowerCase().includes(q) ||
      (item.shortcut && item.shortcut.toLowerCase().includes(q)),
  )
}
