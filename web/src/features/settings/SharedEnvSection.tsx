import { useCallback, useEffect, useState } from 'react'
import { KeyRound, Trash2 } from 'lucide-react'
import { apiFetch } from '../../api/client'
import { GroupedSection, GroupedRow } from '../../components/layout/GroupedSection'
import { useLanguage } from '../../context/LanguageContext'

export function SharedEnvSection() {
  const { language } = useLanguage()
  const isID = language === 'id'
  const [keys, setKeys] = useState<string[]>([])
  const [loading, setLoading] = useState(true)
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
    <GroupedSection
      title={isID ? 'Kredensial Bersama' : 'Shared Credentials'}
      description={
        isID
          ? 'Tersimpan terenkripsi dan otomatis dipakai oleh semua proyek (nilai rahasia tidak pernah ditampilkan ulang).'
          : 'Stored encrypted and automatically inherited by all projects (secret values are never shown again).'
      }
    >
      {loading ? (
        <GroupedRow
          label={isID ? 'Memuat...' : 'Loading...'}
          icon={<KeyRound className="h-4 w-4 text-muted-foreground" />}
        />
      ) : keys.length === 0 ? (
        <GroupedRow
          label={isID ? 'Belum ada kredensial bersama.' : 'No shared credentials yet.'}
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

      <form onSubmit={(e) => void handleSave(e)} className="px-4 py-3 space-y-2 border-t border-border/40">
        <div className="flex flex-col sm:flex-row gap-2">
          <input
            type="text"
            value={newKey}
            onChange={(e) => setNewKey(e.target.value)}
            placeholder={isID ? 'Nama key (mis. NEW_VPS_SSH_PASSWORD)' : 'Key name (e.g. NEW_VPS_SSH_PASSWORD)'}
            className="flex-1 rounded-md bg-muted/40 px-3 py-1.5 text-xs font-mono text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-1 focus:ring-ring"
          />
          <input
            type="password"
            value={newValue}
            onChange={(e) => setNewValue(e.target.value)}
            placeholder={isID ? 'Nilai rahasia' : 'Secret value'}
            className="flex-1 rounded-md bg-muted/40 px-3 py-1.5 text-xs text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-1 focus:ring-ring"
          />
          <button
            type="submit"
            disabled={saving || !newKey.trim() || !newValue}
            className="action-secondary text-xs shrink-0 disabled:opacity-50"
          >
            {saving ? (isID ? 'Menyimpan...' : 'Saving...') : (isID ? 'Simpan' : 'Save')}
          </button>
        </div>
        {error && <p className="text-xs text-muted-foreground">{error}</p>}
      </form>
    </GroupedSection>
  )
}
