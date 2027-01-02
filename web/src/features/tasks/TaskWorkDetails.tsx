import { useMemo, type RefObject } from 'react'
import { CheckSquare, ChevronRight, FileText, SlidersHorizontal } from 'lucide-react'
import type { TaskDetail } from '../../api/types'
import { useLanguage } from '../../context/LanguageContext'
import { ChatMarkdown } from '../inbox/ChatMarkdown'
import { TaskTimeline } from './TaskTimeline'
import { workTimeline } from './task-timeline'
import { parseTaskInstructions, relativeTime, sanitizeCompletedTaskNote } from './task-ui'

export function TaskWorkDetails({task,scrollRef}:{task:TaskDetail;scrollRef:RefObject<HTMLElement>}) {
  const {language}=useLanguage(),id=language==='id'
  const update=task.status==='done'?sanitizeCompletedTaskNote(task.summary||'',true):task.latest_progress
  const instructions=parseTaskInstructions(task.description || task.body || task.prompt || '').cleanText
  const {technical}=useMemo(()=>workTimeline(task,id),[task,id])
  const checklist=task.dod_checklist||[]
  const doneCriteria=checklist.filter((c)=>typeof c!=='string'&&!c.not_applicable&&c.completed).length
  const totalCriteria=checklist.filter((c)=>typeof c==='string'||!c.not_applicable).length
  const hasMenu=checklist.length>0||!!instructions||technical.length>0
  return <div className="space-y-5">
    {!!update?.trim()&&<p className="whitespace-pre-wrap break-words text-sm leading-relaxed text-muted-foreground">{update}</p>}
    {hasMenu&&(
      <div className="overflow-hidden rounded-2xl bg-card/90 divide-y divide-border/20" data-testid="task-detail-menu-card">
        {!!checklist.length&&(
          <details className="group">
            <summary className="flex min-h-11 cursor-pointer list-none items-center gap-3 px-4 py-2.5 text-sm font-medium text-foreground transition-colors hover:bg-foreground/[0.03] [&::-webkit-details-marker]:hidden">
              <CheckSquare className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden />
              <span className="min-w-0 flex-1">{id?'Kriteria selesai':'Acceptance criteria'}</span>
              <span className="shrink-0 tabular-nums text-xs font-normal text-muted-foreground">{id?`${doneCriteria} dari ${totalCriteria}`:`${doneCriteria} of ${totalCriteria}`}</span>
              <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground/60 transition-transform group-open:rotate-90" aria-hidden />
            </summary>
            <ul className="space-y-2.5 px-4 pb-3.5 pt-1">{checklist.map((criterion,index)=>{
              const item=typeof criterion==='string'?{text:criterion,completed:false}:criterion
              return <li key={index} className="flex items-start gap-3 text-sm leading-relaxed"><span aria-hidden className={item.not_applicable?'text-muted-foreground':item.completed?'text-[color:var(--status-success)]':'text-muted-foreground'}>{item.not_applicable?'—':item.completed?'✓':'○'}</span><div className="min-w-0 break-words"><p>{item.text}</p>{item.not_applicable&&<p className="text-xs font-medium text-muted-foreground">{id?'Tidak berlaku':'Not applicable'}</p>}{'evidence' in item&&item.evidence&&<p className="mt-1 text-xs text-muted-foreground">{String(item.evidence)}</p>}</div></li>
            })}</ul>
          </details>
        )}
        {!!instructions&&(
          <details className="group">
            <summary className="flex min-h-11 cursor-pointer list-none items-center gap-3 px-4 py-2.5 text-sm font-medium text-foreground transition-colors hover:bg-foreground/[0.03] [&::-webkit-details-marker]:hidden">
              <FileText className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden />
              <span className="min-w-0 flex-1">{id?'Permintaan awal':'Original request'}</span>
              <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground/60 transition-transform group-open:rotate-90" aria-hidden />
            </summary>
            <div className="task-prose px-4 pb-3.5 pt-1 text-sm"><ChatMarkdown content={instructions}/></div>
          </details>
        )}
        {!!technical.length&&(
          <details className="group">
            <summary className="flex min-h-11 cursor-pointer list-none items-center gap-3 px-4 py-2.5 text-sm font-medium text-foreground transition-colors hover:bg-foreground/[0.03] [&::-webkit-details-marker]:hidden">
              <SlidersHorizontal className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden />
              <span className="min-w-0 flex-1">{id?'Rincian teknis':'Technical details'}</span>
              <span className="shrink-0 tabular-nums text-xs font-normal text-muted-foreground">{id?`${technical.length} log`:`${technical.length} logs`}</span>
              <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground/60 transition-transform group-open:rotate-90" aria-hidden />
            </summary>
            <div className="space-y-2 px-4 pb-3.5 pt-1">{technical.map(event=><details key={event.id}><summary className="min-h-9 cursor-pointer break-words text-xs text-muted-foreground hover:text-foreground">{event.activity_type.replace(/_/g,' ')} · {relativeTime(event.created_at)}</summary><pre className="whitespace-pre-wrap break-words pt-1 text-xs text-muted-foreground">{event.message}</pre></details>)}</div>
          </details>
        )}
      </div>
    )}
    <TaskTimeline task={task} scrollRef={scrollRef} hideTechnical />
  </div>
}
