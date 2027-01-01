import { useLanguage } from '../../context/LanguageContext'
import { AttachmentPicker, AttachmentPreviews, useAttachments } from './Attachments'
import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { ArrowRight, LoaderCircle } from 'lucide-react'
import { apiFetch } from '../../api/client'
import { isSelectableProject } from '../../lib/system-project'
import { TeamView } from '../team/TeamView'
import { agentsApi, type Agent, isModelVisionCapable } from '../../api/agents'
import { projectsApi } from '../../api/projects'
import { tasksApi } from '../../api/tasks'
import type { Project } from '../../api/types'
import { StudioProjectSelector } from './StudioProjectSelector'
import { TerminalModeSwitch, deriveTerminalTaskTitle, markTerminalModeRoom } from './terminal-mode'

export function StudioView({
  onAccepted,
  onConversationCreated,
  agentSetup,
  onAgentConnected,
  onCreateProject,
  onRetrySetup,
  checkRuntime = true,
  autoFocus = false,
  projects: initialProjects,
}: {
  onAccepted: () => void
  onConversationCreated?: (conversationId: string, options?: { terminalMode?: boolean }) => void
  agentSetup: 'loading' | 'needed' | 'ready' | 'error'
  firstGoal: boolean
  hasProject: boolean
  onAgentConnected: () => void
  onCreateProject: () => void
  checkRuntime?: boolean
  onRetrySetup: () => void
  autoFocus?: boolean
  projects?: Project[]
}) {
  const { t } = useLanguage()
  const [connectRequested, setConnectRequested] = useState(false)
  const [addAgentModalOpen, setAddAgentModalOpen] = useState(false)
  const [addAgentTrigger, setAddAgentTrigger] = useState(false)

  const [installation, setInstallation] = useState<'checking' | 'available' | 'incomplete' | 'unsupported' | 'error'>('checking')
  const [checkVersion, setCheckVersion] = useState(0)
  useEffect(() => {
    let active = true
    if (!checkRuntime) { setInstallation('available'); return }
    setInstallation('checking')
    apiFetch<{ runtime_prerequisites?: { cli_available: boolean; sandbox_available: boolean; installation_supported: boolean } }>('/api/v1/agents/auth-status?harness=agy')
      .then((result) => {
        if (!active) return
        const runtime = result.runtime_prerequisites
        setInstallation(!runtime ? 'error' : !runtime.installation_supported ? 'unsupported' :
          runtime.cli_available && runtime.sandbox_available ? 'available' : 'incomplete')
      })
      .catch(() => { if (active) setInstallation('error') })
    return () => { active = false }
  }, [checkVersion, checkRuntime])
  const retrySetup = () => {
    setCheckVersion((version) => version + 1)
    onRetrySetup()
  }
  const navigate = useNavigate()
  const uploads = useAttachments('cuan-studio-attachments')
  const [goal, setGoal] = useState(() => {
    try {
      return localStorage.getItem('cuan-studio-draft') || ''
    } catch {
      return ''
    }
  })
  const goalInput = useRef<HTMLTextAreaElement>(null)
  const [busy, setBusy] = useState(false),
    [error, setError] = useState(''),
    [retryCount, setRetryCount] = useState(0)
  const [terminalMode, setTerminalMode] = useState(false)
  const [agents, setAgents] = useState<Agent[]>([])
  const [searchParams] = useSearchParams()
  const selectedAgentId = agents.find((a) => a.id === 'agent_cuan')?.id || ''

  const [projects, setProjects] = useState<Project[]>(() =>
    (initialProjects || []).filter(
      isSelectableProject
    )
  )
  useEffect(() => {
    if (initialProjects && initialProjects.length > 0) {
      setProjects(
        initialProjects.filter(
          isSelectableProject
        )
      )
      return
    }
    let active = true
    projectsApi.list()
      .then((list) => {
        if (active && Array.isArray(list)) {
          setProjects(
            list.filter(
              isSelectableProject
            )
          )
        }
      })
      .catch(() => {})
    return () => { active = false }
  }, [initialProjects])

  const readInitialProjectSelection = (): { projectId: string; explicit: boolean } => {
    const projectParam = searchParams.get('project')
    if (projectParam) {
      return { projectId: projectParam, explicit: true }
    }
    try {
      const storedSingle = localStorage.getItem('cuan-studio-last-project')
      if (storedSingle !== null) {
        return { projectId: storedSingle, explicit: true }
      }
      const storedLegacy = localStorage.getItem('cuan-studio-last-projects')
      if (storedLegacy !== null) {
        const parsed = JSON.parse(storedLegacy)
        if (Array.isArray(parsed)) {
          return { projectId: typeof parsed[0] === 'string' ? parsed[0] : '', explicit: true }
        }
      }
    } catch {}
    return { projectId: '', explicit: false }
  }

  const [hasExplicitSelection, setHasExplicitSelection] = useState<boolean>(
    () => readInitialProjectSelection().explicit,
  )

  const [selectedProjectId, setSelectedProjectId] = useState<string>(
    () => readInitialProjectSelection().projectId,
  )

  const projectParam = searchParams.get('project')
  useEffect(() => {
    if (projectParam) {
      setHasExplicitSelection(true)
      setSelectedProjectId(projectParam)
    }
  }, [projectParam])

  // When projects load, default to first project only if user has no explicit selection or stored project ID is no longer valid
  useEffect(() => {
    if (projects.length > 0) {
      setSelectedProjectId((prev) => {
        if (prev && projects.some((p) => p.id === prev)) {
          return prev
        }
        if (hasExplicitSelection && prev === '') {
          return prev
        }
        const defaultId = projects[0].id
        try {
          localStorage.setItem('cuan-studio-last-project', defaultId)
          localStorage.removeItem('cuan-studio-last-projects')
        } catch {}
        return defaultId
      })
    }
  }, [projects, hasExplicitSelection])

  const handleSelectProject = (id: string) => {
    setHasExplicitSelection(true)
    setSelectedProjectId((prev) => {
      const next = prev === id ? '' : id
      try {
        localStorage.setItem('cuan-studio-last-project', next)
        localStorage.removeItem('cuan-studio-last-projects')
      } catch {}
      return next
    })
  }

  useEffect(() => {
    const projectParam = searchParams.get('project')
    if (projectParam) {
      setTimeout(() => {
        goalInput.current?.focus()
      }, 60)
    } else if (autoFocus) {
      setTimeout(() => {
        goalInput.current?.focus()
      }, 60)
    }
  }, [searchParams, autoFocus])

  const selectedAgent = agents.find((a) => a.id === selectedAgentId)
  const supportsVision = selectedAgent?.id === 'agent_cuan' ? true : selectedAgent
    ? isModelVisionCapable(selectedAgent.model_id, selectedAgent.provider || selectedAgent.harness)
    : true

  useEffect(() => {
    if (!selectedAgent || selectedAgent.id === 'agent_cuan') return
    const vision = isModelVisionCapable(selectedAgent.model_id, selectedAgent.provider || selectedAgent.harness)
    if (!vision && uploads.hasImages()) {
      uploads.removeImages()
      setError(
        t('Model ini tidak mendukung input gambar (vision). Lampiran gambar telah dibatalkan.')
      )
    }
  }, [selectedAgentId, selectedAgent])

  const update = (text: string) => {
    setGoal(text)
    if (goalInput.current) {
      autoResizeGoal(goalInput.current)
    }
    try {
      localStorage.setItem('cuan-studio-draft', text)
    } catch {
      /* Submission surfaces unavailable storage. */
    }
  }

  const autoResizeGoal = useCallback((el: HTMLTextAreaElement | null) => {
    if (!el) return
    const container = el.closest('.overflow-y-auto') || document.scrollingElement
    const prevScroll = container ? container.scrollTop : 0
    el.style.height = 'auto'
    const minimum = 104
    const cap = 320
    const next = Math.min(Math.max(el.scrollHeight, minimum), cap)
    el.style.height = `${next}px`
    el.style.overflowY = el.scrollHeight > cap ? 'auto' : 'hidden'
    if (container && container.scrollTop !== prevScroll) {
      container.scrollTop = prevScroll
    }
  }, [])

  useEffect(() => {
    const handleResize = () => {
      if (goalInput.current) {
        autoResizeGoal(goalInput.current)
      }
    }
    window.addEventListener('resize', handleResize)
    return () => window.removeEventListener('resize', handleResize)
  }, [autoResizeGoal])

  useEffect(() => {
    if (goalInput.current) {
      autoResizeGoal(goalInput.current)
    }
  }, [goal, autoResizeGoal])

  useEffect(() => {
    let active = true
    agentsApi.list()
      .then((list) => { if (active) setAgents(list) })
      .catch(() => { if (active) setAgents([]) })
    return () => { active = false }
  }, [])

  async function submit() {
    if (busy || uploads.busy || installation !== 'available') return
    if (agentSetup === 'needed') {
      setConnectRequested(true)
      return
    }
    if (agentSetup === 'error') {
      retrySetup()
      return
    }
    if (agentSetup === 'loading' || (!goal.trim() && !uploads.items.length)) return
    setBusy(true)
    setError('')
    try {
      if (terminalMode) {
        if (uploads.items.length > 0) {
          setError(t('Lampiran belum didukung di mode Terminal. Hapus lampiran atau matikan toggle Terminal untuk mengirim lewat chat.'))
          setBusy(false)
          return
        }
        const trimmedGoal = goal.trim()
        const roomTitle = deriveTerminalTaskTitle(trimmedGoal)
        const taskTitle = `Terminal · ${roomTitle}`
        const room = await apiFetch<{ id?: string; conversation_id?: string }>(
          '/api/v1/chat/conversations',
          {
            method: 'POST',
            body: JSON.stringify({
              agent_id: selectedAgentId || 'agent_cuan',
              request_id: crypto.randomUUID(),
              ...(selectedProjectId ? { project_id: selectedProjectId } : {}),
              title: roomTitle,
            }),
          },
        )
        const conversationId = room.conversation_id || room.id || ''
        if (!conversationId) {
          throw new Error(t('Could not create conversation for Terminal mode.'))
        }
        const createdTask = await tasksApi.create({
          title: taskTitle,
          description: trimmedGoal,
          project_id: selectedProjectId || undefined,
          source_room_id: conversationId,
          assignee_id: selectedAgentId || 'agent_cuan',
          priority: 'normal',
        })
        await tasksApi.runAgent(createdTask.id, {
          request_id: crypto.randomUUID(),
          agent_id: selectedAgentId || 'agent_cuan',
          runner_id: 'local_terminal',
          prompt: trimmedGoal,
        })
        markTerminalModeRoom(conversationId, true)
        localStorage.removeItem('cuan-studio-pending')
        localStorage.removeItem('cuan-studio-draft')
        setGoal('')
        uploads.clear()
        onAccepted()
        if (onConversationCreated) {
          onConversationCreated(conversationId, { terminalMode: true })
        } else {
          navigate('/inbox/' + encodeURIComponent(conversationId) + '?mode=terminal')
        }
        return
      }
      let saved = null
      try {
        saved = JSON.parse(
          localStorage.getItem('cuan-studio-pending') || 'null',
        )
      } catch {
        /* An invalid pending draft cannot authorize a replay. */
      }
      const request =
        saved?.goal === goal.trim() &&
        (saved?.agent_id || '') === selectedAgentId &&
        (saved?.project_id || '') === selectedProjectId &&
        JSON.stringify(saved.attachment_ids || []) ===
          JSON.stringify(uploads.items.map((a) => a.id))
          ? saved
          : {
              goal: goal.trim(),
              request_id: crypto.randomUUID(),
              attachment_ids: uploads.items.map((a) => a.id),
              ...(selectedAgentId ? { agent_id: selectedAgentId } : {}),
              ...(selectedProjectId ? { project_id: selectedProjectId } : {}),
            }
      try {
        localStorage.setItem('cuan-studio-pending', JSON.stringify(request))
      } catch {
        throw new Error(
          t(
            'Enable browser storage so Cuan can safely retry this request. Your goal is kept on this page.',
          ),
        )
      }
      const result = await apiFetch<{ conversation_id: string; retry_count?: number }>(
        '/api/v1/studio/goals',
        { method: 'POST', body: JSON.stringify(request) },
      )
      if (result.retry_count != null) {
        setRetryCount(result.retry_count)
      }
      localStorage.removeItem('cuan-studio-pending')
      localStorage.removeItem('cuan-studio-draft')
      setGoal('')
      uploads.clear()
      onAccepted()
      if (onConversationCreated) {
        onConversationCreated(result.conversation_id)
      } else {
        navigate('/inbox/' + encodeURIComponent(result.conversation_id))
      }
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e)
      if (msg.includes('provider_quota_exhausted') || msg.includes('quota')) {
        setError(
          t('AI capacity is temporarily full. Your message is saved.'),
        )
      } else {
        setError(
          t(msg)
        )
      }
    } finally {
      setBusy(false)
    }
  }
  return (
    <section aria-label={t('New work')} className="mx-auto w-full max-w-[75ch]">
      <div
        data-studio-goal-panel
        className="flex min-h-[calc(100dvh-180px)] flex-col justify-center py-6 md:min-h-[calc(100dvh-150px)] md:py-2"
      >
        <h2 className="text-2xl font-semibold tracking-tight sm:text-3xl">
          {t('What would you like to get done today?')}
        </h2>
        {installation === 'incomplete' || installation === 'unsupported' ? (
          <aside aria-label={t('Server setup')} className="mt-4 rounded-lg border p-3 text-sm">
            <p className="font-medium">{t('Finish setting up Cuan')}</p>
            <p className="mt-1 text-muted-foreground">{t(installation === 'unsupported'
              ? 'This installation does not yet support AI execution. Your goal is saved.'
              : 'The AI runtime is not installed yet. Your goal is saved.')}</p>
            <details className="mt-2">
              <summary className="cursor-pointer text-xs text-muted-foreground">{t('For the server administrator')}</summary>
              <p className="mt-2 text-xs text-muted-foreground">{t('Complete the AI runtime setup under the account that runs Cuan, then check again.')}</p>
              <a className="inline-flex min-h-11 items-center underline" href="https://github.com/buchin/cuan/blob/sprint26-agents/docs/guides/onboarding.md#connect-an-agent-and-verify-readiness" target="_blank" rel="noreferrer">{t('Installation guide')}</a>
            </details>
            <button type="button" className="action-secondary mt-2" onClick={retrySetup}>{t('Check again')}</button>
          </aside>
        ) : installation === 'error' || agentSetup === 'error' ? (
          <div role="alert" className="mt-4 rounded-lg border p-3 text-sm">
            <p>{t('Could not check your setup. Your goal is kept.')}</p>
            <button type="button" className="action-secondary mt-2" onClick={retrySetup}>{t('Try again')}</button>
          </div>
        ) : agentSetup === 'needed' && installation === 'available' ? (
          <p className="mt-4 text-sm text-muted-foreground">{t('Write your goal, then connect your AI to get started. Your draft will stay here.')}</p>
        ) : null}
        <form
          className="mt-4 space-y-3 md:mt-6"
          onPaste={(e) => {
            if (!busy) uploads.onPaste(e)
          }}
          onDrop={(e) => {
            e.preventDefault()
            if (!busy) uploads.onDrop(e)
          }}
          onDragOver={uploads.onDragOver}
          onSubmit={(e) => {
            e.preventDefault()
            void submit()
          }}
        >
          <label htmlFor="studio-goal" className="sr-only">
            {t('Your goal')}
          </label>
          <div className="relative rounded-2xl border border-input bg-background focus-within:border-muted-foreground/60 focus-within:ring-1 focus-within:ring-muted-foreground/30">
            <textarea
              data-primary-composer
              id="studio-goal"
              ref={goalInput}
              rows={3}
              className="block min-h-[104px] max-h-80 w-full resize-none border-0 bg-transparent p-4 text-base leading-6 outline-none placeholder:text-muted-foreground disabled:opacity-50"
              placeholder={t('Write whatever is on your mind…')}
              value={goal}
              disabled={busy}
              onChange={(e) => {
                update(e.target.value)
                autoResizeGoal(e.target)
              }}
              onKeyDown={(e) => {
                if (
                  !e.nativeEvent.isComposing &&
                  e.key === 'Enter' &&
                  (e.ctrlKey || e.metaKey)
                ) {
                  e.preventDefault()
                  e.currentTarget.form?.requestSubmit()
                }
              }}
            />
            {/* Attachment previews inside the composer box above toolbar */}
            {(uploads.items.length > 0 || uploads.busy || uploads.error) && (
              <div className="px-3 pb-2.5 pt-1.5 border-t border-border/40">
                <AttachmentPreviews uploads={uploads} disabled={busy} />
              </div>
            )}
            <div className="flex items-center justify-between gap-2 p-2 sm:px-3 sm:pb-3 border-t border-border/40">
              <div className="flex items-center gap-1.5 sm:gap-2 min-w-0 flex-1">
                <AttachmentPicker
                  uploads={uploads}
                  disabled={busy || terminalMode}
                  disableImages={!supportsVision}
                  compact={true}
                />
                {projects.length > 0 && (
                  <StudioProjectSelector
                    projects={projects}
                    selectedProjectId={selectedProjectId}
                    onSelectProject={handleSelectProject}
                    onConnectProjectClick={onCreateProject}
                    disabled={busy}
                  />
                )}
                {projects.length > 0 && (
                  <span aria-hidden="true" className="h-4 w-px bg-border/60 shrink-0" />
                )}
                <TerminalModeSwitch
                  checked={terminalMode}
                  onChange={setTerminalMode}
                  disabled={busy}
                />
              </div>
              <button
                type="submit"
                className="action-primary shrink-0"
                disabled={
                  busy || uploads.busy || installation !== 'available' || agentSetup === 'loading' || agentSetup === 'error' || (agentSetup === 'ready' && !goal.trim() && !uploads.items.length)
                }
              >
                {busy ? (
                  <LoaderCircle
                    className="h-4 w-4 animate-spin"
                    aria-hidden="true"
                  />
                ) : (
                  <ArrowRight className="h-4 w-4" aria-hidden="true" />
                )}
                {busy ? t('Getting started…') : installation === 'checking' || agentSetup === 'loading' ? t('Checking setup…') : agentSetup === 'needed' ? t('Connect Google') : t('Send')}
              </button>
            </div>
          </div>
          {terminalMode && (
            <p className="text-xs text-muted-foreground text-center" data-testid="studio-terminal-mode-hint">
              {uploads.items.length > 0
                ? t('Hapus lampiran atau matikan toggle Terminal sebelum mengirim.')
                : t('Langsung buka sesi terminal dev di Inbox tanpa perantara chat.')}
            </p>
          )}
          {!supportsVision && (
            <p className="mt-1 text-xs text-muted-foreground">
              ℹ {t('Model ini tidak mendukung input gambar (vision). Lampiran gambar dibatalkan; gunakan teks atau dokumen.')}
            </p>
          )}
          {error && (
            <div
              role="alert"
              className="rounded-lg border border-destructive/30 p-3 text-sm"
            >
              <p>{error}</p>
              {retryCount > 0 && (
                <p className="mt-1 text-xs text-muted-foreground">
                  {t('Auto-retry attempted ' + retryCount + ' time(s) with available agents.')}
                </p>
              )}
              <Link
                className="mt-2 inline-flex min-h-11 items-center underline"
                to="/settings/agents"
              >
                {t('Manage agent connections')}
              </Link>
            </div>
          )}
        </form>
      </div>
      {(agentSetup === 'needed' || addAgentModalOpen) && (
        <TeamView
          dialogOnly={agentSetup !== 'needed'}
          connectionOnly={agentSetup === 'needed'}
          createRequested={connectRequested || addAgentTrigger}
          onCreateHandled={() => {
            setConnectRequested(false)
            setAddAgentTrigger(false)
          }}
          onClose={() => {
            setAddAgentModalOpen(false)
          }}
          onAgentConnected={() => {
            setAddAgentModalOpen(false)
            onAgentConnected()
            agentsApi.list().then(setAgents).catch(() => {})
          }}
          onAgentAdded={() => {
            setAddAgentModalOpen(false)
            agentsApi.list().then(setAgents).catch(() => {})
          }}
        />
      )}
    </section>
  )
}
