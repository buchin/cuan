import { useEffect, useState } from 'react'
import { Copy, Check, Eye, EyeOff, KeyRound, Pencil, Plus, Trash2, X } from 'lucide-react'
import { apiFetch } from '../../api/client'
import { useLanguage } from '../../context/LanguageContext'

export interface ContactCredentialItem {
  id: string
  contact_id: string
  label: string
  host: string
  username: string
  has_secret: boolean
  notes: string
  created_at: string
  updated_at: string
}

export function ContactCredentialsPanel({ contactId }: { contactId: string }) {
  const { language } = useLanguage()
  const isID = language === 'id'
  const base = `/api/v1/contacts/${encodeURIComponent(contactId)}/credentials`

  const [items, setItems] = useState<ContactCredentialItem[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [editing, setEditing] = useState<string | null>(null)
  const [label, setLabel] = useState('')
  const [host, setHost] = useState('')
  const [username, setUsername] = useState('')
  const [secret, setSecret] = useState('')
  const [notes, setNotes] = useState('')
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState('')
  const [revealed, setRevealed] = useState<Record<string, string>>({})
  const [copiedId, setCopiedId] = useState<string | null>(null)
  const [revision, setRevision] = useState(0)

  useEffect(() => {
    let stale = false
    setLoading(true)
    setError('')
    setRevealed({})
    apiFetch<{ items: ContactCredentialItem[] }>(base)
      .then((res) => {
        if (!stale) setItems(Array.isArray(res.items) ? res.items : [])
      })
      .catch(() => {
        if (!stale) setError(isID ? 'Gagal memuat akses tersimpan.' : 'Could not load saved access.')
      })
      .finally(() => {
        if (!stale) setLoading(false)
      })
    return () => {
      stale = true
    }
  }, [base, revision, isID])

  function openForm(item?: ContactCredentialItem) {
    setEditing(item ? item.id : 'new')
    setLabel(item?.label || '')
    setHost(item?.host || '')
    setUsername(item?.username || '')
    setSecret('')
    setNotes(item?.notes || '')
    setSaveError('')
  }

  function closeForm() {
    setEditing(null)
    setSecret('')
    setSaveError('')
  }

  async function save() {
    if (saving || !label.trim()) return
    if (editing === 'new' && !secret.trim()) {
      setSaveError(isID ? 'Password atau kunci wajib diisi.' : 'Password or key is required.')
      return
    }
    setSaving(true)
    setSaveError('')
    try {
      const isNew = editing === 'new'
      const payload: Record<string, string> = {
        label: label.trim(),
        host: host.trim(),
        username: username.trim(),
        notes: notes.trim(),
      }
      if (secret.trim()) payload.secret = secret.trim()
      await apiFetch(isNew ? base : `${base}/${encodeURIComponent(editing!)}`, {
        method: isNew ? 'POST' : 'PATCH',
        body: JSON.stringify(payload),
      })
      closeForm()
      setRevision((v) => v + 1)
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : isID ? 'Gagal menyimpan.' : 'Failed to save.')
    } finally {
      setSaving(false)
    }
  }

  async function remove(item: ContactCredentialItem) {
    if (!confirm(isID ? `Hapus akses "${item.label}"?` : `Delete "${item.label}"?`)) return
    try {
      await apiFetch(`${base}/${encodeURIComponent(item.id)}`, { method: 'DELETE' })
      setRevision((v) => v + 1)
    } catch {
      setError(isID ? 'Gagal menghapus akses.' : 'Could not delete access.')
    }
  }

  async function toggleReveal(id: string) {
    if (revealed[id]) {
      setRevealed((prev) => {
        const next = { ...prev }
        delete next[id]
        return next
      })
      return
    }
    try {
      const res = await apiFetch<{ secret: string }>(`${base}/${encodeURIComponent(id)}/reveal`, {
        method: 'POST',
      })
      setRevealed((prev) => ({ ...prev, [id]: res.secret }))
    } catch {
      setError(isID ? 'Gagal membuka akses.' : 'Could not reveal secret.')
    }
  }

  async function copySecret(id: string) {
    try {
      const value =
        revealed[id] ||
        (await apiFetch<{ secret: string }>(`${base}/${encodeURIComponent(id)}/reveal`, { method: 'POST' })).secret
      await navigator.clipboard.writeText(value)
      setCopiedId(id)
      setTimeout(() => setCopiedId((cur) => (cur === id ? null : cur)), 1600)
    } catch {
      setError(isID ? 'Gagal menyalin.' : 'Could not copy.')
    }
  }

  return (
    <section
      aria-label={isID ? 'Akses pelanggan' : 'Customer access'}
      data-testid="contact-credentials-panel"
      className="border-t border-border/40 pt-4 space-y-3"
    >
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-xs font-semibold text-muted-foreground uppercase tracking-wider flex items-center gap-1.5">
          <KeyRound className="h-3 w-3" aria-hidden />
          <span>{isID ? 'Akses pelanggan' : 'Customer access'}</span>
        </h3>
        {editing === null && (
          <button
            type="button"
            onClick={() => openForm()}
            data-testid="contact-credential-add"
            className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-muted/40 hover:text-foreground transition-colors cursor-pointer"
          >
            <Plus className="h-3.5 w-3.5" aria-hidden />
            <span>{isID ? 'Tambah' : 'Add'}</span>
          </button>
        )}
      </div>

      {error && <p className="text-xs text-destructive">{error}</p>}

      {editing !== null && (
        <div className="rounded-xl bg-muted/30 p-3.5 space-y-2.5">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-foreground">
              {editing === 'new'
                ? isID ? 'Tambah akses baru' : 'Add new access'
                : isID ? 'Ubah akses' : 'Edit access'}
            </span>
            <button
              type="button"
              onClick={closeForm}
              className="p-1 text-muted-foreground hover:text-foreground cursor-pointer"
              aria-label={isID ? 'Tutup' : 'Close'}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
          <div className="grid gap-2 sm:grid-cols-2">
            <input
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              placeholder={isID ? 'Label (mis. VPS Dracin)' : 'Label (e.g. VPS Dracin)'}
              className="w-full rounded-lg bg-background/70 px-3 py-1.5 text-sm placeholder:text-muted-foreground/60 focus:outline-none focus:ring-1 focus:ring-ring"
            />
            <input
              value={host}
              onChange={(e) => setHost(e.target.value)}
              placeholder={isID ? 'Host / IP (opsional)' : 'Host / IP (optional)'}
              className="w-full rounded-lg bg-background/70 px-3 py-1.5 text-sm placeholder:text-muted-foreground/60 focus:outline-none focus:ring-1 focus:ring-ring"
            />
            <input
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              placeholder={isID ? 'Username (opsional)' : 'Username (optional)'}
              className="w-full rounded-lg bg-background/70 px-3 py-1.5 text-sm placeholder:text-muted-foreground/60 focus:outline-none focus:ring-1 focus:ring-ring"
            />
            <input
              type="password"
              value={secret}
              onChange={(e) => setSecret(e.target.value)}
              placeholder={
                editing === 'new'
                  ? isID ? 'Password / kunci rahasia' : 'Password / secret key'
                  : isID ? 'Kosongkan jika tidak diganti' : 'Leave blank to keep current'
              }
              className="w-full rounded-lg bg-background/70 px-3 py-1.5 text-sm placeholder:text-muted-foreground/60 focus:outline-none focus:ring-1 focus:ring-ring"
            />
          </div>
          <input
            value={notes}
            onChange={(e) => setNotes(e.target.value)}
            placeholder={isID ? 'Catatan singkat (opsional)' : 'Short note (optional)'}
            className="w-full rounded-lg bg-background/70 px-3 py-1.5 text-sm placeholder:text-muted-foreground/60 focus:outline-none focus:ring-1 focus:ring-ring"
          />
          {saveError && <p className="text-xs text-destructive">{saveError}</p>}
          <div className="flex items-center justify-end gap-2 pt-0.5">
            <button
              type="button"
              onClick={closeForm}
              className="rounded-lg px-3 py-1.5 text-xs font-medium text-muted-foreground hover:text-foreground cursor-pointer"
            >
              {isID ? 'Batal' : 'Cancel'}
            </button>
            <button
              type="button"
              disabled={saving || !label.trim()}
              onClick={() => void save()}
              className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground disabled:opacity-50 cursor-pointer"
            >
              {saving ? (isID ? 'Menyimpan…' : 'Saving…') : isID ? 'Simpan terenkripsi' : 'Save encrypted'}
            </button>
          </div>
        </div>
      )}

      {loading ? (
        <p className="text-xs text-muted-foreground">{isID ? 'Memuat…' : 'Loading…'}</p>
      ) : items.length === 0 ? (
        <p className="text-xs text-muted-foreground/80">
          {isID
            ? 'Belum ada akses tersimpan. Simpan kredensial VPS atau panel pelanggan dengan aman di sini.'
            : 'No saved access yet. Store customer VPS or panel credentials encrypted here.'}
        </p>
      ) : (
        <ul className="divide-y divide-border/20 rounded-xl bg-muted/20">
          {items.map((item) => (
            <li key={item.id} className="px-3.5 py-2.5 flex items-start justify-between gap-3">
              <div className="min-w-0 flex-1 space-y-0.5">
                <p className="text-sm font-medium text-foreground truncate">{item.label}</p>
                <p className="text-xs text-muted-foreground truncate">
                  {[item.username, item.host].filter(Boolean).join('@') || (isID ? 'Terenkripsi' : 'Encrypted')}
                </p>
                <p className="text-xs font-mono text-muted-foreground/90 break-all">
                  {revealed[item.id] ? revealed[item.id] : '••••••••••••'}
                </p>
                {item.notes && <p className="text-xs text-muted-foreground/80">{item.notes}</p>}
              </div>
              <div className="shrink-0 flex items-center gap-0.5">
                <button
                  type="button"
                  onClick={() => void toggleReveal(item.id)}
                  title={revealed[item.id] ? (isID ? 'Sembunyikan' : 'Hide') : isID ? 'Tampilkan' : 'Reveal'}
                  className="rounded-md p-1.5 text-muted-foreground hover:bg-muted/50 hover:text-foreground cursor-pointer"
                >
                  {revealed[item.id] ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                </button>
                <button
                  type="button"
                  onClick={() => void copySecret(item.id)}
                  title={isID ? 'Salin rahasia' : 'Copy secret'}
                  className="rounded-md p-1.5 text-muted-foreground hover:bg-muted/50 hover:text-foreground cursor-pointer"
                >
                  {copiedId === item.id ? <Check className="h-3.5 w-3.5 text-emerald-500" /> : <Copy className="h-3.5 w-3.5" />}
                </button>
                <button
                  type="button"
                  onClick={() => openForm(item)}
                  title={isID ? 'Ubah' : 'Edit'}
                  className="rounded-md p-1.5 text-muted-foreground hover:bg-muted/50 hover:text-foreground cursor-pointer"
                >
                  <Pencil className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  onClick={() => void remove(item)}
                  title={isID ? 'Hapus' : 'Delete'}
                  className="rounded-md p-1.5 text-muted-foreground hover:bg-muted/50 hover:text-destructive cursor-pointer"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
