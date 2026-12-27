import { resolvableConversation, conversationHasUnfinishedTasks, contactUnfinishedTaskCount, resolvePrompt, setConversationResolved } from './conversation-resolution'
import { workConversationPreview } from './conversation-work-preview'
import { ListSearch, ListTabs, ListTab } from '../../components/layout/ListControls'
import { IconButton } from '../../components/ui/IconButton'
import { PageHeader, PageHeaderBrand, PageTitle } from '../../components/layout/PageHeader'
import { HairlineList } from '../../components/layout/HairlineList'
import { isSelectableProject } from '../../lib/system-project'
import { Avatar } from '../../components/ui/Avatar'
import { StatusDot } from '../../components/ui/StatusDot'
import { ItemActions, copyItemLink } from '../../components/ui/ItemActions'
import { useArchivedItems } from '../../hooks/useArchivedItems'
import { useConnectionClock } from '../agents/useConnectionClock'
import { useLanguage } from '../../context/LanguageContext'
import type { Agent } from '../../api/agents'
import { agentForContact, connectionStatus } from '../agents/connection'
import { useState, useEffect, useRef, memo } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { ChatContact, chatApi } from '../../api/chat'
import type { ActiveTerminalSession } from '../../api/tasks'
import { CheckCircle2, CheckCheck, Search, X, Clock3, SlidersHorizontal } from 'lucide-react'
import { cn } from '../../lib/utils'
import { activePhaseDotStatus, TASK_STATUS_THEMES, workDisplayStatus, workStatus } from '../tasks/task-ui'
import { useActiveTerminals } from '../tasks/terminal/useActiveTerminals'
import { getRoomActiveSubstage, setRoomActiveSubstage } from './task-substage'
import { resolveConversationStatus, resolveScopedSubstage, pickPriorityTask } from './conversation-status'
import { conversationWorkflowTab, type InboxWorkflowTab } from './conversation-workflow'
import { InboxTerminalShortcut } from './InboxTerminalShortcut'
import {
  hasCachedConversationInSession,
  writeCachedConversationToSession,
} from './contacts-cache'
import './chat-calm.css'

export function isFailedPreviewPlaceholder(message?: string): boolean {
  const reason = message?.trim()
  return Boolean(reason && (
    /^(?:the work has stopped\.?|pekerjaan tertahan\.?|work stopped\.?)/i.test(reason) ||
    /^no messages yet\.?$/i.test(reason)
  ))
}

export function conversationPreview(message?: string, counts?: ChatContact, t: (value: string) => string = value => value) {
  const resolved = resolveConversationStatus(counts, message)
  const { activeTasks, queuedTasks, reviewTasks, substage } = resolved
  const scopedSubstage = resolveScopedSubstage(resolved.status, substage)

  if (resolved.status === 'active') {
    if (scopedSubstage) {
      return t(scopedSubstage) || scopedSubstage
    }
    return t('Sedang dikerjakan')
  }
  if (resolved.status === 'queued') {
    if (scopedSubstage) {
      return t(scopedSubstage) || scopedSubstage
    }
    return t('Menunggu antrean')
  }
  if (resolved.status === 'review') {
    if (scopedSubstage) {
      return t(scopedSubstage) || scopedSubstage
    }
    return t('Siap ditinjau')
  }
  if (resolved.status === 'failed') {
    const reason = message?.trim()
    if (reason && !isFailedPreviewPlaceholder(reason)) {
      const firstLine = reason.split(/\r?\n/).find(line => line.trim() && !/^\s*\[(?:view work|lihat pekerjaan)\]/i.test(line))?.trim()
      if (firstLine) return firstLine.length > 112 ? `${firstLine.slice(0, 109).trimEnd()}…` : firstLine
    }
    return t('Pekerjaan tertahan')
  }

  if (!message?.trim()) return 'No messages yet.'
  let text = message.trim()

  // Customer reply draft indicator
  const draftMatch = text.match(/\*\*(?:Customer reply draft|Draf balasan(?: untuk pengunjung)?|Draft balasan)\*\*:\s*(?:> )?([^\n]+)/i)
  if (draftMatch) {
    const cleanedDraft = draftMatch[1].replace(/^[>"\s]+|[>"\s]+$/g, '').trim()
    if (cleanedDraft) return `Draf balasan: ${cleanedDraft}`
  }

  // A completion envelope opens with a generic sentence ("Pekerjaan telah selesai
  // dan diverifikasi.") and closes with a task link. Match whole paragraphs, not
  // prefixes, so the real result survives while the envelope does not. The
  // grammar is closed to the exact forms the server emits, so a first sentence
  // that carries information (e.g. an unmet criterion) is never dropped.
  const completionIntro =
    /^(?:(?:Pekerjaan|Tugas|Hasil pekerjaan)\b(?:\s+\*\*[^*]+\*\*)?\s+(?:telah|sudah)\s+(?:berhasil\s+)?(?:selesai|diselesaikan)\b(?:[\s,]*diverifikasi\b)?(?:[\s,]*dan\s+(?:seluruh\s+hasil\s+telah\s+)?diverifikasi\b)?(?:[\s,]*dan\s+kini\s+sudah\s+aktif\s+berjalan\s+di\s+produksi\b)?\.?|Hasil pekerjaan memenuhi kriteria(?: yang disepakati)?\.?|Pekerjaan ditandai selesai\.?|The work has been completed and verified\.?|Work is completed\.?)$/i
  const resultHeading = /^#{1,6}\s*(?:Ringkasan Hasil|Result Summary)\s*:?$/i
  const leadingResultHeading = /^#{1,6}\s*(?:Ringkasan Hasil|Result Summary)\s*:?[ \t]*\n?/i
  const taskLinkLine = /^\[(?:View work|Lihat pekerjaan|Lihat rincian(?:\s+pekerjaan)?|Tinjau rincian(?:\s+pekerjaan)?)\]\((?:\/projects\/[^/]+\/tasks|\/tasks)\/[^)]*\)$/i
  const paragraphs = text.split(/\n{2,}/).map((part) => part.trim()).filter(Boolean)
  const keptParagraphs = paragraphs.filter(
    (part) => !completionIntro.test(part) && !resultHeading.test(part) && !taskLinkLine.test(part),
  )
  if (keptParagraphs.length !== paragraphs.length) text = keptParagraphs.join('\n\n').trim()
  // The result body is introduced by a "Ringkasan Hasil" heading; the heading
  // itself carries no information, so only the summary below it should remain.
  text = text.replace(leadingResultHeading, '').trim()
  if (!text) return t('Completed')

  // Strip repetitive robotic boilerplate prefixes so user sees the actual task summary / context
  text = text
    .replace(/^Hasil pekerjaan memenuhi kriteria(?: yang disepakati)?\.?\s*/i, '')
    .replace(/^Hasil pekerjaan ini sudah diterima\.?\s*(?:Bukti dan hasil tersimpan;[^\n]*\n*)?/i, '')
    .replace(/^Pekerjaan ditandai selesai\.?\s*/i, '')
    .replace(/^Pekerjaan telah (?:berhasil )?diselesaikan(?: dan diverifikasi)?\.?\s*/i, '')
    .replace(/^Pekerjaan telah selesai(?: dan (?:seluruh hasil telah )?diverifikasi)?\.?\s*/i, '')
    .replace(/^The work has been completed and verified\.?\s*/i, '')
    .replace(/^I could not start the work:\s*/i, '')
    .trim()
  if (!text) return t('Completed')
  if (/^Files from this work session/i.test(text)) {
    if (substage) return t(substage) || substage
    if (reviewTasks > 0) return t('Siap ditinjau')
    if (activeTasks > 0) return t('Sedang dikerjakan')
    if (queuedTasks > 0) return t('Menunggu antrean')
    return t('File dari sesi kerja ini')
  }
  const workPreview = workConversationPreview(text, counts)
  if (workPreview) return t(workPreview)
  if (/the work is saved, but could not start|create attempt:|invalid task status/i.test(text)) return t('The work is saved, but could not start.')

  // Clean raw JSON strings (e.g. {"decision": "revise", ...}) to friendly summary text
  try {
    const rawCandidate = text.replace(/^\s*```(?:json)?\s*/i, '').replace(/\s*```\s*$/, '').trim()
    if ((rawCandidate.startsWith('{') && rawCandidate.endsWith('}')) || (rawCandidate.startsWith('[') && rawCandidate.endsWith(']'))) {
      const parsed = JSON.parse(rawCandidate)
      if (parsed && typeof parsed === 'object') {
        if ('decision' in parsed) {
          const dec = String(parsed.decision).toLowerCase()
          const reason = parsed.reason || parsed.feedback || parsed.notes || parsed.message || ''
          if (dec === 'approve' || dec === 'approved') {
            return reason ? `Disetujui: ${reason}` : 'Persetujuan diberikan'
          }
          if (dec === 'revise' || dec === 'revision') {
            return reason ? `Revisi: ${reason}` : 'Permintaan revisi'
          }
          if (dec === 'reject' || dec === 'rejected') {
            return reason ? `Ditolak: ${reason}` : 'Keputusan: Ditolak'
          }
          return `Keputusan: ${parsed.decision}${reason ? ` · ${reason}` : ''}`
        }
        if (parsed.summary) return String(parsed.summary)
        if (parsed.plan) return String(parsed.plan)
        if (parsed.title) return String(parsed.title)
        if (parsed.message) return String(parsed.message)
        if (parsed.text) return String(parsed.text)
        if (parsed.description) return String(parsed.description)
        if (parsed.action) return `Aksi: ${parsed.action}`
      }
    }
  } catch {
    // Regex clean-up if JSON is embedded in text
    text = text.replace(/\{[^{}]*"decision"\s*:\s*"([^"]+)"[^{}]*\}/g, (_m, dec) => `Keputusan: ${dec}`)
    text = text.replace(/\{[^{}]*"summary"\s*:\s*"([^"]+)"[^{}]*\}/g, '$1')
  }

  // Strip residual raw JSON string blocks like {"key": "value", ...}
  text = text.replace(/\{[^{}]*"(?:decision|action|plan|status|reason|type)"\s*:[^{}]*\}/gi, ' ')
  text = text.replace(/\{[^{}]*"[a-zA-Z0-9_]+"\s*:[^{}]*\}/g, ' ')

  return (
    text
      .replace(/^\s*\[@[^\]\r\n]{1,100}\]\s*/, '')
      .replace(/```cuan-task[\s\S]*?(?:```|$)/g, ' Draft task ')
      .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
      .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
      .replace(/```[^\n]*\n?/g, ' ')
      .replace(/`([^`]+)`/g, '$1')
      .replace(/\*\*([^*]+)\*\*/g, '$1')
      .replace(/__([^_]+)__/g, '$1')
      .replace(/\*([^*\n]+)\*/g, '$1')
      .replace(/_([^_\n]+)_/g, '$1')
      .replace(/~~([^~]+)~~/g, '$1')
      .replace(/(^|\n)\s{0,3}(?:#{1,6} |[>]|[-*] )/g, ' ')
      .replace(/\s+/g, ' ')
      .trim() || 'No messages yet.'
  )
}

export function formatConversationTime(iso?: string, language: string = 'en') {
  if (!iso) return ''
  const date = new Date(iso)
  if (!Number.isFinite(date.getTime())) return ''
  const today = new Date()
  const yesterday = new Date()
  yesterday.setDate(today.getDate() - 1)
  if (date.toDateString() === today.toDateString())
    return date.toLocaleTimeString(language, {
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    })
  if (date.toDateString() === yesterday.toDateString()) return 'Yesterday'
  return date.toLocaleDateString(language, { day: 'numeric', month: 'short' })
}

export interface ConversationItemProps {
  contact: ChatContact
  isSelected: boolean
  isLast: boolean
  now: number
  agents?: Agent[]
  archive: ReturnType<typeof useArchivedItems>
  onSelectContact: (contact: ChatContact) => void
  language?: string
}

const MemoizedConversationItem = memo(function MemoizedConversationItem({
  contact,
  isSelected,
  isLast,
  now,
  agents = [],
  archive,
  onSelectContact,
  language,
}: ConversationItemProps) {
  const { t } = useLanguage()
  const status = connectionStatus(
    agentForContact(contact, agents),
    now,
  )
  const id = contact.conversation_id || contact.id
  const unread = contact.only_system_notices ? 0 : archive.unreadCount(id, contact.unread_count, contact.last_message_at || contact.updated_at)
  const resolvedStatus = resolveConversationStatus(contact)
  const {
    status: convStatus,
    doneTasks,
    totalTasks,
    hasTasks,
    isResolved,
    isWorking,
    isQueued,
    hasReview,
    hasFailed,
    fraction,
  } = resolvedStatus
  const allTasksDone = resolvedStatus.allTasksDone
  const isComplete = resolvedStatus.isComplete
  const pieX = 8 + 4.5 * Math.sin(fraction * Math.PI * 2)
  const pieY = 8 - 4.5 * Math.cos(fraction * Math.PI * 2)

  const statusTitle = isResolved
    ? t('Resolved (click to reopen)')
    : allTasksDone
      ? t('All tasks completed')
      : convStatus === 'active'
        ? t('Working on tasks')
        : convStatus === 'queued'
          ? t('Task queued in background')
          : convStatus === 'review'
            ? t('Siap ditinjau')
            : convStatus === 'failed'
              ? t('Action required / paused')
              : hasTasks
                ? t('{{done}} of {{total}} tasks completed')
                    .replace('{{done}}', String(doneTasks))
                    .replace('{{total}}', String(totalTasks))
                : t('Unresolved (click to resolve)')

  const statusAriaLabel = isResolved
    ? t('Resolved')
    : allTasksDone
      ? t('All tasks completed')
      : convStatus === 'active'
        ? t('Working on tasks')
        : convStatus === 'queued'
          ? t('Menunggu antrean')
          : convStatus === 'review'
            ? t('Ready for review')
            : hasTasks
              ? t('Task progress')
              : t('Unresolved')

  const isAgentConnectionIssue =
    contact.type === 'agent' && contact.agent_id !== 'agent_cuan' &&
    !isWorking &&
    ['login_required', 'quota_limited', 'unavailable'].includes(status.state)

  const subject = [contact.product, contact.page_title].find(value =>
    value && value.toLowerCase() !== 'general' && value !== contact.name,
  )

  const openContact = () => {
    onSelectContact(contact)
    void archive.markRead(id, true, contact.last_message_at).catch(() => {})
  }

  const prefetchConversation = () => {
    if (!id || hasCachedConversationInSession(id)) return
    chatApi.getConversation(id, { limit: 50 }).then((data) => {
      if (data && data.messages) {
        if (data.tasks?.length) {
          const activeTask = pickPriorityTask(data.tasks)
          const live = !!activeTask && ['Working', 'Ready for review', 'Answered', 'Queued'].includes(workStatus(activeTask))
          setRoomActiveSubstage(id, live ? workDisplayStatus(activeTask) : undefined)
        } else {
          setRoomActiveSubstage(id, undefined)
        }
        writeCachedConversationToSession(id, {
          messages: data.messages || [],
          requests: data.requests || [],
          tasks: data.tasks || [],
          hasMore: Boolean(data.has_more),
          cachedAt: Date.now(),
        })
      }
    }).catch(() => {})
  }

  const handleResolveAction = async () => {
    if (!contact.resolved) {
      const prompt = resolvePrompt(t, contactUnfinishedTaskCount(contact))
      if (prompt && !window.confirm(prompt)) return
    }
    await setConversationResolved(contact, !contact.resolved, { cancelUnfinished: true })
  }

  const canResolve = Boolean(contact.resolved) || resolvableConversation(contact)
  const archiveAction = {
    label: contact.resolved ? 'Reopen conversation' : 'Resolve conversation',
    previewLabel: contact.resolved ? 'Reopen' : 'Resolve',
    disabled: false,
    run: handleResolveAction,
  }


  return (
    <ItemActions
      key={contact.id}
      label={contact.name}
      quiet
      swipeAction={canResolve ? archiveAction : undefined}
      className={cn(
        'inbox-item-row border-b border-border/40 transition-colors hover:bg-accent/40',
        isSelected && 'bg-accent/35 text-accent-foreground',
        !isLast && 'has-divider',
      )}
      actions={[
        { label: 'Open conversation', run: openContact },
        { label: unread ? 'Mark as read' : 'Mark as unread', disabled: !archive.loaded, run: () => archive.markRead(id, unread > 0) },
        {
          label: 'Rename conversation',
          run: async () => {
            const newTitle = window.prompt(t('Rename conversation'), contact.name)
            if (newTitle && newTitle.trim() && newTitle.trim() !== contact.name) {
              try {
                await chatApi.updateTitle(contact.conversation_id || contact.id, newTitle.trim())
                window.dispatchEvent(
                  new CustomEvent('cuan-conversation-updated', {
                    detail: { roomId: contact.conversation_id || contact.id, title: newTitle.trim() },
                  }),
                )
              } catch (e) {
                console.error('Failed to rename conversation:', e)
              }
            }
          },
        },
        { label: 'Copy link', run: () => copyItemLink('/inbox/' + encodeURIComponent(id)) },
        ...(canResolve ? [archiveAction] : []),
      ]}
    >
      <div data-conversation-row className="relative">
      <button
        type="button"
        onClick={openContact}
        onMouseEnter={prefetchConversation}
        aria-pressed={isSelected}
        data-testid="conversation-item"
        className={cn(
          'inbox-contact-row flex items-start gap-3 w-full min-h-[4.5rem] p-3 text-left focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring border-0 bg-transparent',
          isSelected && 'text-accent-foreground font-medium shadow-none',
        )}
      >
        {/* Unified Identity Avatar with Overlaid Status Badge */}
        <div className="relative shrink-0 mt-0.5">
          <Avatar
            name={contact.name}
            avatar={contact.avatar}
            type={contact.type}
          />

          {/* Overlaid status badge at bottom-right. Every row shows one: a
              conversation with no tasks still has a state, and the badge is also
              the only visible way to resolve it from this list. */}
          <span
              role="button"
              tabIndex={0}
              onClick={async (e) => {
                e.stopPropagation()
                try {
                  await handleResolveAction()
                } catch (err) {
                  console.error('Failed to toggle conversation resolved state:', err)
                }
              }}
              onKeyDown={async (e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault()
                  e.stopPropagation()
                  try {
                    await handleResolveAction()
                  } catch (err) {
                    console.error('Failed to toggle conversation resolved state:', err)
                  }
                }
              }}
              title={statusTitle}
              aria-label={statusAriaLabel}
              data-testid="workflow-status-indicator"
              className={cn(
                'workflow-status-toggle absolute -bottom-0.5 -right-0.5 rounded-full bg-transparent flex items-center justify-center transition-transform hover:scale-110 cursor-pointer select-none',
                isComplete
                  ? TASK_STATUS_THEMES.done.textColor
                  : convStatus === 'active'
                    ? TASK_STATUS_THEMES.working.textColor
                    : convStatus === 'queued'
                      ? TASK_STATUS_THEMES.queued.textColor
                      : convStatus === 'review'
                        ? TASK_STATUS_THEMES.review.textColor
                        : convStatus === 'failed'
                          ? TASK_STATUS_THEMES.attention.textColor
                          : 'text-muted-foreground/60 hover:text-foreground',
              )}
            >
              {isComplete ? (
                <CheckCircle2 className="h-4 w-4" strokeWidth={2} />
              ) : isWorking ? (
                <StatusDot status={activePhaseDotStatus(contact.active_substage ?? getRoomActiveSubstage(id) ?? '')} pulse size="md" className="m-0.5" />
              ) : isQueued ? (
                <Clock3
                  className="h-3.5 w-3.5 rounded-full bg-background"
                  strokeWidth={2}
                  aria-label={t('Menunggu antrean')}
                />
              ) : convStatus === 'review' ? (
                <StatusDot status={activePhaseDotStatus(contact.active_substage ?? getRoomActiveSubstage(id) ?? 'Checking result')} pulse size="md" className="m-0.5" label={t(contact.active_substage ?? getRoomActiveSubstage(id) ?? 'Ready for review')} />
              ) : hasTasks ? (
                <svg
                  viewBox="0 0 16 16"
                  className="h-4 w-4"
                  data-testid="task-pie-progress"
                >
                  <circle
                    cx="8"
                    cy="8"
                    r="6.5"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.5"
                    opacity={hasFailed || hasReview ? "0.9" : "0.65"}
                  />
                  {fraction > 0 && (
                    <path
                      d={`M 8 8 L 8 3.5 A 4.5 4.5 0 ${fraction > 0.5 ? 1 : 0} 1 ${pieX} ${pieY} Z`}
                      fill="currentColor"
                    />
                  )}
                </svg>
              ) : contact.type === 'customer' && contact.is_online === true ? (
                <span
                  className="h-2.5 w-2.5 bg-emerald-500 rounded-full status-dot m-0.5"
                  aria-label="Online"
                  title="Online"
                />
              ) : (
                // Open conversation with no task yet: an empty dot reads as
                // "not started" instead of leaving a blank corner. It uses the
                // shared status-dot contract because this product deliberately
                // squares every other radius (see index.css rounded-full rule).
                <span
                  className="status-dot m-0.5 h-2.5 w-2.5 border border-current bg-transparent opacity-45"
                  data-status-dot="empty"
                  data-task-empty=""
                  aria-label={t('Unresolved')}
                  title={statusTitle}
                />
              )}
            </span>

        </div>

        {/* Content Body */}
        <div className="flex-1 min-w-0 flex flex-col gap-1">
          <div className="flex items-center justify-between gap-1.5">
            <div className="flex items-center gap-1.5 min-w-0">
              <span className={cn("text-sm truncate", unread > 0 ? "font-bold text-foreground" : "font-medium text-foreground/90")}>
                {contact.name}
              </span>
              {contact.actor_type === 'task_session' && (
                <span
                  data-testid="task-session-actor-badge"
                  className="shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium leading-none text-muted-foreground"
                >
                  {contact.actor_handle || '@cuan'}
                </span>
              )}
            </div>
            <div className="flex items-center gap-1.5 shrink-0">
              <span className="text-xs tabular-nums text-muted-foreground">
                {formatConversationTime(contact.last_message_at || contact.updated_at, language)}
              </span>
              {unread > 0 && (
                <span
                  data-testid="unread-micro-dot"
                  data-unread-dot="true"
                  aria-label={t('Unread')}
                  className="h-1.5 w-1.5 rounded-full bg-muted-foreground/70 shrink-0"
                />
              )}
            </div>
            {unread > 0 && <span data-unread-count className="sr-only">{t('{{count}} unread messages').replace('{{count}}', String(unread))}</span>}
          </div>

          {subject && (
            <div className="text-sm font-medium text-foreground/80 truncate">
              {subject}
            </div>
          )}

          <p
            className="text-sm line-clamp-1 leading-normal font-normal text-muted-foreground dark:text-zinc-400"
            title={hasFailed && contact.last_message?.trim() && !isFailedPreviewPlaceholder(contact.last_message) ? contact.last_message : undefined}
          >
            {contact.project_name && (
              <>
                <span
                  data-testid="conversation-project-name"
                  className="inline-block max-w-[45%] truncate align-bottom font-normal text-muted-foreground/70 dark:text-zinc-500"
                >
                  {contact.project_name}
                </span>
                <span className="font-normal text-muted-foreground/50 dark:text-zinc-600" aria-hidden="true">{' · '}</span>
              </>
            )}
            {conversationPreview(contact.last_message, contact, t)}
          </p>

          {isAgentConnectionIssue && (
            <p className="mt-0.5 text-[11px] text-amber-700 dark:text-amber-400">
              {status.label}
            </p>
          )}
        </div>

      </button>
      </div>
      {!isLast && (
        <div
          aria-hidden="true"
          className="inbox-item-divider border-b border-border/40"
        />
      )}
    </ItemActions>
  )
})

export function ConversationItem(props: ConversationItemProps) {
  return <MemoizedConversationItem {...props} />
}

export type ContactFilterTab = InboxWorkflowTab

interface InboxSubPanelProps {
  onNewMessage?: () => void
  onNewStudio?: () => void
  contacts: ChatContact[]
  agents?: Agent[]
  now?: number
  loading?: boolean
  error?: string
  onRetry?: () => void
  activeContactId?: string
  onSelectContact: (contact: ChatContact) => void
  selectedTab?: ContactFilterTab
  onTabChange?: (tab: ContactFilterTab) => void
  hasMore?: boolean
  onLoadMore?: () => void
  tabCounts?: Record<string, number>
  projects?: { id: string; name: string; is_archived?: boolean }[]
  projectFilter?: string
  onProjectFilterChange?: (id: string) => void
  searchQuery?: string
  onSearchChange?: (q: string) => void
}

export function InboxSubPanel({
  contacts,
  onNewMessage,
  onNewStudio,
  agents = [],
  now: suppliedNow,
  loading = false,
  error = '',
  onRetry,
  activeContactId,
  onSelectContact,
  selectedTab = 'discussion',
  onTabChange,
  hasMore = false,
  onLoadMore,
  tabCounts,
  projects,
  projectFilter = '',
  onProjectFilterChange,
  searchQuery = '',
  onSearchChange,
}: InboxSubPanelProps) {
  const location = useLocation()
  const navigate = useNavigate()
  const { sessions: activeTerminals, refresh: refreshTerminals } = useActiveTerminals()
  const searchParams = new URLSearchParams(location.search)
  const activeWorkTaskId = searchParams.get('work_view') === 'terminal' ? searchParams.get('work') || '' : ''
  const handleSelectTerminal = (session: ActiveTerminalSession) => {
    const query = new URLSearchParams(location.search)
    const alreadyOpen = query.has('work')
    query.set('work', session.task_id)
    query.set('work_view', 'terminal')
    const stateObj = (location.state as Record<string, unknown> | null) || null
    navigate(
      { pathname: location.pathname, search: query.toString() },
      {
        replace: alreadyOpen,
        state: {
          ...stateObj,
          inboxWorkEntry: alreadyOpen ? stateObj?.inboxWorkEntry : true,
        },
      },
    )
  }
  const liveChatSettings = '/settings/integrations/live-chat?returnTo=' + encodeURIComponent(location.pathname + location.search)
  const archive = useArchivedItems('conversation')
  const [resolutionError, setResolutionError] = useState('')
  const [, setSubstageTick] = useState(0)
  const clock = useConnectionClock(agents)
  const now = suppliedNow ?? clock
  const { t, language } = useLanguage()

  useEffect(() => {
    const handler = (e: Event) => {
      const custom = e as CustomEvent<{ roomId: string; substage?: string }>
      if (custom?.detail?.roomId) {
        setRoomActiveSubstage(custom.detail.roomId, custom.detail.substage)
        setSubstageTick((v) => v + 1)
      }
    }
    window.addEventListener('cuan:task-substage-changed', handler)
    return () => window.removeEventListener('cuan:task-substage-changed', handler)
  }, [])

  const [internalTab, setInternalTab] = useState<ContactFilterTab>(selectedTab)
  const [internalQuery, setInternalQuery] = useState(searchQuery)
  const [searchOpen, setSearchOpen] = useState(false)
  const searchInputRef = useRef<HTMLInputElement>(null)

  const activeTab = onTabChange ? selectedTab : internalTab
  const handleTabClick = (tab: ContactFilterTab) => {
    if (onTabChange) onTabChange(tab)
    else setInternalTab(tab)
  }

  const query = onSearchChange ? searchQuery : internalQuery
  const handleQueryChange = (val: string) => {
    if (onSearchChange) onSearchChange(val)
    else setInternalQuery(val)
  }
  const hasActiveSearchOrFilter = Boolean(query.trim() || projectFilter)

  useEffect(() => {
    if (!searchOpen) return
    const frameId = window.requestAnimationFrame(() => searchInputRef.current?.focus())
    return () => window.cancelAnimationFrame(frameId)
  }, [searchOpen])

  const customerCount = contacts.filter((c) => c.type === 'customer').length
  const hasHistory = Boolean((tabCounts?.done ?? 0) > 0 || (tabCounts?.working ?? 0) > 0 || contacts.length > 0)

  const [markingAll, setMarkingAll] = useState(false)
  const closeable = contacts.filter(contact => !contact.resolved && resolvableConversation(contact))
  const resolvable = closeable.filter(contact => !conversationHasUnfinishedTasks(contact))
  const unfinished = closeable.filter(contact => conversationHasUnfinishedTasks(contact))
  const handleResolveCompleted = async () => {
    // A room with unfinished work is no longer filtered out of the offer: it is
    // reported honestly and can be closed by cancelling the remainder. Leaving
    // those rooms unreachable was the actual reason they stayed red forever.
    const confirmation = unfinished.length
      ? t('{{done}} percakapan siap ditutup, {{open}} masih punya pekerjaan tertahan. Tutup semuanya dan batalkan pekerjaan yang tertahan?')
          .replace('{{done}}', String(resolvable.length))
          .replace('{{open}}', String(unfinished.length))
      : t('Tutup {{count}} percakapan?').replace('{{count}}', String(resolvable.length))
    if (markingAll || !window.confirm(confirmation)) return
    setMarkingAll(true)
    setResolutionError('')
    try {
      let failed = 0
      for (let offset = 0; offset < closeable.length; offset += 4) {
        const results = await Promise.allSettled(closeable.slice(offset, offset + 4).map(contact => setConversationResolved(contact, true, { cancelUnfinished: true })))
        failed += results.filter(result => result.status === 'rejected').length
      }
      if (failed) setResolutionError(t('Some conversations could not be resolved. Review their latest activity.'))
    } finally { setMarkingAll(false) }
  }

  const filteredContacts = contacts.filter((c) => {
    // A room that only ever received system lifecycle notices is not work the
    // owner has to handle. Resolved history still shows under Done.
    if (c.only_system_notices && !c.resolved) return false
    // Empty visitor sessions have no conversation to discuss yet.
    if (c.type === 'customer' && c.has_messages === false && !c.resolved) return false
    if (conversationWorkflowTab(c) !== activeTab) return false
    if (query.trim()) {
      const q = query.toLowerCase()
      const matchName = [c.name, c.agent_name]
        .join(' ')
        .toLowerCase()
        .includes(q)
      const preview = conversationPreview(c.last_message, c, t).toLowerCase()
      const matchMsg = (c.last_message || '').toLowerCase().includes(q) || preview.includes(q)
      const matchProduct = (c.product || '').toLowerCase().includes(q)
      const matchProject = (c.project_name || '').toLowerCase().includes(q)
      const matchUrl = (c.current_url || '').toLowerCase().includes(q)
      const matchPage = (c.page_title || '').toLowerCase().includes(q)
      return matchName || matchMsg || matchProduct || matchProject || matchUrl || matchPage
    }
    return true
  })


  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        if (onNewStudio) onNewStudio()
        else if (onNewMessage) onNewMessage()
      }
    }
    window.addEventListener('keydown', handleKeyDown)
    return () => window.removeEventListener('keydown', handleKeyDown)
  }, [onNewStudio, onNewMessage])

  return (
    <div className="flex flex-col h-full inbox-list text-foreground select-none">
      {/* ── Single Unified Header (matching shadcn Mail h-13) ── */}
      <PageHeader className="relative">
        <div className="flex min-w-0 items-center gap-2"><PageHeaderBrand /><PageTitle>{t('Inbox')}</PageTitle></div>
        <div className="flex items-center gap-1">
          <InboxTerminalShortcut
            sessions={activeTerminals}
            contacts={contacts}
            activeWorkTaskId={activeWorkTaskId}
            onSelectSession={handleSelectTerminal}
            onRefreshSessions={() => void refreshTerminals()}
            t={t}
          />
          <IconButton
            type="button"
            active={searchOpen || hasActiveSearchOrFilter}
            aria-expanded={searchOpen}
            aria-pressed={searchOpen}
            aria-controls="inbox-search-toolbar"
            onClick={() => setSearchOpen((open) => !open)}
            label={t('Search conversations')}
            className={cn('relative', searchOpen && 'rounded-md bg-muted')}
          >
            <Search className="h-4 w-4" />
            {hasActiveSearchOrFilter && (
              <span aria-hidden="true" className="absolute right-2 top-2 h-1.5 w-1.5 rounded-full bg-primary" />
            )}
          </IconButton>
          {resolvable.length > 0 && (
            <IconButton
              type="button"
              disabled={markingAll}
              label={t('Resolve conversations')}
              title={t('Resolve conversations')}
              onClick={handleResolveCompleted}

            >
              <CheckCheck className="h-4 w-4 text-primary" />
            </IconButton>
          )}

        </div>
      </PageHeader>

      {/* ── Search & Filter Toolbar (collapsible) + Tabs ── */}
      <div className="px-4 border-b border-border/40">
        {searchOpen && (
          <div id="inbox-search-toolbar" className="flex min-w-0 items-center gap-2 pt-3">
            <ListSearch
              ref={searchInputRef}
              aria-label={t('Search conversations')}
              placeholder={t('Search conversations…')}
              value={query}
              onChange={event => handleQueryChange(event.target.value)}
              onKeyDown={event => {
                if (event.key === 'Escape') {
                  event.preventDefault()
                  setSearchOpen(false)
                }
              }}
              className="[&::-webkit-search-cancel-button]:hidden"
              trailing={query ? (
                <button
                  type="button"
                  onClick={() => {
                    handleQueryChange('')
                    searchInputRef.current?.focus()
                  }}
                  aria-label={t('Clear search')}
                  title={t('Clear search')}
                  className="inline-flex h-7 w-7 items-center justify-center rounded text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              ) : undefined}
              containerClassName="flex-1"
            />
            {onProjectFilterChange && (projects?.filter(isSelectableProject).length ?? 0) > 0 && (
              <details className="relative shrink-0">
                <summary
                  className={cn(
                    'icon-action cursor-pointer list-none [&::-webkit-details-marker]:hidden relative',
                    projectFilter && 'text-foreground',
                  )}
                  aria-label={t('Filter by project')}
                  title={t('Filter by project')}
                >
                  <SlidersHorizontal className="h-4 w-4" />
                  {projectFilter && (
                    <span aria-hidden="true" className="absolute right-1.5 top-1.5 h-1.5 w-1.5 rounded-full bg-primary" />
                  )}
                </summary>
                <div className="absolute right-0 top-full z-20 mt-1 max-h-80 min-w-56 overflow-y-auto rounded-lg border bg-popover p-1 text-popover-foreground shadow-lg">
                  <button
                    type="button"
                    className={cn(
                      'flex min-h-11 w-full items-center rounded-md px-3 text-left text-sm hover:bg-accent cursor-pointer',
                      !projectFilter && 'font-semibold',
                    )}
                    onClick={(event) => {
                      ;(event.currentTarget.closest('details') as HTMLDetailsElement | null)?.removeAttribute('open')
                      onProjectFilterChange('')
                    }}
                  >
                    {t('All projects')}
                  </button>
                  {projects
                    ?.filter(isSelectableProject)
                    .map((p) => (
                      <button
                        key={p.id}
                        type="button"
                        className={cn(
                          'flex min-h-11 w-full items-center rounded-md px-3 text-left text-sm hover:bg-accent cursor-pointer',
                          projectFilter === p.id && 'font-semibold',
                        )}
                        onClick={(event) => {
                          ;(event.currentTarget.closest('details') as HTMLDetailsElement | null)?.removeAttribute('open')
                          onProjectFilterChange(p.id)
                        }}
                      >
                        <span className="truncate">{p.name}</span>
                      </button>
                    ))}
                </div>
              </details>
            )}
          </div>
        )}
        <ListTabs aria-label={t('Conversation filters')} className={cn('w-full gap-2 border-b-0', searchOpen && 'mt-2')}>
          <ListTab selected={activeTab==='discussion'} count={tabCounts?.discussion} onClick={()=>handleTabClick('discussion')}>{t('Diskusi')}</ListTab>
          <ListTab selected={activeTab==='working'} count={tabCounts?.working} onClick={()=>handleTabClick('working')}>{t('Dikerjakan')}</ListTab>
          <ListTab selected={activeTab==='done'} onClick={()=>handleTabClick('done')}>{t('Selesai')}</ListTab>
        </ListTabs>
      </div>

      {archive.error && <div role="alert" className="px-3 text-xs">{t(archive.error)} <button className="min-h-11 underline" onClick={() => void archive.refresh()}>{t('Try again')}</button></div>}
      {/* Contacts List */}
      <div className="flex-1 overflow-y-auto divide-y divide-border/40">
        {loading ? (
          <p role="status" className="p-4 text-sm">
            Loading conversations…
          </p>
        ) : error ? (
          <div role="alert" className="p-4 text-sm">
            <p>{error}</p>
            <button className="action-secondary mt-3" onClick={onRetry}>
              Try again
            </button>
          </div>
        ) : filteredContacts.length === 0 ? (
          <div className="p-6 text-center text-xs text-muted-foreground">
            {t(
              query.trim()
                ? 'No matching conversations.'
                : activeTab === 'working'
                ? 'Belum ada pekerjaan yang sedang berjalan.'
                : activeTab === 'done'
                ? 'Belum ada percakapan selesai.'
                : 'Belum ada diskusi yang perlu ditangani.'
            )}
            {!query.trim() && customerCount === 0 && !hasHistory && activeTab === 'discussion' && (
              <div className="mt-3 space-y-2">
                <p>{t('Add live chat to your website to receive messages here.')}</p>
                <Link className="action-secondary inline-flex" to={liveChatSettings}>
                  {t('Connect Live Chat')}
                </Link>
              </div>
            )}
          </div>
        ) : (
          <>
          <HairlineList className="divide-y divide-border/40">
            {filteredContacts.map((contact, index) => {
              const isSelected =
                activeContactId === contact.id ||
                activeContactId === contact.conversation_id
              const isLast = index === filteredContacts.length - 1
              return (
                <MemoizedConversationItem
                  key={contact.id}
                  contact={contact}
                  isSelected={isSelected}
                  isLast={isLast}
                  now={now}
                  agents={agents}
                  archive={archive}
                  onSelectContact={onSelectContact}
                  language={language}
                />
              )
            })}
          </HairlineList>
          {hasMore && onLoadMore && (
            <div className="p-3 text-center">
              <button
                type="button"
                onClick={onLoadMore}
                className="action-secondary text-xs"
              >
                {t('Muat lebih banyak')}
              </button>
            </div>
          )}
          </>
        )}
      </div>
      {resolutionError && <p role="alert" className="px-4 py-2 text-xs text-destructive">{resolutionError}</p>}
    </div>
  )
}
