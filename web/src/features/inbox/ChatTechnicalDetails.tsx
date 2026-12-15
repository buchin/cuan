import { useState, type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import { useLanguage } from '../../context/LanguageContext'
import { cn } from '../../lib/utils'

export interface ChatTechnicalDetailsData {
  commit: string
  checks: string[]
  files: string[]
  note: string
}

// Defense in depth for chat payloads: the server bounds new completion
// messages (5 checks / 8 files / 200-rune lines / 600-rune note), and the
// parser caps anything older or oversized the same way so a stored raw log
// or diffstat cannot dump into chat again. Full evidence stays in the task
// details view.
const MAX_CHAT_CHECKS = 6
const MAX_CHAT_FILES = 9
const MAX_CHAT_LINE = 240
const MAX_CHAT_NOTE = 800

function truncateChatText(value: string, max: number): string {
  const runes = Array.from(value)
  return runes.length <= max ? value : `${runes.slice(0, max - 1).join('')}…`
}

function stringList(value: unknown, maxItems: number): string[] {
  if (!Array.isArray(value)) return []
  return value
    .filter((item): item is string => typeof item === 'string')
    .map((item) => truncateChatText(item.trim(), MAX_CHAT_LINE))
    .filter(Boolean)
    .slice(0, maxItems)
}

export function parseChatTechnicalDetails(raw: string): ChatTechnicalDetailsData | null {
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return null
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null
  const record = parsed as Record<string, unknown>
  const data: ChatTechnicalDetailsData = {
    commit: typeof record.commit === 'string' ? record.commit.trim() : '',
    checks: stringList(record.checks, MAX_CHAT_CHECKS),
    files: stringList(record.files, MAX_CHAT_FILES),
    note:
      typeof record.note === 'string'
        ? truncateChatText(record.note.trim(), MAX_CHAT_NOTE)
        : '',
  }
  if (!data.commit && !data.checks.length && !data.files.length && !data.note) return null
  return data
}

// Path and metadata strings may be longer than a phone line. Offer break
// opportunities at separators so they wrap between tokens instead of across
// the middle of a file name.
function withBreakOpportunities(value: string): ReactNode[] {
  return value.split(/([/_.\-])/).map((part, index) => (
    <span key={index}>
      {part}
      {/^[/_.\-]$/.test(part) && <wbr />}
    </span>
  ))
}

function DetailSection({ label, children }: { label: string; children: ReactNode }) {
  return (
    <section className="min-w-0">
      <h4 className="mb-1 text-[10px] font-medium uppercase tracking-wide text-muted-foreground/70">
        {label}
      </h4>
      {children}
    </section>
  )
}

export function ChatTechnicalDetails({
  data,
  renderNote,
}: {
  data: ChatTechnicalDetailsData
  renderNote: (note: string) => ReactNode
}) {
  const { t } = useLanguage()
  const [open, setOpen] = useState(false)
  const commitShort = data.commit ? data.commit.slice(0, 7) : ''
  const counts = [
    data.checks.length ? `${data.checks.length} ${t('cek')}` : '',
    data.files.length ? `${data.files.length} ${t('file')}` : '',
  ].filter(Boolean)

  return (
    <div
      data-testid="chat-technical-details"
      data-open={open ? 'true' : 'false'}
      className="chat-technical-details my-2 w-full min-w-0 max-w-full overflow-hidden rounded-lg border border-border/40 bg-muted/20"
    >
      <button
        type="button"
        onClick={() => setOpen((value) => !value)}
        aria-expanded={open}
        data-testid="chat-technical-toggle"
        className="flex min-h-11 w-full items-center gap-2 px-3 py-2 text-left text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
      >
        <ChevronRight
          aria-hidden
          className={cn('h-3.5 w-3.5 shrink-0 transition-transform', open && 'rotate-90')}
        />
        <span className="shrink-0">{t('Detail teknis')}</span>
        {commitShort && (
          <code
            title={data.commit}
            className="shrink-0 rounded bg-muted/60 px-1 py-0.5 font-mono text-[10.5px] text-muted-foreground/90"
          >
            {commitShort}
          </code>
        )}
        {counts.length > 0 && (
          <span className="ml-auto shrink-0 text-[10.5px] text-muted-foreground/70">
            {counts.join(' · ')}
          </span>
        )}
      </button>
      {open && (
        <div
          data-testid="chat-technical-body"
          className="space-y-3 border-t border-border/30 px-3 py-2.5"
        >
          {data.commit && (
            <DetailSection label={t('Commit')}>
              <code
                title={data.commit}
                className="inline-block max-w-full rounded bg-muted/50 px-1.5 py-0.5 font-mono text-[11px] leading-relaxed text-foreground/90"
              >
                {commitShort}
              </code>
            </DetailSection>
          )}
          {data.checks.length > 0 && (
            <DetailSection label={t('Cek & tes')}>
              <ul className="space-y-0.5">
                {data.checks.map((check, index) => (
                  <li
                    key={`${index}-${check}`}
                    className="break-words text-[11.5px] leading-relaxed text-muted-foreground"
                  >
                    {check}
                  </li>
                ))}
              </ul>
            </DetailSection>
          )}
          {data.files.length > 0 && (
            <DetailSection label={t('File')}>
              <ul className="space-y-0.5">
                {data.files.map((file, index) => (
                  <li
                    key={`${index}-${file}`}
                    className="break-words font-mono text-[11px] leading-relaxed text-muted-foreground"
                  >
                    {withBreakOpportunities(file)}
                  </li>
                ))}
              </ul>
            </DetailSection>
          )}
          {data.note && (
            <DetailSection label={t('Catatan verifikasi')}>
              <div className="chat-technical-note text-[12.5px] leading-relaxed text-muted-foreground">
                {renderNote(data.note)}
              </div>
            </DetailSection>
          )}
        </div>
      )}
    </div>
  )
}
