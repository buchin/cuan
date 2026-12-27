import { SurfaceHeader } from '../layout/SurfaceHeader'
import { InternalVisibility } from '../ui/InternalVisibility'
import React, {
  useState,
  useEffect,
  useRef,
  useId,
  type ReactNode,
  isValidElement,
  cloneElement,
} from 'react'
import {
  X,
  Download,
  LoaderCircle,
  Copy,
  Check,
  FileText,
  FileCode,
  Image as ImageIcon,
  GitCompare,
  Terminal,
  Info,
  Lightbulb,
  AlertCircle,
  AlertTriangle,
  ShieldAlert,
  Eye,
  Code,
  FileQuestion,
  ZoomIn,
  ZoomOut,
  ChevronLeft,
  ChevronRight,
  RefreshCw,
  Table as TableIcon,
} from 'lucide-react'
import ReactMarkdown, { defaultUrlTransform } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { MermaidDiagram } from '../ui/MermaidDiagram'
import { trapDialogFocus } from '../../lib/dialog'
import { getAuthToken } from '../../api/client'
import type { Attachment } from '../../features/inbox/Attachments'
import { useLanguage } from '../../context/LanguageContext'
import {
  isMarkdownFile,
  isImageFile,
  isHtmlFile,
  isSvgFile,
  isCsvFile,
  isDiffFile,
  isLogFile,
  isJsonFile,
  isCodeFile,
  isTextFile,
  isPreviewableFile,
  resolveAttachmentUrl,
} from './filePreviewUtils'

export {
  isMarkdownFile,
  isImageFile,
  isHtmlFile,
  isSvgFile,
  isCsvFile,
  isDiffFile,
  isLogFile,
  isJsonFile,
  isCodeFile,
  isTextFile,
  isPreviewableFile,
}

export function parseCsv(text: string): { headers: string[]; rows: string[][] } {
  const lines = text.trim().split(/\r?\n/)
  if (!lines.length || !lines[0].trim()) return { headers: [], rows: [] }

  let delimiter = ','
  if (lines[0].includes('\t') && !lines[0].includes(',')) {
    delimiter = '\t'
  } else if (lines[0].includes(';') && !lines[0].includes(',')) {
    delimiter = ';'
  }

  const parseLine = (line: string): string[] => {
    const result: string[] = []
    let current = ''
    let inQuotes = false
    for (let i = 0; i < line.length; i++) {
      const char = line[i]
      if (char === '"' || char === "'") {
        if (inQuotes && line[i + 1] === char) {
          current += char
          i++
        } else {
          inQuotes = !inQuotes
        }
      } else if (char === delimiter && !inQuotes) {
        result.push(current.trim())
        current = ''
      } else {
        current += char
      }
    }
    result.push(current.trim())
    return result
  }

  const headers = parseLine(lines[0])
  const rows = lines.slice(1).filter((l) => l.trim().length > 0).map(parseLine)
  return { headers, rows }
}

function safeLinkUrl(url: string) {
  const safe = defaultUrlTransform(url)
  if (/[\u0000-\u0020\\]/.test(safe)) return ''
  return /^(https?:\/\/|mailto:|\/(?!\/)|#)/i.test(safe) ? safe : ''
}

// Token-based syntax highlighter for common programming languages & JSON
function highlightCodeTokens(code: string): ReactNode[] {
  const tokenRegex =
    /(\/\/[^\n]*|\/\*[\s\S]*?\*\/|#[^\n]*)|("(?:\\.|[^"\\])*"|'[^']*'|`[^`]*`)|(\b(?:const|let|var|function|return|if|else|for|while|import|export|from|type|interface|class|package|func|struct|def|async|await|true|false|null|nil|SELECT|FROM|WHERE|INSERT|UPDATE|DELETE|default|case|switch|break|continue|try|catch|finally|throw|new|this|typeof|instanceof)\b)|(\b\d+(?:\.\d+)?\b)|(\b[A-Z][a-zA-Z0-9_]*\b)/g

  const nodes: ReactNode[] = []
  let lastIndex = 0
  let match: RegExpExecArray | null
  let key = 0

  while ((match = tokenRegex.exec(code)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(
        <span key={key++}>{code.slice(lastIndex, match.index)}</span>,
      )
    }
    if (match[1]) {
      // Comment
      nodes.push(
        <span key={key++} className="italic text-muted-foreground">
          {match[1]}
        </span>,
      )
    } else if (match[2]) {
      // String
      nodes.push(
        <span
          key={key++}
          className="text-emerald-600 dark:text-emerald-400"
        >
          {match[2]}
        </span>,
      )
    } else if (match[3]) {
      // Keyword
      nodes.push(
        <span
          key={key++}
          className="font-semibold text-purple-600 dark:text-purple-400"
        >
          {match[3]}
        </span>,
      )
    } else if (match[4]) {
      // Number
      nodes.push(
        <span key={key++} className="text-amber-600 dark:text-amber-400">
          {match[4]}
        </span>,
      )
    } else if (match[5]) {
      // Type or Class
      nodes.push(
        <span
          key={key++}
          className="text-sky-600 dark:text-sky-400 font-medium"
        >
          {match[5]}
        </span>,
      )
    }
    lastIndex = tokenRegex.lastIndex
  }

  if (lastIndex < code.length) {
    nodes.push(<span key={key++}>{code.slice(lastIndex)}</span>)
  }

  return nodes
}

// Code block with syntax highlighting and copy button
function CodeBlock({ children }: { children?: ReactNode }) {
  const element = isValidElement<{ children?: ReactNode; className?: string }>(
    children,
  )
    ? children
    : null
  const rawText = String(element?.props.children ?? '').replace(/\n$/, '')
  const language =
    element?.props.className?.replace(/^language-/, '') || 'text'
  const lang = language.toLowerCase()
  if (lang === 'mermaid' || lang === 'flowchart') {
    return <MermaidDiagram code={rawText} />
  }
  const [copied, setCopied] = useState(false)
  const timer = useRef<ReturnType<typeof setTimeout>>()

  useEffect(() => () => clearTimeout(timer.current), [])

  const handleCopy = async () => {
    clearTimeout(timer.current)
    try {
      await navigator.clipboard.writeText(rawText)
      setCopied(true)
    } catch {
      const field = document.createElement('textarea')
      field.value = rawText
      field.style.cssText = 'position:fixed;left:-9999px;top:0'
      document.body.appendChild(field)
      try {
        field.select()
        document.execCommand('copy')
        setCopied(true)
      } catch {
        // Fallback failed
      } finally {
        field.remove()
      }
    }
    timer.current = setTimeout(() => setCopied(false), 2500)
  }

  return (
    <div className="my-3 overflow-hidden rounded-lg border border-border bg-muted/40 text-xs">
      <div className="flex items-center justify-between border-b border-border bg-muted/60 px-3 py-1.5 font-mono text-muted-foreground">
        <span className="font-semibold uppercase tracking-wider text-[11px]">
          {language}
        </span>
        <button
          type="button"
          onClick={handleCopy}
          aria-label={copied ? 'Code copied' : 'Copy code'}
          className="inline-flex min-h-8 min-w-8 items-center gap-1.5 rounded px-2 py-0.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring"
        >
          {copied ? (
            <>
              <Check className="h-3.5 w-3.5 text-emerald-500" />
              <span className="text-emerald-600 dark:text-emerald-400 font-sans">
                Copied
              </span>
            </>
          ) : (
            <>
              <Copy className="h-3.5 w-3.5" />
              <span className="font-sans">Copy</span>
            </>
          )}
        </button>
      </div>
      <pre
        tabIndex={0}
        aria-label={`${language} code block`}
        className="overflow-x-auto p-3.5 font-mono text-xs leading-relaxed"
      >
        <code>{highlightCodeTokens(rawText)}</code>
      </pre>
    </div>
  )
}

// GitHub-style Alert Callout blockquote parser & renderer
function CalloutBlockquote({ children }: { children?: ReactNode }) {
  const childArray = React.Children.toArray(children)
  const firstElement = childArray.find((c) => isValidElement(c)) as
    | React.ReactElement<{ children?: ReactNode }>
    | undefined

  if (firstElement && firstElement.props && firstElement.props.children) {
    const pChildren = React.Children.toArray(firstElement.props.children)
    const firstText = pChildren[0]
    if (typeof firstText === 'string') {
      const match = firstText.match(
        /^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?:\s*\n|\s+)?([\s\S]*)$/i,
      )
      if (match) {
        const type = match[1].toLowerCase() as
          | 'note'
          | 'tip'
          | 'important'
          | 'warning'
          | 'caution'
        const remainder = match[2]
        const newPChildren = remainder
          ? [remainder, ...pChildren.slice(1)]
          : pChildren.slice(1)
        const updatedFirst =
          newPChildren.length > 0
            ? cloneElement(firstElement, {}, ...newPChildren)
            : null
        const restElements = childArray.filter((c) => c !== firstElement)

        const alertStyles = {
          note: {
            container:
              'border-l-4 border-blue-500 bg-blue-50/70 dark:bg-blue-950/30 text-blue-950 dark:text-blue-100',
            header: 'text-blue-600 dark:text-blue-400',
            icon: <Info className="h-4 w-4 shrink-0 text-blue-500" />,
            title: 'Note',
          },
          tip: {
            container:
              'border-l-4 border-emerald-500 bg-emerald-50/70 dark:bg-emerald-950/30 text-emerald-950 dark:text-emerald-100',
            header: 'text-emerald-600 dark:text-emerald-400',
            icon: <Lightbulb className="h-4 w-4 shrink-0 text-emerald-500" />,
            title: 'Tip',
          },
          important: {
            container:
              'border-l-4 border-purple-500 bg-purple-50/70 dark:bg-purple-950/30 text-purple-950 dark:text-purple-100',
            header: 'text-purple-600 dark:text-purple-400',
            icon: (
              <AlertCircle className="h-4 w-4 shrink-0 text-purple-500" />
            ),
            title: 'Important',
          },
          warning: {
            container:
              'border-l-4 border-amber-500 bg-amber-50/70 dark:bg-amber-950/30 text-amber-950 dark:text-amber-100',
            header: 'text-amber-600 dark:text-amber-400',
            icon: (
              <AlertTriangle className="h-4 w-4 shrink-0 text-amber-500" />
            ),
            title: 'Warning',
          },
          caution: {
            container:
              'border-l-4 border-destructive bg-destructive/10 text-destructive-foreground',
            header: 'text-destructive',
            icon: <ShieldAlert className="h-4 w-4 shrink-0 text-destructive" />,
            title: 'Caution',
          },
        }[type]

        return (
          <div
            role="region"
            aria-label={`${alertStyles.title} callout`}
            className={`my-4 rounded-r-lg p-3 text-xs leading-relaxed ${alertStyles.container}`}
          >
            <div
              className={`mb-1.5 flex items-center gap-1.5 font-semibold uppercase tracking-wider text-[11px] ${alertStyles.header}`}
            >
              {alertStyles.icon}
              <span>{alertStyles.title}</span>
            </div>
            <div className="space-y-1.5 [&>p]:leading-relaxed">
              {updatedFirst}
              {restElements}
            </div>
          </div>
        )
      }
    }
  }

  return (
    <blockquote className="my-3 border-l-4 border-muted-foreground/30 pl-4 py-1 italic text-muted-foreground text-xs leading-relaxed">
      {children}
    </blockquote>
  )
}

// Diff Viewer component with line numbers and unified additions/deletions styling
function DiffViewer({ content }: { content: string }) {
  const lines = content.split('\n')
  return (
    <div className="overflow-x-auto rounded-lg border border-border bg-muted/20 font-mono text-xs">
      <table className="w-full border-collapse">
        <tbody>
          {lines.map((line, index) => {
            const isChunk = line.startsWith('@@')
            const isAdd = line.startsWith('+') && !line.startsWith('+++')
            const isDel = line.startsWith('-') && !line.startsWith('---')
            const isHeader =
              line.startsWith('diff --git') ||
              line.startsWith('index ') ||
              line.startsWith('--- ') ||
              line.startsWith('+++ ')

            let lineStyle = 'text-foreground'
            let rowStyle = 'hover:bg-muted/40 transition-colors'
            let marker = ' '

            if (isChunk) {
              rowStyle = 'bg-sky-500/10 text-sky-700 dark:text-sky-300 font-semibold'
              lineStyle = 'text-sky-700 dark:text-sky-300'
              marker = ' '
            } else if (isAdd) {
              rowStyle = 'bg-emerald-500/15 dark:bg-emerald-950/40 text-emerald-800 dark:text-emerald-200'
              lineStyle = 'text-emerald-800 dark:text-emerald-200'
              marker = '+'
            } else if (isDel) {
              rowStyle = 'bg-rose-500/15 dark:bg-rose-950/40 text-rose-800 dark:text-rose-200'
              lineStyle = 'text-rose-800 dark:text-rose-200'
              marker = '-'
            } else if (isHeader) {
              rowStyle = 'bg-muted/60 text-muted-foreground font-semibold'
              lineStyle = 'text-muted-foreground'
            }

            return (
              <tr key={index} className={`${rowStyle} border-b border-border/30 last:border-b-0`}>
                <td className="w-10 select-none py-0.5 pr-2 pl-3 text-right text-[11px] text-muted-foreground/60 border-r border-border/40 font-mono">
                  {index + 1}
                </td>
                <td className="w-4 select-none px-1 text-center font-bold font-mono opacity-70">
                  {marker}
                </td>
                <td className="py-0.5 px-2 font-mono whitespace-pre leading-relaxed select-text">
                  <span className={lineStyle}>{line.substring(marker !== ' ' ? 1 : 0)}</span>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

// Code & Text Viewer with line numbers
function CodeWithLineNumbers({ content, language }: { content: string; language?: string }) {
  const lines = content.split('\n')
  return (
    <div
      aria-label={language ? `${language} code block` : 'code block'}
      className="overflow-x-auto rounded-lg border border-border bg-muted/20 font-mono text-xs"
    >
      <table className="w-full border-collapse">
        <tbody>
          {lines.map((line, index) => (
            <tr key={index} className="hover:bg-muted/40 transition-colors border-b border-border/20 last:border-b-0">
              <td className="w-10 select-none py-0.5 pr-2 pl-3 text-right text-[11px] text-muted-foreground/50 border-r border-border/40 font-mono">
                {index + 1}
              </td>
              <td className="py-0.5 px-3 font-mono whitespace-pre leading-relaxed select-text">
                <code>{highlightCodeTokens(line)}</code>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

// Visual HTML renderer inside a safe sandboxed iframe
function HtmlVisualView({ content, title }: { content: string; title: string }) {
  return (
    <div className="w-full flex-1 flex flex-col space-y-2">
      <div className="overflow-hidden rounded-lg border border-border bg-white shadow-xs min-h-[480px] h-[65dvh]">
        <iframe
          srcDoc={content}
          sandbox="allow-same-origin"
          title={title}
          className="w-full h-full border-0 bg-white"
        />
      </div>
    </div>
  )
}

// Visual CSV / TSV data table renderer
function CsvTableView({ content }: { content: string }) {
  const { headers, rows } = parseCsv(content)
  if (headers.length === 0 && rows.length === 0) {
    return (
      <div className="py-8 text-center text-xs text-muted-foreground">
        Tabel CSV kosong.
      </div>
    )
  }
  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between text-xs text-muted-foreground px-1">
        <span className="font-mono text-[11px] bg-muted/60 px-2 py-0.5 rounded border border-border/50">
          {rows.length} baris · {headers.length} kolom
        </span>
      </div>
      <div className="overflow-x-auto rounded-lg border border-border bg-card shadow-xs max-h-[60dvh]">
        <table className="w-full border-collapse text-left text-xs">
          <thead className="border-b border-border bg-muted/90 sticky top-0 z-10 backdrop-blur-sm">
            <tr>
              <th className="w-12 px-3 py-2 text-center text-[10px] font-mono text-muted-foreground/70 border-r border-border/40 select-none">
                #
              </th>
              {headers.map((h, i) => (
                <th
                  key={i}
                  className="px-3.5 py-2 font-semibold text-foreground uppercase tracking-wider text-[11px] whitespace-nowrap"
                >
                  {h || `Col ${i + 1}`}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y divide-border/40">
            {rows.map((row, rIdx) => (
              <tr
                key={rIdx}
                className="hover:bg-muted/30 transition-colors odd:bg-muted/10"
              >
                <td className="px-3 py-1.5 text-center text-[10px] font-mono text-muted-foreground/60 border-r border-border/40 select-none">
                  {rIdx + 1}
                </td>
                {headers.map((_, cIdx) => (
                  <td
                    key={cIdx}
                    className="px-3.5 py-1.5 text-foreground/90 font-mono whitespace-nowrap"
                  >
                    {row[cIdx] ?? ''}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}

// Visual JSON inspector (table for array of records, structured card for objects)
function JsonVisualView({ content }: { content: string }) {
  let parsed: any = null
  let isArrayOfObjects = false
  try {
    parsed = JSON.parse(content)
    if (
      Array.isArray(parsed) &&
      parsed.length > 0 &&
      typeof parsed[0] === 'object' &&
      parsed[0] !== null
    ) {
      isArrayOfObjects = true
    }
  } catch {
    return <CodeWithLineNumbers content={content} language="json" />
  }

  if (isArrayOfObjects) {
    const keys: string[] = Array.from(
      new Set(
        parsed.flatMap((item: any) =>
          typeof item === 'object' && item !== null ? Object.keys(item) : [],
        ),
      ),
    )
    return (
      <div className="space-y-2">
        <div className="flex items-center justify-between text-xs text-muted-foreground px-1">
          <span className="font-mono text-[11px] bg-muted/60 px-2 py-0.5 rounded border border-border/50">
            {parsed.length} item · {keys.length} properti
          </span>
        </div>
        <div className="overflow-x-auto rounded-lg border border-border bg-card shadow-xs max-h-[60dvh]">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="border-b border-border bg-muted/90 sticky top-0 z-10 backdrop-blur-sm">
              <tr>
                <th className="w-12 px-3 py-2 text-center text-[10px] font-mono text-muted-foreground/70 border-r border-border/40 select-none">
                  #
                </th>
                {keys.map((k: string) => (
                  <th
                    key={k}
                    className="px-3.5 py-2 font-semibold text-foreground uppercase tracking-wider text-[11px] whitespace-nowrap"
                  >
                    {k}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody className="divide-y divide-border/40">
              {parsed.map((item: any, rIdx: number) => (
                <tr
                  key={rIdx}
                  className="hover:bg-muted/30 transition-colors odd:bg-muted/10"
                >
                  <td className="px-3 py-1.5 text-center text-[10px] font-mono text-muted-foreground/60 border-r border-border/40 select-none">
                    {rIdx + 1}
                  </td>
                  {keys.map((k: string) => {
                    const record = item as Record<string, unknown>
                    const val = record?.[k]
                    const valStr =
                      typeof val === 'object' && val !== null
                        ? JSON.stringify(val)
                        : String(val ?? '')
                    return (
                      <td
                        key={k}
                        className="px-3.5 py-1.5 text-foreground/90 font-mono whitespace-nowrap max-w-xs truncate"
                        title={valStr}
                      >
                        {valStr}
                      </td>
                    )
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    )
  }

  return (
    <div className="space-y-3">
      <div className="rounded-lg border border-border bg-card p-4 space-y-2">
        <div className="flex items-center justify-between text-xs text-muted-foreground mb-1">
          <span className="font-semibold uppercase tracking-wider text-[11px]">
            Struktur Data JSON
          </span>
        </div>
        <pre className="p-3 bg-muted/30 rounded-md overflow-x-auto font-mono text-xs leading-relaxed text-foreground select-text">
          <code>{highlightCodeTokens(JSON.stringify(parsed, null, 2))}</code>
        </pre>
      </div>
    </div>
  )
}

// Visual SVG renderer with zoom & dimension detection
function SvgVisualView({
  content,
  imageUrl,
  title,
  zoomScale,
  onDimensions,
  onToggleZoom,
}: {
  content: string
  imageUrl: string
  title: string
  zoomScale: number
  onDimensions?: (dim: { width: number; height: number }) => void
  onToggleZoom: () => void
}) {
  const src =
    imageUrl ||
    (content
      ? `data:image/svg+xml;utf8,${encodeURIComponent(content)}`
      : '')
  return (
    <div className="flex flex-col items-center justify-center min-h-[350px] w-full overflow-auto rounded-lg border border-border bg-muted/10 p-4">
      {src ? (
        <img
          src={src}
          alt={title}
          onLoad={(e) => {
            if (onDimensions) {
              onDimensions({
                width: e.currentTarget.naturalWidth,
                height: e.currentTarget.naturalHeight,
              })
            }
          }}
          style={{
            transform: zoomScale !== 1 ? `scale(${zoomScale})` : undefined,
          }}
          className={`max-w-full rounded-md object-contain transition-all duration-200 ${
            zoomScale > 1 ? 'cursor-zoom-out' : 'cursor-zoom-in max-h-[65dvh]'
          }`}
          onClick={onToggleZoom}
        />
      ) : (
        <div className="flex items-center gap-2 text-sm text-muted-foreground">
          <LoaderCircle className="h-4 w-4 animate-spin" />
          <span>Memuat visual SVG…</span>
        </div>
      )}
    </div>
  )
}

export function FilePreviewModal({
  internal = false,
  open,
  attachment,
  onClose,
  onDownload,
  galleryItems,
  galleryIndex,
  onGalleryNavigate,
}: {
  internal?: boolean
  open: boolean
  attachment: Attachment
  onClose: () => void
  onDownload?: () => void
  galleryItems?: Attachment[]
  galleryIndex?: number
  onGalleryNavigate?: (index: number) => void
}) {
  const { t } = useLanguage()
  const dialogRef = useRef<HTMLDialogElement>(null)
  const headingId = useId()

  const [content, setContent] = useState('')
  const [imageUrl, setImageUrl] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [copied, setCopied] = useState(false)
  const [viewMode, setViewMode] = useState<'preview' | 'raw'>('preview')
  const [zoomLevel, setZoomLevel] = useState<number>(1)
  const [imgDimensions, setImgDimensions] = useState<{
    width: number
    height: number
  } | null>(null)
  const copyTimer = useRef<ReturnType<typeof setTimeout>>()
  const imageBlobUrl = useRef<string>('')

  const isMd = isMarkdownFile(attachment.name)
  const isImg = isImageFile(attachment.name, attachment.type)
  const isHtml = isHtmlFile(attachment.name, attachment.type)
  const isSvg = isSvgFile(attachment.name, attachment.type)
  const isCsv = isCsvFile(attachment.name, attachment.type)
  const isDiff = isDiffFile(attachment.name)
  const isLog = isLogFile(attachment.name)
  const isJson = isJsonFile(attachment.name, attachment.type)
  const isCode = isCodeFile(attachment.name)
  const isSupportedPreview = isPreviewableFile(attachment.name, attachment.type)

  // Types that support toggling between visual preview and source code
  const hasToggle = isHtml || isMd || isSvg || isJson || isCsv || isDiff

  // Gallery navigation is opt-in: only a caller that hands over the sibling
  // images of one message (AttachmentGallery) enables it. Single-file callers
  // (AttachmentFile, TaskTerminal) omit these props and keep the original
  // behaviour. Every gallery item is navigable — raster images and SVG alike
  // — so a mixed gallery never strands the user on an SVG; non-image previews
  // (HTML/CSV/JSON/Markdown/documents) are never gallery items. The modal
  // itself filters the hand-over to navigable images so the counter, keys
  // and swipe always agree with the rendered list.
  const navigableGalleryItems = (galleryItems ?? []).filter((item) =>
    isImageFile(item.name, item.type),
  )
  const galleryTotal = navigableGalleryItems.length
  const isGalleryNavEnabled =
    isImg && galleryTotal > 1 && Boolean(onGalleryNavigate)
  const foundGalleryIndex = navigableGalleryItems.findIndex(
    (item) => item.id === attachment.id,
  )
  const clampedGalleryIndex =
    galleryIndex != null
      ? Math.min(Math.max(galleryIndex, 0), galleryTotal - 1)
      : -1
  // The parent's index is authoritative when it still points at the active
  // attachment (it stays correct even for duplicate ids); otherwise fall
  // back to locating the attachment in the navigable list.
  const activeGalleryIndex = isGalleryNavEnabled
    ? clampedGalleryIndex >= 0 &&
      navigableGalleryItems[clampedGalleryIndex]?.id === attachment.id
      ? clampedGalleryIndex
      : foundGalleryIndex >= 0
        ? foundGalleryIndex
        : Math.max(clampedGalleryIndex, 0)
    : 0
  const goToGalleryIndex = (index: number) => {
    if (!isGalleryNavEnabled || !onGalleryNavigate) return
    const next = Math.min(Math.max(index, 0), galleryTotal - 1)
    if (next !== activeGalleryIndex) onGalleryNavigate(next)
  }
  const showPreviousImage = () => goToGalleryIndex(activeGalleryIndex - 1)
  const showNextImage = () => goToGalleryIndex(activeGalleryIndex + 1)

  const touchStartRef = useRef<{ x: number; y: number; id: number } | null>(null)
  const swipedRef = useRef(false)

  const fetchContent = async (
    target: Attachment = attachment,
    isCurrent?: () => boolean,
  ) => {
    const targetIsImg = isImageFile(target.name, target.type)
    const targetIsSvg = isSvgFile(target.name, target.type)
    const stale = () => Boolean(isCurrent && !isCurrent())
    setLoading(true)
    setError('')
    try {
      const targetUrl = resolveAttachmentUrl(target)
      const sep = targetUrl.includes('?') ? '&' : '?'
      const previewUrl = `${targetUrl}${sep}preview=1`
      const res = await fetch(previewUrl, {
        headers: { Authorization: 'Bearer ' + getAuthToken() },
      })
      if (stale()) return
      if (!res.ok) {
        throw new Error(
          t('Could not load file preview.') + ` (Status: ${res.status})`,
        )
      }

      if (targetIsImg && !targetIsSvg) {
        const blob = await res.blob()
        if (stale()) return
        if (imageBlobUrl.current) URL.revokeObjectURL(imageBlobUrl.current)
        const url = URL.createObjectURL(blob)
        imageBlobUrl.current = url
        setImageUrl(url)
      } else {
        const text = await res.text()
        if (stale()) return
        setContent(text)
        if (targetIsSvg) {
          try {
            const blob = new Blob([text], { type: 'image/svg+xml' })
            if (imageBlobUrl.current) URL.revokeObjectURL(imageBlobUrl.current)
            const url = URL.createObjectURL(blob)
            imageBlobUrl.current = url
            setImageUrl(url)
          } catch {
            // fallback to text
          }
        }
      }
    } catch (e) {
      if (stale()) return
      setError(
        e instanceof Error
          ? e.message
          : t('File unavailable. Try downloading again.'),
      )
    } finally {
      if (!stale()) setLoading(false)
    }
  }

  // Dialog lifecycle (showModal/focus restore) intentionally depends only on
  // `open`, so gallery navigation — which swaps `attachment` while open —
  // never closes/reopens the dialog or steals focus back to the page behind it.
  useEffect(() => {
    if (!open) return
    const prevActive = document.activeElement as HTMLElement | null
    const dialog = dialogRef.current
    if (dialog && !dialog.open) dialog.showModal()

    return () => {
      if (dialog?.open) dialog.close()
      if (prevActive?.isConnected) prevActive.focus()
      clearTimeout(copyTimer.current)
    }
  }, [open])

  // Per-file state: every (re)target — first open or gallery navigation —
  // resets zoom, dimensions and previous loading/error content, then fetches
  // the active file. The cancellation guard drops late responses from a
  // previously shown image so stale content can never overwrite the new one.
  useEffect(() => {
    if (!open) return
    let cancelled = false
    setContent('')
    setImageUrl('')
    setError('')
    setZoomLevel(1)
    setImgDimensions(null)
    setViewMode('preview')
    swipedRef.current = false
    touchStartRef.current = null

    if (isSupportedPreview) {
      void fetchContent(attachment, () => !cancelled)
    }

    return () => {
      cancelled = true
      if (imageBlobUrl.current) {
        URL.revokeObjectURL(imageBlobUrl.current)
        imageBlobUrl.current = ''
      }
    }
    // fetchContent intentionally reads the attachment captured for this target.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, attachment.id, attachment.url, attachment.name, attachment.type])

  // Fallback keyboard navigation for when focus sits outside the dialog
  // chrome (e.g. after clicking the image itself): while a gallery preview
  // is open, arrow keys still move between images. Events originating
  // inside the dialog are handled — and stopped — by its onKeyDown above,
  // so this listener never double-navigates.
  useEffect(() => {
    if (!open || !isGalleryNavEnabled) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
      const target = event.target as HTMLElement | null
      if (target?.closest?.('input, textarea, select, [contenteditable="true"]')) return
      event.preventDefault()
      const nextIndex =
        event.key === 'ArrowLeft' ? activeGalleryIndex - 1 : activeGalleryIndex + 1
      const clamped = Math.min(Math.max(nextIndex, 0), galleryTotal - 1)
      if (clamped !== activeGalleryIndex) onGalleryNavigate?.(clamped)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [open, isGalleryNavEnabled, activeGalleryIndex, galleryTotal, onGalleryNavigate])

  const handleDownload = () => {
    if (onDownload) {
      onDownload()
    } else {
      const link = document.createElement('a')
      link.href = resolveAttachmentUrl(attachment)
      link.download = attachment.name
      link.target = '_blank'
      link.rel = 'noopener noreferrer'
      link.click()
    }
  }

  const handleCopyContent = async () => {
    clearTimeout(copyTimer.current)
    const textToCopy = isJson && content ? getFormattedJson(content) : content
    try {
      await navigator.clipboard.writeText(textToCopy)
      setCopied(true)
    } catch {
      const ta = document.createElement('textarea')
      ta.value = textToCopy
      ta.style.cssText = 'position:fixed;left:-9999px;top:0'
      document.body.appendChild(ta)
      ta.select()
      document.execCommand('copy')
      document.body.removeChild(ta)
      setCopied(true)
    }
    copyTimer.current = setTimeout(() => setCopied(false), 2000)
  }

  function getFormattedJson(str: string): string {
    try {
      const parsed = JSON.parse(str)
      return JSON.stringify(parsed, null, 2)
    } catch {
      return str
    }
  }

  if (!open) return null

  // Format file size
  const formattedSize =
    attachment.size < 1024
      ? `${attachment.size} B`
      : attachment.size < 1024 * 1024
        ? `${Math.round(attachment.size / 1024)} KB`
        : `${(attachment.size / (1024 * 1024)).toFixed(1)} MB`

  const displayedRawContent =
    isJson && content ? getFormattedJson(content) : content

  const fileTypeLabel = isHtml
    ? 'HTML'
    : isMd
      ? 'Markdown'
      : isSvg
        ? 'SVG'
        : isCsv
          ? 'CSV'
          : isImg
            ? 'Image'
            : isDiff
              ? 'Diff'
              : isLog
                ? 'Log'
                : isJson
                  ? 'JSON'
                  : isCode
                    ? 'Code'
                    : isSupportedPreview
                      ? 'Text'
                      : 'Binary'

  const fileTypeIcon = isHtml ? (
    <Code className="h-4 w-4" />
  ) : isCsv ? (
    <TableIcon className="h-4 w-4" />
  ) : isSvg || isImg ? (
    <ImageIcon className="h-4 w-4" />
  ) : isDiff ? (
    <GitCompare className="h-4 w-4" />
  ) : isLog ? (
    <Terminal className="h-4 w-4" />
  ) : isCode ? (
    <FileCode className="h-4 w-4" />
  ) : isSupportedPreview ? (
    <FileText className="h-4 w-4" />
  ) : (
    <FileQuestion className="h-4 w-4" />
  )

  const toggleVisualLabel = isCsv
    ? t('Visual Table')
    : isHtml
      ? t('Visual Preview')
      : isMd
        ? t('Preview')
        : t('Visual Preview')

  const toggleSourceLabel = isCode || isHtml || isSvg
    ? t('Source Code')
    : isJson || isCsv
      ? t('Source Code')
      : t('Raw')

  // Shared gallery touch handling for every stage (raster, SVG, raw SVG):
  // a horizontal swipe changes image only at Fit zoom in the visual view;
  // when zoomed in the gesture belongs to panning, and in the raw source
  // view it belongs to scrolling the code.
  const handleGalleryTouchStart = (e: React.TouchEvent) => {
    if (!isGalleryNavEnabled || zoomLevel !== 1 || (isSvg && viewMode === 'raw')) {
      touchStartRef.current = null
      return
    }
    const touch = e.changedTouches[0]
    touchStartRef.current = touch
      ? { x: touch.clientX, y: touch.clientY, id: touch.identifier }
      : null
  }
  const handleGalleryTouchEnd = (e: React.TouchEvent) => {
    const start = touchStartRef.current
    touchStartRef.current = null
    if (
      !start ||
      !isGalleryNavEnabled ||
      zoomLevel !== 1 ||
      (isSvg && viewMode === 'raw')
    )
      return
    const touch = e.changedTouches[0]
    if (!touch || touch.identifier !== start.id) return
    const dx = touch.clientX - start.x
    const dy = touch.clientY - start.y
    if (Math.abs(dx) >= 48 && Math.abs(dx) > Math.abs(dy) * 1.5) {
      swipedRef.current = true
      if (dx < 0) showNextImage()
      else showPreviousImage()
    }
  }

  // Prev/next chrome + counter, rendered inside every gallery stage
  // (including loading and error states) so touch navigation never
  // disappears while an image is loading or failed to load.
  const galleryControls = isGalleryNavEnabled ? (
    <>
      <button
        type="button"
        data-testid="gallery-prev"
        onClick={showPreviousImage}
        aria-label={t('Previous image')}
        aria-disabled={activeGalleryIndex <= 0}
        title={t('Previous image')}
        className={`absolute left-1 top-1/2 z-20 flex h-11 w-11 -translate-y-1/2 items-center justify-center rounded-full border border-border/50 bg-card/90 text-foreground shadow-sm backdrop-blur transition-opacity hover:bg-card focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
          activeGalleryIndex <= 0 ? 'opacity-40' : ''
        }`}
      >
        <ChevronLeft className="h-5 w-5" />
      </button>
      <button
        type="button"
        data-testid="gallery-next"
        onClick={showNextImage}
        aria-label={t('Next image')}
        aria-disabled={activeGalleryIndex >= galleryTotal - 1}
        title={t('Next image')}
        className={`absolute right-1 top-1/2 z-20 flex h-11 w-11 -translate-y-1/2 items-center justify-center rounded-full border border-border/50 bg-card/90 text-foreground shadow-sm backdrop-blur transition-opacity hover:bg-card focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
          activeGalleryIndex >= galleryTotal - 1 ? 'opacity-40' : ''
        }`}
      >
        <ChevronRight className="h-5 w-5" />
      </button>
      <div
        data-testid="gallery-counter"
        role="status"
        aria-live="polite"
        aria-label={`${activeGalleryIndex + 1} / ${galleryTotal}`}
        className="absolute bottom-2 left-1/2 z-20 -translate-x-1/2 rounded-full border border-border/40 bg-background/80 px-3 py-1 text-xs font-medium tabular-nums text-foreground backdrop-blur"
      >
        {activeGalleryIndex + 1} / {galleryTotal}
      </div>
    </>
  ) : null

  const errorPreview = (
    <div
      role="alert"
      className="flex h-64 w-full flex-col items-center justify-center gap-3 rounded-lg border border-destructive/20 bg-destructive/5 px-16 py-6 text-center text-sm sm:px-6"
    >
      <AlertCircle className="h-8 w-8 text-destructive" />
      <p className="font-medium text-destructive">{error}</p>
      <div className="flex gap-2">
        <button
          type="button"
          onClick={() => void fetchContent()}
          className="action-secondary inline-flex items-center gap-1.5 text-xs"
        >
          <RefreshCw className="h-3.5 w-3.5" />
          <span>Retry</span>
        </button>
        <button
          type="button"
          onClick={handleDownload}
          className="action-primary inline-flex items-center gap-1.5 text-xs"
        >
          <Download className="h-3.5 w-3.5" />
          <span>{t('Download')}</span>
        </button>
      </div>
    </div>
  )

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={headingId}
      onKeyDown={(e) => {
        e.stopPropagation()
        if (
          isGalleryNavEnabled &&
          (e.key === 'ArrowLeft' || e.key === 'ArrowRight') &&
          !(e.target as HTMLElement | null)?.closest?.(
            'input, textarea, select, [contenteditable="true"]',
          )
        ) {
          e.preventDefault()
          if (e.key === 'ArrowLeft') showPreviousImage()
          else showNextImage()
          return
        }
        trapDialogFocus(e)
      }}
      onCancel={(e) => {
        e.preventDefault()
        e.stopPropagation()
        onClose()
      }}
      className="m-0 h-dvh max-h-dvh w-full max-w-full overflow-hidden border-0 bg-background text-foreground shadow-2xl backdrop:bg-black/60 sm:m-auto sm:h-auto sm:max-h-[92dvh] sm:w-[calc(100%_-_32px)] sm:max-w-4xl lg:max-w-5xl sm:rounded-2xl sm:border sm:border-border sm:bg-card sm:text-card-foreground"
    >
      <div className="flex h-full flex-col min-h-0 sm:max-h-[92dvh]">
        <SurfaceHeader
          title={<span id={headingId} title={attachment.name}>{attachment.name}</span>}
          description={[formattedSize, fileTypeLabel, imgDimensions ? `${imgDimensions.width} × ${imgDimensions.height} px` : ''].filter(Boolean).join(' · ')}
          leading={<div className="flex items-center gap-2 text-muted-foreground">{internal && <InternalVisibility />}{fileTypeIcon}</div>}
          actions={<button type="button" onClick={onClose} className="icon-action min-h-11 min-w-11 shrink-0 text-muted-foreground hover:text-foreground" aria-label={t('Close')} title={t('Close')}><X className="h-5 w-5" /></button>}
          className="bg-card"
        />
        <div data-preview-toolbar className="flex min-w-0 shrink-0 flex-wrap items-center gap-2 border-b border-border/40 px-4 py-1 sm:px-6">
            {/* Multi-Format Toggle (Visual Preview vs Source Code) */}
            {hasToggle && (
              <div className="flex items-center rounded-lg border border-border bg-muted/40 p-0.5 text-xs">
                <button
                  type="button"
                  onClick={() => setViewMode('preview')}
                  className={`inline-flex min-h-8 items-center gap-1.5 rounded px-2.5 py-1 text-xs font-medium transition-colors ${
                    viewMode === 'preview'
                      ? 'bg-background text-foreground shadow-xs font-semibold'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                  aria-pressed={viewMode === 'preview'}
                >
                  {isCsv ? (
                    <TableIcon className="h-3.5 w-3.5" />
                  ) : (
                    <Eye className="h-3.5 w-3.5" />
                  )}
                  <span>{toggleVisualLabel}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setViewMode('raw')}
                  className={`inline-flex min-h-8 items-center gap-1.5 rounded px-2.5 py-1 text-xs font-medium transition-colors ${
                    viewMode === 'raw'
                      ? 'bg-background text-foreground shadow-xs font-semibold'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                  aria-pressed={viewMode === 'raw'}
                >
                  <Code className="h-3.5 w-3.5" />
                  <span>{toggleSourceLabel}</span>
                </button>
              </div>
            )}

            {/* Copy Content Button (when text content is available) */}
            {content && (!isImg || isSvg) && (
              <button
                type="button"
                onClick={handleCopyContent}
                className="action-secondary inline-flex min-h-9 items-center gap-1.5 text-xs font-medium"
                title={t('Copy content')}
                aria-label={t('Copy content')}
              >
                {copied ? (
                  <>
                    <Check className="h-3.5 w-3.5 text-emerald-500" />
                    <span className="text-emerald-600 dark:text-emerald-400 font-sans">
                      {t('Copied')}
                    </span>
                  </>
                ) : (
                  <>
                    <Copy className="h-3.5 w-3.5" />
                    <span className="hidden sm:inline">{t('Copy content')}</span>
                  </>
                )}
              </button>
            )}

            {/* Image Zoom Toggle in Header */}
            {(isImg || isSvg) && (imageUrl || content) && (
              <div className="flex items-center gap-1 text-xs">
                <button
                  type="button"
                  onClick={() => setZoomLevel((z) => Math.max(0.5, +(z - 0.25).toFixed(2)))}
                  disabled={zoomLevel <= 0.5}
                  className="icon-action min-h-11 min-w-11 text-muted-foreground hover:text-foreground disabled:opacity-40"
                  title={t('Zoom out')}
                  aria-label={t('Zoom out')}
                >
                  <ZoomOut className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  onClick={() => setZoomLevel(1)}
                  className="min-h-11 px-2 font-mono text-[11px] text-muted-foreground hover:text-foreground rounded hover:bg-muted"
                  title={t('Fit to screen')}
                >
                  {zoomLevel === 1 ? 'Fit' : `${Math.round(zoomLevel * 100)}%`}
                </button>
                <button
                  type="button"
                  onClick={() => setZoomLevel((z) => Math.min(3, +(z + 0.25).toFixed(2)))}
                  disabled={zoomLevel >= 3}
                  className="icon-action min-h-11 min-w-11 text-muted-foreground hover:text-foreground disabled:opacity-40"
                  title={t('Zoom in')}
                  aria-label={t('Zoom in')}
                >
                  <ZoomIn className="h-3.5 w-3.5" />
                </button>
              </div>
            )}

            {/* Download Button */}
            <button
              type="button"
              onClick={handleDownload}
              className="action-secondary inline-flex min-h-11 items-center gap-1.5 text-xs font-medium"
              title={t('Download')}
              aria-label={t('Download')}
            >
              <Download className="h-3.5 w-3.5 shrink-0" />
              <span>{t('Download')}</span>
            </button>

        </div>

        {/* Content Area */}
        <div className="min-h-0 flex-1 overflow-y-auto p-4 sm:p-6">
          {loading && !(isImg && !isSvg) && !isGalleryNavEnabled && (
            <div
              role="status"
              className="flex h-64 flex-col items-center justify-center gap-3 text-sm text-muted-foreground"
            >
              <LoaderCircle className="h-8 w-8 animate-spin text-primary" />
              <p>{t('Loading preview…')}</p>
            </div>
          )}

          {/* In a gallery the error box renders inside the image stage so
              prev/next, counter and swipe stay mounted and tappable. */}
          {error && !isGalleryNavEnabled && errorPreview}

          {/* Unsupported binary format fallback */}
          {!isSupportedPreview && !loading && !error && (
            <div className="flex h-64 flex-col items-center justify-center gap-4 rounded-xl border border-border bg-muted/20 p-8 text-center">
              <div className="flex h-16 w-16 items-center justify-center rounded-2xl bg-muted text-muted-foreground">
                <FileQuestion className="h-8 w-8" />
              </div>
              <div className="max-w-md space-y-1">
                <h3 className="font-semibold text-foreground text-sm sm:text-base">
                  {attachment.name}
                </h3>
                <p className="text-xs text-muted-foreground">
                  {t('Preview unavailable for binary file.')} ({formattedSize})
                </p>
              </div>
              <button
                type="button"
                onClick={handleDownload}
                className="action-primary inline-flex min-h-11 items-center gap-2 px-5 py-2.5 text-sm font-medium"
              >
                <Download className="h-4 w-4" />
                <span>{t('Download file')}</span>
              </button>
            </div>
          )}

          {/* The image stage stays mounted while the next gallery image
              loads or fails, so its controls, counter and keyboard focus
              persist across navigation instead of flashing away. */}
          {(!loading || (isImg && !isSvg) || isGalleryNavEnabled) &&
            (!error || isGalleryNavEnabled) &&
            isSupportedPreview && (
            <>
              {/* 1. HTML Visual Preview (Sandboxed iframe) */}
              {isHtml && viewMode === 'preview' && (
                <HtmlVisualView content={content} title={attachment.name} />
              )}

              {/* 2. Image Lightbox Preview */}
              {isImg && !isSvg && (
                <div
                  data-testid="gallery-image-stage"
                  className="relative flex flex-col items-center justify-center min-h-[300px] w-full"
                  onTouchStart={handleGalleryTouchStart}
                  onTouchEnd={handleGalleryTouchEnd}
                >
                  <div
                    className={`flex flex-col items-center justify-center min-h-[300px] w-full overflow-auto ${
                      isGalleryNavEnabled && zoomLevel === 1 ? 'touch-pan-y' : ''
                    }`}
                  >
                    {error ? (
                      errorPreview
                    ) : imageUrl ? (
                      <img
                        src={imageUrl}
                        alt={attachment.name}
                        onLoad={(e) => {
                          setImgDimensions({
                            width: e.currentTarget.naturalWidth,
                            height: e.currentTarget.naturalHeight,
                          })
                        }}
                        style={{
                          transform: zoomLevel !== 1 ? `scale(${zoomLevel})` : undefined,
                        }}
                        className={`max-w-full rounded-md object-contain transition-all duration-200 ${
                          zoomLevel > 1
                            ? 'cursor-zoom-out'
                            : 'max-h-[65dvh] w-auto cursor-zoom-in'
                        }`}
                        onClick={() => {
                          if (swipedRef.current) {
                            swipedRef.current = false
                            return
                          }
                          setZoomLevel((z) => (z === 1 ? 1.5 : 1))
                        }}
                      />
                    ) : (
                      <div className="flex items-center gap-2 text-sm text-muted-foreground">
                        <LoaderCircle className="h-4 w-4 animate-spin" />
                        <span>{t('Loading preview…')}</span>
                      </div>
                    )}
                  </div>
                  {galleryControls}
                </div>
              )}

              {/* 3. SVG Visual Preview — a gallery item like any raster
                  image: same stage, swipe handling and prev/next chrome. */}
              {isSvg && viewMode === 'preview' && (
                <div
                  data-testid="gallery-image-stage"
                  className={`relative flex flex-col items-center justify-center min-h-[300px] w-full ${
                    isGalleryNavEnabled && zoomLevel === 1 ? 'touch-pan-y' : ''
                  } ${isGalleryNavEnabled ? 'pb-12' : ''}`}
                  onTouchStart={handleGalleryTouchStart}
                  onTouchEnd={handleGalleryTouchEnd}
                >
                  {error ? (
                    errorPreview
                  ) : (
                    <>
                  <SvgVisualView
                    content={content}
                    imageUrl={imageUrl}
                    title={attachment.name}
                    zoomScale={zoomLevel}
                    onDimensions={setImgDimensions}
                    onToggleZoom={() => {
                      if (swipedRef.current) {
                        swipedRef.current = false
                        return
                      }
                      setZoomLevel((z) => (z === 1 ? 1.5 : 1))
                    }}
                  />
                  <div className="flex items-center justify-center gap-2 mt-3 p-1.5 rounded-lg border border-border bg-card/80 text-xs">
                    <button
                      type="button"
                      onClick={() => setZoomLevel((z) => Math.max(0.5, +(z - 0.25).toFixed(2)))}
                      disabled={zoomLevel <= 0.5}
                      className="icon-action min-h-11 min-w-11 text-muted-foreground hover:text-foreground disabled:opacity-40"
                      title={t('Zoom out')}
                    >
                      <ZoomOut className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      onClick={() => setZoomLevel(1)}
                      className="px-2.5 py-1 font-mono text-[11px] text-muted-foreground hover:text-foreground rounded hover:bg-muted"
                      title={t('Fit to screen')}
                    >
                      {zoomLevel === 1 ? 'Fit' : `${Math.round(zoomLevel * 100)}%`}
                    </button>
                    <button
                      type="button"
                      onClick={() => setZoomLevel((z) => Math.min(3, +(z + 0.25).toFixed(2)))}
                      disabled={zoomLevel >= 3}
                      className="icon-action min-h-11 min-w-11 text-muted-foreground hover:text-foreground disabled:opacity-40"
                      title={t('Zoom in')}
                    >
                      <ZoomIn className="h-3.5 w-3.5" />
                    </button>
                    {imgDimensions && (
                      <>
                        <div className="h-3.5 w-[1px] bg-border mx-1" />
                        <span className="font-mono text-[11px] text-muted-foreground px-1">
                          {imgDimensions.width} × {imgDimensions.height}
                        </span>
                      </>
                    )}
                    <div className="h-3.5 w-[1px] bg-border mx-1" />
                    <button
                      type="button"
                      onClick={handleDownload}
                      className="action-secondary inline-flex min-h-8 items-center gap-1.5 px-2.5 py-1 text-xs font-medium"
                      title={t('Download')}
                    >
                      <Download className="h-3.5 w-3.5" />
                      <span>{t('Download')}</span>
                    </button>
                  </div>
                    </>
                  )}
                  {galleryControls}
                </div>
              )}

              {/* 4. CSV Visual Table Preview */}
              {isCsv && viewMode === 'preview' && (
                <CsvTableView content={content} />
              )}

              {/* 5. JSON Visual Table / Structured Inspector */}
              {isJson && viewMode === 'preview' && (
                <JsonVisualView content={content} />
              )}

              {/* 6. Markdown Formatted Document Preview */}
              {isMd && viewMode === 'preview' && (
                <article className="prose prose-sm dark:prose-invert max-w-none space-y-3 leading-relaxed text-foreground select-text">
                  <ReactMarkdown
                    remarkPlugins={[remarkGfm]}
                    urlTransform={safeLinkUrl}
                    components={{
                      h1: ({ children }) => (
                        <h1 className="border-b border-border pb-2 text-xl font-bold tracking-tight text-foreground sm:text-2xl mt-2 mb-4">
                          {children}
                        </h1>
                      ),
                      h2: ({ children }) => (
                        <h2 className="border-b border-border pb-1.5 text-lg font-semibold tracking-tight text-foreground sm:text-xl mt-6 mb-3">
                          {children}
                        </h2>
                      ),
                      h3: ({ children }) => (
                        <h3 className="text-base font-semibold text-foreground sm:text-lg mt-5 mb-2">
                          {children}
                        </h3>
                      ),
                      h4: ({ children }) => (
                        <h4 className="text-sm font-semibold text-foreground sm:text-base mt-4 mb-2">
                          {children}
                        </h4>
                      ),
                      p: ({ children }) => (
                        <p className="my-2 text-xs sm:text-sm leading-relaxed text-foreground/90">
                          {children}
                        </p>
                      ),
                      ul: ({ children }) => (
                        <ul className="my-2 ml-5 list-disc space-y-1 text-xs sm:text-sm text-foreground/90">
                          {children}
                        </ul>
                      ),
                      ol: ({ children }) => (
                        <ol className="my-2 ml-5 list-decimal space-y-1 text-xs sm:text-sm text-foreground/90">
                          {children}
                        </ol>
                      ),
                      li: ({ children }) => (
                        <li className="leading-relaxed">{children}</li>
                      ),
                      code: ({ className, children }) => {
                        const isInline = !className
                        if (isInline) {
                          return (
                            <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] sm:text-xs text-foreground font-medium">
                              {children}
                            </code>
                          )
                        }
                        return <CodeBlock>{children}</CodeBlock>
                      },
                      pre: ({ children }) => <CodeBlock>{children}</CodeBlock>,
                      blockquote: ({ children }) => (
                        <CalloutBlockquote>{children}</CalloutBlockquote>
                      ),
                      table: ({ children }) => (
                        <div className="my-4 overflow-x-auto rounded-lg border border-border">
                          <table className="w-full border-collapse text-left text-xs sm:text-sm">
                            {children}
                          </table>
                        </div>
                      ),
                      thead: ({ children }) => (
                        <thead className="border-b border-border bg-muted/60 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                          {children}
                        </thead>
                      ),
                      th: ({ children }) => (
                        <th className="px-3 py-2 font-semibold text-foreground">
                          {children}
                        </th>
                      ),
                      td: ({ children }) => (
                        <td className="border-t border-border px-3 py-2 text-foreground/90">
                          {children}
                        </td>
                      ),
                      tr: ({ children }) => (
                        <tr className="hover:bg-muted/20 transition-colors">
                          {children}
                        </tr>
                      ),
                      hr: () => <hr className="my-6 border-border" />,
                      a: ({ href, children }) =>
                        href ? (
                          <a
                            href={href}
                            target={
                              /^https?:/i.test(href) ? '_blank' : undefined
                            }
                            rel="noopener noreferrer"
                            className="font-medium text-primary underline underline-offset-2 hover:opacity-80"
                          >
                            {children}
                          </a>
                        ) : (
                          <span>{children}</span>
                        ),
                      input: ({ type, checked, disabled }) => {
                        if (type === 'checkbox') {
                          return (
                            <input
                              type="checkbox"
                              checked={checked}
                              disabled={disabled}
                              className="mr-2 h-4 w-4 rounded border-border accent-primary align-middle"
                            />
                          )
                        }
                        return null
                      },
                    }}
                  >
                    {content}
                  </ReactMarkdown>
                </article>
              )}

              {/* 7. Diff Viewer */}
              {isDiff && viewMode === 'preview' && (
                <div className="space-y-2">
                  <div className="flex items-center justify-between text-xs text-muted-foreground">
                    <span className="font-mono">{attachment.name}</span>
                    <button
                      type="button"
                      onClick={handleCopyContent}
                      className="action-secondary inline-flex items-center gap-1.5 text-xs"
                      aria-label={t('Copy content')}
                    >
                      {copied ? (
                        <>
                          <Check className="h-3.5 w-3.5 text-emerald-500" />
                          <span className="text-emerald-600 dark:text-emerald-400">
                            {t('Copied')}
                          </span>
                        </>
                      ) : (
                        <>
                          <Copy className="h-3.5 w-3.5" />
                          <span>{t('Copy content')}</span>
                        </>
                      )}
                    </button>
                  </div>
                  <DiffViewer content={content} />
                </div>
              )}

              {/* 8. Code / Source Code / Raw Viewer with Line Numbers */}
              {((hasToggle && viewMode === 'raw') ||
                (!hasToggle && !isImg)) && (
                <div
                  data-testid={
                    isGalleryNavEnabled ? 'gallery-image-stage' : undefined
                  }
                  className={isGalleryNavEnabled ? 'relative space-y-2 pb-12' : 'space-y-2'}
                  onTouchStart={handleGalleryTouchStart}
                  onTouchEnd={handleGalleryTouchEnd}
                >
                  {error && isGalleryNavEnabled ? (
                    errorPreview
                  ) : (
                    <>
                  <div className="flex items-center justify-between text-xs text-muted-foreground">
                    <span className="font-mono">
                      {isHtml
                        ? 'HTML Source Code'
                        : isSvg
                          ? 'SVG XML Source'
                          : isCsv
                            ? 'Raw CSV'
                            : isLog
                              ? 'Console/Log View'
                              : isJson
                                ? 'Formatted JSON'
                                : isCode
                                  ? 'Source Code'
                                  : 'Raw Content'}
                    </span>
                    <button
                      type="button"
                      onClick={handleCopyContent}
                      className="action-secondary inline-flex items-center gap-1.5 text-xs"
                      aria-label={t('Copy content')}
                    >
                      {copied ? (
                        <>
                          <Check className="h-3.5 w-3.5 text-emerald-500" />
                          <span className="text-emerald-600 dark:text-emerald-400">
                            {t('Copied')}
                          </span>
                        </>
                      ) : (
                        <>
                          <Copy className="h-3.5 w-3.5" />
                          <span>{t('Copy content')}</span>
                        </>
                      )}
                    </button>
                  </div>
                  <CodeWithLineNumbers
                    content={displayedRawContent}
                    language={
                      isHtml
                        ? 'html'
                        : isSvg
                          ? 'xml'
                          : isJson
                            ? 'json'
                            : isCode
                              ? 'code'
                              : isLog
                                ? 'log'
                                : 'text'
                    }
                  />
                    </>
                  )}
                  {galleryControls}
                </div>
              )}
            </>
          )}
        </div>
      </div>
    </dialog>
  )
}
