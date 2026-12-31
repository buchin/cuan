import { useState } from 'react'
import { Check, Copy, KeyRound } from 'lucide-react'
import { projectsApi } from '../../api/projects'
import { useLanguage } from '../../context/LanguageContext'

export function SSHKeyGeneratorCard() {
  const { t } = useLanguage()
  const [name, setName] = useState('VPS_PRIMARY_SSH_KEY')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [publicKey, setPublicKey] = useState('')
  const [copied, setCopied] = useState(false)

  const handleGenerate = async () => {
    if (busy) return
    setBusy(true)
    setError('')
    setCopied(false)
    try {
      const result = await projectsApi.generateSSHKey('', name.trim() || 'VPS_PRIMARY_SSH_KEY', 'shared')
      setPublicKey(result.public_key)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t('Failed to generate SSH key.'))
    } finally {
      setBusy(false)
    }
  }

  const handleCopy = async () => {
    if (!publicKey) return
    try {
      await navigator.clipboard.writeText(publicKey)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 2000)
    } catch {
      setError(t('Could not copy automatically. Select and copy the key text below.'))
    }
  }

  return (
    <section
      className="flex min-w-0 flex-col gap-4 border-b border-border/40 pb-6"
      aria-label={t('SSH Keys (VPS)')}
      data-testid="ssh-key-generator-card"
    >
      <header className="flex items-center gap-3">
        <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-muted">
          <KeyRound className="h-5 w-5" aria-hidden />
        </span>
        <h2 className="text-sm font-semibold">{t('SSH Keys (VPS)')}</h2>
      </header>
      <p className="text-sm leading-6 text-muted-foreground">
        {t('Private key stays encrypted inside Cuan. Copy only the public key to your VPS panel.')}
      </p>
      <div className="flex flex-wrap items-center gap-2">
        <input
          type="text"
          aria-label={t('SSH key name')}
          data-testid="ssh-key-name-input"
          value={name}
          onChange={event => setName(event.target.value.toUpperCase())}
          placeholder="VPS_PRIMARY_SSH_KEY"
          className="field-control min-h-10 min-w-0 flex-1 font-mono text-xs sm:max-w-xs"
          disabled={busy}
        />
        <button
          type="button"
          onClick={() => void handleGenerate()}
          disabled={busy}
          data-testid="ssh-key-generate-button"
          className="action-primary inline-flex min-h-10 items-center justify-center gap-1.5"
        >
          <KeyRound className="h-4 w-4" aria-hidden />
          <span>{t(busy ? 'Generating…' : 'Generate SSH key')}</span>
        </button>
      </div>
      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
      {publicKey && (
        <div className="space-y-2 pt-1" data-testid="ssh-key-public-output">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-foreground">{t('Public key')}</span>
            <button
              type="button"
              onClick={() => void handleCopy()}
              className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground hover:text-foreground cursor-pointer"
              data-testid="ssh-key-copy-button"
            >
              {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
              <span>{t(copied ? 'Copied' : 'Copy')}</span>
            </button>
          </div>
          <textarea
            readOnly
            rows={3}
            value={publicKey}
            className="field-control w-full resize-none font-mono text-[11px] leading-relaxed"
            aria-label={t('Generated SSH public key')}
          />
        </div>
      )}
    </section>
  )
}
