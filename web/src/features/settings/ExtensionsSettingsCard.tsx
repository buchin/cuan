import { useEffect, useState } from 'react'
import { apiFetch } from '../../api/client'
import { Input, Select } from '../../components/ui/forms'

// Mirrors the host SDK ConfigField contract (pkg/extensions/config.go).
type ConfigFieldType = 'text' | 'text_list' | 'bool' | 'number' | 'secret'

interface ConfigField {
  key: string
  label: string
  type: ConfigFieldType | string
  required?: boolean
  options?: string[]
  env?: string
}

interface ExtensionStatus {
  manifest: {
    id: string
    name: string
    config?: ConfigField[]
  }
  enabled: boolean
  error?: string
}

// Non-sensitive placeholder shown in a masked secret input. The stored value
// is never returned by the API and is never rendered into the field.
const SECRET_PLACEHOLDER = '********'

type Feedback = { ok: boolean; message: string }

/**
 * Renders the typed configuration form for trusted build-time extensions.
 * Secret fields are masked password inputs; the form only ever sends values
 * to PUT /api/v1/extensions/{id} and never displays a stored secret. It renders
 * nothing until an extension actually declares configurable fields.
 */
export function ExtensionsSettingsCard() {
  const [extensions, setExtensions] = useState<ExtensionStatus[]>([])
  const [values, setValues] = useState<Record<string, string>>({})
  const [busyId, setBusyId] = useState('')
  const [feedback, setFeedback] = useState<Record<string, Feedback>>({})

  useEffect(() => {
    let alive = true
    apiFetch<{ extensions?: ExtensionStatus[] }>('/api/v1/extensions')
      .then((data) => {
        if (alive) setExtensions(data.extensions ?? [])
      })
      .catch(() => {
        // The extensions catalog is optional on surfaces without it; stay hidden.
      })
    return () => {
      alive = false
    }
  }, [])

  const configurable = extensions.filter(
    (extension) => (extension.manifest.config?.length ?? 0) > 0,
  )

  if (configurable.length === 0) return null

  const fieldValue = (extensionId: string, key: string) =>
    values[`${extensionId}.${key}`] ?? ''

  const setFieldValue = (extensionId: string, key: string, value: string) => {
    const id = `${extensionId}.${key}`
    setValues((previous) => ({ ...previous, [id]: value }))
  }

  async function save(extension: ExtensionStatus) {
    const id = extension.manifest.id
    const fields = extension.manifest.config ?? []
    const config: Record<string, unknown> = {}

    for (const field of fields) {
      const raw = fieldValue(id, field.key)
      if (field.type === 'bool') {
        config[field.key] = raw === 'true'
      } else if (field.type === 'number') {
        if (raw.trim() !== '') config[field.key] = Number(raw)
      } else if (field.type === 'text_list') {
        config[field.key] = raw
          .split(',')
          .map((item) => item.trim())
          .filter(Boolean)
      } else {
        config[field.key] = raw
      }
    }

    setBusyId(id)
    setFeedback((previous) => ({ ...previous, [id]: { ok: true, message: '' } }))
    try {
      await apiFetch('/api/v1/extensions/' + encodeURIComponent(id), {
        method: 'PUT',
        body: JSON.stringify({ enabled: extension.enabled, config }),
      })
      setFeedback((previous) => ({
        ...previous,
        [id]: { ok: true, message: 'Saved.' },
      }))
      // Secret inputs are write-only: clear them after a successful save so a
      // submitted value is never retained or shown in the DOM.
      setValues((previous) => {
        const next = { ...previous }
        for (const field of fields) {
          if (field.type === 'secret') delete next[`${id}.${field.key}`]
        }
        return next
      })
    } catch (cause) {
      setFeedback((previous) => ({
        ...previous,
        [id]: {
          ok: false,
          message: cause instanceof Error ? cause.message : 'Could not save extension configuration.',
        },
      }))
    } finally {
      setBusyId('')
    }
  }

  return (
    <section
      data-testid="extensions-settings"
      className="w-full min-w-0 space-y-6"
      aria-label="Extensions"
    >
      {configurable.map((extension) => {
        const id = extension.manifest.id
        const fields = extension.manifest.config ?? []
        const result = feedback[id]
        return (
          <div
            key={id}
            data-testid={`extension-config-${id}`}
            className="w-full min-w-0 space-y-4"
          >
            <div className="flex items-center justify-between gap-3">
              <h2 className="text-sm font-semibold text-foreground">
                {extension.manifest.name}
              </h2>
              {extension.error ? (
                <span className="text-xs text-destructive">{extension.error}</span>
              ) : null}
            </div>

            <div className="space-y-3">
              {fields.map((field) => {
                const label = field.label || field.key
                const value = fieldValue(id, field.key)
                const inputId = `ext-${id}-${field.key}`

                if (field.type === 'bool') {
                  return (
                    <label
                      key={field.key}
                      htmlFor={inputId}
                      className="flex items-center justify-between gap-4 rounded-xl border border-border/40 bg-muted/20 p-4"
                    >
                      <span className="text-sm font-medium">{label}</span>
                      <input
                        id={inputId}
                        data-testid={`extension-input-${field.key}`}
                        type="checkbox"
                        className="h-4 w-4 shrink-0 rounded border-border text-primary cursor-pointer"
                        checked={value === 'true'}
                        onChange={(event) =>
                          setFieldValue(id, field.key, String(event.target.checked))
                        }
                      />
                    </label>
                  )
                }

                if (field.options && field.options.length > 0) {
                  return (
                    <div key={field.key} className="space-y-1.5">
                      <label htmlFor={inputId} className="text-sm font-medium">
                        {label}
                      </label>
                      <Select
                        id={inputId}
                        data-testid={`extension-input-${field.key}`}
                        value={value}
                        onChange={(event) => setFieldValue(id, field.key, event.target.value)}
                      >
                        <option value="">—</option>
                        {field.options.map((option) => (
                          <option key={option} value={option}>
                            {option}
                          </option>
                        ))}
                      </Select>
                    </div>
                  )
                }

                const isSecret = field.type === 'secret'
                return (
                  <div key={field.key} className="space-y-1.5">
                    <label htmlFor={inputId} className="text-sm font-medium">
                      {label}
                    </label>
                    <Input
                      id={inputId}
                      data-testid={
                        isSecret
                          ? `extension-secret-input-${field.key}`
                          : `extension-input-${field.key}`
                      }
                      type={isSecret ? 'password' : field.type === 'number' ? 'number' : 'text'}
                      autoComplete={isSecret ? 'off' : undefined}
                      placeholder={isSecret ? SECRET_PLACEHOLDER : undefined}
                      value={value}
                      onChange={(event) => setFieldValue(id, field.key, event.target.value)}
                    />
                  </div>
                )
              })}
            </div>

            <div className="flex items-center gap-2">
              <button
                type="button"
                className="action-primary"
                disabled={busyId === id}
                onClick={() => void save(extension)}
              >
                Save
              </button>
            </div>

            {result && result.message ? (
              <p
                role={result.ok ? 'status' : 'alert'}
                className={
                  result.ok
                    ? 'text-xs text-muted-foreground'
                    : 'text-sm text-destructive'
                }
              >
                {result.message}
              </p>
            ) : null}
          </div>
        )
      })}
    </section>
  )
}
