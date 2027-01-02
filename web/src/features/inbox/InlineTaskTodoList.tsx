import { useMemo, useState, type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import type { Task } from '../../api/types'
import { useLanguage } from '../../context/LanguageContext'
import { cn } from '../../lib/utils'
import { workDisplayStatus, workStatus } from '../tasks/task-ui'
import { TaskStatusIcon, resolveActiveBannerSubtitle } from './ComposerTasks'

export interface InlineTaskTodoListProps {
  tasks: Task[]
  onDetails: (task: Task) => void
  onResume?: (task: Task) => void | Promise<void>
  footer?: ReactNode
  joined?: boolean
  className?: string
}

export function InlineTaskTodoList({
  tasks,
  onDetails,
  onResume,
  footer,
  joined,
  className,
}: InlineTaskTodoListProps) {
  const { language } = useLanguage()
  const isID = language === 'id'
  const [resumingId, setResumingId] = useState<string | null>(null)
  const ordered = useMemo(() => {
    return [...tasks].sort((a, b) => {
      const aTime = a.created_at ? new Date(a.created_at).getTime() : 0
      const bTime = b.created_at ? new Date(b.created_at).getTime() : 0
      return aTime - bTime
    })
  }, [tasks])

  if (ordered.length === 0) return null

  const isTaskDone = (task: Task) => {
    if (task.status === 'done') return true
    if (task.status === 'doing' || task.status === 'queued' || task.status === 'review' || task.status === 'blocked' || task.status === 'backlog') return false
    const work = workStatus(task)
    const display = workDisplayStatus(task)
    return display === 'Completed' || work === 'Answered'
  }

  const doneCount = ordered.filter(isTaskDone).length

  return (
    <div
      data-testid="inline-task-todo-list"
      className={cn(
        'w-full p-4 space-y-2.5 shadow-2xs',
        joined ? 'rounded-t-none rounded-b-2xl bg-[var(--wa-incoming)]' : 'rounded-2xl bg-card/90',
        className,
      )}
    >
      <div className="flex items-center justify-between gap-2 text-xs font-semibold tracking-tight text-muted-foreground">
        <span>{isID ? 'Daftar kerja' : 'Work list'}</span>
        {ordered.length > 1 && (
          <span className="tabular-nums font-normal text-[11.5px]">
            {isID
              ? `${doneCount} dari ${ordered.length} selesai`
              : `${doneCount} of ${ordered.length} done`}
          </span>
        )}
      </div>

      <ul className="divide-y divide-border/15">
        {ordered.map((task) => {
          const isDone = isTaskDone(task)
          const isBlocked =
            !isDone &&
            task.status !== 'doing' &&
            task.status !== 'review' &&
            task.status !== 'queued' &&
            (task.status === 'blocked' || workStatus(task) === 'Needs attention')
          const progressText = isDone
            ? isID
              ? 'Selesai'
              : 'Done'
            : resolveActiveBannerSubtitle(task, isID)

          return (
            <li key={task.id} className="w-[calc(100%+2rem)] -mx-4 px-4 transition-colors hover:bg-foreground/[0.03]">
              <button
                type="button"
                data-testid={`inline-todo-item-${task.id}`}
                onClick={() => onDetails(task)}
                className={cn(
                  'group w-full flex items-start gap-2.5 text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring cursor-pointer',
                  isBlocked ? 'pt-2.5 pb-1' : 'py-2.5',
                )}
              >
                <span className="mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center">
                  <TaskStatusIcon task={task} size="sm" />
                </span>
                <span className="min-w-0 flex-1 space-y-0.5">
                  <span
                    className={cn(
                      'block text-[14px] leading-snug break-words',
                      isDone
                        ? 'text-muted-foreground line-through decoration-muted-foreground/50'
                        : 'font-medium text-foreground',
                    )}
                  >
                    {task.title}
                  </span>
                  {progressText && (
                    <span className="block text-[12.5px] leading-relaxed text-muted-foreground">
                      {progressText}
                    </span>
                  )}
                </span>
                <span className="shrink-0 flex items-center gap-1.5 pt-0.5">
                  {task.project_name && (
                    <span className="rounded-full bg-muted/45 px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
                      {task.project_name}
                    </span>
                  )}
                  <ChevronRight
                    aria-hidden="true"
                    className="h-3.5 w-3.5 text-muted-foreground/50 opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
                  />
                </span>
              </button>
              {isBlocked && (
                <div className="flex items-center gap-4 pl-[26px] pb-2.5 pt-0.5">
                  {onResume && (
                    <button
                      type="button"
                      disabled={resumingId === task.id}
                      data-testid={`inline-todo-resume-${task.id}`}
                      onClick={(e) => {
                        e.stopPropagation()
                        if (resumingId === task.id) return
                        setResumingId(task.id)
                        Promise.resolve(onResume(task)).finally(() => {
                          setResumingId((cur) => (cur === task.id ? null : cur))
                        })
                      }}
                      className="text-[12.5px] font-medium text-sky-400 hover:text-sky-300 disabled:opacity-50 transition-colors cursor-pointer disabled:cursor-default"
                    >
                      {resumingId === task.id
                        ? (isID ? 'Melanjutkan…' : 'Resuming…')
                        : (isID ? 'Lanjutkan' : 'Resume')}
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid={`inline-todo-details-${task.id}`}
                    onClick={(e) => {
                      e.stopPropagation()
                      onDetails(task)
                    }}
                    className="text-[12.5px] font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
                  >
                    {isID ? 'Lihat rincian' : 'View details'}
                  </button>
                </div>
              )}
            </li>
          )
        })}
      </ul>

      {footer && (
        <div className="flex items-center justify-end pt-0.5">
          {footer}
        </div>
      )}
    </div>
  )
}
