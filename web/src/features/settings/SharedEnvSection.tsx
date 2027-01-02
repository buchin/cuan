import { useCallback, useEffect, useState } from 'react'
import { KeyRound, Plus, Trash2 } from 'lucide-react'
import { apiFetch } from '../../api/client'
import { GroupedSection, GroupedRow } from '../../components/layout/GroupedSection'
import { SlideDrawer } from '../../components/layout/SlideDrawer'
import { useLanguage } from '../../context/LanguageContext'

export function SharedEnvSection() {
  const { language } = useLanguage()
  const isID = language === 'id'
  const [keys, setKeys] = useState<string[]>([])
  const [loading, setLoading] = useState(true)
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [newKey, setNewKey] = useState('')
  const [newValue, setNewValue] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  const load = useCallback(async () => {
    try {
      const res = await apiFetch<{ keys?: string[] }>('/api/v1/settings/shared-env')
      setKeys(Array.isArray(res.keys) ? res.keys : [])
      setError('')
    } catch {
      setError(isID ? 'Gagal memuat daftar kredensial bersama.' : 'Could not load shared credentials.')
    } finally {
      setLoading(false)
    }
  }, [isID])

  useEffect(() => {
    void load()
  }, [load])

  const closeDrawer = () => {
    setDrawerOpen(false)
    setError('')
  }

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault()
    const key = newKey.trim().toUpperCase()
    if (!key || !newValue) return
    setSaving(true)
    setError('')
    try {
      await apiFetch('/api/v1/settings/shared-env', {
        method: 'PUT',
        body: JSON.stringify({ values: { [key]: newValue } }),
      })
      setNewKey('')
      setNewValue('')
      setDrawerOpen(false)
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : (isID ? 'Gagal menyimpan kredensial.' : 'Could not save credential.'))
    } finally {
      setSaving(false)
    }
  }

  const handleDelete = async (key: string) => {
    setError('')
    try {
      await apiFetch(`/api/v1/settings/shared-env/${encodeURIComponent(key)}`, {
        method: 'DELETE',
      })
      await load()
    } catch {
      setError(isID ? 'Gagal menghapus kredensial.' : 'Could not delete credential.')
    }
  }

  return (
    <>
      <GroupedSection
        title="Secrets"
        description={
          isID
            ? 'Tersimpan terenkripsi dan otomatis dipakai oleh semua proyek (nilai rahasia tidak pernah ditampilkan ulang).'
            : 'Stored encrypted and automatically inherited by all projects (secret values are never shown again).'
        }
        action={
          <button
            type="button"
            onClick={() => {
              setError('')
              setDrawerOpen(true)
            }}
            className="action-primary inline-flex items-center gap-1.5 rounded-full px-3.5 py-1.5 text-xs font-medium shrink-0"
          >
            <Plus className="h-3.5 w-3.5" />
            <span>{isID ? 'Tambah secret' : 'Add secret'}</span>
          </button>
        }
      >
        {loading ? (
          <GroupedRow
            label={isID ? 'Memuat...' : 'Loading...'}
            icon={<KeyRound className="h-4 w-4 text-muted-foreground" />}
          />
        ) : keys.length === 0 ? (
          <GroupedRow
            label={isID ? 'Belum ada secret.' : 'No secrets yet.'}
            icon={<KeyRound className="h-4 w-4 text-muted-foreground" />}
          />
        ) : (
          keys.map((key) => (
            <GroupedRow
              key={key}
              label={<span className="font-mono text-xs">{key}</span>}
              description={isID ? 'Tersimpan terenkripsi' : 'Stored encrypted'}
              icon={<KeyRound className="h-4 w-4 text-muted-foreground" />}
              control={
                <button
                  type="button"
                  aria-label={isID ? `Hapus ${key}` : `Delete ${key}`}
                  onClick={() => void handleDelete(key)}
                  className="inline-flex h-8 w-8 items-center justify-center rounded-md text-muted-foreground hover:text-foreground hover:bg-muted/40 transition-colors"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              }
            />
          ))
        )}
        {error && !drawerOpen && (
          <div className="px-4 py-2.5 border-t border-border/40">
            <p className="text-xs text-destructive">{error}</p>
          </div>
        )}
      </GroupedSection>

      <SlideDrawer
        isOpen={drawerOpen}
        onClose={closeDrawer}
        title={isID ? 'Tambah secret' : 'Add secret'}
        description={
          isID
            ? 'Tersimpan terenkripsi dan otomatis dipakai semua proyek.'
            : 'Stored encrypted and automatically inherited by all projects.'
        }
        size="sm"
        data-testid="add-secret-drawer"
      >
        <form onSubmit={(e) => void handleSave(e)} className="space-y-4 py-2">
          <label className="block space-y-1.5">
            <span className="text-xs font-medium text-foreground">
              {isID ? 'Nama key' : 'Key name'}
            </span>
            <input
              type="text"
              autoFocus
              value={newKey}
              onChange={(e) => setNewKey(e.target.value)}
              placeholder={isID ? 'Mis. NEW_VPS_SSH_PASSWORD' : 'e.g. NEW_VPS_SSH_PASSWORD'}
              className="w-full rounded-lg bg-muted/40 px-3 py-2.5 text-xs font-mono text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-1 focus:ring-ring"
            />
          </label>
          <label className="block space-y-1.5">
            <span className="text-xs font-medium text-foreground">
              {isID ? 'Nilai rahasia' : 'Secret value'}
            </span>
            <input
              type="password"
              value={newValue}
              onChange={(e) => setNewValue(e.target.value)}
              placeholder={isID ? 'Tempel nilai rahasia' : 'Paste secret value'}
              className="w-full rounded-lg bg-muted/40 px-3 py-2.5 text-xs text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-1 focus:ring-ring"
            />
          </label>
          {error && <p className="text-xs text-destructive">{error}</p>}
          <div className="flex items-center justify-end gap-2 pt-2">
            <button
              type="button"
              onClick={closeDrawer}
              className="action-secondary rounded-full px-4 py-2 text-xs font-medium"
            >
              {isID ? 'Batal' : 'Cancel'}
            </button>
            <button
              type="submit"
              disabled={saving || !newKey.trim() || !newValue}
              className="action-primary rounded-full px-4 py-2 text-xs font-medium disabled:opacity-50"
            >
              {saving ? (isID ? 'Menyimpan...' : 'Saving...') : (isID ? 'Simpan' : 'Save')}
            </button>
          </div>
        </form>
      </SlideDrawer>
    </>
  )
}
