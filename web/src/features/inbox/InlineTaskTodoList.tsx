import { useMemo } from 'react'
import { ChevronRight } from 'lucide-react'
import type { Task } from '../../api/types'
import { useLanguage } from '../../context/LanguageContext'
import { cn } from '../../lib/utils'
import { workDisplayStatus, workStatus } from '../tasks/task-ui'
import { TaskStatusIcon, resolveActiveBannerSubtitle } from './ComposerTasks'
import { sortComposerTasks } from './composer-tasks-order'

export interface InlineTaskTodoListProps {
  tasks: Task[]
  onDetails: (task: Task) => void
  className?: string
}

export function InlineTaskTodoList({
  tasks,
  onDetails,
  className,
}: InlineTaskTodoListProps) {
  const { language } = useLanguage()
  const isID = language === 'id'
  const ordered = useMemo(() => sortComposerTasks(tasks), [tasks])

  if (ordered.length === 0) return null

  const doneCount = ordered.filter((task) => {
    const work = workStatus(task)
    const display = workDisplayStatus(task)
    return display === 'Completed' || work === 'Answered'
  }).length

  return (
    <div
      data-testid="inline-task-todo-list"
      className={cn(
        'mt-2.5 pt-2.5 border-t border-border/25 space-y-1.5',
        className,
      )}
    >
      <div className="flex items-center justify-between gap-2 px-0.5 text-[11px] font-medium text-muted-foreground">
        <span>{isID ? 'Daftar kerja' : 'Work list'}</span>
        {ordered.length > 1 && (
          <span className="tabular-nums font-normal">
            {isID
              ? `${doneCount} dari ${ordered.length} selesai`
              : `${doneCount} of ${ordered.length} done`}
          </span>
        )}
      </div>

      <ul className="divide-y divide-border/15">
        {ordered.map((task) => {
          const work = workStatus(task)
          const display = workDisplayStatus(task)
          const isDone = display === 'Completed' || work === 'Answered'
          const progressText = isDone
            ? isID
              ? 'Selesai'
              : 'Done'
            : resolveActiveBannerSubtitle(task, isID)

          return (
            <li key={task.id}>
              <button
                type="button"
                data-testid={`inline-todo-item-${task.id}`}
                onClick={() => onDetails(task)}
                className="group w-full flex items-start gap-2.5 rounded-lg px-1.5 py-2 -mx-1.5 text-left transition-colors hover:bg-muted/35 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring cursor-pointer"
              >
                <span className="mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center">
                  <TaskStatusIcon task={task} size="sm" />
                </span>
                <span className="min-w-0 flex-1 space-y-0.5">
                  <span
                    className={cn(
                      'block text-[13px] leading-snug break-words',
                      isDone
                        ? 'text-muted-foreground line-through decoration-muted-foreground/50'
                        : 'font-medium text-foreground',
                    )}
                  >
                    {task.title}
                  </span>
                  {progressText && (
                    <span className="block text-[11.5px] leading-relaxed text-muted-foreground">
                      {progressText}
                    </span>
                  )}
                </span>
                <span className="shrink-0 flex items-center gap-1 pt-0.5">
                  {task.project_name && (
                    <span className="text-[11px] text-muted-foreground/80">
                      {task.project_name}
                    </span>
                  )}
                  <ChevronRight
                    aria-hidden="true"
                    className="h-3.5 w-3.5 text-muted-foreground/45 opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
                  />
                </span>
              </button>
            </li>
          )
        })}
      </ul>
    </div>
  )
}
