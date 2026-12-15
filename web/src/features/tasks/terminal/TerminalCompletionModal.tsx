import { AlertCircle, ArrowLeft, CheckCircle2, ExternalLink, FileText, Terminal, XCircle } from 'lucide-react'
import type { TaskAttempt, TaskDetail } from '../../../api/types'
import { ChatMarkdown } from '../../inbox/ChatMarkdown'
import { relativeTime, taskConversationSummary } from '../task-ui'

export interface TerminalCompletionModalProps {
  task?: TaskDetail | null
  attempt?: TaskAttempt | null
  language: string
  onBack?: () => void
  onViewLogs: () => void
  onOpenDetail?: () => void
}

type CompletionTone = 'done' | 'review' | 'cancelled' | 'stopped'

export function extractTerminalSessionSummary(
  task: TaskDetail | null | undefined,
  attempt: TaskAttempt | null | undefined,
  language: string,
): { tone: CompletionTone; statusLabel: string; summary: string } {
  const id = language === 'id'
  const taskStatus = task?.status as string | undefined
  const attemptStatus = attempt?.status

  const tone: CompletionTone =
    taskStatus === 'cancelled' || taskStatus === 'canceled' || attemptStatus === 'canceled'
      ? 'cancelled'
      : attemptStatus === 'failed' || attemptStatus === 'interrupted' || taskStatus === 'blocked'
        ? 'stopped'
        : taskStatus === 'review'
          ? 'review'
          : 'done'

  const statusLabel =
    tone === 'cancelled'
      ? id
        ? 'Sesi dibatalkan'
        : 'Session cancelled'
      : tone === 'stopped'
        ? id
          ? 'Sesi berhenti'
          : 'Session stopped'
        : tone === 'review'
          ? id
            ? 'Siap ditinjau'
            : 'Ready for review'
          : id
            ? 'Pekerjaan selesai'
            : 'Work completed'

  let summary = task ? taskConversationSummary(task).trim() : ''

  if (!summary && task?.activities?.length) {
    const reports = task.activities.filter(
      (a) =>
        (!attempt?.id || !a.attempt_id || a.attempt_id === attempt.id) &&
        (a.activity_type === 'agent_report' || a.activity_type === 'status_change') &&
        ['done', 'review', 'blocked'].includes(a.new_status || ''),
    )
    const latest = [...reports].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))[0]
    const match = latest?.message.match(/## Work summary\n([\s\S]*?)(?:\n\n## Verification|$)/)
    if (match?.[1]) {
      summary = match[1].trim()
    }
  }

  if (!summary && attempt?.error_message?.trim()) {
    summary = attempt.error_message.trim()
  }

  if (!summary) {
    summary =
      tone === 'cancelled'
        ? id
          ? 'Sesi terminal ini telah dibatalkan.'
          : 'This terminal session was cancelled.'
        : tone === 'stopped'
          ? id
            ? 'Sesi terminal berhenti sebelum selesai. Anda dapat memeriksa log terminal untuk melihat detailnya.'
            : 'This terminal session stopped before finishing. You can check the terminal logs for details.'
          : id
            ? 'Sesi pekerjaan telah selesai. Anda dapat kembali ke percakapan atau melihat log terminal jika diperlukan.'
            : 'This work session has finished. You can return to the conversation or view the terminal logs if needed.'
  }

  return { tone, statusLabel, summary }
}

export function TerminalCompletionModal({
  task,
  attempt,
  language,
  onBack,
  onViewLogs,
  onOpenDetail,
}: TerminalCompletionModalProps) {
  const id = language === 'id'
  const { tone, statusLabel, summary } = extractTerminalSessionSummary(task, attempt, language)
  const finishedAt = task?.completed_at || attempt?.finished_at || task?.updated_at
  const handleBack = onBack ?? (() => window.history.back())

  const StatusIcon =
    tone === 'cancelled' ? XCircle : tone === 'stopped' ? AlertCircle : CheckCircle2
  const iconClass =
    tone === 'cancelled'
      ? 'text-muted-foreground'
      : tone === 'stopped'
        ? 'text-amber-500'
        : 'text-emerald-500'

  return (
    <div
      data-testid="terminal-completion-overlay"
      className="absolute inset-0 z-30 flex items-center justify-center bg-black/55 backdrop-blur-md p-4 sm:p-6 animate-in fade-in duration-200"
    >
      <div
        role="region"
        aria-label={statusLabel}
        data-testid="terminal-completion-modal"
        className="w-full max-w-lg rounded-2xl border border-border/60 bg-card/95 text-card-foreground shadow-2xl backdrop-blur-xl p-5 sm:p-6 space-y-4"
      >
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
            <span className="inline-flex items-center gap-1.5 font-medium text-foreground/90">
              <StatusIcon className={`h-4 w-4 shrink-0 ${iconClass}`} aria-hidden />
              <span>{statusLabel}</span>
            </span>
            {finishedAt && (
              <time dateTime={finishedAt} className="shrink-0">
                {relativeTime(finishedAt)}
              </time>
            )}
          </div>
          {task?.title && (
            <h2 className="text-base sm:text-lg font-semibold leading-snug text-foreground line-clamp-2">
              {task.title}
            </h2>
          )}
        </div>

        <div
          data-testid="terminal-completion-summary"
          className="max-h-[40vh] overflow-y-auto pr-1 text-sm leading-relaxed text-foreground/90"
        >
          <ChatMarkdown content={summary} />
        </div>

        <div className="flex flex-wrap items-center gap-2 pt-1">
          <button
            type="button"
            data-testid="terminal-completion-back"
            onClick={handleBack}
            className="action-primary inline-flex min-h-10 items-center justify-center gap-1.5 whitespace-nowrap px-4 text-sm font-medium"
          >
            <ArrowLeft className="h-4 w-4 shrink-0" aria-hidden />
            <span>{id ? 'Kembali' : 'Back'}</span>
          </button>

          <button
            type="button"
            data-testid="terminal-completion-view-logs"
            onClick={onViewLogs}
            className="action-secondary inline-flex min-h-10 items-center justify-center gap-1.5 whitespace-nowrap px-3.5 text-sm font-medium"
          >
            <Terminal className="h-4 w-4 shrink-0" aria-hidden />
            <span>{id ? 'Lihat Log Terminal' : 'View terminal logs'}</span>
          </button>

          {onOpenDetail && (
            <button
              type="button"
              data-testid="terminal-completion-open-detail"
              onClick={onOpenDetail}
              className="inline-flex min-h-10 items-center justify-center gap-1.5 whitespace-nowrap rounded-lg px-3 text-sm font-medium text-muted-foreground hover:bg-accent hover:text-foreground transition-colors cursor-pointer"
            >
              <FileText className="h-4 w-4 shrink-0" aria-hidden />
              <span>{id ? 'Lihat Detail' : 'View details'}</span>
            </button>
          )}

          {task?.pr_url && (
            <a
              href={task.pr_url}
              target="_blank"
              rel="noreferrer"
              data-testid="terminal-completion-pr-link"
              className="inline-flex min-h-10 items-center justify-center gap-1.5 whitespace-nowrap rounded-lg px-3 text-sm font-medium text-muted-foreground hover:bg-accent hover:text-foreground transition-colors"
            >
              <ExternalLink className="h-4 w-4 shrink-0" aria-hidden />
              <span>{id ? 'Lihat PR' : 'View PR'}</span>
            </a>
          )}
        </div>
      </div>
    </div>
  )
}
