import { ListSearch, ListTabs, ListTab, ListRowContent } from '../../components/layout/ListControls'
import { HairlineList, HairlineListItem } from '../../components/layout/HairlineList'
import { PageHeader, PageHeaderBrand, PageTitle } from '../../components/layout/PageHeader'
import { SlideDrawer } from '../../components/layout/SlideDrawer'
import { AttachmentGallery } from '../inbox/Attachments'
import { useLanguage } from '../../context/LanguageContext'
import { mediaApi, type MediaItem } from '../../api/media'
import { getAuthToken } from '../../api/client'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import {
  FileText,
  FileImage,
  FileQuestion,
  Download,
  Link2,
  Check,
  X,
  LoaderCircle,
  ArrowUpRight,
} from 'lucide-react'

const PAGE_SIZE = 50

type TypeFilter = '' | 'image' | 'document' | 'text'
type SortFilter = 'newest' | 'name' | 'size'

function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '—'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

function relativeDate(iso: string, language: string, t: (s: string) => string): string {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  const diff = Date.now() - date.getTime()
  const day = 24 * 60 * 60 * 1000
  if (diff < day) return t('today')
  if (diff < 2 * day) return t('yesterday')
  if (diff < 30 * day) return t(`${Math.max(1, Math.round(diff / day))} days ago`)
  return date.toLocaleDateString(language, { day: 'numeric', month: 'short', year: 'numeric' })
}

function fileIcon(item: MediaItem) {
  if (item.type.startsWith('image/') || /\.(png|jpe?g|gif|webp|svg|ico|bmp|avif)$/i.test(item.name)) {
    return <FileImage className="h-5 w-5 text-muted-foreground" aria-hidden="true" />
  }
  if (/\.pdf$/i.test(item.name) || item.type === 'application/pdf' || item.type.startsWith('text/')) {
    return <FileText className="h-5 w-5 text-muted-foreground" aria-hidden="true" />
  }
  return <FileQuestion className="h-5 w-5 text-muted-foreground" aria-hidden="true" />
}

function sourceLabel(item: MediaItem, t: (s: string) => string): string {
  if (item.source === 'visitor') return t('Visitor')
  if (item.source === 'task_artifact') return t('Task result')
  return t('Chat')
}

export function MediaView() {
  const { t, language } = useLanguage()
  const [params, setParams] = useSearchParams()
  const fileParam = params.get('file') || ''
  const queryParam = params.get('q') || ''

  const [items, setItems] = useState<MediaItem[]>([])
  const [total, setTotal] = useState(0)
  const [hasMore, setHasMore] = useState(false)
  const [loading, setLoading] = useState(true)
  const [loadingMore, setLoadingMore] = useState(false)
  const [error, setError] = useState('')
  const [query, setQuery] = useState(queryParam)
  const [type, setType] = useState<TypeFilter>('')
  const [sort, setSort] = useState<SortFilter>('newest')
  const [selected, setSelected] = useState<MediaItem | null>(null)
  const [copied, setCopied] = useState(false)
  const [copiedRowId, setCopiedRowId] = useState<string | null>(null)
  const [rowDownloadErrors, setRowDownloadErrors] = useState<Record<string, string>>({})
  const [downloadError, setDownloadError] = useState('')
  const searchInputRef = useRef<HTMLInputElement>(null)
  const loadSeq = useRef(0)
  const [retryTick, setRetryTick] = useState(0)

  const trimmedQuery = query.trim()
  const searchTooShort = trimmedQuery.length === 1

  // Keep the search box in step when a ?q= deep-link lands or changes.
  useEffect(() => {
    setQuery(queryParam)
  }, [queryParam])

  useEffect(() => {
    const seq = ++loadSeq.current
    const controller = new AbortController()
    if (searchTooShort) {
      setLoading(false)
      return () => controller.abort()
    }
    setLoading(true)
    setError('')
    const timer = setTimeout(() => {
      mediaApi
        .list(
          {
            q: trimmedQuery || undefined,
            type,
            sort,
            limit: PAGE_SIZE,
            offset: 0,
          },
          controller.signal,
        )
        .then((data) => {
          if (controller.signal.aborted || seq !== loadSeq.current) return
          setItems(data.items ?? [])
          setTotal(data.total ?? 0)
          setHasMore(Boolean(data.has_more))
        })
        .catch(() => {
          if (controller.signal.aborted || seq !== loadSeq.current) return
          setError(t('Could not load media. Try again.'))
        })
        .finally(() => {
          if (!controller.signal.aborted && seq === loadSeq.current) setLoading(false)
        })
    }, trimmedQuery ? 250 : 0)
    return () => {
      clearTimeout(timer)
      controller.abort()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [trimmedQuery, searchTooShort, type, sort, retryTick])

  // Deep-link: open the referenced file even when it is not on the
  // loaded first page — page through the inventory by id.
  useEffect(() => {
    if (!fileParam || loading) return
    if (selected?.id === fileParam) return
    const found = items.find((item) => item.id === fileParam)
    if (found) {
      setSelected(found)
      return
    }
    const controller = new AbortController()
    mediaApi
      .byId(fileParam, controller.signal)
      .then((item) => {
        if (!controller.signal.aborted && item) setSelected(item)
      })
      .catch(() => {
        // Keep the list visible; a stale or foreign ?file= id opens nothing.
      })
    return () => controller.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fileParam, items, loading])

  useEffect(() => {
    setCopied(false)
    setDownloadError('')
  }, [selected?.id])

  const description = (item: MediaItem) => {
    const parts: string[] = []
    if (item.room?.id && item.room.title) parts.push(item.room.title)
    if (item.sender) parts.push(item.sender)
    const when = relativeDate(item.created_at, language, t)
    if (when) parts.push(when)
    return parts.length ? parts.join(' · ') : sourceLabel(item, t)
  }

  const loadMore = async () => {
    if (loadingMore || !hasMore || searchTooShort) return
    setLoadingMore(true)
    try {
      const data = await mediaApi.list({
        q: trimmedQuery || undefined,
        type,
        sort,
        limit: PAGE_SIZE,
        offset: items.length,
      })
      setItems((old) => {
        const seen = new Set(old.map((i) => i.id))
        return [...old, ...(data.items ?? []).filter((i) => !seen.has(i.id))]
      })
      setTotal(data.total ?? total)
      setHasMore(Boolean(data.has_more))
    } catch {
      setError(t('Could not load more media. Try again.'))
    } finally {
      setLoadingMore(false)
    }
  }

  const openFile = (item: MediaItem) => {
    setSelected(item)
    const next = new URLSearchParams(params)
    next.set('file', item.id)
    setParams(next, { replace: true })
  }

  const closeDetail = () => {
    setSelected(null)
    const next = new URLSearchParams(params)
    next.delete('file')
    setParams(next, { replace: true })
  }

  const download = async (item: MediaItem): Promise<boolean> => {
    setDownloadError('')
    try {
      const res = await fetch(item.url, {
        headers: { Authorization: 'Bearer ' + getAuthToken() },
      })
      if (!res.ok) throw new Error()
      const blob = await res.blob()
      const objectUrl = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = objectUrl
      link.download = item.name
      link.click()
      setTimeout(() => URL.revokeObjectURL(objectUrl), 1000)
      return true
    } catch {
      setDownloadError(t('File unavailable. Try downloading again.'))
      return false
    }
  }

  const copyPublicLink = async (item: MediaItem) => {
    if (!item.public_url) return
    try {
      await navigator.clipboard.writeText(item.public_url)
    } catch {
      const field = document.createElement('textarea')
      field.value = item.public_url
      field.style.cssText = 'position:fixed;left:-9999px;top:0'
      document.body.appendChild(field)
      field.select()
      document.execCommand('copy')
      document.body.removeChild(field)
    }
    setCopied(true)
  }

  const resetFilters = () => {
    setQuery('')
    setType('')
    const next = new URLSearchParams(params)
    next.delete('q')
    setParams(next, { replace: true })
  }

  const downloadRow = async (item: MediaItem) => {
    setRowDownloadErrors((old) => ({ ...old, [item.id]: '' }))
    if (!await download(item)) {
      setRowDownloadErrors((old) => ({ ...old, [item.id]: t('File unavailable. Try downloading again.') }))
    }
  }

  const copyRowLink = async (item: MediaItem) => {
    if (!item.public_url) return
    try {
      await navigator.clipboard.writeText(item.public_url)
    } catch {
      const field = document.createElement('textarea')
      field.value = item.public_url
      field.style.cssText = 'position:fixed;left:-9999px;top:0'
      document.body.appendChild(field)
      field.select()
      const copied = document.execCommand('copy')
      document.body.removeChild(field)
      if (!copied) return
    }
    setCopiedRowId(item.id)
    window.setTimeout(() => setCopiedRowId((id) => id === item.id ? null : id), 1800)
  }

  const roomHref = selected?.room?.id
    ? `/inbox/${encodeURIComponent(selected.room.id)}${selected.message_id ? `?message=${encodeURIComponent(selected.message_id)}` : ''}`
    : ''

  const typeTabs = useMemo(
    () =>
      [
        { value: '' as TypeFilter, label: t('All') },
        { value: 'image' as TypeFilter, label: t('Images') },
        { value: 'document' as TypeFilter, label: t('Documents') },
        { value: 'text' as TypeFilter, label: t('Text') },
      ] as const,
    [t],
  )

  return (
    <section className="flex h-full min-h-0 min-w-0 flex-col" aria-label={t('Media')} data-testid="media-view">
      <PageHeader className="relative shrink-0">
        <div className="flex min-w-0 items-center gap-2">
          <PageHeaderBrand />
          <PageTitle>{t('Media')}</PageTitle>
        </div>
      </PageHeader>

      <div className="shrink-0 space-y-2.5 border-b border-border/40 px-4 py-3 sm:px-6">
        <div className="flex min-w-0 items-center gap-2">
          <ListSearch
            ref={searchInputRef}
            aria-label={t('Search files')}
            placeholder={t('Search files…')}
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'Escape') {
                event.preventDefault()
                setQuery('')
              }
            }}
            containerClassName="flex-1"
            className="[&::-webkit-search-cancel-button]:hidden"
            trailing={
              query ? (
                <button
                  type="button"
                  onClick={() => {
                    setQuery('')
                    searchInputRef.current?.focus()
                  }}
                  aria-label={t('Clear search')}
                  title={t('Clear search')}
                  className="inline-flex h-7 w-7 items-center justify-center rounded-sm text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <X className="h-3.5 w-3.5" aria-hidden="true" />
                </button>
              ) : undefined
            }
          />
          <label className="sr-only" htmlFor="media-sort">
            {t('Sort files')}
          </label>
          <select
            id="media-sort"
            value={sort}
            onChange={(event) => setSort(event.target.value as SortFilter)}
            className="h-11 shrink-0 rounded-md border border-border/40 bg-transparent px-2 text-sm text-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
            aria-label={t('Sort files')}
          >
            <option value="newest">{t('Newest')}</option>
            <option value="name">{t('Name')}</option>
            <option value="size">{t('Largest')}</option>
          </select>
        </div>
        <ListTabs aria-label={t('File type')}>
          {typeTabs.map((tab) => (
            <ListTab key={tab.value || 'all'} selected={type === tab.value} onClick={() => setType(tab.value)}>
              {tab.label}
            </ListTab>
          ))}
        </ListTabs>
        {searchTooShort && (
          <p className="text-xs text-muted-foreground" role="status">
            {t('Type at least 2 characters to search.')}
          </p>
        )}
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-1 sm:px-3" data-testid="media-list">
        {loading ? (
          <div role="status" className="flex items-center gap-2 px-3 py-8 text-sm text-muted-foreground">
            <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden="true" />
            {t('Loading files…')}
          </div>
        ) : error ? (
          <div className="px-3 py-8">
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
            <button
              type="button"
              className="action-secondary mt-3 inline-flex min-h-11 items-center px-4 text-sm"
              onClick={() => {
                setError('')
                setRetryTick((tick) => tick + 1)
              }}
            >
              {t('Try again')}
            </button>
          </div>
        ) : items.length === 0 && !searchTooShort ? (
          <div className="px-3 py-10">
            <p className="mb-2 text-xs tabular-nums text-muted-foreground" aria-live="polite">{total} {t('files')}</p>
            <p className="text-sm text-muted-foreground" role="status">
              {trimmedQuery || type ? t('No files match your search.') : t('No files yet. Files you share in chat will appear here.')}
            </p>
            {(trimmedQuery.length >= 2 || Boolean(type)) && (
              <button
                type="button"
                className="action-secondary mt-3 inline-flex min-h-11 items-center px-4 text-sm"
                onClick={resetFilters}
              >
                {t('Show all files')}
              </button>
            )}
          </div>
        ) : (
          <>
            {total > 0 && !searchTooShort && <p className="px-3 pt-3 text-xs tabular-nums text-muted-foreground" aria-live="polite">{total} {t('files')}</p>}
            <HairlineList as="ul" aria-label={t('Files')}>
              {items.map((item) => (
                <HairlineListItem
                  key={item.id}
                  as="li"
                  interactive
                  selected={selected?.id === item.id}
                  onClick={() => openFile(item)}
                  aria-label={`${t('Open')} ${item.name}`}
                  data-testid="media-row"
                  data-media-id={item.id}
                >
                  <ListRowContent
                    leading={fileIcon(item)}
                    title={item.name}
                    description={description(item)}
                    trailing={<span className="flex shrink-0 items-center gap-1.5 sm:gap-2">
                      <span className="hidden sm:inline">{formatSize(item.size)}</span>
                      <button
                        type="button"
                        aria-label={`${t('Download')} ${item.name}`}
                        title={`${t('Download')} ${item.name}`}
                        className="inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                        onClick={(event) => { event.stopPropagation(); void downloadRow(item) }}
                      ><Download className="h-4 w-4" aria-hidden="true" /></button>
                      {item.public_url && <button
                        type="button"
                        aria-label={`${t('Copy public link')} ${item.name}`}
                        title={`${t('Copy public link')} ${item.name}`}
                        className="inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                        onClick={(event) => { event.stopPropagation(); void copyRowLink(item) }}
                      >{copiedRowId === item.id ? <Check className="h-4 w-4" aria-hidden="true" /> : <Link2 className="h-4 w-4" aria-hidden="true" />}</button>}
                    </span>}
                  >
                    {copiedRowId === item.id && <span className="mt-1 block text-xs text-muted-foreground" role="status">{t('Link copied')}</span>}
                    {rowDownloadErrors[item.id] && <span className="mt-1 block text-xs text-destructive" role="alert">{rowDownloadErrors[item.id]}</span>}
                  </ListRowContent>
                </HairlineListItem>
              ))}
            </HairlineList>
            {hasMore && (
              <div className="flex justify-center px-3 py-4">
                <button
                  type="button"
                  className="action-secondary inline-flex min-h-11 items-center gap-2 px-4 text-sm"
                  onClick={() => void loadMore()}
                  disabled={loadingMore}
                >
                  {loadingMore && <LoaderCircle className="h-4 w-4 animate-spin" aria-hidden="true" />}
                  {t('Load more')}
                </button>
              </div>
            )}
          </>
        )}
      </div>

      <SlideDrawer
        isOpen={Boolean(selected)}
        onClose={closeDetail}
        title={selected?.name}
        description={selected ? [formatSize(selected.size), selected.type, sourceLabel(selected, t)].filter(Boolean).join(' · ') : undefined}
        size="md"
        data-testid="media-detail-drawer"
      >
        {selected && (
          <div className="space-y-5">
            <AttachmentGallery
              attachments={[{ id: selected.id, name: selected.name, type: selected.type, size: selected.size, url: selected.url }]}
            />

            <dl className="space-y-2 text-sm">
              <div className="flex items-baseline justify-between gap-4">
                <dt className="shrink-0 text-muted-foreground">{t('Size')}</dt>
                <dd className="tabular-nums text-foreground">{formatSize(selected.size)}</dd>
              </div>
              <div className="flex items-baseline justify-between gap-4">
                <dt className="shrink-0 text-muted-foreground">{t('Type')}</dt>
                <dd className="min-w-0 truncate text-foreground">{selected.type || '—'}</dd>
              </div>
              <div className="flex items-baseline justify-between gap-4">
                <dt className="shrink-0 text-muted-foreground">{t('Uploaded')}</dt>
                <dd className="text-foreground">
                  {new Date(selected.created_at).toLocaleString(language, {
                    day: 'numeric',
                    month: 'short',
                    year: 'numeric',
                    hour: '2-digit',
                    minute: '2-digit',
                  })}
                </dd>
              </div>
              <div className="flex items-baseline justify-between gap-4">
                <dt className="shrink-0 text-muted-foreground">{t('Source')}</dt>
                <dd className="text-foreground">{sourceLabel(selected, t)}</dd>
              </div>
              {selected.sender && (
                <div className="flex items-baseline justify-between gap-4">
                  <dt className="shrink-0 text-muted-foreground">{t('Sender')}</dt>
                  <dd className="min-w-0 truncate text-foreground">{selected.sender}</dd>
                </div>
              )}
              {selected.room?.id && selected.room.title && (
                <div className="flex items-baseline justify-between gap-4">
                  <dt className="shrink-0 text-muted-foreground">{t('Conversation')}</dt>
                  <dd className="min-w-0 truncate text-foreground">{selected.room.title}</dd>
                </div>
              )}
            </dl>

            <div className="space-y-2">
              <div className="flex flex-wrap gap-2">
                <button
                  type="button"
                  className="action-primary inline-flex min-h-11 items-center gap-2 px-4 text-sm"
                  onClick={() => void download(selected)}
                >
                  <Download className="h-4 w-4" aria-hidden="true" />
                  {t('Download')}
                </button>
                {selected.public_url ? (
                  <button
                    type="button"
                    className="action-secondary inline-flex min-h-11 items-center gap-2 px-4 text-sm"
                    onClick={() => void copyPublicLink(selected)}
                    aria-live="polite"
                  >
                    {copied ? (
                      <>
                        <Check className="h-4 w-4" aria-hidden="true" />
                        {t('Link copied')}
                      </>
                    ) : (
                      <>
                        <Link2 className="h-4 w-4" aria-hidden="true" />
                        {t('Copy public link')}
                      </>
                    )}
                  </button>
                ) : null}
                {roomHref && (
                  <Link
                    to={roomHref}
                    className="action-secondary inline-flex min-h-11 items-center gap-2 px-4 text-sm"
                  >
                    <ArrowUpRight className="h-4 w-4" aria-hidden="true" />
                    {t('Open conversation')}
                  </Link>
                )}
              </div>
              {!selected.public_url && (
                <p className="text-xs text-muted-foreground">{t('Public link unavailable for this file')}</p>
              )}
              {downloadError && (
                <p role="alert" className="text-xs text-destructive">
                  {downloadError}
                </p>
              )}
              {copied && selected.public_url && (
                <p className="break-all text-xs text-muted-foreground" aria-live="polite">
                  {selected.public_url}
                </p>
              )}
            </div>
          </div>
        )}
      </SlideDrawer>
    </section>
  )
}
