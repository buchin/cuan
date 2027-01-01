import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { ArrowLeft, X, LoaderCircle } from 'lucide-react'
import { useLocation, useNavigate } from 'react-router-dom'
import { useLanguage } from '../../context/LanguageContext'
import { useMediaQuery } from '../../hooks/useMediaQuery'
import { SurfaceHeader } from '../../components/layout/SurfaceHeader'
import { IconButton } from '../../components/ui/IconButton'
import { StatusDot } from '../../components/ui/StatusDot'
import { sameTaskRefreshState, tasksApi, type ActiveTerminalSession, type LiveTaskSession, type TaskRefreshState } from '../../api/tasks'
import type { Task, TaskDetail } from '../../api/types'
import { TaskWorkDetails } from '../tasks/TaskWorkDetails'
import { TerminalSessionHeader } from '../tasks/terminal/TerminalSessionHeader'
import { TerminalStopDialog } from '../tasks/terminal/TerminalStopDialog'
import { useActiveTerminals } from '../tasks/terminal/useActiveTerminals'
import {
  computeTerminalSessionStatus,
  isDedicatedTerminalSession,
  resolveTerminalAttempt,
  TerminalStatusBadge,
  useTerminalSessionControls,
} from '../tasks/terminal/terminal-session-helpers'
import { isTaskActive } from './task-progress'

const TaskTerminal = lazy(() =>
  import('../tasks/TaskTerminal').then((module) => ({ default: module.TaskTerminal })),
)

export function InboxWorkPanel({
  task,
  view,
  onBack,
  onSelectTerminal,
  onOpenDetails,
  embedded = false,
}: {
  task: Task
  view: 'details' | 'terminal'
  onBack: () => void
  onSelectTerminal?: (session: ActiveTerminalSession) => void
  onOpenDetails?: () => void
  embedded?: boolean
}) {
  const { t, language } = useLanguage()
  const id = language === 'id'
  const location = useLocation()
  const navigate = useNavigate()
  const wide = useMediaQuery('(min-width: 1600px)')
  const mobile = useMediaQuery('(max-width: 1199px)')
  const [detail, setDetail] = useState<TaskDetail | null>(null)
  const [live, setLive] = useState<LiveTaskSession | null>(null)
  const [error, setError] = useState('')
  const [runtimeError, setRuntimeError] = useState('')
  const [controls, setControls] = useState<HTMLDivElement | null>(null)
  const [expandedTitle, setExpandedTitle] = useState(false)
  const [terminalConnection, setTerminalConnection] = useState('')
  const [cancelOpen, setCancelOpen] = useState(false)

  const title =
    detail?.title || task.title || (view === 'terminal' ? 'Terminal' : id ? 'Detail tugas' : 'Task details')
  const body = useRef<HTMLDivElement>(null)
  const panel = useRef<HTMLElement>(null)
  const mounted = useRef(true)
  const requestVersion = useRef(0)
  const lastRefreshState = useRef<TaskRefreshState | null>(null)

  const { sessions: activeTerminals, refresh: refreshTerminals } = useActiveTerminals(
    view === 'terminal',
  )

  const refresh = useCallback(async () => {
    const version = ++requestVersion.current
    try {
      const [nextDetail, state] = await Promise.all([tasksApi.get(task.id), tasksApi.refreshState(task.id)])
      if (mounted.current && version === requestVersion.current) {
        setDetail(nextDetail)
        lastRefreshState.current = state
        setError('')
      }
    } catch {
      if (mounted.current && version === requestVersion.current) {
        setError(id ? 'Detail belum berhasil dimuat.' : 'Could not load task details.')
      }
    }
    if (view === 'terminal') {
      try {
        const runtime = await tasksApi.runtime(task.id)
        if (mounted.current && version === requestVersion.current) {
          setLive(runtime.live_session || null)
          setRuntimeError('')
        }
      } catch {
        if (mounted.current && version === requestVersion.current) {
          setRuntimeError(
            id ? 'Koneksi terminal belum tersedia.' : 'Terminal connection is unavailable.',
          )
        }
      }
    }
  }, [task.id, task.updated_at, task.review_state, task.latest_attempt?.id, view, id])

  const pollRefresh = useCallback(async () => {
    try {
      const state = await tasksApi.refreshState(task.id)
      if (!sameTaskRefreshState(lastRefreshState.current, state)) {
        await refresh()
      } else if (view === 'terminal') {
        const runtime = await tasksApi.runtime(task.id)
        setLive(runtime.live_session || null)
        setRuntimeError('')
      }
    } catch {
      // Keep the last saved detail and retry on the next poll.
    }
  }, [refresh, task.id, view])

  useEffect(() => {
    mounted.current = true
    void refresh()
    return () => {
      mounted.current = false
    }
  }, [refresh])

  useEffect(() => {
    if (!detail || (!isTaskActive(detail) && !detail.review_state)) return
    const interval = setInterval(() => {
      if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return
      void pollRefresh()
    }, 5000)
    const onResume = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') void pollRefresh()
    }
    document.addEventListener('visibilitychange', onResume)
    return () => {
      clearInterval(interval)
      document.removeEventListener('visibilitychange', onResume)
    }
  }, [detail?.status, detail?.latest_attempt?.status, detail?.launch?.state, detail?.review_state, pollRefresh])

  useEffect(() => {
    const trigger = document.activeElement instanceof HTMLElement ? document.activeElement : null
    panel.current?.querySelector<HTMLButtonElement>('[data-work-back]')?.focus()
    return () => {
      if (trigger?.isConnected) trigger.focus({ preventScroll: true })
    }
  }, [])

  const isDedicatedTerminal = isDedicatedTerminalSession(detail, detail?.latest_attempt)
  const attempt = resolveTerminalAttempt(detail, 'latest', isDedicatedTerminal)
  const {
    active,
    isStoppedOrCancelled,
    showStatusBadge,
    statusLabel,
    dotVariant,
    badgeClassName,
  } = computeTerminalSessionStatus({
    detail,
    attempt,
    isDedicatedTerminal,
    terminalConnection,
    hasLiveSession: Boolean(live),
    language,
  })

  const {
    assistantName,
    targetProjId,
    activeBrain,
    terminalNonce,
    rotatingBrain,
    brainAccounts,
    brainLoading,
    handleRotateBrain,
    loadBrains,
  } = useTerminalSessionControls({
    taskId: task.id,
    detail,
    isDedicatedTerminal,
    active,
    language,
    onRefresh: refresh,
    onError: setError,
  })

  const handleSwitchTerminal = useCallback(
    (session: ActiveTerminalSession) => {
      if (!session.task_id || session.task_id === task.id) return
      if (onSelectTerminal) {
        onSelectTerminal(session)
        return
      }
      const query = new URLSearchParams(location.search)
      query.set('work', session.task_id)
      query.set('work_view', 'terminal')
      navigate({ pathname: location.pathname, search: query.toString() }, { replace: true, state: location.state })
    },
    [task.id, onSelectTerminal, location.search, location.pathname, location.state, navigate],
  )

  return (
    <aside
      ref={panel}
      aria-label={view === 'terminal' ? 'Terminal' : id ? 'Detail tugas' : 'Task details'}
      role={!embedded && mobile ? 'dialog' : undefined}
      aria-modal={!embedded && mobile ? true : undefined}
      data-testid={embedded ? 'inbox-inline-terminal' : 'inbox-work-panel'}
      data-work-view={view}
      onKeyDown={(event) => {
        if (embedded) return
        if (event.key === 'Escape') {
          event.preventDefault()
          onBack()
        }
        if (mobile && event.key === 'Tab') {
          const focusable = Array.from(
            event.currentTarget.querySelectorAll<HTMLElement>(
              'button:not(:disabled),a[href],textarea,input,[tabindex="0"],summary',
            ),
          ).filter((node) => node.getClientRects().length)
          const first = focusable[0]
          const last = focusable[focusable.length - 1]
          if (event.shiftKey && document.activeElement === first) {
            event.preventDefault()
            last?.focus()
          } else if (!event.shiftKey && document.activeElement === last) {
            event.preventDefault()
            first?.focus()
          }
        }
      }}
      className={
        embedded
          ? 'flex min-h-0 min-w-0 flex-1 flex-col bg-background overflow-hidden'
          : 'fixed inset-0 z-50 flex min-h-0 min-w-0 flex-col bg-background min-[1200px]:relative min-[1200px]:inset-auto min-[1200px]:z-auto min-[1200px]:h-full min-[1200px]:flex-1 min-[1600px]:w-[clamp(520px,38vw,760px)] min-[1600px]:flex-none min-[1600px]:border-l'
      }
    >
      {view === 'terminal' ? (
        <>
          <TerminalSessionHeader
            taskId={task.id}
            title={title}
            branchName={detail?.branch_name}
            assistantName={detail ? assistantName : undefined}
            activeBrain={activeBrain}
            isDedicatedTerminal={isDedicatedTerminal}
            isStoppedOrCancelled={isStoppedOrCancelled}
            active={active}
            activeTerminals={activeTerminals}
            onSelectTerminal={handleSwitchTerminal}
            onRefreshTerminals={() => void refreshTerminals()}
            leading={
              !embedded && !wide ? (
                <button
                  type="button"
                  data-work-back
                  onClick={onBack}
                  className="icon-action shrink-0 -ml-1 text-muted-foreground hover:text-foreground cursor-pointer"
                  aria-label={id ? 'Kembali ke percakapan' : 'Back to conversation'}
                  title={id ? 'Kembali ke percakapan' : 'Back to conversation'}
                >
                  <ArrowLeft className="h-4 w-4" />
                </button>
              ) : null
            }
            trailing={
              !embedded && wide ? (
                <button
                  type="button"
                  data-work-back
                  onClick={onBack}
                  className="icon-action h-8 w-8 rounded-md shrink-0 text-muted-foreground hover:text-foreground hover:bg-muted/40 cursor-pointer"
                  aria-label={id ? 'Tutup detail' : 'Close details'}
                  title={id ? 'Tutup detail' : 'Close details'}
                >
                  <X className="h-4 w-4" />
                </button>
              ) : null
            }
            statusDot={
              detail ? (
                <StatusDot
                  status={dotVariant}
                  pulse={active || dotVariant === 'review'}
                  size="xs"
                  label={statusLabel}
                />
              ) : null
            }
            statusBadge={
              detail ? (
                <TerminalStatusBadge
                  statusLabel={statusLabel}
                  dotVariant={dotVariant}
                  badgeClassName={badgeClassName}
                  terminalConnection={terminalConnection}
                  visible={showStatusBadge}
                />
              ) : null
            }
            canRotateBrain={Boolean(isDedicatedTerminal && targetProjId)}
            rotatingBrain={rotatingBrain}
            brainAccounts={brainAccounts}
            brainLoading={brainLoading}
            onLoadBrains={() => void loadBrains()}
            onSelectBrain={(accountId) => void handleRotateBrain(accountId, { handoff: true })}
            onRotateBrain={() => void handleRotateBrain(undefined, { handoff: true })}
            onStopSession={() => setCancelOpen(true)}
            onOpenDetail={onOpenDetails}
            controlsRef={setControls}
            titleDataWorkAttr
            t={t}
            language={language}
          />
          {error && (
            <p role="alert" className="px-4 py-3 text-sm text-muted-foreground">
              {error}
              <button className="ml-2 min-h-11 underline" onClick={() => void refresh()}>
                {id ? 'Coba lagi' : 'Try again'}
              </button>
            </p>
          )}
          {runtimeError && (
            <p role="status" className="px-4 py-2 text-xs text-muted-foreground">
              {runtimeError}
            </p>
          )}
          <div className="min-h-0 flex-1 overflow-hidden" data-work-terminal>
            {detail && attempt ? (
              <Suspense
                fallback={
                  <div
                    role="status"
                    aria-label={id ? 'Menyiapkan terminal…' : 'Preparing terminal…'}
                    className="flex h-full items-center justify-center gap-2 text-xs text-muted-foreground"
                  >
                    <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden />
                    <span>{id ? 'Menyiapkan terminal…' : 'Preparing terminal…'}</span>
                  </div>
                }
              >
                <TaskTerminal
                  key={detail.id}
                  reconnectNonce={terminalNonce}
                  taskId={detail.id}
                  task={detail}
                  attempt={attempt}
                  live={isDedicatedTerminal || live?.attempt_id === attempt.id ? live : null}
                  controlsTarget={controls}
                  onRefresh={() => void refresh()}
                  onBack={onBack}
                  onConnectionChange={setTerminalConnection}
                  isDedicatedTerminal={isDedicatedTerminal}
                  onOpenDetail={onOpenDetails}
                  hideStatus
                />
              </Suspense>
            ) : (
              <p role="status" className="p-4 text-sm text-muted-foreground">
                {detail ? (id ? 'Belum ada sesi terminal.' : 'No terminal session yet.') : id ? 'Memuat…' : 'Loading…'}
              </p>
            )}
          </div>
          <TerminalStopDialog
            open={cancelOpen}
            taskId={task.id}
            onClose={() => setCancelOpen(false)}
            onStopped={refresh}
            t={t}
          />
        </>
      ) : (
        <>
          <SurfaceHeader
            title={
              <button
                type="button"
                data-work-title
                title={title}
                aria-expanded={expandedTitle}
                onClick={() => setExpandedTitle((value) => !value)}
                className={`min-h-11 w-full whitespace-normal text-left leading-5 ${expandedTitle ? '' : 'line-clamp-2'}`}
              >
                {title}
              </button>
            }
            leading={
              <div className="flex items-center gap-2">
                {!wide && (
                  <IconButton
                    data-work-back
                    label={id ? 'Kembali ke percakapan' : 'Back to conversation'}
                    onClick={onBack}
                  >
                    <ArrowLeft />
                  </IconButton>
                )}
              </div>
            }
            actions={
              <div className="flex shrink-0 items-center gap-1">
                {wide && (
                  <IconButton
                    data-work-back
                    label={id ? 'Tutup detail' : 'Close details'}
                    onClick={onBack}
                  >
                    <X />
                  </IconButton>
                )}
              </div>
            }
          />
          {error && (
            <p role="alert" className="px-4 py-3 text-sm text-muted-foreground">
              {error}
              <button className="ml-2 min-h-11 underline" onClick={() => void refresh()}>
                {id ? 'Coba lagi' : 'Try again'}
              </button>
            </p>
          )}
          <div ref={body} className="relative min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-6" data-work-scroll>
            {detail ? (
              <TaskWorkDetails task={detail} scrollRef={body} />
            ) : (
              !error && <p role="status" className="text-sm text-muted-foreground">{id ? 'Memuat…' : 'Loading…'}</p>
            )}
          </div>
        </>
      )}
    </aside>
  )
}
