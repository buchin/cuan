import { memo, useMemo, useState } from 'react'
import { CheckCircle2, ExternalLink, Send } from 'lucide-react'
import { Button } from '../../components/ui/button'
import { useLanguage } from '../../context/LanguageContext'
import { cn } from '../../lib/utils'
import type { MCPInput } from '../../api/chat'

export interface MCPInputCardProps {
  input: MCPInput
  disabled?: boolean
  onSubmit: (responses: Record<string, unknown>) => Promise<void>
  onOpenURL: (requestId: string) => Promise<string>
  className?: string
}

export const MCPInputCard = memo(function MCPInputCard({ input, disabled = false, onSubmit, onOpenURL, className }: MCPInputCardProps) {
  const { language } = useLanguage()
  const isId = language === 'id'
  const [values, setValues] = useState<Record<string, string | boolean>>({})
  const [submitting, setSubmitting] = useState(false)
  const [submittedLocal, setSubmittedLocal] = useState(false)
  const [openedURLs, setOpenedURLs] = useState<Set<string>>(() => new Set())
  const [completedURLs, setCompletedURLs] = useState<Set<string>>(() => new Set())
  const [openingURL, setOpeningURL] = useState<string | null>(null)
  const [error, setError] = useState('')
  const isSubmitted = Boolean(input.submitted || submittedLocal)
  const requests = useMemo(() => Object.entries(input.input_requests), [input.input_requests])
  const canAccept = requests.every(([id, request]) => {
    const params = request.params
    if (params.mode === 'url') return completedURLs.has(id)
    return (params.requestedSchema.required || []).every((field) => {
      const property = params.requestedSchema.properties[field]
      const raw = values[`${id}:${field}`]
      if (property.type === 'boolean') return true
      if (raw === undefined || raw === '') return false
      if (property.type === 'integer' || property.type === 'number') {
        const number = Number(raw)
        return Number.isFinite(number) && (property.type !== 'integer' || Number.isInteger(number)) && (property.minimum === undefined || number >= property.minimum) && (property.maximum === undefined || number <= property.maximum)
      }
      if (typeof raw === 'string') return (property.minLength === undefined || raw.length >= property.minLength) && (property.maxLength === undefined || raw.length <= property.maxLength)
      return true
    })
  })

  const buildResponses = (action: 'accept' | 'decline') => Object.fromEntries(requests.map(([id, request]) => {
    if (action === 'decline') return [id, { action }]
    if (request.params.mode === 'url') return [id, { action }]
    const content: Record<string, unknown> = {}
    const required = new Set(request.params.requestedSchema.required || [])
    for (const [field, property] of Object.entries(request.params.requestedSchema.properties)) {
      const raw = values[`${id}:${field}`]
      if (property.type === 'boolean' && required.has(field) && raw === undefined) {
        content[field] = false
        continue
      }
      if (raw === undefined || raw === '') continue
      content[field] = property.type === 'number' || property.type === 'integer'
        ? Number(raw)
        : property.type === 'boolean' && property.enum?.length
          ? raw === 'true'
          : raw
    }
    return [id, { action, content }]
  }))

  const submit = async (action: 'accept' | 'decline') => {
    if (disabled || submitting || isSubmitted) return
    setSubmitting(true)
    setError('')
    try {
      await onSubmit(buildResponses(action))
      setSubmittedLocal(true)
    } catch (err) {
      setError(err instanceof Error ? err.message : (isId ? 'Input belum terkirim. Coba lagi.' : 'Input was not sent. Try again.'))
    } finally {
      setSubmitting(false)
    }
  }

  const openURL = async (requestId: string) => {
    if (disabled || submitting || openingURL) return
    const tab = window.open('about:blank', '_blank')
    if (!tab) {
      setError(isId ? 'Izinkan tab baru untuk membuka alur provider.' : 'Allow a new tab to open the provider flow.')
      return
    }
    tab.opener = null
    setOpeningURL(requestId)
    setError('')
    try {
      const target = await onOpenURL(requestId)
      const parsed = new URL(target)
      const host = parsed.hostname.replace(/^\[|\]$/g, '')
      const isLoopback = host === 'localhost' || host === '127.0.0.1' || host === '::1'
      if (parsed.protocol !== 'https:' && !(parsed.protocol === 'http:' && isLoopback)) throw new Error(isId ? 'URL provider tidak aman.' : 'Provider URL is not secure.')
      setOpenedURLs(current => new Set(current).add(requestId))
      setCompletedURLs(current => { const next = new Set(current); next.delete(requestId); return next })
      tab.location.replace(target)
    } catch (err) {
      tab.close()
      setError(err instanceof Error ? err.message : (isId ? 'Alur provider gagal dibuka.' : 'Could not open the provider flow.'))
    } finally {
      setOpeningURL(null)
    }
  }

  return (
    <section data-testid="mcp-input-card" data-status={isSubmitted ? 'submitted' : 'pending'} className={cn('mt-3 max-w-full border-l-2 border-l-primary/60 pl-3 py-0.5 space-y-3', isSubmitted && 'border-l-emerald-500', className)}>
      <div className="flex items-center gap-2 min-w-0">
        {isSubmitted && <CheckCircle2 className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400 shrink-0" />}
        <span className="text-xs font-medium text-foreground/90 truncate">{isId ? 'Informasi tambahan' : 'Additional information'}</span>
      </div>
      {isSubmitted ? (
        <p data-testid="mcp-input-submitted" className="text-xs text-muted-foreground">{isId ? 'Terkirim. Cuan melanjutkan pekerjaan.' : 'Sent. Cuan is continuing the work.'}</p>
      ) : (
        <div className="space-y-3">
          {requests.map(([id, request]) => {
            const params = request.params
            return <fieldset key={id} className="min-w-0 space-y-2">
              <legend className="text-sm leading-relaxed text-foreground">{params.message}</legend>
              {params.mode === 'url' ? (
                <div className="space-y-2">
                  <p className="text-xs text-muted-foreground">{isId ? 'Alur ini dibuka di situs provider. Cuan tidak menerima kata sandi atau data yang Anda masukkan di sana.' : 'This flow opens on the provider site. Cuan does not receive passwords or information you enter there.'}</p>
                  {params.target_host && <p className="text-xs text-muted-foreground">{isId ? 'Tujuan' : 'Destination'}: <span className="font-medium text-foreground/80">{params.target_host}</span></p>}
                  <div className="flex flex-wrap gap-2">
                    <Button type="button" size="sm" variant="outline" disabled={disabled || submitting || openingURL !== null} onClick={() => void openURL(id)} className="min-h-11 rounded-xl gap-1.5">
                      <ExternalLink className="h-3.5 w-3.5" aria-hidden />{openingURL === id ? (isId ? 'Membuka…' : 'Opening…') : (isId ? 'Buka situs provider' : 'Open provider site')}
                    </Button>
                    <Button type="button" size="sm" variant={completedURLs.has(id) ? 'secondary' : 'ghost'} disabled={disabled || submitting || openingURL !== null || !openedURLs.has(id)} aria-pressed={completedURLs.has(id)} onClick={() => setCompletedURLs(current => { const next = new Set(current); if (next.has(id)) next.delete(id); else next.add(id); return next })} className="min-h-11 rounded-xl">
                      {completedURLs.has(id) ? (isId ? 'Selesai di browser' : 'Finished in browser') : (isId ? 'Saya sudah selesai' : 'I have finished')}
                    </Button>
                  </div>
                </div>
              ) : Object.entries(params.requestedSchema.properties).map(([field, property]) => {
                const key = `${id}:${field}`
                const label = property.title || field
                const required = params.requestedSchema.required?.includes(field)
                const common = 'w-full min-h-11 rounded-xl bg-background/70 px-3 text-sm text-foreground placeholder:text-muted-foreground/70 focus:outline-none focus:ring-2 focus:ring-primary/30 disabled:opacity-60'
                if (property.type === 'boolean') return (
                  <label key={key} className="flex min-h-11 items-center gap-2 text-sm text-foreground">
                    <input type="checkbox" checked={Boolean(values[key])} disabled={disabled || submitting} onChange={event => setValues(current => ({ ...current, [key]: event.target.checked }))} />
                    <span>{label}{required ? ' *' : ''}</span>
                  </label>
                )
                if (property.enum?.length) return (
                  <label key={key} className="block space-y-1 text-xs text-muted-foreground">
                    <span>{label}{required ? ' *' : ''}</span>
                    <select data-testid={`mcp-input-${field}`} className={common} value={String(values[key] ?? '')} disabled={disabled || submitting} onChange={event => setValues(current => ({ ...current, [key]: event.target.value }))}>
                      <option value="">{isId ? 'Pilih…' : 'Choose…'}</option>
                      {property.enum.map((option, index) => <option key={`${field}-${index}`} value={String(option)}>{String(option)}</option>)}
                    </select>
                  </label>
                )
                return (
                  <label key={key} className="block space-y-1 text-xs text-muted-foreground">
                    <span>{label}{required ? ' *' : ''}</span>
                    <input data-testid={`mcp-input-${field}`} type={property.type === 'number' || property.type === 'integer' ? 'number' : 'text'} step={property.type === 'integer' ? 1 : property.type === 'number' ? 'any' : undefined} min={property.minimum} max={property.maximum} minLength={property.minLength} maxLength={property.maxLength} required={required} value={String(values[key] ?? '')} disabled={disabled || submitting} placeholder={property.description} className={common} onChange={event => setValues(current => ({ ...current, [key]: event.target.value }))} />
                  </label>
                )
              })}
            </fieldset>
          })}
          {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
          <div className="flex flex-wrap gap-2 pt-1">
            <Button type="button" size="sm" data-testid="mcp-input-submit" disabled={disabled || submitting || !canAccept} onClick={() => void submit('accept')} className="min-h-11 rounded-xl gap-1.5">
              <Send className="h-3.5 w-3.5" aria-hidden />{submitting ? (isId ? 'Mengirim…' : 'Sending…') : (isId ? 'Kirim' : 'Send')}
            </Button>
            <Button type="button" size="sm" variant="ghost" data-testid="mcp-input-decline" disabled={disabled || submitting} onClick={() => void submit('decline')} className="min-h-11 rounded-xl">
              {isId ? 'Lewati' : 'Decline'}
            </Button>
          </div>
        </div>
      )}
    </section>
  )
})
