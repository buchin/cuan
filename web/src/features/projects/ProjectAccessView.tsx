import { useCallback, useEffect, useState } from 'react'
import type { Project } from '../../api/types'
import {
  projectsApi,
  type ProjectResource,
  type PromptSizeInventory,
  type ResourceAccessMode,
  type ResourceAuditEvent,
} from '../../api/projects'
import { useLanguage } from '../../context/LanguageContext'
import { ProjectResourceAccess } from '../settings/ProjectResourceAccess'

export function ProjectAccessView({ project }: { project: Project }) {
  const { t } = useLanguage()
  const [resources, setResources] = useState<ProjectResource[]>([])
  const [promptInventory, setPromptInventory] = useState<PromptSizeInventory | undefined>(undefined)
  const [auditEvents, setAuditEvents] = useState<ResourceAuditEvent[]>([])
  const [loadError, setLoadError] = useState('')
  const [loaded, setLoaded] = useState(false)
  const [busy, setBusy] = useState(false)

  const reload = useCallback(async () => {
    const result = await projectsApi.listResources(project.id)
    setResources(result.resources || [])
    setPromptInventory(result.prompt_inventory)
    setAuditEvents(result.audit_events || [])
    setLoadError('')
    setLoaded(true)
  }, [project.id])

  useEffect(() => {
    let active = true
    setLoaded(false)
    setResources([])
    setPromptInventory(undefined)
    setAuditEvents([])
    setLoadError('')
    projectsApi.listResources(project.id).then(result => {
      if (!active) return
      setResources(result.resources || [])
      setPromptInventory(result.prompt_inventory)
      setAuditEvents(result.audit_events || [])
      setLoadError('')
      setLoaded(true)
    }).catch(() => {
      if (!active) return
      setLoadError(t('Could not load project resources.'))
      setLoaded(true)
    })
    return () => { active = false }
  }, [project.id, t])

  const changeMode = async (id: string, mode: ResourceAccessMode) => {
    setBusy(true)
    try {
      await projectsApi.setResourceAccessMode(project.id, id, mode)
      await reload()
    } finally {
      setBusy(false)
    }
  }

  const grant = async (id: string, scope: 'project' | 'task') => {
    setBusy(true)
    try {
      await projectsApi.grantResourceAccess(project.id, id, scope)
      await reload()
    } finally {
      setBusy(false)
    }
  }

  const revoke = async (id: string) => {
    setBusy(true)
    try {
      await projectsApi.revokeResourceAccess(project.id, id)
      await reload()
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="mx-auto w-full max-w-2xl px-4 py-5 sm:px-5">
      <ProjectResourceAccess
        projectId={project.id}
        resources={resources}
        loaded={loaded}
        busy={busy}
        loadError={loadError}
        promptInventory={promptInventory}
        auditEvents={auditEvents}
        settingsHref={`/projects/${encodeURIComponent(project.id)}/settings`}
        onModeChange={changeMode}
        onGrant={grant}
        onRevoke={revoke}
        onResourceChanged={reload}
      />
    </section>
  )
}
