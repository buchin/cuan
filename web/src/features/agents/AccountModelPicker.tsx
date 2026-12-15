import { useEffect, useState } from 'react'
import { accountsApi, type ProviderAccount } from '../../api/accounts'
import { agentsApi, type ModelInfo } from '../../api/agents'
import { useLanguage } from '../../context/LanguageContext'
import { FormField, Select } from '../../components/ui/forms'

const effortLabels: Record<string, string> = {
  none: 'None',
  minimal: 'Minimal',
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'Extra high',
  max: 'Max',
  ultra: 'Ultra',
}

// Keep draft selection in the parent: discovery failures must not rewrite it.
// label/autoOption let the same picker serve a second purpose (a fallback model),
// where "Auto" is not a meaningful choice and the field needs its own name.
export function AccountModelPicker({
  account,
  provider,
  value,
  onChange,
  disabled = false,
  label,
  autoOption = 'Auto',
  clearable = false,
  effort,
}: {
  account?: ProviderAccount
  provider?: string
  value: string
  onChange: (model: string) => void
  disabled?: boolean
  label?: string
  autoOption?: string | null
  clearable?: boolean
  effort?: { value: string; onChange: (value: string) => void }
}) {
  const { t } = useLanguage()
  const [models, setModels] = useState<ModelInfo[]>([])
  const [loading, setLoading] = useState(false)
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const connected = account ? account.credentials_present : !!provider
  const accountID = account?.id
  useEffect(() => {
    let current = true
    setModels([]); setFailed(false)
    if (!connected) { setLoading(false); return }
    setLoading(true)
    const request = accountID ? accountsApi.models(accountID) : agentsApi.listModels(provider)
    void request.then(result => { if (current) setModels(result) })
      .catch(() => { if (current) setFailed(true) })
      .finally(() => { if (current) setLoading(false) })
    return () => { current = false }
  }, [accountID, provider, connected, attempt])
  const missing = value && !models.some(model => model.id === value)
  const selected = models.find(model => model.id === value)
  const effortOptions = selected?.supported_reasoning_efforts || []
  const defaultEffort = selected?.default_reasoning_effort
  return <div className="space-y-2">
    <FormField label={t(label || 'Preferred model')} htmlFor={clearable ? 'brain-fallback-model' : 'brain-model'}>
      <Select
        id={clearable ? 'brain-fallback-model' : 'brain-model'}
        value={value}
        disabled={disabled || !connected || loading || failed}
        onChange={event => onChange(event.target.value)}
      >
        {clearable && <option value="">{t('No fallback model')}</option>}
        {autoOption !== null && <option value="">{t(autoOption)}</option>}
        {missing && <option value={value}>{value} · {t('Saved selection')}</option>}
        {models.map(model => <option key={model.id} value={model.id}>{model.display_name || model.name || model.id}</option>)}
      </Select>
    </FormField>
    {!connected ? <p className="text-xs leading-5 text-muted-foreground">{t('Connect this account before choosing a model.')}</p>
      : loading ? <p role="status" className="text-xs leading-5 text-muted-foreground">{t('Loading models…')}</p>
      : failed ? <div className="text-xs leading-5 text-muted-foreground"><p role="status">{t('Could not load models. Your saved selection is preserved.')}</p><button type="button" className="min-h-11 underline" onClick={() => setAttempt(old => old + 1)}>{t('Try again')}</button></div>
      : clearable ? <p className="text-xs leading-5 text-muted-foreground">{t('Used only when the preferred model is unavailable.')}</p>
      : <p className="text-xs leading-5 text-muted-foreground">{t('Auto lets the provider choose. Model availability depends on this connection.')}</p>}
    {effort && value && (effortOptions.length > 0 || effort.value) && (
      <FormField label={t('Reasoning effort')} htmlFor="brain-reasoning-effort">
        <Select
          id="brain-reasoning-effort"
          value={effort.value}
          disabled={disabled || loading || failed}
          onChange={event => effort.onChange(event.target.value)}
        >
          <option value="">{defaultEffort ? `${t('Auto')} · ${t(effortLabels[defaultEffort] || defaultEffort)}` : t('Auto')}</option>
          {effort.value && !effortOptions.includes(effort.value) && (
            <option value={effort.value}>{t(effortLabels[effort.value] || effort.value)} · {t('Saved selection')}</option>
          )}
          {effortOptions.map(level => <option key={level} value={level}>{t(effortLabels[level] || level)}</option>)}
        </Select>
      </FormField>
    )}
  </div>
}
