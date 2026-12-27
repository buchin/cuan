import type { NavigateFunction } from 'react-router-dom'
import { agentsApi } from '../../api/agents'
import { tasksApi } from '../../api/tasks'
import type { Project, Task } from '../../api/types'
import {
  TERMINAL_PIN_STORAGE_KEY,
  taskLaunchStorageKey,
} from '../../lib/storage-keys'
import { taskSessionUrl } from '../tasks/task-ui'

interface OpenProjectTerminalOptions {
  project?: Project | null
  projectId: string
  tasks: Task[]
  popout?: boolean
  navigate: NavigateFunction
}

export async function openProjectTerminal({
  project,
  projectId,
  tasks,
  popout = false,
  navigate,
}: OpenProjectTerminalOptions): Promise<void> {
  const projName = project?.name || 'Workspace'
  const terminalTitle = `Terminal · ${projName}`

  // 1. Reconnect to an existing dedicated project terminal task in memory if available
  let targetTask = tasks.find(
    (item) =>
      (item.project_id === projectId || item.project_ids?.includes(projectId)) &&
      item.title.startsWith('Terminal ·') &&
      item.title === terminalTitle &&
      (item.status as string) !== 'cancelled',
  )

  // 2. Query API if not cached in memory (without restrictive status filter so any previous terminal task is reused)
  if (!targetTask) {
    try {
      const res = await tasksApi.page({
        project_id: projectId,
        search: terminalTitle,
        page_size: 20,
      })
      targetTask = res.tasks.find(
        (item) =>
          item.title.startsWith('Terminal ·') &&
          item.title === terminalTitle &&
          (item.status as string) !== 'cancelled',
      )
    } catch {}
  }

  // 3. Resolve active agent and create dedicated terminal task if none exists yet
  let assignedAgentId =
    targetTask?.assignee_id ||
    (targetTask as { assigned_agent?: string } | undefined)?.assigned_agent ||
    ''
  if (!assignedAgentId) {
    try {
      const agentList = await agentsApi.list()
      const available = agentList.filter(
        (a) => a.enabled !== false && a.status !== 'inactive',
      )
      const selected =
        available.find((a) => a.connection_state === 'verified') || available[0]
      if (selected) assignedAgentId = selected.id
    } catch {}
  }

  if (!targetTask) {
    targetTask = await tasksApi.create({
      title: terminalTitle,
      project_id: projectId,
      project_ids: [projectId],
      description: `Interactive terminal workspace session with AI agent for ${projName}.`,
      assignee_id: assignedAgentId,
    })
  }

  let targetSessionId = targetTask.latest_attempt?.id || 'latest'
  const isTaskActive =
    targetTask.status === 'doing' ||
    targetTask.latest_attempt?.status === 'running'
  if (!isTaskActive) {
    const launchPayload = {
      request_id: crypto.randomUUID(),
      agent_id: assignedAgentId,
      runner_id: 'local_terminal',
    }
    try {
      localStorage.setItem(TERMINAL_PIN_STORAGE_KEY, 'true')
      localStorage.setItem(
        taskLaunchStorageKey(targetTask.id),
        JSON.stringify(launchPayload),
      )
    } catch {}

    try {
      const runRes = await tasksApi.runAgent(targetTask.id, launchPayload)
      if (runRes.attempt?.id) {
        targetSessionId = runRes.attempt.id
      }
    } catch (err) {
      console.warn('Direct runAgent attempt fallback to session route:', err)
    }
  }

  const sessionPath = taskSessionUrl(targetTask, targetSessionId)
  if (popout) {
    const popoutUrl = `${sessionPath}${sessionPath.includes('?') ? '&' : '?'}terminal=open&popout=true`
    const winName = `cuan_terminal_${targetTask.id.replace(/[^a-zA-Z0-9_]/g, '_')}`
    const w = 980
    const h = 680
    const left = Math.max(
      0,
      Math.round(window.screenX + (window.outerWidth - w) / 2),
    )
    const top = Math.max(
      0,
      Math.round(window.screenY + (window.outerHeight - h) / 2),
    )
    window.open(
      popoutUrl,
      winName,
      `width=${w},height=${h},left=${left},top=${top},resizable=yes,scrollbars=no,status=no,toolbar=no,menubar=no,location=no`,
    )
    return
  }

  navigate(`${sessionPath}${sessionPath.includes('?') ? '&' : '?'}terminal=open`, {
    state: {
      taskReturnTo: `/projects/${encodeURIComponent(projectId)}/tasks`,
    },
  })
}
