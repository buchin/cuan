import { useState } from 'react'
import { useLanguage } from '../../context/LanguageContext'
import type { ProjectResource, ResourceAccessMode } from '../../api/projects'

export function ProjectResourceAccess({ resources, loaded, busy, loadError, onModeChange }: {
  resources: ProjectResource[]
  loaded: boolean
  busy: boolean
  loadError: string
  onModeChange: (id: string, mode: ResourceAccessMode) => Promise<void>
}) {
  const { t } = useLanguage()
  const [error, setError] = useState('')
  return <section aria-labelledby="project-resources-heading" className="space-y-3 border-t border-border/40 pt-6">
    <h2 id="project-resources-heading" className="text-sm font-semibold">{t('Access & materials')}</h2>
    {(error || loadError) && <p role="alert" className="text-sm text-destructive">{error || loadError}</p>}
    {loaded && resources.length === 0 && !error && !loadError && <p className="text-sm text-muted-foreground">{t('No resources are connected to this project.')}</p>}
    <div className="divide-y divide-border/40">
      {resources.map(resource => <div key={resource.id} className="flex flex-col gap-2 py-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="min-w-0">
          <p className="truncate text-sm font-medium">{resource.name}</p>
          <p className="text-xs text-muted-foreground">{t(resource.category === 'secret' ? 'Credential' : resource.category === 'tool' ? 'Tool' : 'Guide & file')} · {resource.category === 'secret' ? t('Broker search hides secret values') : resource.legacy_compatibility ? t('Legacy access') : resource.authorized ? t('Available') : t('Approval required')}</p>
        </div>
        {resource.category === 'secret' ? <span className="text-xs text-muted-foreground">{t('Legacy task environment')}</span> : <label className="flex min-h-10 shrink-0 items-center gap-2 text-xs text-muted-foreground">
          <span className="sr-only">{t('Access mode for')} {resource.name}</span>
          <select
            aria-label={`${t('Access mode for')} ${resource.name}`}
            className="field-control min-h-10 w-full sm:w-auto"
            value={resource.access_mode}
            disabled={busy}
            onChange={async event => {
              const mode = event.target.value as ResourceAccessMode
              setError('')
              try {
                await onModeChange(resource.id, mode)
              } catch (cause) {
                setError(cause instanceof Error ? cause.message : t('Could not save access mode.'))
              }
            }}
          >
            <option value="auto">{t('Always available')}</option>
            <option value="pull">{t('When requested')}</option>
            <option value="approval">{t('Approval required')}</option>
          </select>
        </label>}
      </div>)}
    </div>
  </section>
}
