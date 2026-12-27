import { computeTerminalSessionStatus } from './terminal/terminal-session-helpers'
import { TerminalInputBuffer } from './terminal-input-buffer'
import { TerminalHelperTextareaInputFilter, terminalInputInvalidatesHelperTextarea } from './terminal/mobile-input'
import { createPortal } from 'react-dom'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import {
  Copy,
  Download,
  Search,
  ArrowDown,
  ChevronDown,
  ChevronUp,
  RefreshCw,
  MoreHorizontal,
  Trash2,
  Maximize2,
  Minimize2,
  ExternalLink,
  MessageSquare,
  LoaderCircle,
  Info,
} from 'lucide-react'
import { useLanguage } from '../../context/LanguageContext'
import { Badge } from '../../components/ui/badge'
import { getAuthToken } from '../../api/client'
import { tasksApi, type LiveTaskSession, type TaskLog } from '../../api/tasks'
import type { TaskAttempt, TaskDetail } from '../../api/types'
import type { Terminal } from '@xterm/xterm'
import { terminalGrid, terminalGutter, TerminalResizeGate } from './terminal/terminal-geometry'
import { workspacePath } from './workspacePath'
import '@xterm/xterm/css/xterm.css'
import './task-workspace.css'
import { MobileTerminalKeyboard } from './terminal/MobileTerminalKeyboard'
import { hasPrimaryTouchInput } from './terminal/mobile-keyboard'
import { TerminalContextMenu } from './terminal/TerminalContextMenu'
import { TerminalDisconnectBanner, TerminalPopoutBanner } from './terminal/TerminalBanners'
import { TerminalCompletionModal } from './terminal/TerminalCompletionModal'
import { TerminalComposer, type TerminalComposerHandle } from './terminal/TerminalComposer'
import { formatLogLineForTerminal } from './terminal/ndjsonFormatter'
import { FilePreviewModal } from '../../components/dialogs/FilePreviewModal'
import type { Attachment } from '../inbox/Attachments'
import {
  encodeTerminalDataFrame,
  isXtermJsAutoResponse,
} from './terminal/xt-version'
import { desktopWordEditSequence } from './terminal/word-keys'
import {
  createTerminalWriteQueue,
  type TerminalWriteQueue,
} from './terminal/write-queue'
import { TerminalStreamDecoder } from './terminal/stream-decoder'

export function TaskTerminal({
  taskId,
  task,
  attempt,
  live,
  onRefresh,
  controlsTarget,
  onConnectionChange,
  isDedicatedTerminal,
  isPopout,
  hideStatus = false,
  reconnectNonce = 0,
  onOpenDetail,
  onBack,
}: {
  taskId: string
  task?: TaskDetail | null
  attempt: TaskAttempt
  live: LiveTaskSession | null
  onRefresh: () => void
  controlsTarget?: HTMLElement | null
  onConnectionChange?: (connection: string) => void
  isDedicatedTerminal?: boolean
  isPopout?: boolean
  hideStatus?: boolean
  reconnectNonce?: number
  onOpenDetail?: () => void
  onBack?: () => void
}) {
  const { t, language } = useLanguage()
  const [searchParams] = useSearchParams()
  const menu = useRef<HTMLDetailsElement>(null)
  const mount = useRef<HTMLDivElement>(null)
  const terminalRoot = useRef<HTMLElement>(null)
  const term = useRef<Terminal | null>(null)
  const fitTerminalRef = useRef<() => void>(() => {})
  const socket = useRef<WebSocket | null>(null)
  const inputQueue = useRef(new TerminalInputBuffer())
  const mobileInputFilter = useRef<TerminalHelperTextareaInputFilter | null>(null)
  const attemptRef = useRef(attempt)
  attemptRef.current = attempt
  const inputGeneration = taskId
  const inputGenerationRef = useRef(taskId)
  inputGenerationRef.current = taskId
  inputQueue.current.bind(taskId)

  const [connection, setConnection] = useState('loading')
  // null = not known yet. A PTY may be in watch mode until the first keystroke
  // and is still perfectly writable, so only an affirmative "no PTY" is a reason
  // to tell the owner their message becomes a follow-up.
  const [ptyAttached, setPtyAttached] = useState<boolean | null>(null)
  const [booting, setBooting] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [follow, setFollow] = useState(true)
  const [input, setInput] = useState(false)
  const [search, setSearch] = useState('')
  const [match, setMatch] = useState('')
  const [isFullscreen, setIsFullscreen] = useState(false)
  const [attachedSession, setAttachedSession] = useState({ generation: taskId, id: '', readOnly: false })
  const activeSessionId = attachedSession.generation === taskId ? attachedSession.id : ''
  const [contextMenu, setContextMenu] = useState<{
    isOpen: boolean
    x: number
    y: number
  }>({
    isOpen: false,
    x: 0,
    y: 0,
  })
  const [isMobileKeyboardActive, setIsMobileKeyboardActive] = useState(false)
  const [showComposer, setShowComposer] = useState(true)
  const [previewAttachment, setPreviewAttachment] = useState<Attachment | null>(null)
  const composerRef = useRef<TerminalComposerHandle>(null)
  const [isDraggingOver, setIsDraggingOver] = useState(false)
  const [uploadingFiles, setUploadingFiles] = useState(false)
  const dragCounter = useRef(0)

  const handlePreviewFile = useCallback(
    (filePath: string) => {
      const clean = filePath.replace(/^['"`(]+|[)'"`]+$/g, '').trim()
      if (!clean) return
      const name = clean.split('/').pop() || clean
      setPreviewAttachment({
        id: clean,
        name,
        type: '',
        size: 0,
        url: `/api/v1/tasks/${encodeURIComponent(taskId)}/files/raw?path=${encodeURIComponent(clean)}`,
      })
    },
    [taskId],
  )

  const following = useRef(true)
  const interactive = useRef(false)
  const searchIndex = useRef(-1)
  const logs = useRef<TaskLog[]>([])
  const retryCount = useRef(0)
  const startupTimeouts = useRef(0)
  // How many consecutive probes found no PTY for a still-running attempt. The
  // runner registers the terminal a few seconds into the attempt, so one probe at
  // connect time must not be treated as "this run has no terminal".
  const ptyAbsenceProbes = useRef(0)
  const isReconnecting = useRef(false)
  const reconnectTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const refreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const pollTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const reconnectNoticeTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const heartbeatTimer = useRef<ReturnType<typeof setInterval> | null>(null)

  const isDedicated = Boolean(isDedicatedTerminal)
  const { active: dedicatedActive } =
    computeTerminalSessionStatus({
      detail: task,
      attempt,
      isDedicatedTerminal: isDedicated,
      terminalConnection: connection,
      hasLiveSession: Boolean(live),
      language,
    })
  const isCancelledOrFinished = isDedicated ? !dedicatedActive :
    Boolean(task?.status && ['done', 'cancelled', 'canceled'].includes(task.status as string)) ||
    Boolean(attempt && ['canceled', 'failed', 'succeeded', 'interrupted'].includes(attempt.status))
  const isTaskActive = isDedicated ? dedicatedActive :
    !isCancelledOrFinished && ['running', 'queued'].includes(attempt?.status || '')
  const isTaskActiveRef = useRef(isTaskActive)
  isTaskActiveRef.current = isTaskActive

  const [dismissedCompletionForKey, setDismissedCompletionForKey] = useState<string | null>(null)
  const completionKey = `${taskId}:${attempt?.id || ''}`
  const showCompletionModal =
    !isDedicated &&
    isCancelledOrFinished &&
    dismissedCompletionForKey !== completionKey

  useEffect(() => {
    if (isTaskActive) return
    if (reconnectNoticeTimer.current) {
      clearTimeout(reconnectNoticeTimer.current)
      reconnectNoticeTimer.current = null
    }
    if (reconnectTimer.current) {
      clearTimeout(reconnectTimer.current)
      reconnectTimer.current = null
    }
    isReconnecting.current = false
    interactive.current = false
    setInput(false)
    setIsMobileKeyboardActive(false)
    setAttachedSession((prev) => (prev.id ? { generation: taskId, id: '', readOnly: false } : prev))
    setNotice((prev) =>
      prev === t('Reconnecting. Unsent input will wait for this terminal session.') ||
      prev === t('Connection paused. Reconnect to send pending input to this session.')
        ? ''
        : prev,
    )
    if (term.current) {
      term.current.options.disableStdin = true
    }
  }, [isTaskActive, taskId, t])

  const isLive =
    !!live &&
    (!live.attempt_id || live.attempt_id === attempt?.id) &&
    isTaskActive
  const readOnly = Boolean((isLive && live.read_only) || (activeSessionId && attachedSession.readOnly))
  const readOnlyRef = useRef(readOnly)
  readOnlyRef.current = readOnly
  const liveId = isLive
    ? live.session_id
    : activeSessionId || (isDedicated ? (live?.session_id || 'project-terminal') : isTaskActive ? attempt?.id || 'active' : '')
  const liveIdRef = useRef(liveId)
  liveIdRef.current = liveId
  const paintedSession = useRef('')

  const refreshRef = useRef(onRefresh)
  refreshRef.current = onRefresh

  const isPopoutMode = Boolean(
    isPopout || (typeof window !== 'undefined' && new URLSearchParams(window.location.search).get('popout') === 'true')
  )
  const [isPoppedOut, setIsPoppedOut] = useState(false)

  // Synchronize popout state across windows via BroadcastChannel
  useEffect(() => {
    if (isPopoutMode || typeof BroadcastChannel === 'undefined') return
    const channel = new BroadcastChannel('cuan_terminal_' + taskId)
    channel.onmessage = (event) => {
      if (event.data?.type === 'open') {
        setIsPoppedOut(true)
      } else if (event.data?.type === 'close') {
        setIsPoppedOut(false)
      }
    }
    return () => {
      channel.close()
    }
  }, [taskId, isPopoutMode])

  useEffect(() => {
    if (!isPopoutMode || typeof BroadcastChannel === 'undefined') return
    const channel = new BroadcastChannel('cuan_terminal_' + taskId)
    channel.postMessage({ type: 'open' })

    const handleBeforeUnload = () => {
      channel.postMessage({ type: 'close' })
    }
    window.addEventListener('beforeunload', handleBeforeUnload)

    channel.onmessage = (event) => {
      if (event.data?.type === 'focus_main') {
        window.close()
      }
    }

    return () => {
      channel.postMessage({ type: 'close' })
      window.removeEventListener('beforeunload', handleBeforeUnload)
      channel.close()
    }
  }, [taskId, isPopoutMode])

  useEffect(() => {
    onConnectionChange?.(connection)
  }, [connection, onConnectionChange])

  const bufferText = useCallback(() => {
    const termInstance = term.current
    if (!termInstance) return logs.current.map((l) => l.line).join('\n')
    const buffer = termInstance.buffer.active
    const lines: string[] = []
    for (let i = 0; i < buffer.length; i++) {
      lines.push(buffer.getLine(i)?.translateToString(true) || '')
    }
    return lines.join('\n').trimEnd()
  }, [])

  const handleCopy = useCallback(async () => {
    try {
      const termInstance = term.current
      const selected = termInstance?.getSelection()
      const textToCopy = selected || bufferText()
      if (!textToCopy) return
      await navigator.clipboard.writeText(textToCopy)
      setNotice(selected ? t('Selected text copied.') : t('Output copied.'))
      setTimeout(() => setNotice(''), 3000)
    } catch {
      setError(t('Could not copy output. Use Download output instead.'))
    }
  }, [bufferText, t])

  const sendKey = useCallback((key: string) => {
    if (readOnlyRef.current) return
    // In raw PTY shells, Enter execution requires Carriage Return ('\r').
    // Normalize trailing '\n' from composers to '\r' so commands execute immediately without double Enter.
    const normalizedKey = key.endsWith('\n') && !key.endsWith('\r\n') ? key.slice(0, -1) + '\r' : key
    const ws = socket.current
    const terminal = term.current
    if (terminalInputInvalidatesHelperTextarea(normalizedKey)) mobileInputFilter.current?.reset()
    if (ws?.readyState !== WebSocket.OPEN) {
      // No live PTY: the attempt ended, or this provider only streams logs. The
      // composer already states that up front, so do not raise a second
      // alarming banner for a keystroke the owner was warned about.
      return
    }
    if (!interactive.current) {
      if (terminal) terminal.options.disableStdin = false
      interactive.current = true
      setInput(true)
      ws.send(JSON.stringify({ type: 'mode', mode: 'interactive' }))
    }
    const send = ws?.readyState === WebSocket.OPEN ? (data: string) => ws.send(encodeTerminalDataFrame(data)) : undefined
    if (!inputQueue.current.write(inputGenerationRef.current, normalizedKey, send)) {
      setError(t('Terminal input is pending. Reconnect to the same session before typing more.'))
    }
    if (send && following.current) term.current?.scrollToBottom()
  }, [t])

  const probeTerminalAvailability = useCallback(async (): Promise<number | null> => {
    try {
      const probeUrl = new URL(
        `/api/v1/tasks/${encodeURIComponent(taskId)}/terminal`,
        window.location.href,
      )
      probeUrl.searchParams.set('attach', '1')
      if (liveIdRef.current) {
        probeUrl.searchParams.set('session_id', liveIdRef.current)
      }
      const token = getAuthToken()
      // Abort probe after 5 seconds so a 60s gateway timeout doesn't block reconnect
      const controller = new AbortController()
      const probeTimeout = setTimeout(() => controller.abort(), 5000)
      try {
        const res = await fetch(probeUrl.toString(), {
          method: 'GET',
          headers: token ? { Authorization: `Bearer ${token}` } : {},
          signal: controller.signal,
        })
        clearTimeout(probeTimeout)
        return res.status
      } catch {
        clearTimeout(probeTimeout)
        return null
      }
    } catch {
      return null
    }
  }, [taskId])

  const handleSteer = useCallback(
    async (promptText: string) => {
      // Interactive dedicated project terminal executes directly via onSend in the PTY.
      // Skip background steering API calls to prevent disruptive task activity polling reloads.
      if (isDedicated) return

      const textToSend = promptText.trim()
      if (!textToSend) return

      // 1. Deliver to task & runner steering API endpoint (/api/v1/tasks/:id/steer)
      // Note: Direct PTY keystrokes are handled by onSend in TerminalComposer.
      if (isTaskActiveRef.current) {
        const steerTarget = taskId || attempt?.id
        if (steerTarget) {
          try {
            const res = await tasksApi.steer(steerTarget, textToSend)
            if (res.status === 'delivered') {
              setNotice(t('Steering instruction delivered to agent.'))
            } else {
              setNotice(t('Steering instruction queued for agent.'))
            }
            setTimeout(() => setNotice(''), 3000)
          } catch {
            if (taskId && attempt?.id && steerTarget !== attempt.id) {
              try {
                const res = await tasksApi.steer(attempt.id, textToSend)
                if (res.status === 'delivered') {
                  setNotice(t('Steering instruction delivered to agent.'))
                } else {
                  setNotice(t('Steering instruction queued for agent.'))
                }
                setTimeout(() => setNotice(''), 3000)
                return
              } catch {}
            }
            setError(t('Could not deliver steering instruction.'))
            setTimeout(() => setError(''), 4000)
          }
        }
      }
    },
    [taskId, attempt?.id, sendKey, t],
  )

  const handleInterrupt = useCallback(() => {
    sendKey('\x03')
  }, [sendKey])

  const handleStop = useCallback(async () => {
    handleInterrupt()
    if (isTaskActiveRef.current && taskId) {
      try {
        setNotice(t('Stopping task execution…'))
        if (socket.current) {
          socket.current.close(1000, 'User stopped execution')
        }
        await tasksApi.cancel(taskId)
        setNotice(t('Task execution stopped.'))
        setTimeout(() => setNotice(''), 3000)
        refreshRef.current?.()
      } catch {
        // Transient error
      }
    }
  }, [handleInterrupt, taskId, t])

  const uploadTaskFiles = useCallback(
    async (files: FileList | File[]) => {
      if (readOnlyRef.current || !files || files.length === 0) return
      const fileList = Array.from(files)
      setUploadingFiles(true)
      setError('')
      try {
        const formData = new FormData()
        for (const f of fileList) {
          formData.append('file', f)
        }
        const token = getAuthToken()
        const headers: Record<string, string> = {}
        if (token) {
          headers['Authorization'] = `Bearer ${token}`
        }
        const res = await fetch(`/api/v1/tasks/${encodeURIComponent(taskId)}/files`, {
          method: 'POST',
          headers,
          credentials: 'include',
          body: formData,
        })
        if (!res.ok) {
          const errJson = await res.json().catch(() => ({}))
          throw new Error(errJson.error || errJson.message || `Upload failed (${res.status})`)
        }

        const data = await res.json().catch(() => ({}))
        const serverFiles: Array<{ filename?: string; path?: string; abs_path?: string }> =
          Array.isArray(data?.files) ? data.files : []
        const paths =
          serverFiles.length > 0
            ? serverFiles
                .map((sf) => {
                  const p = sf.abs_path || sf.path || `./${sf.filename || ''}`
                  return /\s/.test(p) ? `"${p}"` : p
                })
                .join(' ')
            : fileList
                .map((f) => (f.name.includes(' ') ? `"./${f.name}"` : `./${f.name}`))
                .join(' ')

        // Inject relative path into terminal stdin with trailing space
        sendKey(paths + ' ')

        const fileNames = fileList.map((f) => f.name).join(', ')
        setNotice(`${t('File uploaded to workspace')}: ${fileNames}`)
        setTimeout(() => setNotice(''), 4000)
      } catch (err) {
        setError(err instanceof Error ? err.message : t('Failed to upload file to workspace'))
        setTimeout(() => setError(''), 4000)
      } finally {
        setUploadingFiles(false)
      }
    },
    [taskId, sendKey, t],
  )

  const handleUploadDroppedFiles = useCallback(
    async (files: FileList | File[]) => {
      if (showComposer && composerRef.current) {
        await composerRef.current.uploadFiles(files)
        return
      }
      await uploadTaskFiles(files)
    },
    [showComposer, uploadTaskFiles],
  )

  const resetDragOverlay = useCallback(() => {
    dragCounter.current = 0
    setIsDraggingOver(false)
  }, [])

  useEffect(() => {
    window.addEventListener('dragend', resetDragOverlay)
    return () => window.removeEventListener('dragend', resetDragOverlay)
  }, [resetDragOverlay])

  const handleDragEnter = useCallback((e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return
    e.preventDefault()
    e.stopPropagation()
    if (readOnlyRef.current) return
    dragCounter.current += 1
    if (dragCounter.current === 1) {
      setIsDraggingOver(true)
    }
  }, [])

  const handleDragOver = useCallback((e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return
    e.preventDefault()
    e.stopPropagation()
    e.dataTransfer.dropEffect = readOnlyRef.current ? 'none' : 'copy'
  }, [])

  const handleDragLeave = useCallback((e: React.DragEvent) => {
    if (!e.dataTransfer?.types?.includes('Files')) return
    e.preventDefault()
    e.stopPropagation()
    dragCounter.current -= 1
    if (dragCounter.current <= 0) {
      resetDragOverlay()
    }
  }, [resetDragOverlay])

  const handleDrop = useCallback(
    (e: React.DragEvent) => {
      if (!e.dataTransfer?.types?.includes('Files')) return
      e.preventDefault()
      e.stopPropagation()
      resetDragOverlay()
      const files = e.dataTransfer.files
      if (files && files.length > 0) {
        void handleUploadDroppedFiles(files)
      }
    },
    [handleUploadDroppedFiles, resetDragOverlay],
  )

  const handleContainerPaste = useCallback(
    (e: React.ClipboardEvent) => {
      if (e.defaultPrevented) return
      const items = e.clipboardData?.items
      if (!items || items.length === 0) return
      const fileList: File[] = []
      for (let i = 0; i < items.length; i++) {
        const item = items[i]
        if (item.kind === 'file') {
          const file = item.getAsFile()
          if (file) fileList.push(file)
        }
      }
      if (fileList.length > 0) {
        e.preventDefault()
        e.stopPropagation()
        void handleUploadDroppedFiles(fileList)
      }
    },
    [handleUploadDroppedFiles],
  )

  const handlePaste = useCallback(async () => {
    try {
      if (navigator.clipboard?.read) {
        const items = await navigator.clipboard.read().catch(() => [])
        const imageFiles: File[] = []
        for (const item of items) {
          for (const type of item.types) {
            if (type.startsWith('image/')) {
              const blob = await item.getType(type)
              const ext = type.split('/')[1] || 'png'
              const file = new File([blob], `pasted_image_${Date.now()}.${ext}`, { type })
              imageFiles.push(file)
            }
          }
        }
        if (imageFiles.length > 0) {
          void handleUploadDroppedFiles(imageFiles)
          return
        }
      }
      const text = await navigator.clipboard.readText()
      if (text) {
        sendKey(text)
      }
    } catch {
      setError(t('Clipboard access denied by browser.'))
      setTimeout(() => setError(''), 4000)
    }
  }, [handleUploadDroppedFiles, sendKey, t])

  const handleClear = useCallback(() => {
    term.current?.clear()
    sendKey('\x0c')
  }, [sendKey])

  const handleSelectAll = useCallback(() => {
    term.current?.selectAll()
  }, [])

  const handlePopout = useCallback(() => {
    const attemptId = attempt?.id || 'latest'
    const pathname = window.location.pathname
    const inboxMatch = pathname.match(/^\/inbox\/([A-Za-z0-9_-]+)$/)
    let popoutPath: string
    if (inboxMatch) {
      popoutPath = `/inbox/${inboxMatch[1]}?work=${encodeURIComponent(taskId)}&work_view=terminal`
    } else {
      const base = workspacePath(taskId, pathname)
      popoutPath = base.startsWith('/projects/')
        ? `${base}/sessions/${encodeURIComponent(attemptId)}`
        : pathname.startsWith('/tasks/')
          ? // Preserve a saved historic session route already open in this
            // window; the /tasks compatibility redirect resolves it to the
            // canonical project/Inbox destination. Never mint /tasks anew
            // from a canonical route.
            `/tasks/${encodeURIComponent(taskId)}/sessions/${encodeURIComponent(attemptId)}`
          : '/projects'
    }
    const popoutUrl = new URL(popoutPath, window.location.href)
    popoutUrl.searchParams.set('terminal', 'open')
    popoutUrl.searchParams.set('popout', 'true')
    const winName = `cuan_terminal_${taskId.replace(/[^a-zA-Z0-9_]/g, '_')}`
    const w = 980
    const h = 680
    const left = Math.max(0, Math.round(window.screenX + (window.outerWidth - w) / 2))
    const top = Math.max(0, Math.round(window.screenY + (window.outerHeight - h) / 2))
    const popout = window.open(
      popoutUrl.toString(),
      winName,
      `width=${w},height=${h},left=${left},top=${top},resizable=yes,scrollbars=no,status=no,toolbar=no,menubar=no,location=no`,
    )
    if (popout) {
      popout.focus()
      setIsPoppedOut(true)
    }
  }, [taskId, attempt?.id])

  const handleReturnToMain = useCallback(() => {
    if (typeof BroadcastChannel !== 'undefined') {
      const channel = new BroadcastChannel('cuan_terminal_' + taskId)
      channel.postMessage({ type: 'focus_main' })
      channel.close()
    }
    setIsPoppedOut(false)
  }, [taskId])

  const handleContextMenu = useCallback((e: React.MouseEvent) => {
    e.preventDefault()
    setContextMenu({
      isOpen: true,
      x: e.clientX,
      y: e.clientY,
    })
  }, [])

  const find = useCallback(
    (direction = 1) => {
      const termInstance = term.current
      if (!termInstance || !search) {
        termInstance?.clearSelection()
        setMatch('')
        return
      }
      const matches: { line: number; column: number }[] = []
      const query = search.toLowerCase()
      for (let line = 0; line < termInstance.buffer.active.length; line++) {
        const text =
          termInstance.buffer.active
            .getLine(line)
            ?.translateToString(true)
            .toLowerCase() || ''
        let from = 0
        let index: number
        while ((index = text.indexOf(query, from)) >= 0) {
          matches.push({ line, column: index })
          from = index + Math.max(1, query.length)
        }
      }
      if (!matches.length) {
        termInstance.clearSelection()
        setMatch('No matches')
        return
      }
      searchIndex.current =
        (searchIndex.current + direction + matches.length) % matches.length
      const target = matches[searchIndex.current]
      termInstance.select(target.column, target.line, search.length)
      termInstance.scrollToLine(Math.max(0, target.line - 2))
      setMatch(`${searchIndex.current + 1} of ${matches.length}`)
      following.current = false
      setFollow(false)
    },
    [search],
  )

  useEffect(() => {
    searchIndex.current = -1
    find(1)
  }, [search, find])

  useEffect(() => {
    const viewport = window.visualViewport
    let baseline = Math.max(window.innerHeight, viewport?.height || 0)
    let lastHeight = 0
    let lastWidth = 0
    const update = (source?: string) => {
      const height = Math.round(viewport?.height || window.innerHeight)
      const width = Math.round(viewport?.width || window.innerWidth)
      const isDimensionChange = Math.abs(height - lastHeight) >= 8 || Math.abs(width - lastWidth) >= 8
      if (!isDimensionChange && source === 'resize') return
      lastHeight = height
      lastWidth = width
      baseline = Math.max(baseline, height)
      const active = document.activeElement
      const isTerminalHelper = active === term.current?.textarea
      const editing = active instanceof HTMLTextAreaElement || active instanceof HTMLInputElement || (active instanceof HTMLElement && active.isContentEditable)
      const isTouchMobile = hasPrimaryTouchInput()
      const isKeyboardShrunk = baseline - height > Math.max(100, baseline * 0.15)
      const isWithinTerminal = Boolean(active && terminalRoot.current?.contains(active))
      // Only the command composer is a typing surface here. The quick-reply and
      // slash-command search fields live inside the terminal section too, but
      // opening their keyboard would unnecessarily shove the composer upward.
      const isComposerInput = active instanceof HTMLTextAreaElement && active.id === 'terminal_composer_input'
      const open = isTouchMobile && (
        isTerminalHelper ||
        isComposerInput ||
        (isKeyboardShrunk && (editing || isWithinTerminal || !active || active === document.body))
      )

      setIsMobileKeyboardActive(Boolean(open))

      // When mobile virtual keyboard is open, adjust terminalRoot height so xterm fits within visible viewport
      if (terminalRoot.current && viewport) {
        if (open && isKeyboardShrunk) {
          terminalRoot.current.style.maxHeight = `${viewport.height}px`
        } else {
          terminalRoot.current.style.maxHeight = ''
        }
        fitTerminalRef.current?.()
      }
    }
    const rotate = () => { baseline = viewport?.height || window.innerHeight; lastHeight = 0; lastWidth = 0; update('rotate') }
    update('init')
    const handleResize = () => update('resize')
    viewport?.addEventListener('resize', handleResize)
    window.addEventListener('resize', handleResize)
    window.screen.orientation?.addEventListener('change', rotate)
    const handleFocusIn = () => update('focusin')
    document.addEventListener('focusin', handleFocusIn)
    const handleFocusOut = () => {
      setTimeout(() => update('focusout'), 50)
    }
    document.addEventListener('focusout', handleFocusOut)
    return () => {
      viewport?.removeEventListener('resize', handleResize)
      window.removeEventListener('resize', handleResize)
      window.screen.orientation?.removeEventListener('change', rotate)
      document.removeEventListener('focusin', handleFocusIn)
      document.removeEventListener('focusout', handleFocusOut)
    }
  }, [])

  // Ref to hold connectSocket so reconnect and event listeners can call it
  const connectSocketRef = useRef<() => void>(() => {})
  const pollNextLogsRef = useRef<() => void>(() => {})
  const writeQueueRef = useRef<TerminalWriteQueue | null>(null)
  const streamDecoderRef = useRef<TerminalStreamDecoder>(new TerminalStreamDecoder())

  const handleReconnect = useCallback(() => {
    setError('')
    setNotice('')
    if (reconnectTimer.current) clearTimeout(reconnectTimer.current)
    retryCount.current = 0
    startupTimeouts.current = 0
    isReconnecting.current = true
    if (!paintedSession.current) setBooting(true)
    setConnection(isTaskActiveRef.current ? 'streaming' : 'connecting')
    onRefresh()
    connectSocketRef.current()
  }, [onRefresh])

  useEffect(() => {
    if (!reconnectNonce) return
    paintedSession.current = ''
    setBooting(true)
    handleReconnect()
  }, [reconnectNonce, handleReconnect])

  // Handle active / online recovery
  const lastAutoRetry = useRef(0)
  useEffect(() => {
    const handleActive = () => {
      if (document.visibilityState === 'visible') {
        writeQueueRef.current?.resume()
      }
      if (document.visibilityState !== 'visible') return
      if (!isTaskActiveRef.current) return
      // If task is actively streaming or connected, maintain calm Things 3 serenity
      if (connection === 'streaming' || connection === 'connected') return
      // Never tear down an active OPEN or CONNECTING socket!
      if (socket.current && (socket.current.readyState === WebSocket.OPEN || socket.current.readyState === WebSocket.CONNECTING)) return
      if (connection !== 'disconnected' && connection !== 'error') return

      const now = Date.now()
      if (now - lastAutoRetry.current < 2000) return
      lastAutoRetry.current = now

      handleReconnect()
    }

    document.addEventListener('visibilitychange', handleActive)
    window.addEventListener('online', handleActive)
    return () => {
      document.removeEventListener('visibilitychange', handleActive)
      window.removeEventListener('online', handleActive)
    }
  }, [connection, handleReconnect])

  useEffect(() => {
    if (isDedicated && live?.session_id && connection === 'saved') handleReconnect()
  }, [isDedicated, live?.session_id, connection, handleReconnect])

  // Fullscreen resize re-fitting
  useEffect(() => {
    const timer = setTimeout(() => {
      fitTerminalRef.current()
    }, 60)
    return () => clearTimeout(timer)
  }, [isFullscreen])

  // Terminal lifecycle & WebSocket connection
  useEffect(() => {
    let disposed = false
    let resize: ResizeObserver | undefined
    let cleanupTouch: (() => void) | undefined
    let terminal: Terminal | undefined
    let linkDisposable: { dispose: () => void } | undefined
    let ptyResizeTimer: ReturnType<typeof setTimeout> | null = null
    let fitTimer: ReturnType<typeof setTimeout> | null = null
    const resizeGate = new TerminalResizeGate()
    let outputSessionId = ''
    let startupTimer: ReturnType<typeof setTimeout> | undefined
    startupTimeouts.current = 0
    const clearStartupTimer = () => clearTimeout(startupTimer)
    const markOutputPainted = () => {
      clearStartupTimer()
      paintedSession.current = outputSessionId
      retryCount.current = 0
      startupTimeouts.current = 0
      setBooting(false)
    }

    setConnection('loading')
    setPtyAttached(null)
    setBooting(true)
    paintedSession.current = ''
    setError('')
    setNotice('')
    setInput(false)
    interactive.current = false
    logs.current = []
    following.current = true
    // A fresh mount gets its own patience window for a PTY that is still being
    // registered by the runner.
    ptyAbsenceProbes.current = 0
    setFollow(true)

    const connectSocket = () => {
      if (disposed) return
      clearStartupTimer()
      const currentLiveId = liveIdRef.current
      outputSessionId = ''

      // If task is not active and we don't have a liveId, nothing to attach to
      if (!isTaskActiveRef.current && !currentLiveId && !isDedicated) return

      if (socket.current) {
        try {
          socket.current.close()
        } catch {}
        socket.current = null
      }

      // In decoupled runner architecture, default active tasks to calm 'streaming' status
      if (isTaskActiveRef.current) {
        setConnection('streaming')
      } else {
        setConnection('connecting')
      }
      const url = new URL(
        `/api/v1/tasks/${encodeURIComponent(taskId)}/terminal`,
        window.location.href,
      )
      url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
      url.searchParams.set('mode', 'interactive')
      // NOTE: Do not request output_ack. Client-side createTerminalWriteQueue handles
      // render task yielding via MessageChannel, eliminating WAN stop-and-wait stalling.
      if (currentLiveId) {
        url.searchParams.set('attach', '1')
        url.searchParams.set('session_id', currentLiveId)
      }
      if (isReconnecting.current) url.searchParams.set('reconnect', '1')
      // Only a canvas that has parsed output from this PTY can skip replay.
      const skipSeed = Boolean(!readOnlyRef.current && currentLiveId && paintedSession.current === currentLiveId)
      if (skipSeed) {
        url.searchParams.set('skip_seed', '1')
        url.searchParams.set('seed', '0')
      } else {
        // Bound initial attach seed to 16 KiB (clean, instant paint without UI freeze)
        url.searchParams.set('seed_max_bytes', '16384')
      }
      if (term.current && term.current.cols > 0 && term.current.rows > 0) {
        url.searchParams.set('cols', String(term.current.cols))
        url.searchParams.set('rows', String(term.current.rows))
      }
      const requestedAccount = searchParams.get('account_id')
      if (requestedAccount) {
        url.searchParams.set('account_id', requestedAccount)
      }

      const token = getAuthToken()
      const ws = new WebSocket(
        url.toString(),
        token ? ['cuan-terminal', `token.${token}`] : ['cuan-terminal'],
      )
      socket.current = ws
      ws.binaryType = 'arraybuffer'
      let handshakeReceived = false
      let acknowledgeOutput = false
      let outputSequence = 0

      // Application-level heartbeat keeps Cloudflare and backend read deadline alive indefinitely
      if (heartbeatTimer.current) clearInterval(heartbeatTimer.current)
      heartbeatTimer.current = setInterval(() => {
        if (!disposed && socket.current === ws && ws.readyState === WebSocket.OPEN) {
          try {
            ws.send(JSON.stringify({ type: 'ping' }))
          } catch {}
        }
      }, 15000)

      ws.onmessage = (event) => {
        if (disposed || socket.current !== ws || !term.current) return
        const t = term.current

        if (event.data instanceof ArrayBuffer) {
          if (typeof isReconnecting !== 'undefined') isReconnecting.current = false
          if (typeof setConnection === 'function') setConnection('connected')
          setPtyAttached(true)
          const sequence = ++outputSequence
          const rawBytes = new Uint8Array(event.data)
          if (typeof writeQueueRef !== 'undefined' && writeQueueRef.current && typeof streamDecoderRef !== 'undefined' && streamDecoderRef.current) {
            writeQueueRef.current.enqueue(streamDecoderRef.current.decode(rawBytes))
            if (acknowledgeOutput) {
              setTimeout(() => {
                if (!disposed && socket.current === ws && ws.readyState === WebSocket.OPEN) {
                  ws.send(JSON.stringify({ type: 'output_ack', sequence }))
                }
              }, 0)
            }
          } else {
            // Direct write fallback (e.g. unit test runner without React hook refs)
            t.write(rawBytes, () => {
              if (disposed || socket.current !== ws) return
              markOutputPainted()
              if (following.current) t.scrollToBottom()
              if (acknowledgeOutput) {
                setTimeout(() => {
                  if (!disposed && socket.current === ws && ws.readyState === WebSocket.OPEN) {
                    ws.send(JSON.stringify({ type: 'output_ack', sequence }))
                  }
                }, 0)
              }
            })
          }
          return
        }

        try {
          const rawText = String(event.data)
          const data = JSON.parse(rawText)
          if (data.type === 'connected') {
            // One handshake per socket. A repeated control frame must not
            // erase the rendered screen or disturb an active IME composition.
            if (handshakeReceived) return
            handshakeReceived = true
            // Cancel any pending reconnect notice timer (from onclose of prior socket)
            if (reconnectNoticeTimer.current) {
              clearTimeout(reconnectNoticeTimer.current)
              reconnectNoticeTimer.current = null
            }
            acknowledgeOutput = data.output_ack === true
            const sameSession = skipSeed && data.session_id === paintedSession.current
            if (isDedicated && !sameSession) {
              // A connected control frame does not mean the harness has painted.
              // Reattach with replay if startup output never reaches the canvas.
              startupTimer = setTimeout(() => {
                if (disposed || socket.current !== ws) return
                startupTimeouts.current++
                ws.close(4000, 'Terminal startup output timed out')
              }, 8000)
            }
            const retainedInput = sameSession ? t.textarea?.value || '' : ''
            outputSessionId = data.session_id || ''
            if (data.session_id) {
              liveIdRef.current = data.session_id
              readOnlyRef.current = data.read_only === true
              setAttachedSession({ generation: inputGeneration, id: data.session_id, readOnly: readOnlyRef.current })
            }

            // Start replay with a clean canvas. A soft reconnect keeps the
            // rendered buffer and mobile input context for the same PTY.
            if (!sameSession) {
              t.reset()
              paintedSession.current = ''
              mobileInputFilter.current?.reset()
            } else {
              if (t.textarea) t.textarea.value = retainedInput
              mobileInputFilter.current?.sync()
            }
            isReconnecting.current = false
            if (sameSession || !isDedicated) retryCount.current = 0

            // Disarm incremental database log poller while live PTY is connected
            if (pollTimerRef.current) {
              clearTimeout(pollTimerRef.current)
              pollTimerRef.current = null
            }

            const enabled = !readOnlyRef.current && data.mode === 'interactive'
            interactive.current = enabled
            setInput(enabled)
            if (t.options.disableStdin !== !enabled) t.options.disableStdin = !enabled
            if (t.options.cursorBlink !== enabled) t.options.cursorBlink = enabled
            if (enabled) inputQueue.current.flush(inputGenerationRef.current, data => ws.send(encodeTerminalDataFrame(data)))
            // A live PTY answered: forget the probes that found none, so a later
            // reconnect starts its own patient window instead of inheriting an
            // exhausted budget.
            ptyAbsenceProbes.current = 0
            setPtyAttached(true)
            setConnection('connected')
            setNotice('')
            setError('')
            fitTerminalRef.current()
          } else if (data.type === 'pong') {
            return
          } else if (data.type === 'status') {
            const enabled = !readOnlyRef.current && data.mode === 'interactive'
            interactive.current = enabled
            setInput(enabled)
            if (t.options.disableStdin !== !enabled) t.options.disableStdin = !enabled
            if (t.options.cursorBlink !== enabled) t.options.cursorBlink = enabled
          } else if (data.type === 'error') {
            setError(data.message || 'Terminal request failed.')
          }
          // Control frames (stdin echo, pong, etc.) are consumed without writing to terminal canvas
        } catch {
          // Non-JSON string data: direct raw string output over terminal stream (filter out any leaked stdin JSON control text)
          const raw = String(event.data)
          if (
            !raw.includes('"type":"stdin"') &&
            !raw.includes('"type": "stdin"') &&
            !raw.includes('", "data": "}{') &&
            !raw.includes('{"type":')
          ) {
              if (typeof setConnection === 'function') setConnection('connected')
            setPtyAttached(true)
            writeQueueRef.current?.enqueue(raw)
          }
        }
      }

      ws.onerror = () => {
        if (!disposed && socket.current === ws) {
          if (isTaskActiveRef.current) {
            setConnection('streaming')
          } else {
            setConnection('disconnected')
          }
        }
      }

      ws.onclose = async (event) => {
        if (disposed || socket.current !== ws) return
        clearStartupTimer()
        socket.current = null
        if (isDedicated) {
          setConnection('connecting')
          refreshRef.current?.()
        }
        if (heartbeatTimer.current) {
          clearInterval(heartbeatTimer.current)
          heartbeatTimer.current = null
        }
        const retainInput = interactive.current && isTaskActiveRef.current && event.code !== 1000
        if (!retainInput) {
          interactive.current = false
          setInput(false)
          if (term.current) term.current.options.disableStdin = true
        } else {
          // Soft reconnect: keep stdin enabled so the cursor stays put and
          // keystrokes are buffered by xterm's internal queue (then drained
          // by inputQueue on reconnect). Showing the notice immediately
          // creates a distracting flash for short blips — delay it so it
          // only appears if reconnect actually takes a noticeable amount of time.
          if (reconnectNoticeTimer.current) clearTimeout(reconnectNoticeTimer.current)
          reconnectNoticeTimer.current = setTimeout(() => {
            if (!disposed && isTaskActiveRef.current) {
              setNotice(t('Reconnecting. Unsent input will wait for this terminal session.'))
            }
          }, 900)
        }

        if (isTaskActiveRef.current) {
          // Dedicated attaches start their own PTY. A plain HTTP probe would
          // re-enter that startup path without a WebSocket upgrade.
          const httpStatus = isDedicated ? null : await probeTerminalAvailability()
          if (disposed || socket.current) return
          if (httpStatus === 404) {
            // A missing PTY is not always final. The runner registers the terminal
            // session a few seconds after the attempt starts (workspace prep and
            // brain leasing come first), so probing once at start made the client
            // give up forever: it fell into the log-polling view for the rest of a
            // 60-minute run and typing stayed dead, even though the PTY existed by
            // then. Keep watching for it while the attempt is alive, at a calm
            // cadence, instead of concluding "no session" from a single probe.
            const ptyWaitAttempts = ptyAbsenceProbes.current + 1
            ptyAbsenceProbes.current = ptyWaitAttempts
            if (ptyWaitAttempts <= 20) {
              setConnection('streaming')
              setNotice('')
              setError('')
              isReconnecting.current = false
              retryCount.current = 0
              if (!pollTimerRef.current) {
                pollTimerRef.current = setTimeout(() => pollNextLogsRef.current(), 300)
              }
              if (reconnectTimer.current) clearTimeout(reconnectTimer.current)
              reconnectTimer.current = setTimeout(() => {
                if (!disposed && isTaskActiveRef.current && socket.current === null) {
                  connectSocket()
                }
              }, Math.min(3000 * ptyWaitAttempts, 15000))
              return
            }
            interactive.current = false
            setInput(false)
            setPtyAttached(false)
            if (term.current) term.current.options.disableStdin = true
            // Decoupled runner daemon: quiet live log stream fallback without panicky reconnect loop or banner
            setConnection('streaming')
            setNotice('')
            setError('')
            isReconnecting.current = false
            retryCount.current = 0
            if (reconnectTimer.current) {
              clearTimeout(reconnectTimer.current)
              reconnectTimer.current = null
            }
            if (!pollTimerRef.current) {
              pollTimerRef.current = setTimeout(() => pollNextLogsRef.current(), 300)
            }
            return
          }

          // If unexpected drop or initial startup on active task, retry quietly while maintaining streaming view
          // Dedicated project terminals get more retries (20) to handle server restarts gracefully
          const maxRetries = isDedicated ? 20 : 8
          const startupIncomplete = !handshakeReceived || (isDedicated && !paintedSession.current)
          if ((event.code !== 1000 || startupIncomplete) && retryCount.current < maxRetries && startupTimeouts.current < 3) {
            const delay = Math.min(
              1000 * Math.pow(1.3, retryCount.current),
              isDedicated ? 8000 : 4000,
            )
            retryCount.current++
            isReconnecting.current = true
            setConnection('streaming')
            if (reconnectTimer.current) clearTimeout(reconnectTimer.current)
            reconnectTimer.current = setTimeout(() => {
              if (!disposed && isTaskActiveRef.current && !socket.current) {
                refreshRef.current?.()
                connectSocket()
              }
            }, delay)
            return
          }

          if (isDedicated) {
            if (reconnectNoticeTimer.current) {
              clearTimeout(reconnectNoticeTimer.current)
              reconnectNoticeTimer.current = null
            }
            if (reconnectTimer.current) {
              clearTimeout(reconnectTimer.current)
              reconnectTimer.current = null
            }
            isReconnecting.current = false
            interactive.current = false
            setInput(false)
            setIsMobileKeyboardActive(false)
            setPtyAttached(false)
            setAttachedSession((prev) => (prev.id ? { generation: taskId, id: '', readOnly: false } : prev))
            setBooting(false)
            setConnection('disconnected')
            setNotice('')
            if (event.code !== 1000 || startupIncomplete) {
              setError(
                startupIncomplete
                  ? t('The terminal worker stopped before finishing startup. Click Stop and reopen the terminal, or switch brain from the header.')
                  : t('Could not load project terminal. Try again.'),
              )
            }
            if (term.current) term.current.options.disableStdin = true
            return
          }

          // Fallback to streaming polling view only after retries exhausted
          interactive.current = false
          setInput(false)
          setPtyAttached(false)
          if (term.current) term.current.options.disableStdin = true
          setConnection('streaming')
          setNotice(retainInput ? t('Connection paused. Reconnect to send pending input to this session.') : '')
          setError('')
          if (!pollTimerRef.current) {
            pollTimerRef.current = setTimeout(() => pollNextLogsRef.current(), 500)
          }
        } else {
          setConnection('saved')
          setAttachedSession((prev) => (prev.id ? { generation: taskId, id: '', readOnly: false } : prev))
          if (refreshTimer.current) clearTimeout(refreshTimer.current)
          refreshTimer.current = setTimeout(() => refreshRef.current(), 300)
        }
      }
    }

    connectSocketRef.current = connectSocket

    const initTerminal = async () => {
      try {
        const [
          { Terminal: XtermTerminal },
          { FitAddon },
          { WebLinksAddon },
          webglModule,
        ] = await Promise.all([
          import('@xterm/xterm'),
          import('@xterm/addon-fit'),
          import('@xterm/addon-web-links'),
          import('@xterm/addon-webgl').catch(() => null),
        ])

        if (disposed || !mount.current) return

        const isMobileScreen =
          typeof window !== 'undefined' && window.innerWidth < 640
        const terminalFontSize = isMobileScreen ? 12 : 13
        const scrollbackLimit = isMobileScreen ? 2000 : 8000

        // Font gate: wait for terminal font face to be ready before computing metrics
        try {
          if (typeof document !== 'undefined' && document.fonts?.load) {
            await document.fonts.load(`${terminalFontSize}px "JetBrainsMono NFM"`)
            await document.fonts.load(`${terminalFontSize}px "Geist Mono Variable"`)
          }
        } catch {}

        if (disposed || !mount.current) return

        terminal = new XtermTerminal({
          fontFamily: "'JetBrainsMono NFM', 'Geist Mono Variable', ui-monospace, SFMono-Regular, Menlo, monospace",
          fontSize: terminalFontSize,
          lineHeight: 1.2,
          letterSpacing: 0,
          scrollback: scrollbackLimit,
          convertEol: false,
          disableStdin: true,
          cursorBlink: true,
          cursorStyle: 'block',
          cursorInactiveStyle: 'outline',
          allowProposedApi: true,
          scrollOnUserInput: false,
          reflowCursorLine: true,
          theme: {
            background: '#141414',
            foreground: '#e4e4e7',
            selectionBackground: '#52525b40',
            cursor: '#e4e4e7',
            cursorAccent: '#141414',
          },
        })

        const fit = new FitAddon()
        terminal.loadAddon(fit)

        // Clickable web links
        const webLinks = new WebLinksAddon()
        terminal.loadAddon(webLinks)

        // Custom Link Provider for workspace file paths in terminal output
        const fileRegex = /(?:[\w.-]+\/)*[\w.-]+\.(?:md|json|ts|tsx|js|jsx|go|py|html|css|txt|csv|png|jpg|jpeg|svg|webp|gif|sh|yml|yaml|sql)\b/gi
        try {
          linkDisposable = terminal.registerLinkProvider({
            provideLinks(bufferLineNumber: number, callback: (links: any[] | undefined) => void) {
              const line = terminal?.buffer.active.getLine(bufferLineNumber - 1)
              if (!line) {
                callback(undefined)
                return
              }
              const lineText = line.translateToString(true)
              if (!lineText.includes('.')) {
                callback(undefined)
                return
              }
              fileRegex.lastIndex = 0
              const found: any[] = []
              let m: RegExpExecArray | null
              while ((m = fileRegex.exec(lineText)) !== null) {
                const matched = m[0]
                if (matched.startsWith('http://') || matched.startsWith('https://')) continue
                found.push({
                  range: {
                    start: { x: m.index + 1, y: bufferLineNumber },
                    end: { x: m.index + matched.length, y: bufferLineNumber },
                  },
                  text: matched,
                  decorations: { underline: true, pointerCursor: true },
                  activate: (_e: MouseEvent, text: string) => handlePreviewFile(text),
                })
              }
              callback(found.length > 0 ? found : undefined)
            },
          })
        } catch {}

        terminal.open(mount.current)
        term.current = terminal

        // WebGL GPU acceleration with graceful fallback to standard DOM renderer
        if (webglModule && webglModule.WebglAddon && typeof window !== 'undefined' && !window.navigator.webdriver) {
          try {
            const webgl = new webglModule.WebglAddon()
            webgl.onContextLoss(() => {
              webgl.dispose()
            })
            terminal.loadAddon(webgl)
          } catch {
            // WebGL unsupported or context limit reached: xterm continues seamlessly with DOM renderer
          }
        }
        writeQueueRef.current = createTerminalWriteQueue(terminal, {
          isActive: () => !disposed && term.current === terminal,
          onChunkWritten: () => {
            if (disposed) return
            markOutputPainted()
          },
          onDrained: () => {
            if (following.current && term.current) {
              term.current.scrollToBottom()
            }
          },
        })

        // Natural word-editing keys & clipboard shortcuts matching Fural / macOS Terminal / iTerm
        terminal.attachCustomKeyEventHandler((event) => {
          if (event.type !== 'keydown') return true

          // Ctrl+C / Cmd+C when text is selected: copy without sending SIGINT
          if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && (event.key === 'c' || event.key === 'C')) {
            if (terminal && terminal.hasSelection()) {
              const text = terminal.getSelection()
              if (text) {
                void navigator.clipboard?.writeText(text)
              }
              return false
            }
          }

          // Ctrl+Shift+C: copy selection
          if ((event.ctrlKey || event.metaKey) && event.shiftKey && (event.key === 'c' || event.key === 'C')) {
            if (terminal && terminal.hasSelection()) {
              const text = terminal.getSelection()
              if (text) {
                void navigator.clipboard?.writeText(text)
              }
              return false
            }
          }

          // Word-level editing keys (Alt+Arrow, Alt+Backspace) for natural typing in readline / bash / agy
          const wordSeq = desktopWordEditSequence(event)
          if (wordSeq != null) {
            try {
              event.preventDefault()
              event.stopPropagation()
              terminal?.input(wordSeq)
            } catch {}
            return false
          }

          return true
        })

        // Mobile predictive IME filter: ONLY activate on small mobile screens with touch.
        // Desktop browsers (including trackpads with maxTouchPoints > 0) must never be
        // subjected to predictive IME backspace erasing.
        const isTouchMobile =
          typeof window !== 'undefined' &&
          window.innerWidth < 640 &&
          navigator.maxTouchPoints > 0
        mobileInputFilter.current = isTouchMobile
          ? new TerminalHelperTextareaInputFilter(() => terminal?.textarea)
          : null

        // Prevent iOS Safari auto-zoom on textarea focus and position helper within viewport
        if (terminal.textarea) {
          terminal.textarea.style.fontSize = '16px'
          terminal.textarea.setAttribute('autocorrect', 'off')
          terminal.textarea.setAttribute('autocapitalize', 'none')
          terminal.textarea.setAttribute('spellcheck', 'false')
          terminal.textarea.setAttribute('autocomplete', 'off')
          terminal.textarea.setAttribute('inputmode', 'text')
          terminal.textarea.setAttribute('enterkeyhint', 'send')
          terminal.textarea.style.position = 'absolute'
          terminal.textarea.style.top = '0px'
          terminal.textarea.style.left = '0px'
          terminal.textarea.style.width = '1px'
          terminal.textarea.style.height = '1px'
          terminal.textarea.style.opacity = '0.01'
          terminal.textarea.style.pointerEvents = 'none'
          terminal.textarea.style.zIndex = '0'
        }

        // Match Fural's single measured-cell path. Mixing fit() with a
        // second manual resize alternates the PTY grid and triggers TUI redraws.
        //
        // One coalescing timer owns the PTY report. It is never cancelled
        // outright: a burst of observer notifications (a mobile keyboard opening,
        // a panel settling after paint) used to clear a pending resize and then
        // re-run the fit, which saw the grid already matched and skipped the send.
        // The PTY then stayed at its provisional size while xterm drew at the new
        // one, so the TUI's frame was wider than the screen: each status redraw
        // wrapped and left a stale '*Thinking…' line, and the right edge was
        // clipped. Re-arming against the latest grid makes the report converge.
        const flushGrid = () => {
          const ws = socket.current
          if (disposed || ws?.readyState !== WebSocket.OPEN || !terminal) return
          resizeGate.send(ws, { cols: terminal.cols, rows: terminal.rows }, grid =>
            ws.send(JSON.stringify({ type: 'resize', ...grid })),
          )
        }
        const scheduleGridReport = () => {
          if (ptyResizeTimer) clearTimeout(ptyResizeTimer)
          ptyResizeTimer = setTimeout(flushGrid, 120)
        }
        const fitTerminal = () => {
          if (disposed || !terminal || !mount.current?.clientWidth || !mount.current?.clientHeight) return
          try {
            const cell = (terminal as any)._core?._renderService?.dimensions?.css?.cell
            // xterm lays its canvas inside the scrollable element, and a platform
            // that renders a space-taking scrollbar shrinks that content box.
            // Dividing the outer container width assumed the full width was
            // drawable, so the PTY was told about one or two columns that then sat
            // under the scrollbar. Measure the box the canvas is laid out in.
            const canvasBox = mount.current.querySelector<HTMLElement>(
              '.xterm-scrollable-element, .xterm-screen',
            )
            // xterm 6 also overlays a vertical scrollbar lane on the right edge of
            // the canvas. It takes no layout space, so offset/client widths cannot
            // reveal it; mirroring FitAddon's reservation is the only way the last
            // columns stay drawable. The lane is display:none on mobile, where it
            // must reserve nothing.
            const scroller = mount.current.querySelector<HTMLElement>('.xterm-scrollable-element')
            const lane = scroller?.querySelector<HTMLElement>('.scrollbar.vertical')
            const overlayScrollbar = lane
              ? getComputedStyle(lane).display === 'none'
                ? 0
                : lane.getBoundingClientRect().width || 0
              : scroller
                ? 0
                : (terminal.options.scrollback ?? 0) > 0
                  ? terminal.options.overviewRuler?.width || 14
                  : 0
            const style = terminal.element ? window.getComputedStyle(terminal.element) : null
            const gutter = terminalGutter(mount.current, canvasBox, {
              left: parseFloat(style?.paddingLeft || '0') || 0,
              right: parseFloat(style?.paddingRight || '0') || 0,
            }, overlayScrollbar)
            const measured = cell
              ? terminalGrid(mount.current.clientWidth, mount.current.clientHeight, cell.width, cell.height, gutter)
              : null
            const next = measured || fit.proposeDimensions()
            if (!next || next.cols < 2 || next.rows < 1) return
            if (readOnlyRef.current) {
              // Remote read-only watch streams render at the runner's fixed PTY width;
              // shrinking local cols wraps spinner redraws (\r) into duplicate scrollback lines.
              const nextCols = Math.max(terminal.cols, next.cols)
              if (terminal.cols !== nextCols || terminal.rows !== next.rows) {
                terminal.resize(nextCols, next.rows)
              }
              return
            }
            if (terminal.cols !== next.cols || terminal.rows !== next.rows) {
              terminal.resize(next.cols, next.rows)
              scheduleGridReport()
            }
          } catch {}
        }
        const scheduleFit = () => {
          if (fitTimer) clearTimeout(fitTimer)
          fitTimer = setTimeout(fitTerminal, 100)
        }
        fitTerminalRef.current = scheduleFit
        fitTerminal()
        resize = new ResizeObserver(scheduleFit)
        resize.observe(mount.current)

        // Touch scrolling & inertia handling
        const mountEl = mount.current
        let touchStartY = 0
        let touchStartX = 0
        let lastTouchY = 0
        let accumulatedY = 0
        let isTouchDragging = false
        let momentumRaf: number | null = null
        let lastTouchTime = 0
        let touchVelocityY = 0

        const cancelMomentum = () => {
          if (momentumRaf !== null) {
            cancelAnimationFrame(momentumRaf)
            momentumRaf = null
          }
        }

        const getRowHeight = () => {
          if (terminal && terminal.rows > 0 && mountEl.clientHeight > 0) {
            const computed = mountEl.clientHeight / terminal.rows
            if (computed > 4 && computed < 100) return computed
          }
          const fontSize = (terminal?.options.fontSize as number) || 13
          const lineHeight = (terminal?.options.lineHeight as number) || 1.25
          return fontSize * lineHeight || 16.25
        }

        let touchStartTime = 0
        const onTouchStart = (e: TouchEvent) => {
          cancelMomentum()
          if (e.touches.length !== 1) return
          const touch = e.touches[0]
          touchStartY = touch.clientY
          touchStartX = touch.clientX
          lastTouchY = touch.clientY
          accumulatedY = 0
          isTouchDragging = false
          touchStartTime = Date.now()
          lastTouchTime = touchStartTime
          touchVelocityY = 0
        }

        const onTouchMove = (e: TouchEvent) => {
          if (e.touches.length !== 1 || !terminal) return
          const touch = e.touches[0]
          const deltaY = touch.clientY - lastTouchY
          const totalY = touch.clientY - touchStartY
          const totalX = touch.clientX - touchStartX

          if (!isTouchDragging) {
            if (Math.abs(totalY) > 3 && Math.abs(totalY) >= Math.abs(totalX)) {
              isTouchDragging = true
            }
          }

          if (isTouchDragging) {
            if (e.cancelable) {
              e.preventDefault()
            }
            const now = Date.now()
            const dt = now - lastTouchTime
            if (dt > 0) {
              const currentVelocity = deltaY / dt
              touchVelocityY = touchVelocityY * 0.4 + currentVelocity * 0.6
            }
            lastTouchTime = now
            lastTouchY = touch.clientY
            accumulatedY += deltaY

            const rowHeight = getRowHeight()
            const lines = Math.trunc(accumulatedY / rowHeight)
            if (lines !== 0) {
              terminal.scrollLines(-lines)
              accumulatedY -= lines * rowHeight
            }
          }
        }

        const onTouchEnd = () => {
          if (!isTouchDragging && terminal) {
            // User did not drag: this was a short tap!
            // Focus xterm helper textarea synchronously with preventScroll so soft keyboard opens cleanly on single tap
            const tapDuration = Date.now() - touchStartTime
            if (tapDuration < 450 && !readOnlyRef.current) {
              // A tap is a request to type here. xterm suppresses onData
              // entirely while disableStdin is true, so focusing the helper
              // textarea alone left the cursor blinking with no input ever
              // reaching the PTY. Re-enable stdin and promote the live socket
              // to interactive, matching the composer path.
              if (!terminal.options.disableStdin) {
                // already writable
              } else if (socket.current?.readyState === WebSocket.OPEN) {
                terminal.options.disableStdin = false
              }
              if (terminal.textarea) {
                terminal.textarea.setAttribute('inputmode', 'text')
                terminal.textarea.setAttribute('enterkeyhint', 'send')
                try {
                  terminal.textarea.focus({ preventScroll: true })
                } catch {
                  terminal.focus()
                }
              } else {
                terminal.focus()
              }
              if (socket.current?.readyState === WebSocket.OPEN && !interactive.current) {
                interactive.current = true
                setInput(true)
                try {
                  socket.current.send(JSON.stringify({ type: 'mode', mode: 'interactive' }))
                } catch {}
              }
              setIsMobileKeyboardActive(true)
              setTimeout(() => {
                terminal?.scrollToBottom()
              }, 50)
            }
            return
          }
          if (!terminal) {
            isTouchDragging = false
            return
          }
          isTouchDragging = false

          if (Date.now() - lastTouchTime > 120) {
            touchVelocityY = 0
            return
          }

          let remainingVelocity = touchVelocityY * 16
          if (Math.abs(remainingVelocity) > 2) {
            let momentumAccumulator = 0
            const step = () => {
              if (disposed || !terminal || Math.abs(remainingVelocity) < 0.3) {
                momentumRaf = null
                return
              }
              momentumAccumulator += remainingVelocity
              const rowHeight = getRowHeight()
              const lines = Math.trunc(momentumAccumulator / rowHeight)
              if (lines !== 0) {
                terminal.scrollLines(-lines)
                momentumAccumulator -= lines * rowHeight
              }
              remainingVelocity *= 0.92
              momentumRaf = requestAnimationFrame(step)
            }
            momentumRaf = requestAnimationFrame(step)
          }
        }

        mountEl.addEventListener('touchstart', onTouchStart, {
          capture: true,
          passive: true,
        })
        mountEl.addEventListener('touchmove', onTouchMove, {
          capture: true,
          passive: false,
        })
        mountEl.addEventListener('touchend', onTouchEnd, {
          capture: true,
          passive: true,
        })
        mountEl.addEventListener('touchcancel', onTouchEnd, {
          capture: true,
          passive: true,
        })

        // A click (mouse or trackpad) is the desktop equivalent of the mobile
        // tap: it means "I want to type here". Re-enable stdin and promote the
        // socket to interactive so a click in the terminal body starts echoing
        // keystrokes instead of only the composer working.
        const onTerminalClick = () => {
          if (disposed || !terminal || readOnlyRef.current) return
          if (terminal.options.disableStdin) terminal.options.disableStdin = false
          // xterm only emits onData while its helper textarea has focus, so a
          // click must move focus into the terminal first; otherwise the body
          // looks clickable but swallows every key.
          try {
            terminal.focus()
          } catch {}
          if (socket.current?.readyState === WebSocket.OPEN && !interactive.current) {
            interactive.current = true
            setInput(true)
            try {
              socket.current.send(JSON.stringify({ type: 'mode', mode: 'interactive' }))
            } catch {}
          }
        }
        mountEl.addEventListener('click', onTerminalClick)

        cleanupTouch = () => {
          mountEl.removeEventListener('touchstart', onTouchStart, {
            capture: true,
          } as EventListenerOptions)
          mountEl.removeEventListener('touchmove', onTouchMove, {
            capture: true,
          } as EventListenerOptions)
          mountEl.removeEventListener('touchend', onTouchEnd, {
            capture: true,
          } as EventListenerOptions)
          mountEl.removeEventListener('touchcancel', onTouchEnd, {
            capture: true,
          } as EventListenerOptions)
          mountEl.removeEventListener('click', onTerminalClick)
          cancelMomentum()
        }

        terminal.onScroll((position) => {
          if (disposed || !terminal) return
          if (position < terminal.buffer.active.baseY) {
            following.current = false
            setFollow(false)
          } else {
            following.current = true
            setFollow(true)
          }
        })

        terminal.onData((data) => {
          if (readOnlyRef.current) return
          const ws = socket.current
          if (ws?.readyState !== WebSocket.OPEN) return
          if (isXtermJsAutoResponse(data)) return
          // Typing directly in the terminal must behave like typing in the
          // composer: if the session is still in watch mode, promote it to
          // interactive instead of silently dropping the keystroke. Dropping
          // here made the terminal look dead — the user tapped it, typed, and
          // nothing appeared — while the composer (which calls sendKey and
          // promotes the mode) worked fine. Do it once per socket handshake.
          if (!interactive.current) {
            interactive.current = true
            setInput(true)
            const active = term.current
            if (active) active.options.disableStdin = false
            try {
              ws.send(JSON.stringify({ type: 'mode', mode: 'interactive' }))
            } catch {
              interactive.current = false
              setInput(false)
              return
            }
          }
          const payload = mobileInputFilter.current ? mobileInputFilter.current.filter(data) : data
          if (payload === null) return
          const send = (value: string) => ws.send(encodeTerminalDataFrame(value))
          if (!inputQueue.current.write(inputGenerationRef.current, payload, send)) {
            setError(t('Terminal input is pending. Reconnect to the same session before typing more.'))
          }
        })

        // Incremental polling loop used exclusively as fallback when PTY socket is unavailable
        let after = 0
        const pollNextLogs = async () => {
          if (disposed) return
          if (!isTaskActiveRef.current) {
            setConnection('saved')
            setBooting(false)
            return
          }
          // Do NOT poll or write database logs while pure PTY WebSocket is actively streaming
          if (socket.current?.readyState === WebSocket.OPEN) {
            return
          }
          try {
            const attId = attemptRef.current?.id
            if (!attId) return
            const result = await tasksApi.logs(taskId, attId, after)
            if (disposed) return
            setBooting(false)
            const next = result.logs || []
            const activeTerm = term.current || terminal
            // When xterm already holds a live-painted PTY frame for this session,
            // never dump flattened DB log rows (whose ANSI cursor codes were
            // stripped by taskOutputRecorder) on top of it during reconnect or
            // post-run verification transitions.
            const hasLivePaintedCanvas = Boolean(paintedSession.current)
            if (
              next.length > 0 &&
              activeTerm &&
              socket.current?.readyState !== WebSocket.OPEN &&
              !hasLivePaintedCanvas
            ) {
              logs.current.push(...next)
              activeTerm.write(next.map((l) => formatLogLineForTerminal(l.line, activeTerm.cols)).join('\r\n') + '\r\n')
              if (following.current) activeTerm.scrollToBottom()
              after = next[next.length - 1].id
            } else if (next.length > 0 && hasLivePaintedCanvas) {
              after = next[next.length - 1].id
            }
            const isFinal =
              (result as any).is_final ||
              ['succeeded', 'failed', 'canceled', 'cancelled'].includes(
                (result as any).status || '',
              )
            if (isFinal) {
              setConnection('saved')
              refreshRef.current?.()
              return
            }
          } catch {
            // Ignore transient polling failure
          }

          if (!disposed && isTaskActiveRef.current && socket.current?.readyState !== WebSocket.OPEN) {
            pollTimerRef.current = setTimeout(pollNextLogs, 1000)
          } else {
            if (!isTaskActiveRef.current) setConnection('saved')
          }
        }
        pollNextLogsRef.current = pollNextLogs

        // Always clear any previous poll timer
        if (pollTimerRef.current) {
          clearTimeout(pollTimerRef.current)
          pollTimerRef.current = null
        }

        // If task is active, connect socket directly for pure real-time PTY stream (zero log collision)
        if (isTaskActiveRef.current) {
          connectSocket()
          setConnection('streaming')
        } else {
          // Task is finished: load saved historical output from database. Keep the
          // calm loading indicator up until the first page of output is painted so
          // opening a finished session never flashes an empty dark canvas.
          for (let page = 0; page < 8 && !disposed; page++) {
            const attId = attemptRef.current?.id
            if (!attId) break
            const result = await tasksApi.logs(taskId, attId, after)
            if (disposed) return
            const next = result.logs || []
            logs.current.push(...next)
            if (next.length) {
              const cols = terminal.cols
              terminal.write(next.map((l) => formatLogLineForTerminal(l.line, cols)).join('\r\n') + '\r\n')
              if (following.current) terminal.scrollToBottom()
              after = next[next.length - 1].id
            }
            if (next.length < 250) break
          }
          if (!logs.current.length) {
            setNotice(t('No output was saved for this session.'))
          }
          if (!disposed) {
            setConnection('saved')
            setBooting(false)
          }
        }
      } catch (e) {
        if (!disposed) {
          setBooting(false)
          setConnection('error')
          setError(
            e instanceof Error ? e.message : 'Could not load saved output.',
          )
        }
      }
    }

    void initTerminal()

    return () => {
      disposed = true
      clearStartupTimer()
      cleanupTouch?.()
      resize?.disconnect()
      linkDisposable?.dispose()
      if (ptyResizeTimer) clearTimeout(ptyResizeTimer)
      if (fitTimer) clearTimeout(fitTimer)
      if (reconnectTimer.current) clearTimeout(reconnectTimer.current)
      if (refreshTimer.current) clearTimeout(refreshTimer.current)
      if (pollTimerRef.current) clearTimeout(pollTimerRef.current)
      if (reconnectNoticeTimer.current) { clearTimeout(reconnectNoticeTimer.current); reconnectNoticeTimer.current = null }
      if (heartbeatTimer.current) {
        clearInterval(heartbeatTimer.current)
        heartbeatTimer.current = null
      }
      if (socket.current) {
        socket.current.close()
        socket.current = null
      }
      writeQueueRef.current?.clear()
      writeQueueRef.current = null
      streamDecoderRef.current.reset()
      terminal?.dispose()
      mobileInputFilter.current = null
      if (term.current === terminal) term.current = null
      fitTerminalRef.current = () => {}
    }
  }, [taskId, isDedicatedTerminal])

  // Context menu click-outside / escape
  useEffect(() => {
    const outside = (event: PointerEvent) => {
      if (menu.current?.open && !menu.current.contains(event.target as Node)) {
        menu.current.open = false
      }
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        if (menu.current?.open) {
          menu.current.open = false
          menu.current.querySelector<HTMLElement>('summary')?.focus()
        }
        if (isFullscreen) {
          setIsFullscreen(false)
        }
      }
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [isFullscreen])

  // Eliminate false "Terminal disconnected" yellow banners when task is actively running.
  // When runner daemon executes decoupled, xterm gracefully consumes the live log stream without disruption.
  const showDisconnectBanner =
    !isTaskActive &&
    !isCancelledOrFinished &&
    (connection === 'disconnected' || connection === 'connecting') &&
    retryCount.current > 0 &&
    !logs.current.length

  const isInline = !controlsTarget || isFullscreen
  const btnClass = isInline
    ? 'inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md transition-colors'
    : 'icon-action h-8 w-8 rounded-md'

  const controls = (
    <div
      data-terminal-controls
      className={
        controlsTarget && !isFullscreen
          ? 'flex min-w-0 items-center gap-0.5'
          : 'flex shrink-0 items-center justify-between gap-1.5 border-b border-border/40 bg-background/95 px-2.5 py-1 text-xs'
      }
    >
      {/* Status indicator: only rendered in fullscreen, or when standalone without an external status badge */}
      {(isFullscreen || (!controlsTarget && !hideStatus)) && (
        <div className="flex items-center gap-1.5 min-w-0">
          {isTaskActive && (connection === 'streaming' || connection === 'connected') ? (
            <Badge
              variant="success"
              className="gap-1.5 px-2 py-0.5 text-[11px] font-medium"
              role="status"
            >
              <span className="h-1.5 w-1.5 rounded-full bg-emerald-500 animate-pulse task-pulse-subtle" />
              <span>{language === 'id' ? '• Berjalan' : '• Live'}</span>
            </Badge>
          ) : (
            <span
              role="status"
              className="min-w-0 flex-1 truncate text-xs text-muted-foreground"
            >
              {
                (
                  {
                    loading: t('Loading output…'),
                    connecting: t('Connecting to existing session…'),
                    connected: input
                      ? t('Connected · input enabled')
                      : t('Connected · read-only'),
                    streaming: t('Streaming live logs…'),
                    saved: t('Saved output'),
                    disconnected: t(
                      'Disconnected · task status is checked separately',
                    ),
                    error: t('Output unavailable'),
                  } as Record<string, string>
                )[connection]
              }
            </span>
          )}
          {!(isTaskActive && (connection === 'streaming' || connection === 'connected')) && (
            <span
              aria-hidden
              className={
                'mx-1 h-1.5 w-1.5 shrink-0 rounded-full ' +
                (connection === 'connected' || connection === 'streaming'
                  ? 'bg-emerald-500 animate-pulse task-pulse-subtle'
                  : connection === 'saved'
                    ? 'bg-muted-foreground'
                    : 'bg-amber-500')
              }
              title={connection}
            />
          )}
        </div>
      )}

      {/* Action Toolbar: Clean Calm Design without redundant header clutter */}
      <div className="flex items-center gap-0.5 ml-auto">
        {/* Detach / Popout Window */}
        {!isPopoutMode && (
          <button
            type="button"
            className={`${btnClass} text-muted-foreground hover:text-foreground hover:bg-muted/40 hidden sm:inline-flex`}
            aria-label={t('Open terminal in separate window')}
            title={t('Open terminal in separate window')}
            onClick={handlePopout}
          >
            <ExternalLink className="h-3.5 w-3.5" />
          </button>
        )}

        {/* Mobile keeps only the essentials in the header. The keyboard appears
            naturally when the terminal or composer is tapped, so a manual
            toggle would only consume space. */}
        {/* Toggle Composer button (desktop inline; mobile lives in the tools menu) */}
        {!readOnly && (isTaskActive || (isDedicated && Boolean(activeSessionId || live?.session_id))) && (
          <button
            type="button"
            className={`${btnClass} ${showComposer ? 'text-primary bg-primary/10' : 'text-muted-foreground hover:text-foreground hover:bg-muted/40'} hidden sm:inline-flex`}
            aria-label={t('Toggle input composer')}
            title={showComposer ? (language === 'id' ? 'Sembunyikan bar input' : 'Hide composer') : (language === 'id' ? 'Tampilkan bar input' : 'Show composer')}
            onClick={() => setShowComposer((prev) => !prev)}
          >
            <MessageSquare className="h-3.5 w-3.5" />
          </button>
        )}

        {/* Fullscreen / Maximize toggle (desktop inline; mobile lives in the tools menu) */}
        <button
          type="button"
          className={`${btnClass} text-muted-foreground hover:text-foreground hover:bg-muted/40 hidden sm:inline-flex`}
          aria-label={isFullscreen ? t('Exit fullscreen') : t('Fullscreen')}
          title={isFullscreen ? t('Exit fullscreen') : t('Fullscreen')}
          onClick={() => setIsFullscreen((prev) => !prev)}
        >
          {isFullscreen ? (
            <Minimize2 className="h-3.5 w-3.5" />
          ) : (
            <Maximize2 className="h-3.5 w-3.5" />
          )}
        </button>
      </div>

      {/* Details dropdown for extra tools */}
      <details ref={menu} className="relative shrink-0">
          <summary
            aria-label={t('Terminal tools')}
            title={t('Terminal tools')}
            className={`${btnClass} cursor-pointer list-none text-muted-foreground hover:text-foreground hover:bg-muted/40 [&::-webkit-details-marker]:hidden`}
          >
            <MoreHorizontal className="h-4 w-4" />
          </summary>
          <div className="absolute right-0 top-full z-20 w-[min(320px,calc(100vw-24px))] space-y-2 rounded-lg border bg-popover p-3 text-popover-foreground shadow-xl">
            <div className="flex flex-wrap justify-end gap-1">
              <button
                type="button"
                className="icon-action text-muted-foreground hover:text-foreground"
                aria-label={t('Clear terminal')}
                title={t('Clear terminal screen buffer')}
                onClick={() => {
                  handleClear()
                  if (menu.current) menu.current.open = false
                }}
              >
                <Trash2 className="h-4 w-4" />
              </button>
            {!isPopoutMode && (
              <button
                type="button"
                className="icon-action text-muted-foreground hover:text-foreground sm:hidden"
                aria-label={t('Open terminal in separate window')}
                title={t('Open terminal in separate window')}
                onClick={() => {
                  handlePopout()
                  if (menu.current) menu.current.open = false
                }}
              >
                <ExternalLink className="h-4 w-4" />
              </button>
            )}
            {!readOnly && (isTaskActive || (isDedicated && Boolean(activeSessionId || live?.session_id))) && (
              <button
                type="button"
                className="icon-action sm:hidden"
                aria-label={t('Toggle input composer')}
                title={showComposer ? (language === 'id' ? 'Sembunyikan bar input' : 'Hide composer') : (language === 'id' ? 'Tampilkan bar input' : 'Show composer')}
                onClick={() => {
                  setShowComposer((prev) => !prev)
                  if (menu.current) menu.current.open = false
                }}
              >
                <MessageSquare className="h-4 w-4" />
              </button>
            )}
            <button
              type="button"
              className="icon-action sm:hidden"
              aria-label={isFullscreen ? t('Exit fullscreen') : t('Fullscreen')}
              title={isFullscreen ? t('Exit fullscreen') : t('Fullscreen')}
              onClick={() => {
                setIsFullscreen((prev) => !prev)
                if (menu.current) menu.current.open = false
              }}
            >
              {isFullscreen ? <Minimize2 className="h-4 w-4" /> : <Maximize2 className="h-4 w-4" />}
            </button>
            {onOpenDetail && (
              <button
                type="button"
                className="icon-action sm:hidden"
                aria-label={t('Detail')}
                title={t('Detail')}
                onClick={() => {
                  onOpenDetail()
                  if (menu.current) menu.current.open = false
                }}
              >
                <Info className="h-4 w-4" />
              </button>
            )}
            <button
              type="button"
              className="icon-action"
              aria-label={t('Reconnect terminal')}
              title={t('Reconnect to this session')}
              onClick={handleReconnect}
            >
              <RefreshCw className="h-4 w-4" />
            </button>
            <button
              type="button"
              className="icon-action"
              aria-label={t('Copy output')}
              title={t('Copy output')}
              onClick={handleCopy}
            >
              <Copy className="h-4 w-4" />
            </button>
            <button
              type="button"
              className="icon-action"
              aria-label={t('Download output')}
              title={t('Download output')}
              onClick={() => {
                const url = URL.createObjectURL(
                  new Blob([bufferText()], {
                    type: 'text/plain;charset=utf-8',
                  }),
                )
                const a = document.createElement('a')
                a.href = url
                a.download = `task-${taskId}-session-${attempt.attempt_number}.txt`
                a.click()
                setTimeout(() => URL.revokeObjectURL(url), 1000)
              }}
            >
              <Download className="h-4 w-4" />
            </button>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            <label className="relative min-w-0 flex-1">
              <Search
                aria-hidden
                className="absolute left-2 top-3.5 h-4 w-4 text-muted-foreground"
              />
              <input
                className="field-control pl-8 text-sm"
                aria-label={t('Search output…')}
                placeholder={t('Search output…')}
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault()
                    find(e.shiftKey ? -1 : 1)
                  }
                }}
              />
            </label>
            {search && (
              <>
                <span
                  role="status"
                  className="max-w-20 text-xs text-muted-foreground"
                >
                  {match}
                </span>
                <button
                  type="button"
                  className="icon-action"
                  aria-label={t('Previous match')}
                  onClick={() => find(-1)}
                >
                  <ChevronUp className="h-4 w-4" />
                </button>
                <button
                  type="button"
                  className="icon-action"
                  aria-label={t('Next match')}
                  onClick={() => find(1)}
                >
                  <ChevronDown className="h-4 w-4" />
                </button>
              </>
            )}
            <button
              type="button"
              className="action-secondary px-2 text-xs"
              aria-pressed={follow}
              onClick={() => {
                const next = !follow
                following.current = next
                setFollow(next)
                if (next) term.current?.scrollToBottom()
              }}
            >
              <ArrowDown className="h-4 w-4" />
              {t('Follow')}
            </button>
          </div>
        </div>
      </details>
    </div>
  )

  return (
    <section
      ref={terminalRoot}
      aria-label={t('Session terminal')}
      className={
        isFullscreen
          ? 'fixed inset-0 z-50 flex h-full w-full flex-col bg-[#141414] overscroll-contain select-text'
          : 'task-terminal-container flex h-full min-h-0 min-w-0 flex-col bg-[#141414] overscroll-contain'
      }
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
      onPaste={handleContainerPaste}
    >
      {controlsTarget && !isFullscreen
        ? createPortal(controls, controlsTarget)
        : controls}

      {isPoppedOut && !isPopoutMode && (
        <TerminalPopoutBanner onReturnToMain={handleReturnToMain} t={t} />
      )}

      {showDisconnectBanner && (
        <TerminalDisconnectBanner
          connection={connection}
          language={language}
          onReconnect={handleReconnect}
          t={t}
        />
      )}

      {error && !showDisconnectBanner && (
        <p
          role="alert"
          className="shrink-0 px-3 py-1.5 text-xs text-destructive"
        >
          {error}
        </p>
      )}
      <div
        className={`relative min-h-0 min-w-0 flex-1 overflow-hidden bg-[#141414] p-1.5 sm:p-2 overscroll-contain flex flex-col ${
          !isTaskActive && !Boolean(activeSessionId || live?.session_id)
            ? 'pb-[max(0.75rem,env(safe-area-inset-bottom))]'
            : ''
        }`}
        aria-label="Terminal output"
        onContextMenu={handleContextMenu}
      >
        {isDraggingOver && (
          <div
            className="pointer-events-none absolute inset-0 z-40 flex flex-col items-center justify-center bg-black/60 backdrop-blur-[2px] transition-all animate-in fade-in"
            role="region"
            aria-label={t('Drop files to upload to workspace')}
          >
            <div className="flex flex-col items-center gap-2 rounded-2xl border-2 border-dashed border-emerald-500/60 bg-neutral-900/90 px-6 py-5 shadow-2xl">
              <div className="flex h-12 w-12 items-center justify-center rounded-full bg-emerald-500/10 text-emerald-400">
                <ArrowDown className="h-6 w-6 animate-bounce" />
              </div>
              <p className="text-sm font-medium text-neutral-100">
                {t('Drop files to upload to workspace')}
              </p>
              <p className="text-xs text-neutral-400">
                {t('Files will be uploaded and path inserted')}
              </p>
            </div>
          </div>
        )}

        {uploadingFiles && (
          <div
            role="status"
            className="pointer-events-none absolute top-3 right-3 z-30 inline-flex items-center gap-2 rounded-full border border-neutral-700 bg-neutral-900/90 px-3.5 py-1.5 text-xs text-emerald-400 backdrop-blur-md shadow-md animate-in fade-in"
          >
            <LoaderCircle className="h-3.5 w-3.5 animate-spin" />
            <span>{t('Uploading file to workspace…')}</span>
          </div>
        )}

        {notice && !uploadingFiles && !showCompletionModal && (
          <div
            role="status"
            className="pointer-events-none absolute top-3 right-3 z-30 inline-flex items-center gap-1.5 rounded-full border border-neutral-700 bg-neutral-900/90 px-3 py-1 text-xs text-neutral-300 backdrop-blur-md shadow-md transition-all animate-in fade-in"
          >
            <span className="h-1.5 w-1.5 rounded-full bg-amber-400 animate-pulse" />
            <span>{notice}</span>
          </div>
        )}
        {!isDedicated && isCancelledOrFinished && !showCompletionModal && (
          <button
            type="button"
            data-testid="terminal-reopen-summary"
            onClick={() => setDismissedCompletionForKey(null)}
            className="absolute top-3 right-3 z-20 inline-flex items-center gap-1.5 rounded-full border border-neutral-700/80 bg-neutral-900/90 px-3 py-1.5 text-xs font-medium text-neutral-200 backdrop-blur-md shadow-md hover:bg-neutral-800 transition-colors cursor-pointer"
          >
            <Info className="h-3.5 w-3.5 text-emerald-400" aria-hidden />
            <span>{language === 'id' ? 'Ringkasan' : 'Summary'}</span>
          </button>
        )}
        {showCompletionModal && (
          <TerminalCompletionModal
            task={task}
            attempt={attempt}
            language={language}
            onBack={onBack}
            onViewLogs={() => setDismissedCompletionForKey(completionKey)}
            onOpenDetail={onOpenDetail}
          />
        )}
        {booting && !showCompletionModal && (
          <div
            role="status"
            aria-label={t('Preparing terminal…')}
            data-terminal-booting
            className="pointer-events-none absolute inset-0 z-20 flex flex-col items-center justify-center gap-2.5 bg-[#141414] text-xs text-neutral-400"
          >
            <LoaderCircle className="h-5 w-5 animate-spin text-neutral-500" aria-hidden />
            <span>{t('Preparing terminal…')}</span>
          </div>
        )}
        <div
          ref={mount}
          data-terminal-blurred={showCompletionModal ? 'true' : undefined}
          className={`task-terminal-viewport h-full w-full overscroll-contain touch-none block transition-all duration-200 ${
            readOnly ? 'overflow-x-auto' : ''
          } ${
            showCompletionModal ? 'blur-[4px] opacity-55 pointer-events-none select-none' : ''
          }`}
        />
      </div>

      {/* Right-click & touch context menu */}
      <TerminalContextMenu
        isOpen={contextMenu.isOpen}
        x={contextMenu.x}
        y={contextMenu.y}
        hasSelection={Boolean(term.current?.getSelection())}
        selectedText={term.current?.getSelection() || ''}
        isFullscreen={isFullscreen}
        onClose={() => setContextMenu((c) => ({ ...c, isOpen: false }))}
        onCopy={handleCopy}
        onPaste={readOnly ? undefined : handlePaste}
        onSelectAll={handleSelectAll}
        onClear={handleClear}
        onInterrupt={readOnly ? undefined : handleInterrupt}
        onToggleFullscreen={() => setIsFullscreen((prev) => !prev)}
        onPreviewFile={handlePreviewFile}
        t={t}
      />

      {/* Inline File Preview Modal for files clicked or requested in workspace */}
      {previewAttachment && (
        <FilePreviewModal
          open={Boolean(previewAttachment)}
          attachment={previewAttachment}
          onClose={() => setPreviewAttachment(null)}
          onDownload={() => {
            window.open(
              `/api/v1/tasks/${encodeURIComponent(taskId)}/files/raw?path=${encodeURIComponent(previewAttachment.id)}&download=1`,
              '_blank',
              'noopener,noreferrer',
            )
          }}
        />
      )}

      {/* Universal Modern Terminal Composer Capsule (Desktop & Mobile) - Toggleable & Default Hidden */}
      {readOnly && (
        <p data-terminal-readonly-reason className="shrink-0 border-t border-neutral-800 px-3 py-2 text-xs text-neutral-400">
          {t('Read-only terminal')}
        </p>
      )}
      {!readOnly && showComposer && (isTaskActive || (isDedicated && Boolean(activeSessionId || live?.session_id))) && (
        <TerminalComposer
          composerRef={composerRef}
          onDragReset={resetDragOverlay}
          taskId={taskId}
          attemptId={attempt?.id || ''}
          onSend={sendKey}
          onSteer={handleSteer}
          onStop={handleStop}
          onClearScreen={handleClear}
          onInterrupt={handleInterrupt}
          // A harness without a PTY only streams logs: there is nothing to type
          // into. Leaving the composer active made keystrokes vanish and the
          // terminal look broken. Steering still reaches the running attempt
          // through the question/answer path, so the composer stays usable —
          // it just must not pretend to be a shell prompt. PTY-backed harnesses
          // (Antigravity, CommandCode, OpenCode) attach for real.
          disabled={false}
          // A missing PTY means only that this panel cannot attach a terminal; it
          // does not mean typing is lost. The composer delivers the message through
          // the steering API, which the runner forwards to the agent whether it is
          // in a PTY or in print mode. Say which one is the case instead of
          // implying the message is discarded.
          readOnlyReason={
            ptyAttached === false && isTaskActive
              ? t('This session streams output only. Your message is delivered to the agent as a follow-up.')
              : undefined
          }
          className="pb-[max(0.75rem,env(safe-area-inset-bottom))]"
        />
      )}

      {/* Mobile Accessory Keyboard Bar (Blink & Developer style) */}
      {!readOnly && isMobileKeyboardActive && isTaskActive && (
        <MobileTerminalKeyboard
          onInject={sendKey}
          onCopy={handleCopy}
          onPaste={handlePaste}
          onClear={handleClear}
          onClose={() => {
            setIsMobileKeyboardActive(false)
            term.current?.textarea?.blur()
            term.current?.blur()
          }}
          disabled={false}
          compact={Boolean(showComposer)}
          className="pb-[max(0.5rem,env(safe-area-inset-bottom))] border-t border-border/40 bg-[#18181b]"
        />
      )}

      <p className="sr-only">
        {readOnly ? 'Closing this view does not stop the task.' : activeSessionId || live?.session_id
          ? 'Closing this view does not stop the task. Use Stop session to stop execution.'
          : 'Saved output is bounded and redacted. This view does not start a process.'}
      </p>
    </section>
  )
}
