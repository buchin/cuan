import { useCallback, useEffect, useRef, useState } from 'react'
import { accountsApi, type ProviderAccount } from '../../../api/accounts'
import { agentsApi } from '../../../api/agents'
import { projectsApi } from '../../../api/projects'
import { tasksApi } from '../../../api/tasks'
import type { TaskAttempt, TaskDetail } from '../../../api/types'
import { StatusDot, type StatusDotVariant } from '../../../components/ui/StatusDot'
import { Badge } from '../../../components/ui/badge'
import { cn } from '../../../lib/utils'
import { activePhaseDotStatus, attemptLabel, workDisplayStatus, workStatus, workStatusBadgeClass } from '../task-ui'

export interface UpstreamStatusInfo {
  sync_status?: string
  upstream?: string
  branch?: string
  behind_count?: number
  ahead_count?: number
  status_summary?: string
}

export interface ActiveBrainInfo {
  account_id?: string
  account_label?: string
  model_id?: string
  provider?: string
}

export function isDedicatedTerminalSession(
  detail?: Pick<TaskDetail, 'title'> | null,
  attempt?: Pick<TaskAttempt, 'runner_id'> | null,
): boolean {
  return Boolean(
    detail?.title?.startsWith('Terminal ') ||
      detail?.title?.startsWith('Terminal·') ||
      detail?.title?.startsWith('Terminal:') ||
      detail?.title?.startsWith('Terminal-') ||
      detail?.title?.includes('Terminal ·') ||
      attempt?.runner_id === 'local_terminal',
  )
}

export function resolveTerminalAttempt(
  detail: TaskDetail | null | undefined,
  sessionId: string,
  isDedicatedTerminal: boolean,
): TaskAttempt | undefined {
  const resolved =
    sessionId === 'latest'
      ? detail?.latest_attempt || detail?.attempts?.[0]
      : detail?.attempts?.find((a) => a.id === sessionId)
  if (resolved) return resolved
  if (isDedicatedTerminal && detail) {
    return {
      id: 'terminal-' + detail.id,
      task_id: detail.id,
      runner_id: 'local_terminal',
      agent_name: detail.assignee_id || 'local_terminal',
      status: 'running',
      attempt_number: 1,
      created_at: detail.created_at || new Date().toISOString(),
    }
  }
  return undefined
}

export function computeTerminalSessionStatus({
  detail,
  attempt,
  isDedicatedTerminal,
  terminalConnection,
  hasLiveSession = false,
  answer = false,
  latest = true,
  language,
}: {
  detail?: TaskDetail | null
  attempt?: TaskAttempt | null
  isDedicatedTerminal: boolean
  terminalConnection: string
  hasLiveSession?: boolean
  answer?: boolean
  latest?: boolean
  language: string
}) {
  // "streaming" can be a log poller or a retry. Only a PTY handshake
  // or a task-scoped runtime response can override stale task/attempt state.
  const liveTerminal = hasLiveSession || terminalConnection === 'connected'
  const isTerminalSessionCancelled = Boolean(
    isDedicatedTerminal
      ? !liveTerminal &&
          (['disconnected', 'saved', 'error'].includes(terminalConnection) ||
            (attempt &&
              ['canceled', 'cancelled', 'failed', 'succeeded', 'interrupted'].includes(
                attempt.status,
              )) ||
            (detail && ['cancelled', 'canceled', 'blocked', 'done'].includes(detail.status)))
      : (attempt &&
          ['canceled', 'cancelled', 'failed', 'succeeded', 'interrupted'].includes(
            attempt.status,
          )) ||
          (detail && ['cancelled', 'done'].includes(detail.status)),
  )
  const active = Boolean(
    !isTerminalSessionCancelled &&
      (isDedicatedTerminal ||
        (attempt && ['running', 'queued'].includes(attempt.status))),
  )
  const status = detail ? workStatus(detail) : 'Queued'
  const isWorking = status === 'Working'
  const isConnected =
    isDedicatedTerminal ? liveTerminal : terminalConnection === 'connected' || terminalConnection === 'streaming'
  const isConnecting =
    (terminalConnection === 'connecting' || terminalConnection === 'loading') &&
    !isConnected
  const isStoppedOrCancelled = isDedicatedTerminal
    ? isTerminalSessionCancelled
    : isTerminalSessionCancelled ||
      attempt?.status === 'canceled' ||
      (detail?.status as string) === 'cancelled'

  const statusLabel = isDedicatedTerminal
    ? isStoppedOrCancelled
      ? language === 'id'
        ? 'Sesi dihentikan'
        : 'Session stopped'
      : isConnected
        ? language === 'id'
          ? 'Berjalan'
          : 'Live'
        : language === 'id'
          ? 'Menghubungkan…'
          : 'Connecting…'
    : answer
      ? 'Answered'
      : !latest && attempt
        ? attemptLabel(attempt)
        : isWorking
          ? language === 'id'
            ? 'Berjalan'
            : 'Live'
          : status

  const displayStatus = detail ? workDisplayStatus(detail) : status
  const dotVariant: StatusDotVariant = isDedicatedTerminal
    ? isStoppedOrCancelled
      ? 'neutral'
      : isConnected
        ? 'healthy'
        : isConnecting
          ? 'warning'
          : 'neutral'
    : isWorking
      ? activePhaseDotStatus(displayStatus)
      : status === 'Completed' || status === 'Answered'
        ? 'success'
        : status === 'Needs attention'
          ? 'exception'
          : status === 'Queued'
            ? 'warning'
            : status === 'Ready for review'
              ? 'review'
              : 'neutral'

  const badgeClassName = isDedicatedTerminal
    ? isConnected && !isStoppedOrCancelled
      ? 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
      : isConnecting
        ? 'bg-amber-500/10 text-amber-600 dark:text-amber-400'
        : 'bg-muted/80 text-muted-foreground'
    : workStatusBadgeClass(status)

  const isNormalRunning = isDedicatedTerminal
    ? !isStoppedOrCancelled && isConnected
    : !isStoppedOrCancelled && !answer && latest && isWorking
  const showStatusBadge = !isNormalRunning

  return {
    isTerminalSessionCancelled,
    active,
    status,
    isWorking,
    isConnected,
    isConnecting,
    isStoppedOrCancelled,
    showStatusBadge,
    statusLabel,
    dotVariant,
    badgeClassName,
  }
}

export function TerminalStatusBadge({
  statusLabel,
  dotVariant,
  badgeClassName,
  terminalConnection,
  visible = true,
}: {
  statusLabel: string
  dotVariant: StatusDotVariant
  badgeClassName: string
  terminalConnection?: string
  visible?: boolean
}) {
  if (!visible) return null
  return (
    <Badge
      data-terminal-status-badge
      className={cn(
        'shrink-0 gap-1 sm:gap-1.5 px-2 sm:px-2.5 py-0.5 text-[11px] sm:text-xs font-semibold',
        badgeClassName,
      )}
      title={terminalConnection ? `${statusLabel} (${terminalConnection})` : statusLabel}
    >
      <StatusDot status={dotVariant} size="sm" aria-hidden />
      <span className="truncate max-w-[70px] min-[380px]:max-w-[100px] min-[440px]:max-w-none">
        {statusLabel}
      </span>
    </Badge>
  )
}

/** Shared agent identity, active brain, and brain-rotation state for terminal views. */
export function useTerminalSessionControls({
  taskId,
  detail,
  isDedicatedTerminal,
  active,
  language,
  onAttemptCreated,
  onRefresh,
  onError,
}: {
  taskId: string
  detail: TaskDetail | null
  isDedicatedTerminal: boolean
  active: boolean
  language: string
  onAttemptCreated?: (attemptId: string) => void
  onRefresh: () => Promise<void> | void
  onError: (message: string) => void
}) {
  const [assistantName, setAssistantName] = useState('@cuan')
  const [upstreamStatus, setUpstreamStatus] = useState<UpstreamStatusInfo | null>(null)
  const [activeBrain, setActiveBrain] = useState<ActiveBrainInfo | null>(null)
  const [terminalNonce, setTerminalNonce] = useState(0)
  const [rotatingBrain, setRotatingBrain] = useState(false)
  const [brainAccounts, setBrainAccounts] = useState<ProviderAccount[]>([])
  const [brainLoading, setBrainLoading] = useState(false)
  const [upstreamLoading, setUpstreamLoading] = useState(false)

  useEffect(() => {
    let alive = true
    agentsApi
      .list()
      .then((list) => {
        const assistant = list.find((a) => a.id === 'agent_cuan')
        if (alive && assistant) setAssistantName(assistant.name)
      })
      .catch(() => {})
    return () => {
      alive = false
    }
  }, [])

  const targetProjId = detail?.project_id || detail?.project_ids?.[0]

  const loadUpstreamStatus = useCallback(
    async (fetchRemote = false) => {
      if (!targetProjId) return
      setUpstreamLoading(true)
      try {
        const res = await projectsApi.getTerminalStatus(targetProjId, fetchRemote, taskId)
        if (res?.upstream) {
          setUpstreamStatus(res.upstream)
        }
        setActiveBrain(res?.brain || null)
      } catch {
        // Keep prior brain/upstream state on transient errors
      } finally {
        setUpstreamLoading(false)
      }
    },
    [targetProjId, taskId],
  )

  const upstreamFetchedKeyRef = useRef<string>('')
  useEffect(() => {
    if (!isDedicatedTerminal || !targetProjId) return
    const key = `${targetProjId}:${active ? '1' : '0'}`
    if (upstreamFetchedKeyRef.current !== key) {
      upstreamFetchedKeyRef.current = key
      void loadUpstreamStatus(false)
    }
  }, [isDedicatedTerminal, targetProjId, active, loadUpstreamStatus])

  const handleRotateBrain = useCallback(
    async (accountId?: string, opts?: { handoff?: boolean }) => {
      if (!targetProjId || rotatingBrain) return
      setRotatingBrain(true)
      onError('')
      try {
        // Handoff (default from the brain menu): the replacement session
        // opens in the same workdir/branch with a server-assembled summary
        // of the outgoing session as its first prompt.
        const rotated = await projectsApi.rotateTerminalBrain(targetProjId, accountId, {
          handoff: opts?.handoff ?? true,
          taskId,
        })
        setActiveBrain({
          account_id: rotated.account_id,
          account_label: rotated.account_label,
          model_id: rotated.model_id,
          provider: rotated.provider,
        })
        if (
          detail?.status === 'done' ||
          (detail?.status as string) === 'cancelled' ||
          (detail?.status as string) === 'canceled'
        ) {
          await tasksApi.updateStatus(taskId, 'todo')
        }
        if (!active) {
          const runRes = await tasksApi.runAgent(taskId, {
            request_id: crypto.randomUUID(),
            agent_id: detail?.assignee_id || 'default',
            runner_id: 'local_terminal',
            account_id: rotated.account_id,
          })
          if (runRes.attempt?.id) {
            onAttemptCreated?.(runRes.attempt.id)
          }
        }
        setTerminalNonce((n) => n + 1)
        await onRefresh()
      } catch (e) {
        onError(
          e instanceof Error
            ? e.message
            : language === 'id'
              ? 'Tidak ada brain lain yang tersedia saat ini.'
              : 'No other healthy brain is available right now.',
        )
      } finally {
        setRotatingBrain(false)
      }
    },
    [
      targetProjId,
      rotatingBrain,
      detail?.status,
      detail?.assignee_id,
      taskId,
      active,
      onAttemptCreated,
      onRefresh,
      onError,
      language,
    ],
  )

  const loadBrains = useCallback(async () => {
    if (brainLoading) return
    setBrainLoading(true)
    try {
      const [accounts] = await Promise.all([
        accountsApi.list(true),
        isDedicatedTerminal && targetProjId ? loadUpstreamStatus(false) : Promise.resolve(),
      ])
      setBrainAccounts(accounts)
    } catch {
      setBrainAccounts([])
    } finally {
      setBrainLoading(false)
    }
  }, [brainLoading, isDedicatedTerminal, targetProjId, loadUpstreamStatus])

  return {
    assistantName,
    targetProjId,
    upstreamStatus,
    upstreamLoading,
    activeBrain,
    terminalNonce,
    setTerminalNonce,
    rotatingBrain,
    brainAccounts,
    brainLoading,
    loadUpstreamStatus,
    handleRotateBrain,
    loadBrains,
  }
}
