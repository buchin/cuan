import { ActionDialog } from '../../components/dialogs/ActionDialog'
import { ListRowContent, ListTab, ListTabs } from '../../components/layout/ListControls'
import { ItemActions } from '../../components/ui/ItemActions'
import { TERMINAL_PIN_STORAGE_KEY, taskLaunchStorageKey } from '../../lib/storage-keys'
import { useCallback, useEffect, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { Bot, LogIn, Play, Plus, RefreshCw, Terminal } from 'lucide-react'
import { useLanguage } from '../../context/LanguageContext'
import { useAuth } from '../../context/AuthContext'
import { aiProvidersApi, type AIProviderDTO } from '../../api/aiProviders'
import { accountsApi, type ProviderAccount } from '../../api/accounts'
import { agentsApi, type Agent } from '../../api/agents'
import { tasksApi } from '../../api/tasks'
import { taskSessionUrl } from '../tasks/task-ui'
import { projectsApi } from '../../api/projects'
import type { Project } from '../../api/types'
import { AddBrainModal } from './AddBrainModal'
import { CodexSubscriptionConnect } from './CodexSubscriptionConnect'
import { AccountModelPicker } from './AccountModelPicker'
import { AccountUsageDetails } from './AccountUsageDetails'
import { SlideDrawer } from '../../components/layout/SlideDrawer'
import { GroupedSection } from '../../components/layout/GroupedSection'
import { FormField, Input } from '../../components/ui/forms'
import { BrandLogo, isCommandCodeProvider } from '../../components/ui/BrandLogo'

// A reconnect session lives server-side for up to 10 minutes, but its id used
// to exist only in this component's memory: refreshing the settings page
// mid-sign-in orphaned a still-live session and the pasted code had nowhere
// to go ("login session expired or cancelled"). Persisting the id per account
// in sessionStorage lets a refresh restore the code form for the same session.
const RECONNECT_SESSION_WINDOW_MS = 10 * 60_000
const reconnectStorageKey = (accountId: string) => `cuan-brain-reconnect:${accountId}`

function storeReconnectSession(accountId: string, sessionId: string) {
  try {
    sessionStorage.setItem(
      reconnectStorageKey(accountId),
      JSON.stringify({ sessionId, startedAt: Date.now() })
    )
  } catch { /* storage unavailable: the in-memory form still works */ }
}

function readReconnectSession(accountId: string): string {
  try {
    const raw = sessionStorage.getItem(reconnectStorageKey(accountId))
    if (!raw) return ''
    const parsed = JSON.parse(raw) as { sessionId?: string; startedAt?: number }
    if (!parsed.sessionId || Date.now() - (parsed.startedAt || 0) > RECONNECT_SESSION_WINDOW_MS) {
      clearReconnectSession(accountId)
      return ''
    }
    return parsed.sessionId
  } catch {
    return ''
  }
}

function clearReconnectSession(accountId: string) {
  try { sessionStorage.removeItem(reconnectStorageKey(accountId)) } catch { /* ignore */ }
}

function isNativeBrainAccount(provider: string, id: string) {
  return (
    provider === 'agy' ||
    provider === 'antigravity' ||
    (provider === 'google' && !id.startsWith('byok_'))
  )
}

function BrainQuotaTag({ account }: { account: ProviderAccount }) {
  const { t, language } = useLanguage()
  const [pct, setPct] = useState<number | null>(null)
  const isNative = isNativeBrainAccount(account.provider, account.id)
  useEffect(() => {
    if (!account.credentials_present || !isNative || account.state !== 'verified') return
    let live = true
    // Show average quota across all models from the usage API (Gemini + Claude included).
    void accountsApi.usage(account.id)
      .then((usage) => {
        if (!live) return
        const rows = usage.models.filter(r => Number.isFinite(r.remaining_percent) && r.remaining_percent >= 0)
        if (rows.length === 0) return
        const avg = rows.reduce((s, r) => s + r.remaining_percent, 0) / rows.length
        setPct(Math.round(Math.min(100, Math.max(0, avg))))
      }).catch(() => {/* silent */})
    return () => { live = false }
  }, [account.id, account.credentials_present, isNative, account.state])
  if (account.provider === 'codex' && account.state === 'quota_limited' && account.quota_retry_at) {
    const retryAt = new Date(account.quota_retry_at)
    if (Number.isFinite(retryAt.getTime())) {
      return <span className="mt-1 block text-xs tabular-nums text-muted-foreground">{t('Next capacity check')} · {retryAt.toLocaleString(language)}</span>
    }
  }
  if (pct === null) return null
  return <span className="mt-1 block text-xs tabular-nums text-muted-foreground">{pct}% {t('remaining')}</span>
}

const ASSISTANT_NAME_KEY = 'cuan.assistant_name'

export function getStoredAssistantName(): string {
  try {
    return localStorage.getItem(ASSISTANT_NAME_KEY) || 'Cuan'
  } catch {
    return 'Cuan'
  }
}

export function setStoredAssistantName(name: string): void {
  try {
    const clean = name.trim() || 'Cuan'
    localStorage.setItem(ASSISTANT_NAME_KEY, clean)
    window.dispatchEvent(
      new CustomEvent('cuan:assistant-name-changed', { detail: { name: clean } })
    )
  } catch {
    // Ignore storage restrictions
  }
}

type Brain = {
  id: string
  label: string
  provider: string
  state: string
  account?: ProviderAccount
  byok?: AIProviderDTO
  cliAgent?: Agent
}

function getProviderBadge(provider: string) {
  const p = provider.toLowerCase()
  let bgClass = 'bg-muted/50 text-muted-foreground'
  if (p.includes('google') || p.includes('antigravity') || p.includes('agy')) {
    bgClass = 'bg-blue-500/10 text-blue-500'
  } else if (p.includes('claude') || p.includes('anthropic')) {
    bgClass = 'bg-amber-500/10 text-amber-600 dark:text-amber-400'
  } else if (p.includes('codex') || p.includes('openai')) {
    bgClass = 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400'
  } else if (p.includes('grok') || p.includes('xai')) {
    bgClass = 'bg-sky-500/10 text-sky-500'
  } else if (isCommandCodeProvider(provider)) {
    bgClass = 'bg-zinc-900/10 text-zinc-900 dark:bg-zinc-100/10 dark:text-zinc-100'
  }
  return (
    <span className={`flex h-9 w-9 items-center justify-center rounded-xl ${bgClass}`}>
      <BrandLogo id={provider} className="h-4 w-4" />
    </span>
  )
}

export function AgentSettingsView({
  showHeading = true,
  createBrainRequested = false,
  onCreateBrainHandled,
}: {
  showHeading?: boolean
  createBrainRequested?: boolean
  onCreateBrainHandled?: () => void
}) {
  const { t } = useLanguage()
  const { isOwner } = useAuth()
  const [searchParams, setSearchParams] = useSearchParams()
  const activeTab = searchParams.get('tab') === 'assistant' ? 'assistant' : 'brain'

  const selectTab = (tab: 'brain' | 'assistant') => {
    if (tab === activeTab) return
    const next = new URLSearchParams(searchParams)
    next.set('tab', tab)
    setSearchParams(next)
  }
  const [primary, setPrimary] = useState<Agent | null>(null)
  const [name, setName] = useState(getStoredAssistantName)
  const [baselineName, setBaselineName] = useState('')
  const [accounts, setAccounts] = useState<ProviderAccount[]>([])
  const [providers, setProviders] = useState<AIProviderDTO[]>([])
  const [agents, setAgents] = useState<Agent[]>([])
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [addOpen, setAddOpen] = useState(false)

  useEffect(() => {
    if (!createBrainRequested) return
    if (isOwner && activeTab === 'brain') {
      setAddOpen(true)
    }
    onCreateBrainHandled?.()
  }, [createBrainRequested, isOwner, activeTab, onCreateBrainHandled])
  const [selected, setSelected] = useState<Brain | null>(null)
  const [model, setModel] = useState('')
  const [reasoningEffort, setReasoningEffort] = useState('')
  const [replyCheckID, setReplyCheckID] = useState('')
  const [checkingReply, setCheckingReply] = useState(false)
  // Draft fields for a BYOK brain's own connection details. Empty key means
  // "leave the saved key alone": the stored key is never sent to the browser.
  const [apiKeyDraft, setApiKeyDraft] = useState('')
  const [baseURLDraft, setBaseURLDraft] = useState('')
  const [drawerError, setDrawerError] = useState('')
  const [drawerNotice, setDrawerNotice] = useState('')
  const [checking, setChecking] = useState(false)
  const [reconnectAccountId, setReconnectAccountId] = useState('')
  const [reconnectSessionId, setReconnectSessionId] = useState('')
  const [reconnectCode, setReconnectCode] = useState('')
  const [reconnectBusy, setReconnectBusy] = useState(false)
  const [codexSignInOpen, setCodexSignInOpen] = useState(false)
  const [policyBusy, setPolicyBusy] = useState(false)
  const [fallbackModelDraft, setFallbackModelDraft] = useState('')
  const [disconnectOpen, setDisconnectOpen] = useState(false)
  const [disconnectBusy, setDisconnectBusy] = useState(false)
  const [terminalLaunching, setTerminalLaunching] = useState<string | null>(null)
  const [projectPickerBrain, setProjectPickerBrain] = useState<Brain | null>(null)
  const [availableProjects, setAvailableProjects] = useState<Project[]>([])
  const [selectedProjectId, setSelectedProjectId] = useState<string>('')
  const navigate = useNavigate()

  const launchTerminalForBrain = useCallback(async (brain: Brain, projId: string) => {
    if (terminalLaunching) return
    setTerminalLaunching(brain.id)
    setError('')
    try {
      const brainLabel = brain.label || brain.id
      let targetProject: Project | null = null
      try {
        if (availableProjects.length > 0) {
          targetProject = availableProjects.find(p => p.id === projId) || null
        } else {
          const list = await projectsApi.list()
          targetProject = list.find(p => p.id === projId) || null
        }
      } catch {}

      const projSuffix = targetProject && targetProject.name.toLowerCase() !== 'cuan' ? ` · ${targetProject.name}` : ''
      const taskTitle = `Terminal · ${brainLabel}${projSuffix}`
      let targetTask = null
      try {
        const res = await tasksApi.page({ search: taskTitle, page_size: 10 })
        targetTask = res.tasks.find(
          (t) => t.title === taskTitle && (t.status as string) !== 'cancelled',
        )
      } catch {}

      let assignedAgentId: string | undefined
      const candidateAgentId = brain.account?.agent_id || brain.cliAgent?.id
      if (candidateAgentId) {
        const matched = agents.find((a) => a.id === candidateAgentId)
        if (
          matched &&
          matched.enabled !== false &&
          matched.status !== 'archived' &&
          matched.status !== 'inactive'
        ) {
          assignedAgentId = matched.id
        }
      }
      if (!assignedAgentId) {
        const p = brain.provider.toLowerCase()
        const matchingCli = agents.find(
          (a) =>
            a.enabled !== false &&
            a.status !== 'archived' &&
            a.status !== 'inactive' &&
            (a.harness === brain.provider ||
              a.provider === brain.provider ||
              (p.includes('claude') && (a.harness === 'claude' || a.provider === 'claude')) ||
              (p.includes('codex') && (a.harness === 'codex' || a.provider === 'codex')) ||
              (p.includes('grok') && (a.harness === 'grok' || a.provider === 'grok')) ||
              (p.includes('commandcode') && (a.harness === 'commandcode' || a.provider === 'commandcode')))
        )
        if (matchingCli) {
          assignedAgentId = matchingCli.id
        } else {
          assignedAgentId = primary?.id || 'agent_cuan'
        }
      }
      const accountId = brain.account?.id || ''

      if (!targetTask) {
        targetTask = await tasksApi.create({
          title: taskTitle,
          project_id: projId,
          project_ids: [projId],
          description: `Interactive terminal session to test and evaluate AI brain: ${brainLabel}.`,
          assignee_id: assignedAgentId,
        })
      } else if (
        targetTask.status === 'done' ||
        (targetTask.status as string) === 'cancelled' ||
        (targetTask.status as string) === 'canceled'
      ) {
        try {
          await tasksApi.updateStatus(targetTask.id, 'todo')
        } catch {}
      }

      const launchPayload = {
        request_id: crypto.randomUUID(),
        agent_id: assignedAgentId,
        account_id: accountId,
        runner_id: 'local_terminal',
      }

      try {
        localStorage.setItem(TERMINAL_PIN_STORAGE_KEY, 'true')
        localStorage.setItem(taskLaunchStorageKey(targetTask.id), JSON.stringify(launchPayload))
      } catch {}

      let targetSessionId = targetTask.latest_attempt?.id || 'latest'
      const isAlreadyRunning = targetTask.latest_attempt?.status === 'running'
      if (!isAlreadyRunning) {
        try {
          const runRes = await tasksApi.runAgent(targetTask.id, launchPayload)
          if (runRes.attempt?.id) {
            targetSessionId = runRes.attempt.id
          }
        } catch (e) {
          const msg = e instanceof Error ? e.message : ''
          if (/active (process|session)/i.test(msg)) {
            console.warn('Active terminal session fallback:', e)
          } else {
            setError(msg || t('Could not start terminal session for this brain. Try again.'))
            return
          }
        }
      }

      const accountParam = accountId ? `&account_id=${encodeURIComponent(accountId)}` : ''
      const sessionPath = taskSessionUrl(targetTask, targetSessionId)
      navigate(`${sessionPath}${sessionPath.includes('?') ? '&' : '?'}terminal=open${accountParam}`, {
        state: {
          taskReturnTo: '/settings/agent',
        },
      })
    } catch {
      setError(t('Could not start terminal session for this brain. Try again.'))
    } finally {
      setTerminalLaunching(null)
      setProjectPickerBrain(null)
    }
  }, [terminalLaunching, availableProjects, primary?.id, agents, navigate, t])

  const openTerminalForBrain = useCallback(async (brain: Brain) => {
    if (terminalLaunching) return
    setError('')
    try {
      const projectList = await projectsApi.list()
      const activeProjects = projectList.filter(p => !p.is_archived)

      if (activeProjects.length <= 1) {
        const targetProjId = activeProjects[0]?.id || 'default'
        void launchTerminalForBrain(brain, targetProjId)
        return
      }

      setAvailableProjects(activeProjects)
      const defaultProj = activeProjects.find(p => p.name.toLowerCase() === 'cuan') || activeProjects[0]
      setSelectedProjectId(defaultProj.id)
      setProjectPickerBrain(brain)
    } catch {
      void launchTerminalForBrain(brain, 'default')
    }
  }, [terminalLaunching, launchTerminalForBrain])

  const load = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const [accountList, providerList, agentList] = await Promise.all([
        accountsApi.list(),
        aiProvidersApi.list(),
        agentsApi.list(),
      ])
      setAccounts(accountList || [])
      setProviders(providerList || [])
      setAgents(agentList || [])
      const assistant = agentList.find((a) => a.id === 'agent_cuan') || null
      setPrimary(assistant)
      if (assistant) {
        const saved = assistant.name.replace(/^@/, '')
        setName(saved)
        setBaselineName(saved)
        setStoredAssistantName(saved)
      }
      // Auto-verify unknown accounts in background
      const unknownAccounts = (accountList || []).filter(
        (a) => !a.legacy && a.credentials_present && a.state === 'unknown'
      )
      if (unknownAccounts.length > 0) {
        void Promise.allSettled(unknownAccounts.map((a) => accountsApi.verify(a.id))).then(
          (results) => {
            const verified: Record<string, (typeof accountList)[number]> = {}
            results.forEach((r, i) => {
              if (r.status === 'fulfilled') verified[unknownAccounts[i].id] = r.value
            })
            if (Object.keys(verified).length > 0) {
              setAccounts((old) => old.map((a) => verified[a.id] ?? a))
            }
          }
        )
      }
      // Reconcile quota-limited native brains whose provider quota has already reset
      const quotaLimitedNative = (accountList || []).filter(
        (a) =>
          !a.legacy &&
          a.credentials_present &&
          a.state === 'quota_limited' &&
          isNativeBrainAccount(a.provider, a.id)
      )
      if (quotaLimitedNative.length > 0) {
        void Promise.allSettled(
          quotaLimitedNative.map(async (a) => {
            const usage = await accountsApi.usage(a.id)
            if (!usage?.available || !Array.isArray(usage.models)) return null
            const selected = a.model_id
            const hasCapacity = selected
              ? usage.models.some((m) => m.model === selected && m.remaining_percent > 0)
              : usage.models.some((m) => m.remaining_percent > 0) &&
                !usage.models.some((m) => m.remaining_percent === 0)
            if (!hasCapacity) return null
            return accountsApi.verify(a.id)
          })
        ).then((results) => {
          const recovered: Record<string, (typeof accountList)[number]> = {}
          results.forEach((r, i) => {
            if (r.status === 'fulfilled' && r.value) recovered[quotaLimitedNative[i].id] = r.value
          })
          if (Object.keys(recovered).length > 0) {
            setAccounts((old) => old.map((a) => recovered[a.id] ?? a))
          }
        })
      }
    } catch {
      setError(t('Could not load assistant settings. Try again.'))
    } finally {
      setLoading(false)
    }
  }, [t])

  useEffect(() => {
    void load()
  }, [load])

  // Registered CLI agents (Claude Code, Codex, Grok, CommandCode). A harness
  // that is already bound to a brain account is shown from that account (which
  // owns the model picker and quota), so hide it here to avoid listing the same
  // brain twice.
  const boundConnectionIDs = new Set(
    accounts
      .filter((account) => !account.legacy && account.connection_id)
      .map((account) => account.connection_id as string)
  )
  const cliAgents = agents.filter(
    (a) =>
      a.id !== 'agent_cuan' &&
      !(a.connection_id && boundConnectionIDs.has(a.connection_id)) &&
      (a.harness === 'claude' ||
        a.harness === 'codex' ||
        a.harness === 'grok' ||
        a.harness === 'commandcode' ||
        a.provider === 'claude' ||
        a.provider === 'codex' ||
        a.provider === 'grok' ||
        a.provider === 'commandcode')
  )

  const brains: Brain[] = [
    ...accounts
      .filter((account) => !account.legacy)
      .map((account) => {
        const providerLabel =
          account.provider === 'agy'
            ? 'Google · Antigravity'
            : account.provider === 'commandcode'
            ? 'CommandCode'
            : account.provider
        return {
          id: account.id,
          label: account.label,
          provider: providerLabel,
          state: account.state,
          account,
        }
      }),
    ...cliAgents.map((agent) => {
      const p = agent.harness || agent.provider || 'cli'
      const providerLabel =
        p === 'claude'
          ? 'Anthropic · Claude Code'
          : p === 'codex'
          ? 'OpenAI · Codex CLI'
          : p === 'grok'
          ? 'xAI · Grok CLI'
          : p === 'commandcode'
          ? 'CommandCode'
          : p
      return {
        id: 'agent_' + agent.id,
        label: agent.name,
        provider: providerLabel,
        state: agent.status === 'active' ? 'verified' : agent.status || 'configured',
        cliAgent: agent,
      }
    }),
    // A BYOK provider that already has a brain account (e.g. byok_opencode) is
    // listed from the account above. Listing the provider again showed the same
    // brain twice, and the second row had no usable account id.
    ...providers
      .filter(
        (provider) =>
          provider.has_api_key &&
          !accounts.some((account) => account.id === 'byok_' + provider.id)
      )
      .map((byok) => {
        const providerLabel =
          byok.id === 'claude' || byok.id === 'anthropic'
            ? 'Anthropic · Claude Code (BYOK)'
            : byok.id === 'codex' || byok.id === 'openai'
            ? 'OpenAI · Codex CLI (BYOK)'
            : byok.id === 'grok' || byok.id === 'xai'
            ? 'xAI · Grok (BYOK)'
            : byok.name
        return {
          id: 'byok_' + byok.id,
          label: byok.name,
          provider: providerLabel,
          state: 'configured',
          byok,
        }
      }),
  ]

  const verified = brains.filter((brain) => brain.state === 'verified').length
  const cooldown = brains.filter((brain) => brain.state === 'quota_limited').length
  const statusText = (state: string) =>
    t(
      (
        {
          verified: 'Connected',
          quota_limited: 'Waiting for capacity',
          login_required: 'Sign-in required',
          unavailable: 'Connection needs attention',
          unknown: 'Not checked',
          configured: 'Configured',
        } as Record<string, string>
      )[state] || 'Not checked'
    )

  const isBYOKBrain =
    !!selected &&
    (!!selected.byok ||
      (!!selected.account && selected.account.id.startsWith('byok_')))

  // Server account/error strings are operational English; an Antigravity
  // eligibility refusal (valid sign-in, Google refuses the account) is shown
  // as one plain sentence naming the remedy instead of the raw provider
  // wording owners were copying out of the drawer.
  const friendlyAccountText = (text: string) =>
    /not eligible for Antigravity/i.test(text)
      ? t(
          'This Google account cannot be used for Antigravity yet. Your sign-in itself is fine — Google is refusing this account, not the login. Verify the account with Google, or reconnect with a different personal Google account.'
        )
      : /last sign-in attempt failed|authorization failed/i.test(text)
        ? t(
            'The last sign-in attempt failed, but your saved login did not change. Use Check connection to see the current status.'
          )
        : text

  // A broken Antigravity credential reconnects by signing in again; the server
  // only permits that for unavailable/login_required accounts, so the action
  // is offered exactly then — beside Check connection, where owners look.
  const canReconnect =
    !!selected?.account &&
    !selected.account.legacy &&
    isOwner &&
    (selected.account.provider === 'agy' || selected.account.provider === 'antigravity') &&
    (selected.account.state === 'unavailable' || selected.account.state === 'login_required')

  // A Codex/ChatGPT subscription whose sign-in expired reconnects through the
  // device-code flow, not the Google code-paste flow above: offering it only
  // the Google action (or nothing at all, as before) left the brain with no
  // path back — Check connection can never repair a revoked credential.
  const canSignInCodex =
    !!selected?.account &&
    !selected.account.legacy &&
    isOwner &&
    selected.account.provider === 'codex' &&
    selected.account.auth_mode === 'subscription' &&
    (selected.account.state === 'unavailable' || selected.account.state === 'login_required')

  // A brain whose usage list is not a model catalog needs the owner to name a
  // fallback explicitly: an API-key endpoint, or a subscription brain whose
  // provider reports no per-model quota. agy is different — its usage list does
  // describe its catalog, so a fallback can be resolved without asking.
  const needsExplicitFallback =
    !!selected?.account &&
    !selected.account.legacy &&
    !isNativeBrainAccount(selected.account.provider, selected.account.id)

  const openBrain = (brain: Brain) => {
    // This page is a snapshot taken at load: an account verified elsewhere
    // (CLI, another tab, a background probe) would keep showing its old
    // "needs checking" state here. Refresh silently on open and sync the
    // drawer to the fresh account row when it lands.
    void accountsApi
      .list()
      .then((list) => {
        if (!list?.length) return
        setAccounts(list)
        const fresh = brain.account ? list.find((a) => a.id === brain.account?.id) : undefined
        if (fresh) {
          setSelected((prev) =>
            prev && prev.id === brain.id ? { ...prev, account: fresh, state: fresh.state } : prev
          )
        }
      })
      .catch(() => {})
    setSelected(brain)
    setReplyCheckID('')
    setReasoningEffort(brain.account?.reasoning_effort || '')
    setModel(
      brain.account?.model_id ||
        brain.cliAgent?.model_id ||
        brain.byok?.default_model ||
        ''
    )
    setDrawerError('')
    setDrawerNotice('')
    setCodexSignInOpen(false)
    // Never prefill the key: the server does not send it back. The endpoint is
    // shown so the owner can correct it and see where the brain points.
    setApiKeyDraft('')
    setBaseURLDraft(brain.account?.base_url || '')
    setFallbackModelDraft(brain.account?.fallback_model_id || '')
  }

  const saveName = async (event: React.FormEvent) => {
    event.preventDefault()
    if (!primary || busy || !name.trim() || !isOwner) return
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const clean = name.trim().replace(/^@/, '')
      const saved = await agentsApi.patch(primary.id, { name: '@' + clean })
      setPrimary(saved)
      setName(clean)
      setBaselineName(clean)
      setStoredAssistantName(clean)
      setNotice(t('Changes saved.'))
    } catch {
      setError(t('Could not save the assistant name. Your draft is preserved.'))
    } finally {
      setBusy(false)
    }
  }

  const togglePolicy = async (kind: 'failover' | 'model-fallback', enabled: boolean) => {
    if (!selected?.account || policyBusy) return
    const accountID = selected.account.id
    setPolicyBusy(true)
    setDrawerError('')
    setDrawerNotice('')
    try {
      const saved =
        kind === 'failover'
          ? await accountsApi.failover(accountID, enabled)
          : await accountsApi.modelFallback(accountID, enabled)
      // Merge onto the account actually selected: the response may arrive after
      // the drawer switched brains.
      setAccounts((old) => old.map((item) => (item.id === saved.id ? saved : item)))
      setSelected((current) =>
        current?.account?.id === saved.id ? { ...current, account: saved } : current
      )
      // These save on change, unlike the form below, so say so: the checkbox is
      // already the result and the "Save changes" button stays inert.
      setDrawerNotice(t('Changes saved.'))
    } catch (err) {
      setDrawerError(
        err instanceof Error && err.message
          ? err.message
          : t('Could not save this setting. Try again.')
      )
    } finally {
      setPolicyBusy(false)
    }
  }

  const setFallbackModel = async (value: string) => {
    if (!selected?.account || policyBusy) return
    const accountID = selected.account.id
    // Choosing a model both names it and enables switching; clearing it disables
    // switching, because a fallback with nowhere to go is a false promise.
    setFallbackModelDraft(value)
    setPolicyBusy(true)
    setDrawerError('')
    setDrawerNotice('')
    try {
      // Pass the value through unchanged: '' must mean "clear", not "unspecified".
      const saved = await accountsApi.modelFallback(accountID, value !== '', value)
      setAccounts((old) => old.map((item) => (item.id === saved.id ? saved : item)))
      setSelected((current) =>
        current?.account?.id === saved.id ? { ...current, account: saved } : current
      )
      setFallbackModelDraft(saved.fallback_model_id || '')
      setDrawerNotice(t('Changes saved.'))
    } catch (err) {
      setFallbackModelDraft(selected.account.fallback_model_id || '')
      setDrawerError(
        err instanceof Error && err.message
          ? err.message
          : t('Could not save this setting. Try again.')
      )
    } finally {
      setPolicyBusy(false)
    }
  }

  const saveBrain = async (event: React.FormEvent) => {
    event.preventDefault()
    if (!selected || busy || !isOwner) return
    setBusy(true)
    setDrawerError('')
    setDrawerNotice('')
    try {
      if (selected.account) {
        const saved = await accountsApi.update(selected.account.id, {
          label: selected.label,
          model_id: model,
          ...(selected.account.provider === 'codex' && selected.account.auth_mode === 'subscription'
            ? { reasoning_effort: reasoningEffort }
            : {}),
          // Only send what the owner actually changed. An empty key means the
          // saved one stays as it is.
          ...(apiKeyDraft.trim() ? { api_key: apiKeyDraft.trim() } : {}),
          ...(baseURLDraft.trim() !== (selected.account.base_url || '')
            ? { base_url: baseURLDraft.trim() }
            : {}),
        })
        setAccounts((old) =>
          old.map((account) => (account.id === saved.id ? saved : account))
        )
        setSelected({ ...selected, label: saved.label, account: saved })
        setModel(saved.model_id || '')
        setReasoningEffort(saved.reasoning_effort || '')
        setApiKeyDraft('')
        setBaseURLDraft(saved.base_url || '')
      } else if (selected.cliAgent) {
        const saved = await agentsApi.patch(selected.cliAgent.id, { model_id: model })
        setAgents((old) => (old.map((a) => (a.id === saved.id ? saved : a))))
        setSelected({ ...selected, label: saved.name, cliAgent: saved })
        setModel(saved.model_id || '')
      } else if (selected.byok) {
        await aiProvidersApi.save({
          provider: selected.byok.id,
          id: selected.byok.id,
          default_model: model,
        })
        setProviders((old) =>
          old.map((provider) =>
            provider.id === selected.byok?.id
              ? { ...provider, default_model: model }
              : provider
          )
        )
        setSelected({
          ...selected,
          byok: { ...selected.byok, default_model: model },
        })
      }
      setDrawerNotice(t('Changes saved.'))
    } catch {
      setDrawerError(t('Could not save brain settings. Your draft is preserved.'))
    } finally {
      setBusy(false)
    }
  }

  const checkBrain = async () => {
    if (!selected || checking) return
    setChecking(true)
    setDrawerError('')
    setDrawerNotice('')
    try {
      if (selected.account) {
        const saved = await accountsApi.verify(selected.account.id)
        setAccounts((old) =>
          old.map((account) => (account.id === saved.id ? saved : account))
        )
        setSelected({ ...selected, state: saved.state, account: saved })
        setDrawerNotice(statusText(saved.state))
      } else if (selected.cliAgent) {
        const harness = selected.cliAgent.harness || selected.cliAgent.provider || ''
        const result = await agentsApi.authStatus(harness)
        setDrawerNotice(
          result.authenticated || result.verified
            ? t('Connection verified.')
            : t('Connection needs attention')
        )
      } else if (selected.byok) {
        const result = await aiProvidersApi.test({
          provider: selected.byok.id,
          id: selected.byok.id,
          model: selected.byok.default_model,
        })
        setDrawerNotice(
          result.valid ? t('Connection verified.') : t('Connection needs attention')
        )
      }
    } catch {
      setDrawerError(t('Could not check this connection. Try again.'))
    } finally {
      setChecking(false)
    }
  }

  const startReconnect = async () => {
    if (!selected?.account || reconnectBusy) return
    const account = selected.account
    setReconnectBusy(true)
    setDrawerError('')
    setDrawerNotice('')
    try {
      const session = await accountsApi.login(account.id)
      if (!session.auth_url || !session.session_id)
        throw new Error(t('The Google sign-in link is unavailable. Try again.'))
      // The CLI waits on the server for the authorization code, so opening
      // the link alone finishes nothing: keep the inline code form open.
      setReconnectAccountId(account.id)
      setReconnectSessionId(session.session_id)
      setReconnectCode('')
      storeReconnectSession(account.id, session.session_id)
      window.open(session.auth_url, '_blank', 'noopener,noreferrer')
      setDrawerNotice(
        t('Sign in with Google in the opened tab, then paste the code from the redirect URL.')
      )
    } catch (e) {
      setDrawerError(
        e instanceof Error ? e.message : t('Could not reconnect. Try again.')
      )
    } finally {
      setReconnectBusy(false)
    }
  }

  const submitReconnect = async () => {
    if (!selected?.account || selected.account.id !== reconnectAccountId) return
    const codeValue = reconnectCode.trim()
    if (!codeValue || !reconnectSessionId || reconnectBusy) return
    const account = selected.account
    setReconnectBusy(true)
    setDrawerError('')
    try {
      let saved
      try {
        saved = await accountsApi.code(account.id, reconnectSessionId, codeValue, true)
      } catch (err) {
        if (!(err instanceof Error) || !/setup is (not complete|incomplete)/i.test(err.message)) throw err
        saved = await accountsApi.finishSetup(account.id)
      }
      if (!saved.credentials_present)
        throw new Error(t('Sign-in is incomplete. Open Google and copy the code provided.'))
      const verified = await accountsApi.verify(account.id).catch(() => saved)
      setAccounts((old) =>
        old.map((item) => (item.id === verified.id ? verified : item))
      )
      setSelected({ ...selected, state: verified.state, account: verified })
      clearReconnectSession(account.id)
      setReconnectAccountId('')
      setReconnectSessionId('')
      setReconnectCode('')
      setDrawerNotice(t('{name} reconnected.').replace('{name}', selected.label))
    } catch (e) {
      setDrawerError(
        e instanceof Error ? e.message : t('Could not reconnect. Try again.')
      )
    } finally {
      setReconnectBusy(false)
    }
  }

  const cancelReconnect = async () => {
    if (reconnectSessionId && reconnectAccountId)
      await accountsApi.cancel(reconnectAccountId, reconnectSessionId).catch(() => {})
    if (reconnectAccountId) clearReconnectSession(reconnectAccountId)
    setReconnectAccountId('')
    setReconnectSessionId('')
    setReconnectCode('')
  }

  // A finished Codex device sign-in has already replaced this account's
  // credential server-side (same account id); refresh the drawer from the
  // server so the verified state, fresh identity, and cleared capacity
  // retry replace the expired-sign-in wording the owner was looking at.
  const handleCodexReconnected = async (accountId?: string) => {
    const id = accountId || selected?.account?.id
    const label = selected?.label
    setCodexSignInOpen(false)
    if (!id || !selected) return
    try {
      const list = await accountsApi.list()
      setAccounts(list)
      const fresh = list.find((a) => a.id === id)
      if (fresh) setSelected({ ...selected, state: fresh.state, account: fresh })
    } catch {
      const verified = await accountsApi.verify(id).catch(() => null)
      if (verified) {
        setAccounts((old) => old.map((item) => (item.id === verified.id ? verified : item)))
        setSelected({ ...selected, state: verified.state, account: verified })
      }
    }
    if (label) setDrawerNotice(t('{name} reconnected.').replace('{name}', label))
  }

  // Restore a refresh-orphaned reconnect form for the brain being opened.
  useEffect(() => {
    const accountId = selected?.account?.id
    if (!accountId || reconnectSessionId) return
    const restored = readReconnectSession(accountId)
    if (restored) {
      setReconnectAccountId(accountId)
      setReconnectSessionId(restored)
      setReconnectCode('')
    }
  }, [selected?.account?.id, reconnectSessionId])

  const disconnect = async (force = false) => {
    if (!selected || !isOwner || busy) return
    setBusy(true)
    setDrawerError('')
    setDisconnectBusy(false)
    try {
      if (selected.account) {
        await accountsApi.delete(selected.account.id, force)
        setAccounts((old) => old.filter((account) => account.id !== selected.account?.id))
      } else if (selected.cliAgent) {
        await agentsApi.delete(selected.cliAgent.id)
        setAgents((old) => old.filter((a) => a.id !== selected.cliAgent?.id))
      } else if (selected.byok) {
        await aiProvidersApi.save({
          provider: selected.byok.id,
          id: selected.byok.id,
          clear_api_key: true,
          enabled: false,
        })
        setProviders((old) => old.filter((provider) => provider.id !== selected.byok?.id))
      }
      setDisconnectOpen(false)
      setSelected(null)
      setNotice(t('Connection removed. Your saved work is preserved.'))
    } catch (cause) {
      const msg =
        cause instanceof Error
          ? cause.message
          : 'Could not disconnect this brain. Try again.'
      setDrawerError(t(msg))
      // Reveal "force disconnect" option only on busy-conflict (409)
      if (msg === 'This AI account is in use. Wait for its active work to finish, then disconnect.') {
        setDisconnectBusy(true)
      }
    } finally {
      setBusy(false)
    }
  }

  const dirty = selected
    ? model !==
        (selected.account?.model_id ||
          selected.cliAgent?.model_id ||
          selected.byok?.default_model ||
          '') ||
      reasoningEffort !== (selected.account?.reasoning_effort || '') ||
      apiKeyDraft.trim() !== '' ||
      baseURLDraft.trim() !== (selected.account?.base_url || '')
    : false

  const closeDrawer = () => {
    if (busy || checking || checkingReply) return
    if (dirty && !confirm(t('Discard unsaved changes?'))) return
    if (reconnectSessionId && reconnectAccountId)
      void accountsApi.cancel(reconnectAccountId, reconnectSessionId).catch(() => {})
    if (reconnectAccountId) clearReconnectSession(reconnectAccountId)
    setReconnectAccountId('')
    setReconnectSessionId('')
    setReconnectCode('')
    setCodexSignInOpen(false)
    setSelected(null)
  }

  const checkCodexReply = async () => {
    if (!selected?.account || checkingReply) return
    const requestID = replyCheckID || crypto.randomUUID()
    setReplyCheckID(requestID)
    setCheckingReply(true)
    setDrawerError('')
    try {
      const result = await accountsApi.checkCodexReply(selected.account.id, requestID)
      navigate(`/inbox/${encodeURIComponent(result.room_id)}`)
    } catch (error) {
      setDrawerError(error instanceof Error ? error.message : t('Could not start the reply check.'))
    } finally {
      setCheckingReply(false)
    }
  }

  return (
    <div className="mx-auto w-full max-w-2xl space-y-8 pb-8">
      {showHeading && (
        <h2 className="text-lg font-semibold">{t('Assistant & AI Brain')}</h2>
      )}
      <ListTabs aria-label={t('Assistant & AI Brain')}>
        <ListTab id="agent-brain-tab" aria-controls="agent-brain-panel" selected={activeTab === 'brain'} onClick={() => selectTab('brain')}>
          {t('AI Brain')}
        </ListTab>
        <ListTab id="agent-assistant-tab" aria-controls="agent-assistant-panel" selected={activeTab === 'assistant'} onClick={() => selectTab('assistant')}>
          {t('Assistant')}
        </ListTab>
      </ListTabs>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}{' '}
          <button className="min-h-11 underline" onClick={() => void load()}>
            {t('Try again')}
          </button>
        </p>
      )}
      {notice && <p role="status" className="text-sm text-muted-foreground">{notice}</p>}
      <section id="agent-assistant-panel" role="tabpanel" aria-labelledby="agent-assistant-tab" hidden={activeTab !== 'assistant'} className="space-y-4">
        <div className="flex items-center gap-3">
          <Bot className="h-5 w-5 text-muted-foreground" />
          <div>
            <h3 className="text-base font-semibold">{primary?.name || name}</h3>
            <p className="mt-1 text-sm text-muted-foreground">
              {loading
                ? t('Loading…')
                : `${verified} ${t('connected')} · ${cooldown} ${t('waiting for capacity')}`}
            </p>
          </div>
        </div>
        <form onSubmit={saveName} className="space-y-2">
          <FormField
            label={t('Assistant name')}
            htmlFor="assistant-name-input"
          >
            <div className="flex flex-col gap-2 sm:flex-row">
              <Input
                id="assistant-name-input"
                className="min-w-0 flex-1"
                maxLength={100}
                required
                value={name}
                disabled={busy || loading || !isOwner}
                onChange={(event) => setName(event.target.value)}
              />
              <button
                type="submit"
                className="action-secondary"
                disabled={
                  busy || loading || !primary || !isOwner || !name.trim() || name === baselineName
                }
              >
                {t(busy ? 'Saving…' : 'Save changes')}
              </button>
            </div>
          </FormField>
        </form>
      </section>

      <section id="agent-brain-panel" role="tabpanel" aria-labelledby="agent-brain-tab" hidden={activeTab !== 'brain'} className="space-y-3">
        <h3 className="text-base font-semibold">{t('AI brains')}</h3>
        {loading ? (
          <p role="status" className="py-5 text-sm text-muted-foreground">
            {t('Loading…')}
          </p>
        ) : brains.length === 0 ? (
          <div className="py-6 space-y-3">
            <p className="text-sm text-muted-foreground">
              {t('Connect an AI brain to get started.')}
            </p>
            {isOwner && (
              <button
                type="button"
                className="action-secondary inline-flex items-center gap-1.5"
                onClick={() => setAddOpen(true)}
              >
                <Plus className="h-4 w-4" aria-hidden="true" />
                {t('Add brain')}
              </button>
            )}
          </div>
        ) : (
          <GroupedSection inset={false} containerClassName="!bg-transparent">
            {brains.map((brain) => (
              <ItemActions
                key={brain.id}
                label={brain.label}
                actions={[
                  {
                    label: t('Uji coba Terminal'),
                    run: () => void openTerminalForBrain(brain),
                  },
                  { label: 'Edit brain', run: () => openBrain(brain) },
                  ...(isOwner
                    ? [
                        {
                          label: 'Disconnect brain',
                          run: () => {
                            openBrain(brain)
                            setDisconnectOpen(true)
                          },
                        },
                      ]
                    : []),
                ]}
              >
                <div className="flex min-h-[76px] w-full items-center justify-between gap-3 px-3 py-3 hover:bg-muted/20">
                  <button
                    className="flex flex-1 min-w-0 items-center gap-3 text-left focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring"
                    onClick={() => openBrain(brain)}
                    aria-label={t('Edit brain') + ': ' + brain.label}
                  >
                    <ListRowContent
                      leading={getProviderBadge(brain.provider)}
                      title={brain.label}
                      description={
                        <>
                          <span className="block whitespace-normal break-all">
                            {brain.account
                              ? brain.account.email ||
                                brain.account.account_identifier ||
                                (brain.account.id.startsWith('byok_')
                                  ? t('API key connection')
                                  : t('Account identity unavailable'))
                              : brain.provider}
                          </span>
                          <span className="mt-1 block whitespace-normal">
                            {brain.provider} · {statusText(brain.state)}
                          </span>
                          {brain.account && <BrainQuotaTag account={brain.account} />}
                        </>
                      }
                    />
                  </button>
                  <button
                    type="button"
                    className="action-secondary inline-flex items-center gap-1.5 px-2.5 py-1.5 text-xs font-medium shrink-0"
                    disabled={terminalLaunching === brain.id}
                    onClick={(e) => {
                      e.stopPropagation()
                      void openTerminalForBrain(brain)
                    }}
                    title={t('Uji coba di terminal')}
                    aria-label={`${t('Uji coba terminal')}: ${brain.label}`}
                  >
                    <Terminal className="h-3.5 w-3.5 text-primary" />
                    <span className="hidden sm:inline">
                      {terminalLaunching === brain.id ? t('Starting…') : t('Terminal')}
                    </span>
                  </button>
                </div>
              </ItemActions>
            ))}
          </GroupedSection>
        )}
      </section>

      <SlideDrawer
        isOpen={activeTab === 'brain' && !!selected}
        onClose={closeDrawer}
        title={t('Brain settings')}
        description={selected?.label}
        size="md"
      >
        {selected && (
          <div className="space-y-6">
            <div className="space-y-3 border-t border-border/40 pt-5">
              <h3 className="text-sm font-medium">{t('Connection')}</h3>
              {/* One status line only. It already reads "Connected" for a verified
                  brain, so repeating the message right below it said the same
                  thing twice. */}
              <p className="text-sm text-muted-foreground">{statusText(selected.state)}</p>
              {selected.account && (
                <div className="space-y-1 text-sm">
                  {selected.account.email || selected.account.account_identifier ? (
                    <p className="break-all">
                      {selected.account.email || selected.account.account_identifier}
                    </p>
                  ) : isBYOKBrain ? (
                    // A BYOK brain talks to an API endpoint with a key; it has no
                    // sign-in identity, so asking for an email is meaningless. The
                    // model is not repeated here: the picker below already shows it.
                    <p className="break-words text-xs leading-5 text-muted-foreground">
                      {t('Connected with your own API key')}
                    </p>
                  ) : (
                    <p className="break-all text-xs leading-5 text-muted-foreground">
                      {t('Account identity unavailable')}
                    </p>
                  )}
                </div>
              )}
              {selected.cliAgent && (
                <div className="space-y-1 text-sm">
                  <p className="text-xs font-mono text-muted-foreground">
                    {selected.cliAgent.name} ({selected.cliAgent.harness || selected.cliAgent.provider})
                  </p>
                  <p className="text-xs leading-5 text-muted-foreground">
                    {t('Coding harness agent for interactive terminal and tasks.')}
                  </p>
                </div>
              )}
              {/* The account message often restates the status ("Provider
                  connection verified using …"). Show it only when it carries
                  something the status line does not: a capacity retry, a rejected
                  key, an unreachable endpoint. */}
              {selected.account?.message &&
                !/^Provider connection verified/i.test(selected.account.message) && (
                  <p className="break-words text-xs leading-6 text-muted-foreground">
                    {friendlyAccountText(selected.account.message)}
                  </p>
                )}
              {/* A capacity retry is only meaningful while the account is
                  actually quota-limited. On a login_required account it is a
                  leftover from an earlier window and sent owners waiting for
                  a capacity check that would never fix the sign-in. */}
              {selected.account?.quota_retry_at && selected.account.state === 'quota_limited' && (
                <p className="text-xs text-muted-foreground">
                  {t('Next capacity check')}:{' '}
                  {new Date(selected.account.quota_retry_at).toLocaleString()}
                </p>
              )}
              {selected.byok?.api_key_masked && (
                <p className="text-xs font-mono text-muted-foreground">
                  {selected.byok.api_key_masked}
                </p>
              )}
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  className="action-secondary inline-flex items-center gap-2"
                  disabled={checking || busy}
                  onClick={() => void checkBrain()}
                >
                  <RefreshCw className={`h-4 w-4 ${checking ? 'animate-spin' : ''}`} />
                  {t(checking ? 'Checking…' : 'Check connection')}
                </button>
                {canReconnect && (
                  <button
                    type="button"
                    className="action-secondary inline-flex items-center gap-2"
                    aria-label={`${t('Reconnect')} ${selected.label}`}
                    disabled={checking || busy || reconnectBusy}
                    onClick={() => void startReconnect()}
                  >
                    <LogIn className="h-4 w-4 text-primary" />
                    {t('Reconnect')}
                  </button>
                )}
                {canSignInCodex && !codexSignInOpen && (
                  <button
                    type="button"
                    className="action-secondary inline-flex items-center gap-2"
                    aria-label={`${t('Sign in again')} ${selected.label}`}
                    disabled={checking || busy}
                    onClick={() => setCodexSignInOpen(true)}
                  >
                    <LogIn className="h-4 w-4 text-primary" />
                    {t('Sign in again')}
                  </button>
                )}
                <button
                  type="button"
                  className="action-secondary inline-flex items-center gap-2"
                  disabled={checking || busy || !!terminalLaunching}
                  onClick={() => void openTerminalForBrain(selected)}
                >
                  <Terminal className="h-4 w-4 text-primary" />
                  {t('Uji coba di terminal')}
                </button>
                {isOwner && selected.account?.auth_mode === 'subscription' && selected.account.provider === 'codex' && (
                  <button
                    type="button"
                    className="action-secondary inline-flex min-h-11 items-center gap-2"
                    disabled={checkingReply || busy || dirty || !selected.account.credentials_present}
                    onClick={() => void checkCodexReply()}
                  >
                    {t(checkingReply ? 'Starting reply check…' : 'Test reply')}
                  </button>
                )}
              </div>
              {codexSignInOpen && canSignInCodex && selected.account && (
                <div className="space-y-2 rounded-lg border border-border bg-muted/40 p-3">
                  <div className="flex items-center justify-between gap-2">
                    <p className="text-sm font-medium">{t('Sign in again')}</p>
                    <button
                      type="button"
                      className="action-secondary inline-flex min-h-11 items-center gap-2"
                      onClick={() => setCodexSignInOpen(false)}
                    >
                      {t('Close')}
                    </button>
                  </div>
                  <CodexSubscriptionConnect
                    accountId={selected.account.id}
                    onConnected={(accountId) => void handleCodexReconnected(accountId)}
                  />
                </div>
              )}
              {reconnectSessionId &&
                selected.account &&
                selected.account.id === reconnectAccountId && (
                  <div className="space-y-2 rounded-lg border border-border bg-muted/40 p-3">
                    <p className="text-xs leading-5 text-muted-foreground">
                      {t(
                        'Sign in with Google in the opened tab, then paste the code from the redirect URL:'
                      )}
                    </p>
                    <FormField label={t('Google authorization code')} htmlFor="brain-reconnect-code">
                      <Input
                        id="brain-reconnect-code"
                        type="text"
                        autoComplete="off"
                        value={reconnectCode}
                        onChange={(event) => setReconnectCode(event.target.value)}
                        placeholder={t('Paste authorization code')}
                        disabled={reconnectBusy}
                      />
                    </FormField>
                    <div className="flex flex-wrap items-center gap-2">
                      <button
                        type="button"
                        className="action-secondary inline-flex items-center gap-2"
                        disabled={!reconnectCode.trim() || reconnectBusy}
                        onClick={() => void submitReconnect()}
                      >
                        {t(reconnectBusy ? 'Working…' : 'Reconnect')}
                      </button>
                      <button
                        type="button"
                        className="action-secondary inline-flex items-center gap-2"
                        disabled={reconnectBusy}
                        onClick={() => void cancelReconnect()}
                      >
                        {t('Cancel')}
                      </button>
                    </div>
                    {/* Reconnect failures land under the form where the owner
                        is working; the drawer's main alert sits far below. */}
                    {drawerError && (
                      <p role="alert" className="whitespace-pre-wrap break-words text-sm leading-6 text-destructive">
                        {friendlyAccountText(drawerError)}
                      </p>
                    )}
                  </div>
                )}
            </div>

            <form onSubmit={saveBrain} className="space-y-5">
              {!selected.account && <p className="text-sm font-medium">{selected.label}</p>}
              {isBYOKBrain && selected.account && (
                <div className="space-y-4">
                  <FormField label={t('API key')} htmlFor="brain-api-key">
                    <Input
                      id="brain-api-key"
                      type="password"
                      autoComplete="off"
                      placeholder={
                        selected.account.api_key_masked
                          ? `${selected.account.api_key_masked} · ${t('leave empty to keep')}`
                          : t('Paste the key for this endpoint')
                      }
                      value={apiKeyDraft}
                      onChange={(event) => setApiKeyDraft(event.target.value)}
                      disabled={busy || !isOwner || selected.account.legacy}
                    />
                  </FormField>
                  <FormField label={t('Endpoint')} htmlFor="brain-base-url">
                    <Input
                      id="brain-base-url"
                      inputMode="url"
                      placeholder="https://gateway.example.com/v1"
                      value={baseURLDraft}
                      onChange={(event) => setBaseURLDraft(event.target.value)}
                      disabled={busy || !isOwner || selected.account.legacy}
                    />
                  </FormField>
                  <p className="text-xs leading-5 text-muted-foreground">
                    {t(
                      'Changing the key or endpoint marks this brain unchecked until you verify it.'
                    )}
                  </p>
                </div>
              )}
              <AccountModelPicker
                account={selected.account}
                provider={
                  selected.cliAgent?.harness ||
                  selected.cliAgent?.provider ||
                  selected.byok?.id
                }
                value={model}
                onChange={(next) => {
                  setModel(next)
                  setReasoningEffort('')
                }}
                effort={selected.account?.provider === 'codex' && selected.account.auth_mode === 'subscription'
                  ? { value: reasoningEffort, onChange: setReasoningEffort }
                  : undefined}
                disabled={busy || !isOwner || selected.account?.legacy}
              />
              {selected.account && !selected.account.legacy && (
                // Both policies were tucked away under Team -> Agent details, so
                // finding them here is what an owner expects. They are on by
                // default; these controls exist to opt out.
                <div className="space-y-3 border-t border-border/40 pt-5">
                  <h3 className="text-sm font-medium">{t('Cadangan & pengalihan')}</h3>
                  <label className="flex cursor-pointer items-start gap-2.5">
                    <input
                      type="checkbox"
                      className="mt-0.5 h-4 w-4 rounded border-border text-primary"
                      checked={!!selected.account.allow_failover}
                      disabled={busy || !isOwner || policyBusy}
                      onChange={(event) => void togglePolicy('failover', event.target.checked)}
                    />
                    <span className="min-w-0 text-xs leading-5">
                      <span className="block font-medium text-foreground">{t('Gunakan sebagai cadangan')}</span>
                      <span className="block text-muted-foreground">
                        {t('Otak ini menjawab percakapan saat otak utama kehabisan kuota.')}
                      </span>
                    </span>
                  </label>
                  <label className="flex cursor-pointer items-start gap-2.5">
                    <input
                      type="checkbox"
                      className="mt-0.5 h-4 w-4 rounded border-border text-primary"
                      checked={!!selected.account.allow_model_fallback}
                      disabled={busy || !isOwner || policyBusy || (needsExplicitFallback && !selected.account.fallback_model_id)}
                      onChange={(event) => void togglePolicy('model-fallback', event.target.checked)}
                    />
                    <span className="min-w-0 text-xs leading-5">
                      <span className="block font-medium text-foreground">{t('Ganti model otomatis')}</span>
                      <span className="block text-muted-foreground">
                        {needsExplicitFallback
                          ? t('Pakai model cadangan di bawah saat model pilihan kena batas. Pilih modelnya dulu.')
                          : t('Pakai model lain di otak ini saat model pilihan kena batas.')}
                      </span>
                    </span>
                  </label>
                  {needsExplicitFallback && (
                    // Nothing can be inferred from a usage list here, so the owner
                    // names the backup model. Choosing one automatically would
                    // guess, and a guess can bill a paid model nobody asked for.
                    <div className="pl-6">
                      <AccountModelPicker
                        account={selected.account}
                        provider={selected.byok?.id || selected.account.provider}
                        value={fallbackModelDraft}
                        onChange={(value) => void setFallbackModel(value)}
                        disabled={busy || !isOwner || policyBusy}
                        label={t('Model cadangan')}
                        autoOption={null}
                        clearable
                      />
                    </div>
                  )}
                </div>
              )}
              {drawerError && !reconnectSessionId && (
                <p role="alert" className="whitespace-pre-wrap break-words text-sm leading-6 text-destructive">
                  {friendlyAccountText(drawerError)}
                </p>
              )}
              {drawerNotice && (
                <p role="status" className="text-sm text-muted-foreground">
                  {drawerNotice}
                </p>
              )}
              {isOwner && !selected.account?.legacy && (
                <button className="action-primary" disabled={busy || !dirty}>
                  {t(busy ? 'Saving…' : 'Save changes')}
                </button>
              )}
            </form>

            {selected.account && (
              <AccountUsageDetails key={selected.id} account={selected.account} />
            )}

            {isOwner && (
              <div className="border-t border-border/40 pt-5">
                <button
                  type="button"
                  className="min-h-11 text-sm text-muted-foreground hover:text-destructive"
                  disabled={busy || checking}
                  onClick={() => setDisconnectOpen(true)}
                >
                  {t('Disconnect brain')}
                </button>
              </div>
            )}
          </div>
        )}
      </SlideDrawer>

      <ActionDialog
        open={activeTab === 'brain' && disconnectOpen}
        onClose={() => {
          if (!busy) {
            setDisconnectOpen(false)
            setDisconnectBusy(false)
            setDrawerError('')
          }
        }}
        title={t('Disconnect brain')}
        busy={busy}
      >
        <div className="space-y-4">
          <p className="text-sm leading-6 text-muted-foreground">
            {t(
              'Disconnect this AI brain? Saved conversations and work will be preserved.'
            )}
          </p>
          <p className="break-all text-sm font-medium">
            {selected?.account?.email || selected?.label}
          </p>
          {drawerError && (
            <p role="alert" className="whitespace-pre-wrap break-words text-sm leading-6 text-destructive">
              {friendlyAccountText(drawerError)}
            </p>
          )}
          {disconnectBusy && (
            <p className="text-sm text-muted-foreground">
              {t(
                'Active sessions will finish their current step before stopping. Data will not be lost.'
              )}
            </p>
          )}
          <div className="flex justify-end gap-2">
            <button
              type="button"
              className="action-secondary"
              disabled={busy}
              onClick={() => {
                setDisconnectOpen(false)
                setDisconnectBusy(false)
                setDrawerError('')
              }}
            >
              {t('Cancel')}
            </button>
            {disconnectBusy ? (
              <button
                type="button"
                className="action-destructive"
                disabled={busy}
                onClick={() => void disconnect(true)}
              >
                {t(busy ? 'Saving…' : 'Disconnect anyway')}
              </button>
            ) : (
              <button
                type="button"
                className="action-primary"
                disabled={busy}
                onClick={() => void disconnect()}
              >
                {t(busy ? 'Saving…' : 'Disconnect brain')}
              </button>
            )}
          </div>
        </div>
      </ActionDialog>

      <ActionDialog
        open={activeTab === 'brain' && !!projectPickerBrain}
        onClose={() => {
          if (!terminalLaunching) setProjectPickerBrain(null)
        }}
        title={t('Test AI brain')}
        busy={!!terminalLaunching}
      >
        <div className="space-y-4">
          <p className="text-sm leading-6 text-muted-foreground">
            {t('Select project workspace to test this AI brain:')}
          </p>
          <div className="rounded-lg border border-border/60 bg-muted/20 p-3 space-y-1">
            <p className="text-xs text-muted-foreground">{t('Tested AI brain:')}</p>
            <p className="text-sm font-medium text-foreground">
              {projectPickerBrain?.label || projectPickerBrain?.id}
            </p>
          </div>
          <div className="space-y-1.5">
            <label htmlFor="brain-project-select" className="text-xs font-medium text-foreground">
              {t('Project workspace')}
            </label>
            <select
              id="brain-project-select"
              className="field-control text-sm w-full"
              value={selectedProjectId}
              disabled={!!terminalLaunching}
              onChange={(e) => setSelectedProjectId(e.target.value)}
            >
              {availableProjects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} {p.name.toLowerCase() === 'cuan' ? `(${t('Primary')})` : ''}
                </option>
              ))}
            </select>
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <button
              type="button"
              className="action-secondary"
              disabled={!!terminalLaunching}
              onClick={() => setProjectPickerBrain(null)}
            >
              {t('Cancel')}
            </button>
            <button
              type="button"
              className="action-primary inline-flex items-center gap-1.5"
              disabled={!!terminalLaunching || !selectedProjectId}
              onClick={() => {
                if (projectPickerBrain && selectedProjectId) {
                  void launchTerminalForBrain(projectPickerBrain, selectedProjectId)
                }
              }}
            >
              <Play className="h-3.5 w-3.5 fill-current" />
              <span>{terminalLaunching ? t('Starting…') : t('Start terminal')}</span>
            </button>
          </div>
        </div>
      </ActionDialog>

      <AddBrainModal
        open={activeTab === 'brain' && addOpen}
        onClose={() => setAddOpen(false)}
        onBrainAdded={load}
        existingProviders={providers}
      />
    </div>
  )
}
