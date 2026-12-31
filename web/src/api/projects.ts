import { apiFetch } from './client'
import { Project, CreateProjectRequest } from './types'

export const projectsApi = {
  updateSettings: async (id: string, data: { name: string; goal: string; instructions: string; repo_url: string; default_branch: string; deploy_branch?: string; deploy_script?: string; expected_updated_at: string; auto_deploy?: boolean; environment?: string }): Promise<Project> =>
    apiFetch<Project>('/api/v1/projects/' + encodeURIComponent(id) + '/settings', { method: 'PATCH', body: JSON.stringify(data) }),

  list: async (): Promise<Project[]> => {
    const res = await apiFetch<{ projects: Project[] }>(
      '/api/v1/projects?include_archived=true',
    )
    return res.projects || []
  },

  get: async (id: string): Promise<Project> => {
    return apiFetch<Project>(`/api/v1/projects/${id}`)
  },

  listResources: async (id: string): Promise<{
    resources: ProjectResource[]
    policy_version?: number
    prompt_inventory?: PromptSizeInventory
    audit_events?: ResourceAuditEvent[]
  }> =>
    apiFetch(`/api/v1/projects/${encodeURIComponent(id)}/resources`),

  setResourceAccessMode: async (projectId: string, id: string, mode: ResourceAccessMode): Promise<Project> => {
    const result = await apiFetch<{ project: Project }>(`/api/v1/projects/${encodeURIComponent(projectId)}/resource-access`, {
      method: 'PUT',
      body: JSON.stringify({ id, mode }),
    })
    return result.project
  },

  grantResourceAccess: async (projectId: string, id: string, scope: 'project' | 'task' = 'project', taskId?: string): Promise<Project> => {
    const result = await apiFetch<{ project: Project }>(`/api/v1/projects/${encodeURIComponent(projectId)}/resource-grants`, {
      method: 'POST',
      body: JSON.stringify({ id, scope, task_id: taskId }),
    })
    return result.project
  },

  revokeResourceAccess: async (projectId: string, id: string): Promise<Project> => {
    const result = await apiFetch<{ project: Project }>(`/api/v1/projects/${encodeURIComponent(projectId)}/resource-revoke`, {
      method: 'POST',
      body: JSON.stringify({ id }),
    })
    return result.project
  },

  listResourceAudit: async (projectId: string, resourceId?: string): Promise<{ events: ResourceAuditEvent[] }> => {
    const q = resourceId ? `?resource_id=${encodeURIComponent(resourceId)}` : ''
    return apiFetch(`/api/v1/projects/${encodeURIComponent(projectId)}/resource-audit${q}`)
  },

  create: async (data: CreateProjectRequest): Promise<Project> => {
    return apiFetch<Project>('/api/v1/projects', {
      method: 'POST',
      body: JSON.stringify(data),
    })
  },

  delete: async (id: string): Promise<void> => {
    await apiFetch(`/api/v1/projects/${id}`, {
      method: 'DELETE',
    })
  },

  archive: async (id: string, isArchived: boolean): Promise<Project> => {
    return apiFetch<Project>(
      `/api/v1/projects/${encodeURIComponent(id)}/${isArchived ? 'archive' : 'unarchive'}`,
      {
        method: 'POST',
      },
    )
  },

  reconcile: async (id: string): Promise<{ status: string; project_id: string; interrupted_count: number }> => {
    return apiFetch<{ status: string; project_id: string; interrupted_count: number }>(
      `/api/v1/projects/${encodeURIComponent(id)}/reconcile`,
      {
        method: 'POST',
      },
    )
  },

  getTerminalStatus: async (id: string, fetch?: boolean, taskId?: string) => {
    const params = new URLSearchParams()
    if (fetch) params.set('fetch', '1')
    if (taskId) params.set('task_id', taskId)
    const query = params.toString()
    return apiFetch<{
      project_id: string
      project_name: string
      work_dir: string
      session: {
        active: boolean
        session_id?: string
        subscribers?: number
        created_at?: string
        last_activity?: string
        cols?: number
        rows?: number
        pid?: number
        work_dir?: string
      }
      upstream: {
        branch: string
        head_sha: string
        short_head_sha: string
        status_summary: string
        upstream: string
        ahead_count: number
        behind_count: number
        sync_status: string
        warnings?: string[]
      }
      brain?: {
        account_id?: string
        account_label?: string
        model_id?: string
        provider?: string
      }
    }>(`/api/v1/projects/${encodeURIComponent(id)}/terminal/status${query ? `?${query}` : ''}`)
  },

  rotateTerminalBrain: async (
    id: string,
    accountId?: string,
    opts?: { handoff?: boolean; taskId?: string },
  ) => {
    return apiFetch<{
      status: string
      account_id: string
      account_label?: string
      model_id?: string
      provider?: string
      handoff?: boolean
    }>(`/api/v1/projects/${encodeURIComponent(id)}/terminal/rotate-brain`, {
      method: 'POST',
      body: JSON.stringify({
        ...(accountId ? { account_id: accountId } : {}),
        ...(opts?.handoff ? { handoff: true } : {}),
        ...(opts?.taskId ? { task_id: opts.taskId } : {}),
      }),
    })
  },

  syncTerminalUpstream: async (id: string) => {
    return apiFetch<{
      status: string
      upstream: {
        branch: string
        head_sha: string
        short_head_sha: string
        status_summary: string
        upstream: string
        ahead_count: number
        behind_count: number
        sync_status: string
        warnings?: string[]
      }
    }>(`/api/v1/projects/${encodeURIComponent(id)}/terminal/sync-upstream`, {
      method: 'POST',
    })
  },

  getGitLog: async (id: string, limit = 50, branch?: string): Promise<ProjectGitLogResponse> => {
    const params = new URLSearchParams()
    if (limit) params.set('limit', String(limit))
    if (branch) params.set('branch', branch)
    const qs = params.toString() ? `?${params.toString()}` : ''
    return apiFetch<ProjectGitLogResponse>(`/api/v1/projects/${encodeURIComponent(id)}/git-log${qs}`)
  },

  getCommitDetail: async (id: string, sha: string): Promise<ProjectCommitDetail> => {
    return apiFetch<ProjectCommitDetail>(`/api/v1/projects/${encodeURIComponent(id)}/commits/${encodeURIComponent(sha)}`)
  },

  getDeployments: async (id: string, limit = 50): Promise<ProjectDeploymentsResponse> => {
    const params = new URLSearchParams()
    if (limit) params.set('limit', String(limit))
    const qs = params.toString() ? `?${params.toString()}` : ''
    return apiFetch<ProjectDeploymentsResponse>(`/api/v1/projects/${encodeURIComponent(id)}/deployments${qs}`)
  },

  revealDeployWebhookSecret: async (id: string): Promise<{ webhook_secret: string }> =>
    apiFetch<{ webhook_secret: string }>(`/api/v1/projects/${encodeURIComponent(id)}/deployment-webhook-secret/reveal`, {
      method: 'POST',
    }),

  getDeploymentDetail: async (id: string, depId: string): Promise<{ deployment: ProjectDeploymentItem }> => {
    return apiFetch<{ deployment: ProjectDeploymentItem }>(`/api/v1/projects/${encodeURIComponent(id)}/deployments/${encodeURIComponent(depId)}`)
  },

  triggerDeploy: async (id: string, data?: { branch?: string; commit_sha?: string }): Promise<{ deployment: ProjectDeploymentItem; message: string }> => {
    return apiFetch<{ deployment: ProjectDeploymentItem; message: string }>(`/api/v1/projects/${encodeURIComponent(id)}/deployments`, {
      method: 'POST',
      body: JSON.stringify(data || {}),
    })
  },

  cancelDeploy: async (id: string, depId: string): Promise<{ deployment: ProjectDeploymentItem; message: string }> => {
    return apiFetch<{ deployment: ProjectDeploymentItem; message: string }>(`/api/v1/projects/${encodeURIComponent(id)}/deployments/${encodeURIComponent(depId)}/cancel`, {
      method: 'POST',
    })
  },

  updateDeploymentConfig: async (id: string, data: { auto_deploy?: boolean; deploy_branch?: string; deploy_script?: string }): Promise<{ message: string; auto_deploy: boolean; deploy_branch: string; deploy_script: string }> => {
    return apiFetch(`/api/v1/projects/${encodeURIComponent(id)}/deployment-config`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(data),
    })
  },

  generateSSHKey: async (id: string, name = 'VPS_PRIMARY_SSH_KEY', scope: 'shared' | 'project' = 'shared'): Promise<{ name: string; resource_id: string; scope: 'shared' | 'project'; public_key: string }> => {
    const path = id ? `/api/v1/projects/${encodeURIComponent(id)}/ssh-keys/generate` : '/api/v1/ssh-keys/generate'
    return apiFetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, scope }),
    })
  },
}

export type ResourceAccessMode = 'auto' | 'pull' | 'approval'
export type ProjectResource = {
  id: string
  category: 'secret' | 'tool' | 'context'
  name: string
  summary?: string
  scope?: 'project' | 'shared' | 'global'
  access_mode: ResourceAccessMode
  risk: string
  risk_level?: 'low' | 'medium' | 'high'
  authorized: boolean
  grant_status?: 'approved' | 'revoked' | 'pending' | ''
  expires_at?: string
  policy_version?: number
  size_bytes?: number
  legacy_compatibility?: boolean
}

export type PromptSizeInventory = {
  secrets_keys_bytes: number
  tools_bytes: number
  skills_bytes: number
  taste_bytes: number
  instructions_bytes: number
  total_auto_bytes: number
  total_pull_bytes: number
}

export type ResourceAuditEvent = {
  event_id: string
  task_id?: string
  project_id: string
  actor_id?: string
  resource_id?: string
  category: string
  resource_name?: string
  operation: string
  requested_at: string
  decision: string
  reason_code?: string
  policy_version?: number
}

export interface ProjectDeploymentStep {
  id: string
  name: string
  status: 'pending' | 'building' | 'success' | 'failed' | 'skipped'
  duration?: string
  started_at?: string
  completed_at?: string
  summary?: string
  log?: string
}

export interface ProjectDeploymentItem {
  id: string
  project_id: string
  commit_sha: string
  short_sha: string
  commit_message: string
  branch: string
  status: 'queued' | 'building' | 'success' | 'failed' | 'canceled'
  trigger_source: 'manual' | 'auto_deploy' | 'git_push' | 'cli' | 'webhook'
  trigger_author: string
  duration_seconds: number
  duration: string
  started_at: string
  completed_at?: string
  steps: ProjectDeploymentStep[]
  error_message?: string
  created_at: string
  relative_time: string
}

export interface ProjectDeploymentsResponse {
  project_id: string
  project_name: string
  branch: string
  domain: string
  deployments: ProjectDeploymentItem[]
  total: number
  live_sha?: string
  webhook_url?: string
  auto_deploy?: boolean
  deploy_branch?: string
  deploy_script?: string
}

export interface ProjectCommit {
  sha: string
  short_sha: string
  author_name: string
  author_email: string
  date: string
  relative_date: string
  message: string
  task_id?: string
  task_ref?: string
}

export interface ProjectGitLogResponse {
  project_id: string
  branch: string
  commits: ProjectCommit[]
  total: number
}

export interface CommitFileStat {
  path: string
  insertions: number
  deletions: number
}

export interface ProjectCommitDetail {
  sha: string
  short_sha: string
  author_name: string
  author_email: string
  date: string
  relative_date: string
  message: string
  body: string
  stats_summary: string
  files: CommitFileStat[]
  patch_preview?: string
  task_id?: string
  task_ref?: string
}
