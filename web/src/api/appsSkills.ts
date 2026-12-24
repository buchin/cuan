import { apiFetch } from './client'

export interface App {
  id: string
  name: string
  description: string
  icon: string
  category: string // "productivity", "finance", "messaging", etc.
  status: 'connected' | 'disconnected' | 'error'
  connection_supported: boolean
  account?: string
  connected_at?: string
  capabilities: string[]
  error?: string
  base_url?: string
  project_id?: string
  transport?: string
  allow_private_network?: boolean
  is_custom?: boolean
}

export interface Skill {
  id: string
  app_id?: string
  name: string
  description: string
  icon: string
  category: string // "vision", "finance", "automation", "productivity"
  enabled: boolean
  tools: string[]
  bound_agents: string[]
  created_at?: string
  updated_at?: string
  source_url?: string
  content?: string
  is_custom?: boolean
}

export interface AgentSkillView {
  skill_id: string
  name: string
  description: string
  icon: string
  category: string
  app_id?: string
  remote_mcp?: boolean
  enabled: boolean
  tools?: string[]
  tool_permissions?: AgentToolPermissionView[]
  updated_at?: string
}

export interface AgentToolPermissionView {
  name: string
  description?: string
  enabled: boolean
}

export interface GoogleWorkspaceOAuthConfig {
  configured: boolean
  source: 'unconfigured' | 'stored' | 'environment' | 'legacy_environment'
  client_id: string
  redirect_url: string
  has_client_secret: boolean
}

export type GoogleWorkspaceAppID =
  | 'google_sheets'
  | 'google_drive'
  | 'google_tasks'
  | 'google_gmail'
  | 'google_calendar'
  | 'google_docs'
  | 'google_chat'
  | 'google_slides'
  | 'google_people'

export interface AgentSkillInput {
  skill_id: string
  enabled: boolean
  allowed_tools?: string[]
}

export interface ReceiptItem {
  name: string
  quantity: number
  price: number
  total: number
}

export interface ReceiptExtraction {
  merchant: string
  date: string
  total_amount: number
  currency: string
  items: ReceiptItem[]
  category: string
  confidence: number
  raw_text?: string
  confirmed?: boolean
  recorded_at?: string
}

export const appsSkillsApi = {
  /**
   * List all third-party external apps in the catalog.
   */
  async listApps(category?: string): Promise<{ status: string; apps: App[]; total: number }> {
    const query = category ? `?category=${encodeURIComponent(category)}` : ''
    return apiFetch<{ status: string; apps: App[]; total: number }>(`/api/v1/apps${query}`)
  },

  /**
   * 1-Click connect an external app.
   */
  async connectApp(id: string, account?: string): Promise<{ status: string; app: App }> {
    return apiFetch<{ status: string; app: App }>(`/api/v1/apps/${encodeURIComponent(id)}/connect`, {
      method: 'POST',
      body: JSON.stringify({ account: account || 'bisnis@cuan.id' }),
    })
  },

  async getGoogleWorkspaceOAuth(appId: GoogleWorkspaceAppID): Promise<{ configured: boolean; connected: boolean }> {
    const slug = { google_sheets: 'google-sheets', google_drive: 'google-drive', google_tasks: 'google-tasks', google_gmail: 'google-gmail', google_calendar: 'google-calendar', google_docs: 'google-docs', google_chat: 'google-chat', google_slides: 'google-slides', google_people: 'google-people' }[appId]
    return apiFetch<{ configured: boolean; connected: boolean }>(`/api/v1/apps/${slug}/oauth`)
  },

  async beginGoogleWorkspaceOAuth(appId: GoogleWorkspaceAppID): Promise<{ authorize_url: string }> {
    const slug = { google_sheets: 'google-sheets', google_drive: 'google-drive', google_tasks: 'google-tasks', google_gmail: 'google-gmail', google_calendar: 'google-calendar', google_docs: 'google-docs', google_chat: 'google-chat', google_slides: 'google-slides', google_people: 'google-people' }[appId]
    return apiFetch<{ authorize_url: string }>(`/api/v1/apps/${slug}/oauth`, {
      method: 'POST',
      body: JSON.stringify({}),
    })
  },

  async getGoogleWorkspaceOAuthConfig(): Promise<GoogleWorkspaceOAuthConfig> {
    return apiFetch<GoogleWorkspaceOAuthConfig>('/api/v1/integrations/google-workspace/oauth/config')
  },

  async saveGoogleWorkspaceOAuthConfig(config: {
    client_id: string
    client_secret?: string
    redirect_url: string
  }): Promise<GoogleWorkspaceOAuthConfig> {
    return apiFetch<GoogleWorkspaceOAuthConfig>('/api/v1/integrations/google-workspace/oauth/config', {
      method: 'PUT',
      body: JSON.stringify(config),
    })
  },

  /**
   * 1-Click disconnect an external app.
   */
  async disconnectApp(id: string): Promise<{ status: string; app: App }> {
    return apiFetch<{ status: string; app: App }>(`/api/v1/apps/${encodeURIComponent(id)}/disconnect`, {
      method: 'POST',
    })
  },

  /**
   * List all modular intelligence skills in the catalog.
   */
  async listSkills(category?: string): Promise<{ status: string; skills: Skill[]; total: number }> {
    const query = category ? `?category=${encodeURIComponent(category)}` : ''
    return apiFetch<{ status: string; skills: Skill[]; total: number }>(`/api/v1/skills${query}`)
  },

  /**
   * Get skill enablement configuration for a specific agent.
   */
  async getAgentSkills(agentId: string): Promise<{
    status: string
    agent_id: string
    skills: AgentSkillView[]
    total: number
  }> {
    return apiFetch<{
      status: string
      agent_id: string
      skills: AgentSkillView[]
      total: number
    }>(`/api/v1/agents/${encodeURIComponent(agentId)}/skills`)
  },

  /**
   * Update skill enablement configuration for a specific agent.
   */
  async updateAgentSkills(
    agentId: string,
    skills: AgentSkillInput[]
  ): Promise<{
    status: string
    agent_id: string
    skills: AgentSkillView[]
    total: number
  }> {
    return apiFetch<{
      status: string
      agent_id: string
      skills: AgentSkillView[]
      total: number
    }>(`/api/v1/agents/${encodeURIComponent(agentId)}/skills`, {
      method: 'PUT',
      body: JSON.stringify({ skills }),
    })
  },

  /**
   * Install a custom skill from URL (e.g. GitHub raw SKILL.md) or direct content.
   */
  async installSkill(req: {
    url?: string
    name?: string
    category?: string
    content?: string
    bound_agents?: string[]
    mcp_connector?: {
      app_id?: string
      id?: string
      name?: string
      description?: string
      base_url?: string
      transport?: string
      command?: string
      args?: string[]
      env?: Record<string, string>
      /** Maps a subprocess environment variable to encrypted private file content. */
      secret_files?: Record<string, string>
      working_dir?: string
      api_key?: string
      headers?: Record<string, string>
    }
  }): Promise<{ status: string; skill: Skill }> {
    return apiFetch<{ status: string; skill: Skill }>(`/api/v1/skills/install`, {
      method: 'POST',
      body: JSON.stringify(req),
    })
  },

  /**
   * Uninstall a custom skill.
   */
  async uninstallSkill(id: string): Promise<{ status: string; skill_id: string }> {
    return apiFetch<{ status: string; skill_id: string }>(`/api/v1/skills/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    })
  },

  /**
   * Connect a remote MCP server / app.
   */
  async connectRemoteApp(req: {
    id?: string
    project_id?: string
    name: string
    allow_private_network?: boolean
    base_url?: string
    transport?: string
    command?: string
    args?: string[]
    env?: Record<string, string>
    /** Maps a subprocess environment variable to encrypted private file content. */
    secret_files?: Record<string, string>
    api_key?: string
    headers?: Record<string, string>
    description?: string
  }): Promise<{ status: string; app: App; tools: any[] }> {
    return apiFetch<{ status: string; app: App; tools: any[] }>(`/api/v1/apps/connect-remote`, {
      method: 'POST',
      body: JSON.stringify(req),
    })
  },

  /** Start a provider-neutral browser authorization flow for a remote MCP server. */
  async startRemoteMCPOAuth(req: {
    id?: string
    project_id?: string
    name: string
    base_url: string
    allow_private_network?: boolean
    transport?: string
    description?: string
    oauth_client_id?: string
    oauth_client_secret?: string
    clear_oauth_client?: boolean
  }): Promise<{ status: string; flow_id: string }> {
    return apiFetch<{ status: string; flow_id: string }>(`/api/v1/apps/connect-remote/oauth/start`, {
      method: 'POST',
      body: JSON.stringify(req),
    })
  },

  async getRemoteMCPAuthMetadata(): Promise<{ redirect_uris: string[] }> {
    return apiFetch<{ redirect_uris: string[] }>('/api/v1/apps/connect-remote/oauth/client-metadata')
  },

  async getRemoteMCPOAuthStatus(flowID: string): Promise<{
    status: 'starting' | 'authorizing' | 'connected' | 'failed' | 'cancelled'
    message?: string
    authorization_url?: string
    app?: App
    tools?: any[]
  }> {
    return apiFetch<{
      status: 'starting' | 'authorizing' | 'connected' | 'failed' | 'cancelled'
      message?: string
      authorization_url?: string
      app?: App
      tools?: any[]
    }>(`/api/v1/apps/connect-remote/oauth/status/${encodeURIComponent(flowID)}`)
  },

  async cancelRemoteMCPOAuth(flowID: string): Promise<{ status: string }> {
    return apiFetch<{ status: string }>(`/api/v1/apps/connect-remote/oauth/cancel/${encodeURIComponent(flowID)}`, {
      method: 'POST',
    })
  },

  /**
   * Unregister a custom remote MCP server / app.
   */
  async unregisterRemoteApp(id: string): Promise<{ status: string; app_id: string }> {
    return apiFetch<{ status: string; app_id: string }>(`/api/v1/apps/${encodeURIComponent(id)}/custom`, {
      method: 'DELETE',
    })
  },
}
