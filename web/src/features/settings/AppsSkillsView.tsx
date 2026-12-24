import { ListTabs, ListTab } from '../../components/layout/ListControls'
import { IconButton } from '../../components/ui/IconButton'
import { useRef, useState, useEffect, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import {
  Boxes,
  Plug,
  Sparkles,
  Check,
  X,
  AlertCircle,
  RefreshCw,
  Bot,
  Receipt,
  Table,
  HardDrive,
  ListChecks,
  Mail,
  CalendarDays,
  FileText,
  MessageSquare,
  Presentation,
  Users,
  Unplug,
  ArrowRight,
  Plus,
  Trash2,
  Globe,
  Pencil,
  ChevronRight,
} from 'lucide-react'
import { useLanguage } from '../../context/LanguageContext'
import { ApiError } from '../../api/client'
import {
  appsSkillsApi,
  type App,
  type Skill,
  type GoogleWorkspaceOAuthConfig,
} from '../../api/appsSkills'
import { GroupedSection } from '../../components/layout/GroupedSection'
import { SlideDrawer } from '../../components/layout/SlideDrawer'
import { StatusDot } from '../../components/layout/StatusDot'
import { projectsApi } from '../../api/projects'
import type { Project } from '../../api/types'

export interface AppsSkillsViewProps {
  showHeading?: boolean
  initialTab?: 'apps' | 'skills'
}

const googleWorkspaceServices = {
  google_sheets: 'Google Sheets',
  google_drive: 'Google Drive',
  google_tasks: 'Google Tasks',
  google_gmail: 'Gmail',
  google_calendar: 'Google Calendar',
  google_docs: 'Google Docs',
  google_chat: 'Google Chat',
  google_slides: 'Google Slides',
  google_people: 'Google Contacts',
} as const

function encodeStdioMCPBaseURL(command: string, args: string[]): string {
  const url = new URL('stdio://local')
  url.searchParams.set('cmd', command)
  args.forEach((arg) => url.searchParams.append('arg', arg))
  return url.toString()
}

export function AppsSkillsView({ initialTab = 'apps', showHeading = true }: AppsSkillsViewProps) {
  const { t } = useLanguage()

  const [activeTab, setActiveTab] = useState<'apps' | 'skills'>(initialTab)
  const [apps, setApps] = useState<App[]>([])
  const [projects, setProjects] = useState<Project[]>([])
  const [googleWorkspaceConfigured, setGoogleWorkspaceConfigured] = useState<Record<string, boolean | undefined>>({})
  const [googleWorkspaceOAuthConfig, setGoogleWorkspaceOAuthConfig] = useState<GoogleWorkspaceOAuthConfig | null>(null)
  const [googleWorkspaceOAuthConfigFailure, setGoogleWorkspaceOAuthConfigFailure] = useState<'forbidden' | 'unavailable' | null>(null)
  const [googleWorkspaceClientID, setGoogleWorkspaceClientID] = useState('')
  const [googleWorkspaceClientSecret, setGoogleWorkspaceClientSecret] = useState('')
  const [googleWorkspaceRedirectURL, setGoogleWorkspaceRedirectURL] = useState('')
  const [savingGoogleWorkspaceConfig, setSavingGoogleWorkspaceConfig] = useState(false)
  const [skills, setSkills] = useState<Skill[]>([])
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [actionFeedback, setActionFeedback] = useState<{
    type: 'success' | 'error'
    message: string
  } | null>(null)

  // App Connect Modal State
  const [connectingAppId, setConnectingAppId] = useState<string | null>(null)
  const [accountInput, setAccountInput] = useState('')
  const [connecting, setConnecting] = useState(false)

  // App Disconnect Confirmation State
  const [disconnectingAppId, setDisconnectingAppId] = useState<string | null>(null)
  const [disconnecting, setDisconnecting] = useState(false)

  // Remote MCP Modal & Action State
  const [isRemoteMCPModalOpen, setIsRemoteMCPModalOpen] = useState(false)
  const [editingRemoteMCPId, setEditingRemoteMCPId] = useState<string | null>(null)
  const [remoteMCPName, setRemoteMCPName] = useState('')
  const [remoteMCPBaseURL, setRemoteMCPBaseURL] = useState('')
  const [remoteMCPProjectID, setRemoteMCPProjectID] = useState('')
  const [remoteMCPAdvancedOpen, setRemoteMCPAdvancedOpen] = useState(false)
  const [remoteMCPTransport, setRemoteMCPTransport] = useState<'http' | 'sse' | 'stdio'>('http')
  const [remoteMCPAllowPrivateNetwork, setRemoteMCPAllowPrivateNetwork] = useState(false)
  const [remoteMCPCommand, setRemoteMCPCommand] = useState('')
  const [remoteMCPArgs, setRemoteMCPArgs] = useState('')
  const [remoteMCPEnv, setRemoteMCPEnv] = useState<Array<{ name: string; value: string }>>([{ name: '', value: '' }])
  const [remoteMCPSecretFiles, setRemoteMCPSecretFiles] = useState<Array<{ name: string; fileName: string; value: string }>>([{ name: '', fileName: '', value: '' }])
  const remoteMCPSecretFileInputs = useRef<Array<HTMLInputElement | null>>([])
  const [remoteMCPAuthMode, setRemoteMCPAuthMode] = useState<'manual' | 'oauth'>('manual')
  const [remoteMCPOAuthClientID, setRemoteMCPOAuthClientID] = useState('')
  const [remoteMCPOAuthClientSecret, setRemoteMCPOAuthClientSecret] = useState('')
  const [remoteMCPClearOAuthClient, setRemoteMCPClearOAuthClient] = useState(false)
  const [remoteMCPAuthCallbackURL, setRemoteMCPAuthCallbackURL] = useState('')
  const [loadingRemoteMCPAuthMetadata, setLoadingRemoteMCPAuthMetadata] = useState(false)
  const [remoteMCPAPIKey, setRemoteMCPAPIKey] = useState('')
  const [remoteMCPHeaders, setRemoteMCPHeaders] = useState<Array<{ name: string; value: string }>>([{ name: '', value: '' }])
  const [remoteMCPError, setRemoteMCPError] = useState<string | null>(null)
  const [connectingRemoteMCP, setConnectingRemoteMCP] = useState(false)
  const [remoteMCPOAuthFlowID, setRemoteMCPOAuthFlowID] = useState<string | null>(null)
  const remoteMCPOAuthPopup = useRef<Window | null>(null)
  const [unregisteringAppId, setUnregisteringAppId] = useState<string | null>(null)
  const [unregistering, setUnregistering] = useState(false)

  // Install Skill Modal & Action State
  const [isInstallSkillModalOpen, setIsInstallSkillModalOpen] = useState(false)
  const [installSkillMode, setInstallSkillMode] = useState<'url' | 'content'>('url')
  const [skillURL, setSkillURL] = useState('')
  const [skillName, setSkillName] = useState('')
  const [skillCategory, setSkillCategory] = useState('productivity')
  const [skillContent, setSkillContent] = useState('')
  const [skillMCPAppID, setSkillMCPAppID] = useState('')
  const [installingSkill, setInstallingSkill] = useState(false)
  const [uninstallingSkillId, setUninstallingSkillId] = useState<string | null>(null)
  const [uninstalling, setUninstalling] = useState(false)

  // Skills filter
  const [skillCategoryFilter, setSkillCategoryFilter] = useState<string>('all')

  // App & capabilities detail drawer
  const [detailAppId, setDetailAppId] = useState<string | null>(null)
  const detailApp = apps.find((a) => a.id === detailAppId) ?? null
  const googleWorkspaceSetupRequired = apps.some((app) => app.id in googleWorkspaceServices && googleWorkspaceConfigured[app.id] === false)

  const loadData = async (isRefresh = false) => {
    if (isRefresh) setRefreshing(true)
    else setLoading(true)
    setError(null)

    try {
      const [appsRes, skillsRes, adminOAuthConfigResult] = await Promise.all([
        appsSkillsApi.listApps(),
        appsSkillsApi.listSkills(),
        appsSkillsApi.getGoogleWorkspaceOAuthConfig()
          .then((config) => ({ config, failure: null }))
          .catch((err: unknown) => ({
            config: null,
            failure: err instanceof ApiError && err.status === 403 ? 'forbidden' as const : 'unavailable' as const,
          })),
      ])
      const googleSetup = await Promise.all(
        (Object.keys(googleWorkspaceServices) as Array<keyof typeof googleWorkspaceServices>).map(async (appId) => {
          try {
            const availability = await appsSkillsApi.getGoogleWorkspaceOAuth(appId)
            return [appId, availability.configured] as const
          } catch {
            return [appId, undefined] as const
          }
        }),
      )
      setApps(appsRes.apps || [])
      setSkills(skillsRes.skills || [])
      setGoogleWorkspaceOAuthConfig(adminOAuthConfigResult.config)
      setGoogleWorkspaceOAuthConfigFailure(adminOAuthConfigResult.failure)
      const adminOAuthConfig = adminOAuthConfigResult.config
      if (adminOAuthConfig) {
        setGoogleWorkspaceClientID(adminOAuthConfig.client_id)
        setGoogleWorkspaceRedirectURL(adminOAuthConfig.redirect_url || new URL('/api/v1/integrations/google-workspace/oauth/callback', window.location.origin).href)
      }
      try {
        const availableProjects = await projectsApi.list()
        setProjects(availableProjects.filter((project) => !project.is_archived))
      } catch {
        setProjects([])
      }
      setGoogleWorkspaceConfigured(Object.fromEntries(googleSetup))
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : t('Failed to load apps and skills catalog')
      setError(msg)
    } finally {
      setLoading(false)
      setRefreshing(false)
    }
  }

  useEffect(() => {
    loadData()
  }, [])

  useEffect(() => {
    const params = new URLSearchParams(window.location.search)
    const statusAppId = (Object.keys(googleWorkspaceServices) as Array<keyof typeof googleWorkspaceServices>)
      .find((appId) => params.has(`${appId}_status`))
    if (!statusAppId) return
    const statusKey = `${statusAppId}_status`
    const appName = googleWorkspaceServices[statusAppId]
    const status = params.get(statusKey)
    if (!status) return
    const messages: Record<string, { type: 'success' | 'error'; message: string }> = {
      connected: { type: 'success', message: t('{service} connected and is ready for Cuan.').replace('{service}', appName) },
      connected_skill_disabled: { type: 'success', message: t('{service} connected. Its skill remains off as you set it.').replace('{service}', appName) },
      connected_setup_failed: { type: 'error', message: t('{service} connected, but its Cuan skill could not be enabled. Review Skills.').replace('{service}', appName) },
      cancelled: { type: 'error', message: t('{service} sign-in was cancelled. Your other work is unchanged.').replace('{service}', appName) },
      expired: { type: 'error', message: t('{service} sign-in expired. Try connecting again.').replace('{service}', appName) },
      failed: { type: 'error', message: t('{service} could not connect. Check access and try again.').replace('{service}', appName) },
      unavailable: { type: 'error', message: t('{service} sign-in is not configured yet.').replace('{service}', appName) },
    }
    setActionFeedback(messages[status] || messages.failed)
    const next = new URL(window.location.href)
    next.searchParams.delete(statusKey)
    window.history.replaceState({}, '', `${next.pathname}${next.search}${next.hash}`)
    if (status === 'connected') void loadData(true)
  }, [])

  const handleConnectGoogleWorkspace = async (appId: keyof typeof googleWorkspaceServices) => {
    const appName = googleWorkspaceServices[appId]
    setActionFeedback(null)
    try {
      const availability = await appsSkillsApi.getGoogleWorkspaceOAuth(appId)
      if (!availability.configured) {
        setActionFeedback({ type: 'error', message: t('{service} sign-in is not configured yet.').replace('{service}', appName) })
        return
      }
      const result = await appsSkillsApi.beginGoogleWorkspaceOAuth(appId)
      const url = new URL(result.authorize_url)
      if (url.origin !== 'https://accounts.google.com' || url.pathname !== '/o/oauth2/v2/auth') {
        throw new Error('Unexpected Google authorization address')
      }
      window.location.assign(url.href)
    } catch {
      setActionFeedback({ type: 'error', message: t('{service} could not connect. Check access and try again.').replace('{service}', appName) })
    }
  }

  const handleSaveGoogleWorkspaceConfig = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    setSavingGoogleWorkspaceConfig(true)
    setActionFeedback(null)
    try {
      const config = await appsSkillsApi.saveGoogleWorkspaceOAuthConfig({
        client_id: googleWorkspaceClientID.trim(),
        client_secret: googleWorkspaceClientSecret,
        redirect_url: googleWorkspaceRedirectURL,
      })
      setGoogleWorkspaceOAuthConfig(config)
      setGoogleWorkspaceClientID(config.client_id)
      setGoogleWorkspaceClientSecret('')
      setGoogleWorkspaceConfigured(Object.fromEntries(
        Object.keys(googleWorkspaceServices).map((appId) => [appId, config.configured]),
      ))
      setActionFeedback({ type: 'success', message: t('Google Workspace setup saved.') })
    } catch {
      setActionFeedback({ type: 'error', message: t('Google Workspace setup could not be saved. Check the values and try again.') })
    } finally {
      setSavingGoogleWorkspaceConfig(false)
    }
  }

  const handleOpenConnect = (app: App) => {
    setConnectingAppId(app.id)
    setAccountInput(app.account || 'bisnis@cuan.id')
  }

  const handleConfirmConnect = async () => {
    if (!connectingAppId) return
    setConnecting(true)
    setActionFeedback(null)

    try {
      const res = await appsSkillsApi.connectApp(connectingAppId, accountInput.trim())
      setApps((prev) =>
        prev.map((a) => (a.id === connectingAppId ? res.app : a))
      )
      setActionFeedback({
        type: 'success',
        message: t('App connected successfully! 1-click integration is now active.'),
      })
      setConnectingAppId(null)
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : t('Failed to connect app')
      setActionFeedback({ type: 'error', message: msg })
    } finally {
      setConnecting(false)
    }
  }

  const handleConfirmDisconnect = async () => {
    if (!disconnectingAppId) return
    setDisconnecting(true)
    setActionFeedback(null)

    try {
      const res = await appsSkillsApi.disconnectApp(disconnectingAppId)
      setApps((prev) =>
        prev.map((a) => (a.id === disconnectingAppId ? res.app : a))
      )
      setActionFeedback({
        type: 'success',
        message: t('App disconnected successfully.'),
      })
      setDisconnectingAppId(null)
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : t('Failed to disconnect app')
      setActionFeedback({ type: 'error', message: msg })
    } finally {
      setDisconnecting(false)
    }
  }

  const handleOpenRemoteMCPModal = (existingApp?: App) => {
    setRemoteMCPError(null)
    setRemoteMCPAdvancedOpen(Boolean(existingApp))
    if (existingApp) {
      setEditingRemoteMCPId(existingApp.id)
      setRemoteMCPName(existingApp.name || '')
      setRemoteMCPBaseURL(existingApp.base_url || '')
      setRemoteMCPProjectID(existingApp.project_id || '')
      const transport = existingApp.transport === 'sse' || existingApp.transport === 'stdio' ? existingApp.transport : 'http'
      setRemoteMCPTransport(transport)
      setRemoteMCPAllowPrivateNetwork(Boolean(existingApp.allow_private_network))
      setRemoteMCPCommand('')
      setRemoteMCPArgs('')
      setRemoteMCPEnv([{ name: '', value: '' }])
      setRemoteMCPSecretFiles([{ name: '', fileName: '', value: '' }])
      setRemoteMCPAuthMode('manual')
      setRemoteMCPOAuthClientID('')
      setRemoteMCPOAuthClientSecret('')
      setRemoteMCPClearOAuthClient(false)
      setRemoteMCPAuthCallbackURL('')
      setRemoteMCPAPIKey('')
      setRemoteMCPHeaders([{ name: '', value: '' }])
    } else {
      setEditingRemoteMCPId(null)
      setRemoteMCPName('')
      setRemoteMCPBaseURL('')
      setRemoteMCPProjectID('')
      setRemoteMCPTransport('http')
      setRemoteMCPAllowPrivateNetwork(false)
      setRemoteMCPCommand('')
      setRemoteMCPArgs('')
      setRemoteMCPEnv([{ name: '', value: '' }])
      setRemoteMCPSecretFiles([{ name: '', fileName: '', value: '' }])
      setRemoteMCPAuthMode('manual')
      setRemoteMCPOAuthClientID('')
      setRemoteMCPOAuthClientSecret('')
      setRemoteMCPClearOAuthClient(false)
      setRemoteMCPAuthCallbackURL('')
      setRemoteMCPAPIKey('')
      setRemoteMCPHeaders([{ name: '', value: '' }])
    }
    setIsRemoteMCPModalOpen(true)
  }

  const handleCloseRemoteMCPModal = () => {
    setRemoteMCPSecretFiles([{ name: '', fileName: '', value: '' }])
    setRemoteMCPAllowPrivateNetwork(false)
    setRemoteMCPOAuthClientID('')
    setRemoteMCPOAuthClientSecret('')
    setRemoteMCPClearOAuthClient(false)
    setRemoteMCPAuthCallbackURL('')
    setLoadingRemoteMCPAuthMetadata(false)
    setIsRemoteMCPModalOpen(false)
  }

  const handleConnectRemoteMCP = async () => {
    const isStdio = remoteMCPTransport === 'stdio'
    const hasStdioCommand = Boolean(remoteMCPCommand.trim()) || Boolean(editingRemoteMCPId && remoteMCPBaseURL.startsWith('stdio://'))
    if (!remoteMCPName.trim() || (isStdio ? !hasStdioCommand : !remoteMCPBaseURL.trim())) return
    const useOAuth = !isStdio && remoteMCPAuthMode === 'oauth'
    if (useOAuth && !remoteMCPClearOAuthClient && !remoteMCPOAuthClientID.trim() && remoteMCPOAuthClientSecret.trim()) {
      setRemoteMCPError(t('Enter an OAuth client ID before its secret.'))
      return
    }
    const popup = useOAuth
      ? window.open('about:blank', '_blank', 'popup,width=560,height=720')
      : null
    if (useOAuth && !popup) {
      setRemoteMCPError(t('Allow the sign-in window to open, then try again.'))
      return
    }
    remoteMCPOAuthPopup.current = popup
    const configuredHeaders = remoteMCPHeaders.map(({ name, value }) => ({ name: name.trim(), value: value.trim() }))
    if (!isStdio && remoteMCPAuthMode === 'manual' && configuredHeaders.some(({ name, value }) => Boolean(name) !== Boolean(value))) {
      setRemoteMCPError(t('Enter both the custom header name and value for each header.'))
      popup?.close()
      return
    }
    const nonEmptyHeaders = configuredHeaders.filter(({ name, value }) => name && value)
    const uniqueHeaderNames = new Set(nonEmptyHeaders.map(({ name }) => name.toLowerCase()))
    if (!isStdio && remoteMCPAuthMode === 'manual' && uniqueHeaderNames.size !== nonEmptyHeaders.length) {
      setRemoteMCPError(t('Each authentication header must have a unique name.'))
      popup?.close()
      return
    }
    const configuredEnv = remoteMCPEnv.map(({ name, value }) => ({ name: name.trim(), value: value.trim() }))
    if (isStdio && configuredEnv.some(({ name, value }) => Boolean(name) !== Boolean(value))) {
      setRemoteMCPError(t('Enter both the environment variable name and value for each row.'))
      return
    }
    const nonEmptyEnv = configuredEnv.filter(({ name, value }) => name && value)
    const envNames = new Set(nonEmptyEnv.map(({ name }) => name))
    if (isStdio && envNames.size !== nonEmptyEnv.length) {
      setRemoteMCPError(t('Each environment variable must have a unique name.'))
      return
    }
    if (isStdio && nonEmptyEnv.some(({ name }) => !/^[A-Za-z_][A-Za-z0-9_]*$/.test(name))) {
      setRemoteMCPError(t('Environment variable names can use letters, numbers, and underscores, and cannot start with a number.'))
      return
    }
    const configuredSecretFiles = remoteMCPSecretFiles.map(({ name, value }) => ({ name: name.trim(), value }))
    if (isStdio && configuredSecretFiles.some(({ name, value }) => Boolean(name) !== Boolean(value))) {
      setRemoteMCPError(t('Enter both the environment variable name and private file contents for each row.'))
      return
    }
    const nonEmptySecretFiles = configuredSecretFiles.filter(({ name, value }) => name && value)
    const secretFileNames = new Set(nonEmptySecretFiles.map(({ name }) => name))
    if (isStdio && secretFileNames.size !== nonEmptySecretFiles.length) {
      setRemoteMCPError(t('Each private credential file must have a unique environment variable name.'))
      return
    }
    if (isStdio && nonEmptySecretFiles.some(({ name }) => !/^[A-Za-z_][A-Za-z0-9_]*$/.test(name))) {
      setRemoteMCPError(t('Environment variable names can use letters, numbers, and underscores, and cannot start with a number.'))
      return
    }
    const reservedSecretFileNames = new Set(['PATH', 'HOME', 'TMPDIR', 'LANG', 'SSH_AUTH_SOCK', 'SSH_AGENT_PID'])
    if (isStdio && nonEmptySecretFiles.some(({ name }) => reservedSecretFileNames.has(name.toUpperCase()) || name.toUpperCase().startsWith('CUAN_TASK_'))) {
      setRemoteMCPError(t('This environment variable name is reserved by Cuan. Choose another name.'))
      return
    }
    const plainEnvNames = new Set(nonEmptyEnv.map(({ name }) => name))
    if (isStdio && nonEmptySecretFiles.some(({ name }) => plainEnvNames.has(name))) {
      setRemoteMCPError(t('A variable cannot be both a plain value and a private file path.'))
      return
    }
    const secretFileBytes = nonEmptySecretFiles.reduce((total, { value }) => total + new TextEncoder().encode(value).byteLength, 0)
    if (secretFileBytes > 512 * 1024) {
      setRemoteMCPError(t('Private credential files together must be 512 KB or smaller.'))
      return
    }
    setConnectingRemoteMCP(true)
    setRemoteMCPError(null)
    setActionFeedback(null)

    let startedFlowID: string | null = null
    try {
      let connectedApp: App | null = null
      if (useOAuth) {
        const started = await appsSkillsApi.startRemoteMCPOAuth({
          id: editingRemoteMCPId || undefined,
          project_id: remoteMCPProjectID || undefined,
          name: remoteMCPName.trim(),
          base_url: remoteMCPBaseURL.trim(),
          allow_private_network: remoteMCPAllowPrivateNetwork,
          transport: remoteMCPTransport,
          oauth_client_id: remoteMCPClearOAuthClient ? undefined : remoteMCPOAuthClientID.trim() || undefined,
          oauth_client_secret: remoteMCPClearOAuthClient ? undefined : remoteMCPOAuthClientSecret || undefined,
          clear_oauth_client: remoteMCPClearOAuthClient || undefined,
        })
        setRemoteMCPOAuthFlowID(started.flow_id)
        startedFlowID = started.flow_id
        const deadline = Date.now() + 10 * 60 * 1000
        let popupNavigated = false
        while (Date.now() < deadline) {
          const status = await appsSkillsApi.getRemoteMCPOAuthStatus(started.flow_id)
          if (status.authorization_url && !popupNavigated) {
            if (!popup || popup.closed) throw new Error(t('The sign-in window was closed. Start the connection again.'))
            popup.location.href = status.authorization_url
            popupNavigated = true
          }
          if (status.status === 'connected' && status.app) {
            connectedApp = status.app
            break
          }
          if (status.status === 'failed' || status.status === 'cancelled') {
            throw new Error(status.message || t('MCP sign-in did not complete.'))
          }
          await new Promise((resolve) => window.setTimeout(resolve, 900))
        }
        if (!connectedApp) throw new Error(t('MCP sign-in timed out. Try connecting again.'))
        popup?.close()
        remoteMCPOAuthPopup.current = null
        setRemoteMCPOAuthFlowID(null)
      } else {
        const stdioArgs = isStdio && remoteMCPCommand.trim()
          ? remoteMCPArgs.split(/\r?\n/).map((arg) => arg.trim()).filter(Boolean)
          : []
        const res = await appsSkillsApi.connectRemoteApp({
          id: editingRemoteMCPId || undefined,
          project_id: remoteMCPProjectID || undefined,
          name: remoteMCPName.trim(),
          base_url: isStdio && remoteMCPCommand.trim()
            ? encodeStdioMCPBaseURL(remoteMCPCommand.trim(), stdioArgs)
            : remoteMCPBaseURL.trim(),
          transport: remoteMCPTransport,
          allow_private_network: !isStdio && remoteMCPAllowPrivateNetwork,
          command: isStdio ? remoteMCPCommand.trim() || undefined : undefined,
          args: isStdio && remoteMCPCommand.trim() ? stdioArgs : undefined,
          env: isStdio && nonEmptyEnv.length > 0
            ? Object.fromEntries(nonEmptyEnv.map(({ name, value }) => [name, value]))
            : undefined,
          secret_files: isStdio && nonEmptySecretFiles.length > 0
            ? Object.fromEntries(nonEmptySecretFiles.map(({ name, value }) => [name, value]))
            : undefined,
          api_key: remoteMCPAPIKey.trim() || undefined,
          headers: nonEmptyHeaders.length > 0
            ? Object.fromEntries(nonEmptyHeaders.map(({ name, value }) => [name, value]))
            : undefined,
        })
        connectedApp = res.app
      }
      const app = connectedApp
      if (!app) throw new Error(t('MCP connection did not complete.'))
      setApps((prev) => [app, ...prev.filter((a) => a.id !== app.id)])
      setActionFeedback({
        type: 'success',
        message: editingRemoteMCPId
          ? t('MCP connector reconnected.')
          : t('MCP connector connected.'),
      })
      handleCloseRemoteMCPModal()
      setEditingRemoteMCPId(null)
      loadData(true)
    } catch (err: unknown) {
      if (startedFlowID) {
        void appsSkillsApi.cancelRemoteMCPOAuth(startedFlowID).catch(() => undefined)
      }
      popup?.close()
      remoteMCPOAuthPopup.current = null
      setRemoteMCPOAuthFlowID(null)
      const msg = err instanceof Error ? err.message : t('Failed to connect MCP server')
      setRemoteMCPError(msg)
      setRemoteMCPAdvancedOpen(true)
    } finally {
      setConnectingRemoteMCP(false)
    }
  }

  const handleCancelRemoteMCPConnect = async () => {
    if (remoteMCPOAuthFlowID) {
      await appsSkillsApi.cancelRemoteMCPOAuth(remoteMCPOAuthFlowID).catch(() => undefined)
    }
    remoteMCPOAuthPopup.current?.close()
    remoteMCPOAuthPopup.current = null
    setRemoteMCPOAuthFlowID(null)
    setConnectingRemoteMCP(false)
    handleCloseRemoteMCPModal()
  }

  const handleConfirmUnregisterRemoteMCP = async () => {
    if (!unregisteringAppId) return
    setUnregistering(true)
    setActionFeedback(null)

    try {
      await appsSkillsApi.unregisterRemoteApp(unregisteringAppId)
      setApps((prev) => prev.filter((a) => a.id !== unregisteringAppId))
      setActionFeedback({
        type: 'success',
        message: t('Remote MCP uninstalled successfully.'),
      })
      setUnregisteringAppId(null)
      loadData(true)
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : t('Failed to remove remote MCP')
      setActionFeedback({ type: 'error', message: msg })
    } finally {
      setUnregistering(false)
    }
  }

  const handleOpenInstallSkillModal = () => {
    setInstallSkillMode('url')
    setSkillURL('')
    setSkillName('')
    setSkillCategory('productivity')
    setSkillContent('')
    setSkillMCPAppID('')
    setIsInstallSkillModalOpen(true)
  }

  const handleInstallSkill = async () => {
    if (installSkillMode === 'url' && !skillURL.trim()) return
    if (installSkillMode === 'content' && (!skillName.trim() || !skillContent.trim())) return

    setInstallingSkill(true)
    setActionFeedback(null)

    try {
      const res = await appsSkillsApi.installSkill({
        url: installSkillMode === 'url' ? skillURL.trim() : undefined,
        name: skillName.trim() || undefined,
        category: skillCategory,
        content: installSkillMode === 'content' ? skillContent.trim() : undefined,
        mcp_connector: skillMCPAppID ? { app_id: skillMCPAppID } : undefined,
      })
      setSkills((prev) => [res.skill, ...prev.filter((s) => s.id !== res.skill.id)])
      setActionFeedback({
        type: 'success',
        message: t('Skill installed successfully! Ready to assign to agents.'),
      })
      setIsInstallSkillModalOpen(false)
      loadData(true)
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : t('Failed to install skill')
      setActionFeedback({ type: 'error', message: msg })
    } finally {
      setInstallingSkill(false)
    }
  }

  const handleConfirmUninstallSkill = async () => {
    if (!uninstallingSkillId) return
    setUninstalling(true)
    setActionFeedback(null)

    try {
      await appsSkillsApi.uninstallSkill(uninstallingSkillId)
      setSkills((prev) => prev.filter((s) => s.id !== uninstallingSkillId))
      setActionFeedback({
        type: 'success',
        message: t('Skill uninstalled successfully.'),
      })
      setUninstallingSkillId(null)
      loadData(true)
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : t('Failed to uninstall skill')
      setActionFeedback({ type: 'error', message: msg })
    } finally {
      setUninstalling(false)
    }
  }

  const filteredSkills =
    skillCategoryFilter === 'all'
      ? skills
      : skills.filter((s) => s.category?.toLowerCase() === skillCategoryFilter.toLowerCase())

  return (
    <div className="space-y-6" data-testid="apps-skills-view">
      {/* Header & Description */}
      <div className={showHeading ? "flex flex-col sm:flex-row sm:items-center justify-between gap-3 pb-2 border-b border-border/50" : "hidden"}>
        {showHeading && <div>
          <h1 className="text-xl font-bold tracking-tight text-foreground flex items-center gap-2">
            <Boxes className="h-5 w-5 text-primary" />
            <span>{t('Apps & Skills')}</span>
          </h1>
          <p className="mt-1 text-xs sm:text-sm text-muted-foreground">
            {t(
              'Connect 1-click external business apps and discover modular AI intelligence capabilities.'
            )}
          </p>
        </div>}

        <IconButton label={t('Refresh catalog')} disabled={loading || refreshing} onClick={() => loadData(true)}><RefreshCw className={refreshing ? 'animate-spin' : ''} /></IconButton>
      </div>
      <ListTabs aria-label={t('Apps & Skills')}>
        <ListTab selected={activeTab === 'apps'} count={apps.length} onClick={() => setActiveTab('apps')} data-testid="subtab-apps">{t('Connected Apps')}</ListTab>
        <ListTab selected={activeTab === 'skills'} count={skills.length} onClick={() => setActiveTab('skills')} data-testid="subtab-skills">{t('Skills Catalog')}</ListTab>
      </ListTabs>

      {/* Action Notification Banner */}
      {actionFeedback && (
        <div
          role="status"
          className={`p-3 rounded-lg border text-xs flex items-center justify-between gap-2 animate-in fade-in ${
            actionFeedback.type === 'success'
              ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-700 dark:text-emerald-300'
              : 'bg-destructive/10 border-destructive/30 text-destructive'
          }`}
        >
          <div className="flex items-center gap-2">
            {actionFeedback.type === 'success' ? (
              <Check className="h-4 w-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
            ) : (
              <AlertCircle className="h-4 w-4 text-destructive shrink-0" />
            )}
            <span>{actionFeedback.message}</span>
          </div>
          <button
            type="button"
            onClick={() => setActionFeedback(null)}
            className="p-1 rounded hover:bg-black/5 dark:hover:bg-white/5"
            aria-label={t('Dismiss')}
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      {/* Global Error Banner */}
      {error && (
        <div className="p-3.5 rounded-lg border border-destructive/30 bg-destructive/10 text-destructive text-xs flex items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <AlertCircle className="h-4 w-4 shrink-0" />
            <span>{error}</span>
          </div>
          <button
            type="button"
            onClick={() => loadData()}
            className="font-semibold underline hover:no-underline"
          >
            {t('Retry')}
          </button>
        </div>
      )}

      {/* Loading Skeleton */}
      {loading && !refreshing && (
        <div className="py-12 flex flex-col items-center justify-center gap-3 text-muted-foreground">
          <RefreshCw className="h-6 w-6 animate-spin text-primary" />
          <p className="text-xs">{t('Loading catalog...')}</p>
        </div>
      )}

      {/* ==================================================================== */}
      {/* TAB 1: CONNECTED APPS (Apple-style Inset Grouped Rows) */}
      {/* ==================================================================== */}
      {!loading && activeTab === 'apps' && (
        <div className="space-y-4">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2.5 pb-1">
            <p className="text-xs text-muted-foreground">
              {t('1-click integrations with your business services.')}
            </p>
            <button
              type="button"
              onClick={() => handleOpenRemoteMCPModal()}
              className="min-h-11 sm:min-h-8 inline-flex items-center justify-center gap-1.5 rounded-lg bg-primary px-3 py-1.5 text-xs font-semibold text-primary-foreground hover:bg-primary/90 transition-colors shadow-2xs cursor-pointer shrink-0 self-start sm:self-auto"
              data-testid="add-remote-mcp-btn"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>{t('Connect tools')}</span>
            </button>
          </div>

          {apps.length === 0 ? (
            <div className="p-8 text-center rounded-xl border border-border bg-card text-muted-foreground text-xs space-y-2">
              <Plug className="h-8 w-8 mx-auto opacity-40" />
              <p className="font-semibold">{t('No integrated apps found')}</p>
              <p>{t('Apps registered in the system will automatically appear here.')}</p>
            </div>
          ) : (
            <GroupedSection
              title={t('Connected Apps')}
            >
              {(googleWorkspaceSetupRequired || googleWorkspaceOAuthConfig) && (
                  <div className="border-b border-border/50 px-3.5 py-3.5 text-xs leading-relaxed text-muted-foreground sm:px-4">
                    {googleWorkspaceSetupRequired && (
                      <p data-testid="google-oauth-setup-required">
                        {t('Google Workspace needs one-time setup before you can connect it.')}
                      </p>
                    )}
                    {googleWorkspaceOAuthConfig ? (
                      <details className={googleWorkspaceSetupRequired ? 'mt-2' : ''} open={!googleWorkspaceOAuthConfig.configured} data-testid="google-oauth-admin-setup">
                        <summary className="min-h-11 cursor-pointer font-medium text-foreground">
                          {t('Google Workspace OAuth setup')}
                        </summary>
                        {googleWorkspaceOAuthConfig.source === 'environment' || googleWorkspaceOAuthConfig.source === 'legacy_environment' ? (
                          <p className="mt-2 max-w-2xl" role="status">
                            {t('Google Workspace setup is managed through the server environment and cannot be changed here.')}
                          </p>
                        ) : (
                          <form
                            className="mt-3 max-w-2xl space-y-3.5"
                            data-testid="google-oauth-setup-form"
                            onSubmit={handleSaveGoogleWorkspaceConfig}
                          >
                            <p>{t('Create a Web application OAuth client in Google Cloud, then enter its client ID and secret here. Cuan encrypts the secret and never shows it again.')}</p>
                            <div className="grid gap-3.5 sm:grid-cols-2">
                              <label className="block space-y-1.5 sm:col-span-2" htmlFor="google-workspace-client-id">
                                <span className="font-medium text-foreground">{t('Google OAuth client ID')}</span>
                                <input
                                  id="google-workspace-client-id"
                                  className="min-h-11 w-full rounded-md border border-border bg-background px-3 text-sm text-foreground focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring"
                                  value={googleWorkspaceClientID}
                                  onChange={(event) => setGoogleWorkspaceClientID(event.target.value)}
                                  autoComplete="off"
                                  required
                                  data-testid="google-oauth-client-id"
                                />
                              </label>
                              <label className="block space-y-1.5 sm:col-span-2" htmlFor="google-workspace-client-secret">
                                <span className="font-medium text-foreground">{t('Google OAuth client secret')}</span>
                                <input
                                  id="google-workspace-client-secret"
                                  type="password"
                                  className="min-h-11 w-full rounded-md border border-border bg-background px-3 text-sm text-foreground focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring"
                                  value={googleWorkspaceClientSecret}
                                  onChange={(event) => setGoogleWorkspaceClientSecret(event.target.value)}
                                  autoComplete="new-password"
                                  aria-describedby="google-workspace-client-secret-help"
                                  required={!googleWorkspaceOAuthConfig.has_client_secret}
                                  data-testid="google-oauth-client-secret"
                                />
                                <span id="google-workspace-client-secret-help" className="block text-muted-foreground">
                                  {googleWorkspaceOAuthConfig.has_client_secret
                                    ? t('Leave blank to keep the saved secret.')
                                    : t('The secret is encrypted when saved and is never returned to this page.')}
                                </span>
                              </label>
                              <label className="block space-y-1.5 sm:col-span-2" htmlFor="google-workspace-redirect-url">
                                <span className="font-medium text-foreground">{t('Google OAuth redirect URL')}</span>
                                <input
                                  id="google-workspace-redirect-url"
                                  className="min-h-11 w-full rounded-md border border-border bg-muted/40 px-3 text-sm text-foreground"
                                  value={googleWorkspaceRedirectURL}
                                  readOnly
                                  aria-readonly="true"
                                  data-testid="google-oauth-redirect-url"
                                />
                                <span className="block text-muted-foreground">
                                  {t('Register this exact URL as an authorized redirect URI for the Google OAuth client.')}
                                </span>
                              </label>
                            </div>
                            <button
                              type="submit"
                              disabled={savingGoogleWorkspaceConfig || !googleWorkspaceClientID.trim() || (!googleWorkspaceOAuthConfig.has_client_secret && !googleWorkspaceClientSecret.trim())}
                              className="min-h-11 inline-flex items-center justify-center rounded-lg bg-primary px-4 text-sm font-medium text-primary-foreground transition-colors hover:bg-primary/90 focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-50"
                              data-testid="save-google-oauth-setup"
                            >
                              {savingGoogleWorkspaceConfig ? t('Saving...') : t('Save Google Workspace setup')}
                            </button>
                          </form>
                        )}
                      </details>
                    ) : googleWorkspaceSetupRequired ? (
                      <p className="mt-2">
                        {googleWorkspaceOAuthConfigFailure === 'forbidden'
                          ? t('Ask the Cuan owner to complete the one-time Google Workspace setup.')
                          : googleWorkspaceOAuthConfigFailure === 'unavailable'
                            ? t('Google Workspace setup could not be loaded. Refresh this page and try again.')
                            : null}
                      </p>
                    ) : null}
                  </div>
              )}
              {apps.map((app) => {
                const isConnected = app.status === 'connected'
                const isError = app.status === 'error'
                const canConnect = app.connection_supported || app.is_custom
                const googleSetupRequired = app.id in googleWorkspaceServices && googleWorkspaceConfigured[app.id] === false
                const capabilitiesCount = app.capabilities?.length ?? 0
                const hasDetails = capabilitiesCount > 0 || Boolean(app.is_custom || app.base_url)

                return (
                  <div
                    key={app.id}
                    className="px-3.5 py-3.5 sm:px-4 sm:py-4 transition-colors"
                    data-testid={`app-card-${app.id}`}
                  >
                    {/* Header & Info: full available width without side-button squeeze */}
                    <div className="flex items-start gap-3 min-w-0">
                      <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary mt-0.5">
                        {app.icon === 'sheet' || app.id.includes('sheet') ? (
                          <Table className="h-4 w-4" />
                        ) : app.icon === 'drive' || app.id.includes('drive') ? (
                          <HardDrive className="h-4 w-4" />
                        ) : app.icon === 'tasks' || app.id.includes('tasks') ? (
                          <ListChecks className="h-4 w-4" />
                        ) : app.icon === 'mail' || app.id.includes('gmail') ? (
                          <Mail className="h-4 w-4" />
                        ) : app.icon === 'calendar' || app.id.includes('calendar') ? (
                          <CalendarDays className="h-4 w-4" />
                        ) : app.icon === 'file-text' || app.id.includes('docs') ? (
                          <FileText className="h-4 w-4" />
                        ) : app.icon === 'message-square' || app.id.includes('chat') ? (
                          <MessageSquare className="h-4 w-4" />
                        ) : app.icon === 'presentation' || app.id.includes('slides') ? (
                          <Presentation className="h-4 w-4" />
                        ) : app.icon === 'users' || app.id.includes('people') ? (
                          <Users className="h-4 w-4" />
                        ) : (
                          <Plug className="h-4 w-4" />
                        )}
                      </div>

                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
                          <span className="text-sm font-semibold text-foreground">
                            {app.name}
                          </span>
                          <span className="inline-flex items-center gap-1.5 text-xs shrink-0">
                            <StatusDot
                              status={isConnected ? 'healthy' : isError ? 'exception' : 'neutral'}
                              size="xs"
                            />
                            <span
                              className={`text-xs font-medium ${
                                isConnected
                                  ? 'text-emerald-600 dark:text-emerald-400'
                                  : isError
                                  ? 'text-destructive'
                                  : 'text-muted-foreground'
                              }`}
                              data-testid={`app-status-${app.id}`}
                            >
                              {!canConnect
                                ? t('Not available')
                                : isConnected
                                ? t('Connected')
                                : isError
                                ? t('Connection Error')
                                : t('Disconnected')}
                            </span>
                          </span>
                        </div>

                        {app.description && (
                          <p className="text-xs text-muted-foreground leading-relaxed">
                            {app.description}
                          </p>
                        )}

                        {app.is_custom && (
                          <p className="text-xs text-muted-foreground leading-relaxed">
                            {t('Available in')}: {app.project_id
                              ? projects.find((project) => project.id === app.project_id)?.name || app.project_id
                              : t('All projects')}
                          </p>
                        )}

                        {/* Base URL info for custom remote MCP */}
                        {app.base_url && (
                          <div className="text-xs text-muted-foreground flex items-start gap-1.5 pt-0.5 font-mono">
                            <Globe className="h-3.5 w-3.5 text-muted-foreground/70 shrink-0 mt-0.5" />
                            <span className="min-w-0 break-all">{app.base_url}</span>
                          </div>
                        )}

                        {/* Error detail for custom remote MCP */}
                        {isError && app.error && (
                          <p
                            className="text-xs text-destructive leading-relaxed pt-0.5"
                            data-testid={`app-error-${app.id}`}
                          >
                            {app.error}
                          </p>
                        )}

                        {/* Connected Account Info - flat inline, 0 nested cards */}
                        {isConnected && app.account && (
                          <div className="text-xs text-muted-foreground flex flex-wrap items-center gap-1.5 pt-0.5">
                            <span className="text-muted-foreground/80">
                              {t('Connected Account')}:
                            </span>
                            <span className="font-mono text-foreground font-medium">
                              {app.account}
                            </span>
                          </div>
                        )}
                      </div>
                    </div>

                    {/* Quiet capabilities summary + action bar */}
                    <div className="mt-3 flex flex-wrap items-center justify-between gap-2 sm:pl-12">
                      <div>
                        {hasDetails && (
                          <button
                            type="button"
                            onClick={() => setDetailAppId(app.id)}
                            className="min-h-11 sm:min-h-8 inline-flex items-center gap-1 rounded-md px-1.5 -ml-1.5 text-xs font-medium text-muted-foreground hover:text-foreground hover:bg-muted/50 transition-colors cursor-pointer focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring"
                            data-testid={`app-capabilities-btn-${app.id}`}
                          >
                            <span>
                              {capabilitiesCount > 0
                                ? t('{count} capabilities').replace('{count}', String(capabilitiesCount))
                                : t('View details')}
                            </span>
                            <ChevronRight className="h-3.5 w-3.5 opacity-60" />
                          </button>
                        )}
                      </div>

                      <div className="flex flex-wrap items-center gap-2">
                        {app.is_custom && (
                          <>
                            {isConnected && (
                              <button
                                type="button"
                                onClick={() => handleOpenRemoteMCPModal(app)}
                                className="min-h-11 sm:min-h-8 inline-flex items-center justify-center gap-1.5 rounded-lg border border-border/60 bg-background px-2.5 py-1.5 text-xs font-medium text-foreground hover:bg-muted transition-colors cursor-pointer"
                                data-testid={`edit-mcp-btn-${app.id}`}
                                title={t('Edit')}
                              >
                                <Pencil className="h-3.5 w-3.5" />
                                <span>{t('Edit')}</span>
                              </button>
                            )}
                            <button
                              type="button"
                              onClick={() => setUnregisteringAppId(app.id)}
                              className="min-h-11 sm:min-h-8 inline-flex items-center justify-center gap-1.5 rounded-lg border border-border/60 bg-background px-2.5 py-1.5 text-xs font-medium text-destructive hover:bg-destructive/10 transition-colors cursor-pointer"
                              data-testid={`remove-mcp-btn-${app.id}`}
                              title={t('Remove Connector')}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                              <span>{t('Remove Connector')}</span>
                            </button>
                          </>
                        )}
                        {isConnected ? (
                          <button
                            type="button"
                            onClick={() => setDisconnectingAppId(app.id)}
                            className="min-h-11 sm:min-h-8 inline-flex items-center justify-center gap-1.5 rounded-lg border border-border/60 bg-background px-3 py-1.5 text-xs font-medium text-destructive hover:bg-destructive/10 transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.99] cursor-pointer"
                            data-testid={`disconnect-btn-${app.id}`}
                          >
                            <Unplug className="h-3.5 w-3.5" />
                            <span>{t('Disconnect App')}</span>
                          </button>
                        ) : app.is_custom ? (
                          <button
                            type="button"
                            onClick={() => handleOpenRemoteMCPModal(app)}
                            className="min-h-11 sm:min-h-8 inline-flex items-center justify-center gap-1.5 rounded-lg bg-primary px-3.5 py-1.5 text-xs font-semibold text-primary-foreground hover:bg-primary/90 transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.99] shadow-2xs cursor-pointer"
                            data-testid={`reconnect-mcp-btn-${app.id}`}
                          >
                            <RefreshCw className="h-3.5 w-3.5" />
                            <span>{t('Reconnect')}</span>
                          </button>
                        ) : canConnect && !googleSetupRequired ? (
                          <button
                            type="button"
                            onClick={() => app.id in googleWorkspaceServices ? void handleConnectGoogleWorkspace(app.id as keyof typeof googleWorkspaceServices) : handleOpenConnect(app)}
                            className="min-h-11 sm:min-h-8 inline-flex items-center justify-center gap-1.5 rounded-lg bg-primary px-3.5 py-1.5 text-xs font-semibold text-primary-foreground hover:bg-primary/90 transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.99] shadow-2xs cursor-pointer"
                            data-testid={`connect-btn-${app.id}`}
                          >
                            <Plug className="h-3.5 w-3.5" />
                            <span>{app.id in googleWorkspaceServices ? t(`Connect ${googleWorkspaceServices[app.id as keyof typeof googleWorkspaceServices]}`) : t('1-Click Connect')}</span>
                          </button>
                        ) : null}
                      </div>
                    </div>
                  </div>
                )
              })}
            </GroupedSection>
          )}
        </div>
      )}

      {/* ==================================================================== */}
      {/* TAB 2: SKILLS CATALOG (Apple-style Inset Grouped Rows) */}
      {/* ==================================================================== */}
      {!loading && activeTab === 'skills' && (
        <div className="space-y-4">
          {/* Category Filter Chips & Install Skill Button */}
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2.5 pb-2">
            <div className="flex flex-wrap items-center gap-1.5">
              {[
                { id: 'all', label: t('All Skills') },
                { id: 'vision', label: t('Vision & OCR') },
                { id: 'finance', label: t('Finance & Accounting') },
                { id: 'productivity', label: t('Productivity') },
                { id: 'automation', label: t('Automation') },
                { id: 'custom', label: t('Custom') },
              ].map((cat) => (
                <button
                  key={cat.id}
                  type="button"
                  onClick={() => setSkillCategoryFilter(cat.id)}
                  className={`inline-flex min-h-11 sm:min-h-8 items-center rounded-lg px-3 py-1 text-xs font-medium border transition-colors cursor-pointer ${
                    skillCategoryFilter === cat.id
                      ? 'border-primary bg-primary/10 text-primary font-semibold'
                      : 'border-border/60 bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
                  }`}
                >
                  {cat.label}
                </button>
              ))}
            </div>

            <button
              type="button"
              onClick={handleOpenInstallSkillModal}
              className="min-h-11 sm:min-h-8 inline-flex items-center justify-center gap-1.5 rounded-lg bg-primary px-3 py-1.5 text-xs font-semibold text-primary-foreground hover:bg-primary/90 transition-colors shadow-2xs cursor-pointer shrink-0 self-start sm:self-auto"
              data-testid="install-skill-btn"
            >
              <Plus className="h-3.5 w-3.5" />
              <span>{t('Install New Skill')}</span>
            </button>
          </div>

          {filteredSkills.length === 0 ? (
            <div className="p-8 text-center rounded-xl border border-border bg-card text-muted-foreground text-xs space-y-2">
              <Sparkles className="h-8 w-8 mx-auto opacity-40" />
              <p className="font-semibold">{t('No skills found in this category')}</p>
            </div>
          ) : (
            <GroupedSection
              title={t('Skills Catalog')}
              description={t('Modular intelligence capabilities available to assign to agents.')}
            >
              {filteredSkills.map((skill) => {
                const isVision =
                  skill.category === 'vision' ||
                  skill.id.includes('vision') ||
                  skill.id.includes('receipt')
                const isSheet =
                  skill.category === 'productivity' || skill.id.includes('sheet')

                return (
                  <div
                    key={skill.id}
                    className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 px-3.5 py-3.5 sm:px-4 sm:py-4 transition-colors"
                    data-testid={`skill-card-${skill.id}`}
                  >
                    {/* Left: Icon + Info */}
                    <div className="flex items-start gap-3 min-w-0 flex-1">
                      <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary mt-0.5">
                        {isVision ? (
                          <Receipt className="h-4 w-4" />
                        ) : isSheet ? (
                          <Table className="h-4 w-4" />
                        ) : (
                          <Boxes className="h-4 w-4" />
                        )}
                      </div>

                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-sm font-semibold text-foreground">
                            {skill.name}
                          </span>
                          <span className="text-[10px] uppercase tracking-wider font-medium text-muted-foreground">
                            {skill.category}
                          </span>
                          {skill.is_custom && (
                            <span className="px-1.5 py-0.5 rounded text-[10px] font-mono bg-purple-500/10 text-purple-700 dark:text-purple-300 border border-purple-500/20">
                              {t('Custom Skill')}
                            </span>
                          )}
                          <span className="inline-flex items-center gap-1.5 text-xs">
                            <StatusDot status="healthy" size="xs" />
                            <span className="text-[11px] font-medium text-emerald-600 dark:text-emerald-400">
                              {t('Active')}
                            </span>
                          </span>
                        </div>

                        <p className="text-xs text-muted-foreground leading-relaxed">
                          {skill.description}
                        </p>

                        {/* Source URL for custom installed skills */}
                        {skill.source_url && (
                          <div className="text-[11px] text-muted-foreground flex items-center gap-1.5 pt-0.5 font-mono">
                            <Globe className="h-3 w-3 text-muted-foreground/70 shrink-0" />
                            <span className="truncate max-w-sm">{skill.source_url}</span>
                          </div>
                        )}

                        {/* Bound Agents Badge List */}
                        <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground pt-0.5">
                          <span className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground flex items-center gap-1">
                            <Bot className="h-3 w-3 text-primary" />
                            <span>{t('Bound Agents')}:</span>
                          </span>

                          {skill.bound_agents && skill.bound_agents.length > 0 ? (
                            <div className="flex flex-wrap gap-1">
                              {skill.bound_agents.map((agId) => (
                                <span
                                  key={agId}
                                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] font-medium bg-muted text-foreground"
                                >
                                  <span>{agId.replace('agent_', '@')}</span>
                                </span>
                              ))}
                            </div>
                          ) : (
                            <span className="text-[11px] text-muted-foreground italic">
                              {t('No agents bound yet')}
                            </span>
                          )}
                        </div>

                        {/* Tools list */}
                        {skill.tools && skill.tools.length > 0 && (
                          <div className="flex flex-wrap items-center gap-1 pt-0.5">
                            <span className="text-[10px] font-semibold uppercase tracking-wider text-muted-foreground">
                              Tools:
                            </span>
                            {skill.tools.map((tl) => (
                              <span
                                key={tl}
                                className="px-1.5 py-0.5 rounded text-[10px] font-mono bg-muted/60 text-muted-foreground"
                              >
                                {tl}
                              </span>
                            ))}
                          </div>
                        )}
                      </div>
                    </div>

                    {/* Right: Configure link & Uninstall button */}
                    <div className="flex shrink-0 items-center gap-2 sm:self-center pl-12 sm:pl-0">
                      {skill.is_custom && (
                        <button
                          type="button"
                          onClick={() => setUninstallingSkillId(skill.id)}
                          className="min-h-11 sm:min-h-8 inline-flex items-center justify-center gap-1 rounded-lg border border-border/60 bg-background px-2.5 py-1.5 text-xs font-medium text-destructive hover:bg-destructive/10 transition-colors cursor-pointer"
                          data-testid={`uninstall-skill-btn-${skill.id}`}
                          title={t('Uninstall Skill')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                          <span className="hidden sm:inline">{t('Uninstall Skill')}</span>
                        </button>
                      )}
                      <Link
                        to="/settings/agents"
                        className="min-h-11 sm:min-h-8 inline-flex items-center justify-center gap-1.5 rounded-lg border border-border/60 bg-background px-3 py-1.5 text-xs font-semibold text-foreground hover:bg-muted transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring"
                      >
                        <Bot className="h-3.5 w-3.5 text-primary" />
                        <span>{t('Configure in Agents & Team')}</span>
                        <ArrowRight className="h-3.5 w-3.5 ml-0.5 opacity-60" />
                      </Link>
                    </div>
                  </div>
                )
              })}
            </GroupedSection>
          )}
        </div>
      )}

      {/* ==================================================================== */}
      {/* 1-CLICK CONNECT MODAL */}
      {/* ==================================================================== */}
      {connectingAppId && (
        <div
          role="dialog"
          aria-modal="true"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs animate-in fade-in"
        >
          <div className="w-full max-w-md rounded-xl border border-border bg-card p-5 shadow-xl space-y-4">
            <div className="flex items-center justify-between pb-2 border-b border-border/60">
              <div className="flex items-center gap-2">
                <Plug className="h-4 w-4 text-primary" />
                <h3 className="text-sm font-bold text-foreground">
                  {t('1-Click Connect Account')}
                </h3>
              </div>
              <button
                type="button"
                onClick={() => setConnectingAppId(null)}
                disabled={connecting}
                className="p-1 rounded text-muted-foreground hover:text-foreground"
                aria-label={t('Close')}
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="space-y-3">
              <p className="text-xs text-muted-foreground leading-relaxed">
                {t(
                  'Enter the account email or identifier you wish to connect for this integration. Zero ambient credentials will be leaked.'
                )}
              </p>

              <div className="space-y-1.5">
                <label
                  htmlFor="connect-account-input"
                  className="block text-xs font-semibold text-foreground"
                >
                  {t('Account Identifier / Email')}
                </label>
                <input
                  id="connect-account-input"
                  type="text"
                  value={accountInput}
                  onChange={(e) => setAccountInput(e.target.value)}
                  placeholder="bisnis@cuan.id"
                  disabled={connecting}
                  className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                />
              </div>

              {/* Quick preset account chips */}
              <div className="flex flex-wrap gap-1.5 pt-1">
                {['bisnis@cuan.id', 'owner@workspace.com', 'admin@cuan.id'].map((acc) => (
                  <button
                    key={acc}
                    type="button"
                    onClick={() => setAccountInput(acc)}
                    disabled={connecting}
                    className="px-2 py-1 text-[11px] rounded bg-muted hover:bg-muted/80 text-foreground border border-border/50 transition-colors"
                  >
                    {acc}
                  </button>
                ))}
              </div>
            </div>

            <div className="flex flex-col-reverse sm:flex-row items-center justify-end gap-2 pt-2 border-t border-border/60">
              <button
                type="button"
                onClick={() => setConnectingAppId(null)}
                disabled={connecting}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center rounded-lg border border-border bg-background px-4 py-2 text-xs font-medium text-foreground hover:bg-muted transition-colors disabled:opacity-50"
              >
                {t('Cancel')}
              </button>
              <button
                type="button"
                onClick={handleConfirmConnect}
                disabled={connecting || !accountInput.trim()}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center gap-1.5 rounded-lg bg-primary px-5 py-2 text-xs font-semibold text-primary-foreground hover:bg-primary/90 transition-colors shadow-xs disabled:opacity-50"
              >
                {connecting ? (
                  <>
                    <RefreshCw className="h-3.5 w-3.5 animate-spin" />
                    <span>{t('Connecting...')}</span>
                  </>
                ) : (
                  <>
                    <Check className="h-3.5 w-3.5" />
                    <span>{t('Connect Now')}</span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* ==================================================================== */}
      {/* 1-CLICK DISCONNECT CONFIRMATION MODAL */}
      {/* ==================================================================== */}
      {disconnectingAppId && (
        <div
          role="dialog"
          aria-modal="true"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs animate-in fade-in"
        >
          <div className="w-full max-w-md rounded-xl border border-border bg-card p-5 shadow-xl space-y-4">
            <div className="flex items-center gap-2 text-destructive">
              <AlertCircle className="h-5 w-5" />
              <h3 className="text-sm font-bold text-foreground">
                {t('Disconnect Application?')}
              </h3>
            </div>

            <p className="text-xs text-muted-foreground leading-relaxed">
              {t(
                'Are you sure you want to disconnect this app? Agents will no longer be able to sync data with this service until reconnected.'
              )}
            </p>

            <div className="flex flex-col-reverse sm:flex-row items-center justify-end gap-2 pt-2 border-t border-border/60">
              <button
                type="button"
                onClick={() => setDisconnectingAppId(null)}
                disabled={disconnecting}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center rounded-lg border border-border bg-background px-4 py-2 text-xs font-medium text-foreground hover:bg-muted transition-colors disabled:opacity-50"
              >
                {t('Cancel')}
              </button>
              <button
                type="button"
                onClick={handleConfirmDisconnect}
                disabled={disconnecting}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center gap-1.5 rounded-lg bg-destructive px-5 py-2 text-xs font-semibold text-destructive-foreground hover:bg-destructive/90 transition-colors shadow-xs disabled:opacity-50"
              >
                {disconnecting ? (
                  <>
                    <RefreshCw className="h-3.5 w-3.5 animate-spin" />
                    <span>{t('Disconnecting...')}</span>
                  </>
                ) : (
                  <>
                    <Unplug className="h-3.5 w-3.5" />
                    <span>{t('Yes, Disconnect')}</span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* ==================================================================== */}
      {/* CONNECT REMOTE MCP MODAL */}
      {/* ==================================================================== */}
      {isRemoteMCPModalOpen && (
        <div
          role="dialog"
          aria-modal="true"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs animate-in fade-in"
        >
          <div data-testid="remote-mcp-modal" className="flex w-full max-w-md max-h-[calc(100dvh-2rem)] flex-col gap-4 overflow-hidden rounded-xl border border-border bg-card p-5 shadow-xl">
            <div className="flex shrink-0 items-center justify-between pb-2 border-b border-border/60">
              <div className="flex items-center gap-2">
                <Plug className="h-4 w-4 text-primary" />
                <h3 className="text-sm font-bold text-foreground">
                  {editingRemoteMCPId
                    ? t('Edit tool connection')
                    : t('Connect tools from another service')}
                </h3>
              </div>
              <button
                type="button"
                onClick={() => connectingRemoteMCP && remoteMCPAuthMode === 'oauth' ? void handleCancelRemoteMCPConnect() : handleCloseRemoteMCPModal()}
                disabled={connectingRemoteMCP && remoteMCPAuthMode === 'manual'}
                className="p-1 rounded text-muted-foreground hover:text-foreground cursor-pointer"
                aria-label={t('Close')}
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div data-testid="remote-mcp-modal-content" className="min-h-0 flex-1 space-y-3 overflow-y-auto overscroll-contain">
              {remoteMCPError && (
                <div
                  role="alert"
                  data-testid="remote-mcp-modal-error"
                  className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive flex items-start gap-2"
                >
                  <AlertCircle className="h-4 w-4 shrink-0 mt-0.5" />
                  <span className="leading-relaxed break-words">{remoteMCPError}</span>
                </div>
              )}

              <p className="text-xs text-muted-foreground leading-relaxed">
                {remoteMCPTransport === 'stdio'
                  ? t('Run a local tool service already installed on the Cuan server.')
                  : t('Connect an MCP server and choose which Cuan project can use it. Sign-in and private network access are in advanced settings.')}
              </p>

              <div className="space-y-1.5">
                <label
                  htmlFor="remote-mcp-name"
                  className="block text-xs font-semibold text-foreground"
                >
                  {t('Service name')}
                </label>
                <input
                  id="remote-mcp-name"
                  type="text"
                  value={remoteMCPName}
                  onChange={(e) => setRemoteMCPName(e.target.value)}
                  placeholder="e.g. Accounting MCP"
                  disabled={connectingRemoteMCP}
                  className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                />
              </div>

              {remoteMCPTransport !== 'stdio' && (
                <div className="space-y-1.5">
                  <label htmlFor="remote-mcp-url" className="block text-xs font-semibold text-foreground">
                    {t('Server URL')}
                  </label>
                  <input
                    id="remote-mcp-url"
                    type="url"
                    value={remoteMCPBaseURL}
                    onChange={(e) => setRemoteMCPBaseURL(e.target.value)}
                    placeholder="https://mcp.example.com"
                    disabled={connectingRemoteMCP}
                    className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                  />
                </div>
              )}

              <div className="space-y-1.5">
                <label htmlFor="remote-mcp-project" className="block text-xs font-semibold text-foreground">
                  {t('Available in')}
                </label>
                <select
                  id="remote-mcp-project"
                  value={remoteMCPProjectID}
                  onChange={(e) => setRemoteMCPProjectID(e.target.value)}
                  disabled={connectingRemoteMCP}
                  className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                >
                  <option value="">{t('All projects')}</option>
                  {projects.map((project) => <option key={project.id} value={project.id}>{project.name}</option>)}
                </select>
                <p className="text-xs text-muted-foreground leading-relaxed">
                  {t('Choose one project to limit access, or all projects to share the connector.')}
                </p>
              </div>

              <div className="space-y-1">
                <button
                  type="button"
                  aria-expanded={remoteMCPAdvancedOpen}
                  aria-controls="remote-mcp-advanced-settings"
                  data-testid="remote-mcp-advanced-toggle"
                  onClick={() => setRemoteMCPAdvancedOpen((open) => !open)}
                  disabled={connectingRemoteMCP}
                  className="inline-flex min-h-11 items-center gap-2 rounded-md px-1.5 text-xs font-medium text-muted-foreground hover:bg-muted/50 hover:text-foreground disabled:opacity-50"
                >
                  <ChevronRight className={`h-3.5 w-3.5 transition-transform ${remoteMCPAdvancedOpen ? 'rotate-90' : ''}`} />
                  {t('Advanced connection settings')}
                </button>
              </div>

              {remoteMCPAdvancedOpen && (
                <div id="remote-mcp-advanced-settings" data-testid="remote-mcp-advanced-settings" className="space-y-3 border-t border-border/60 pt-3">

              {remoteMCPTransport !== 'stdio' && (
                <div className="space-y-1.5">
                  <label htmlFor="remote-mcp-private-network" className="inline-flex min-h-11 items-center gap-2 text-sm text-foreground">
                    <input
                      id="remote-mcp-private-network"
                      type="checkbox"
                      checked={remoteMCPAllowPrivateNetwork}
                      onChange={(event) => setRemoteMCPAllowPrivateNetwork(event.target.checked)}
                      disabled={connectingRemoteMCP}
                      className="h-4 w-4 rounded border-border text-primary focus:ring-primary/20 disabled:opacity-50"
                    />
                    {t('Allow private network access')}
                  </label>
                  <p className="text-xs text-muted-foreground leading-relaxed">
                    {t('This lets the connector reach private addresses on the Cuan host. Enable only for a trusted MCP server.')}
                  </p>
                </div>
              )}

              <div className="space-y-1.5">
                <label
                  htmlFor="remote-mcp-transport"
                  className="block text-xs font-semibold text-foreground"
                >
                  {t('Transport Protocol')}
                </label>
                <select
                  id="remote-mcp-transport"
                  value={remoteMCPTransport}
                  onChange={(e) => {
                    const nextTransport = e.target.value as 'http' | 'sse' | 'stdio'
                    if (nextTransport === 'stdio') {
                      setRemoteMCPAuthMode('manual')
                      setRemoteMCPAllowPrivateNetwork(false)
                      if (remoteMCPTransport !== 'stdio') {
                        setRemoteMCPBaseURL('')
                        setRemoteMCPCommand('')
                        setRemoteMCPArgs('')
                      }
                    } else if (remoteMCPTransport === 'stdio') {
                      setRemoteMCPBaseURL('')
                      setRemoteMCPCommand('')
                      setRemoteMCPArgs('')
                    }
                    setRemoteMCPTransport(nextTransport)
                    setRemoteMCPError(null)
                  }}
                  disabled={connectingRemoteMCP}
                  className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                >
                  <option value="http">HTTP (JSON-RPC)</option>
                  <option value="sse" disabled={remoteMCPAuthMode === 'oauth'}>SSE (Server-Sent Events)</option>
                  <option value="stdio">{t('Local process (stdio)')}</option>
                </select>
              </div>

              {remoteMCPTransport === 'stdio' ? (
                <>
                  <div className="space-y-1.5">
                    <label htmlFor="remote-mcp-command" className="block text-xs font-semibold text-foreground">
                      {t('Command on the Cuan host')}
                    </label>
                    <input
                      id="remote-mcp-command"
                      type="text"
                      value={remoteMCPCommand}
                      onChange={(e) => {
                        setRemoteMCPCommand(e.target.value)
                        setRemoteMCPBaseURL('')
                      }}
                      placeholder="npx"
                      disabled={connectingRemoteMCP}
                      autoComplete="off"
                      className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                    />
                    {editingRemoteMCPId && !remoteMCPCommand.trim() && remoteMCPBaseURL.startsWith('stdio://') && (
                      <p className="text-xs text-muted-foreground leading-relaxed">
                        {t('Leave command and arguments blank to keep the saved process configuration. Enter a command to replace it.')}
                      </p>
                    )}
                  </div>
                  <div className="space-y-1.5">
                    <label htmlFor="remote-mcp-args" className="block text-xs font-semibold text-foreground">
                      {t('Arguments (one per line)')}
                    </label>
                    <textarea
                      id="remote-mcp-args"
                      rows={3}
                      value={remoteMCPArgs}
                      onChange={(e) => {
                        setRemoteMCPArgs(e.target.value)
                        setRemoteMCPBaseURL('')
                      }}
                      placeholder={'-y\n@provider/mcp-server'}
                      disabled={connectingRemoteMCP}
                      className="w-full rounded-lg border border-border bg-background px-3 py-2 font-mono text-xs text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50 resize-y"
                    />
                    <p className="text-xs text-muted-foreground leading-relaxed">
                      {t('Each line is one argument. The process runs on the Cuan host; do not put credentials in command arguments.')}
                    </p>
                  </div>
                  <div className="space-y-2 border-t border-border/60 pt-3" data-testid="stdio-mcp-env">
                    <p className="text-xs font-semibold text-foreground">{t('Environment variables')}</p>
                    <div className="space-y-2">
                      {remoteMCPEnv.map((variable, index) => (
                        <div key={index} className="flex items-start gap-2" data-testid="stdio-mcp-env-row">
                          <div className="min-w-0 flex-1 space-y-2">
                            <input
                              id={`stdio-mcp-env-name-${index}`}
                              type="text"
                              value={variable.name}
                              onChange={(e) => setRemoteMCPEnv((current) => current.map((item, itemIndex) => itemIndex === index ? { ...item, name: e.target.value } : item))}
                              placeholder={t('Variable name, for example API_KEY')}
                              disabled={connectingRemoteMCP}
                              autoComplete="off"
                              aria-label={t('Environment variable name')}
                              className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                            />
                            <input
                              id={`stdio-mcp-env-value-${index}`}
                              type="password"
                              value={variable.value}
                              onChange={(e) => setRemoteMCPEnv((current) => current.map((item, itemIndex) => itemIndex === index ? { ...item, value: e.target.value } : item))}
                              placeholder={t('Environment variable value')}
                              disabled={connectingRemoteMCP}
                              autoComplete="new-password"
                              aria-label={t('Environment variable value')}
                              className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                            />
                          </div>
                          {remoteMCPEnv.length > 1 && (
                            <button
                              type="button"
                              onClick={() => setRemoteMCPEnv((current) => current.filter((_, itemIndex) => itemIndex !== index))}
                              disabled={connectingRemoteMCP}
                              className="mt-1 inline-flex min-h-11 min-w-11 items-center justify-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                              aria-label={t('Remove environment variable')}
                            >
                              <Trash2 className="h-4 w-4" />
                            </button>
                          )}
                        </div>
                      ))}
                    </div>
                    <button
                      type="button"
                      onClick={() => setRemoteMCPEnv((current) => current.length < 64 ? [...current, { name: '', value: '' }] : current)}
                      disabled={connectingRemoteMCP || remoteMCPEnv.length >= 64}
                      className="inline-flex min-h-9 items-center gap-1.5 rounded-md px-1.5 text-xs font-medium text-muted-foreground hover:bg-muted/60 hover:text-foreground disabled:opacity-50"
                    >
                      <Plus className="h-3.5 w-3.5" />
                      {t('Add environment variable')}
                    </button>
                    <p className="text-xs text-muted-foreground leading-relaxed">
                      {t('Values are stored with this Cuan installation and sent only to the local MCP process.')}
                    </p>
                    {editingRemoteMCPId && (
                      <p className="text-xs text-muted-foreground leading-relaxed">
                        {t('Saved environment values are hidden. Enter every value this process needs when changing its environment.')}
                      </p>
                    )}
                  </div>
                  <div className="space-y-2 border-t border-border/60 pt-3" data-testid="stdio-mcp-secret-files">
                    <p className="text-xs font-semibold text-foreground">{t('Private credential files')}</p>
                    <p className="text-xs leading-relaxed text-muted-foreground">
                      {t('Some tools need a key or certificate as a file. Choose a text file from your device. Cuan stores its contents encrypted, creates a private temporary file for this local process, and sets the matching environment variable to its path.')}
                    </p>
                    <p className="text-xs leading-relaxed text-muted-foreground">
                      {t('Each file is limited to 64 KB; all files together may use up to 512 KB.')}
                    </p>
                    {remoteMCPSecretFiles.map((file, index) => (
                      <div key={index} className="space-y-2" data-testid="stdio-mcp-secret-file-row">
                        <div className="flex items-start gap-2">
                          <input
                            id={`stdio-mcp-secret-file-name-${index}`}
                            type="text"
                            value={file.name}
                            onChange={(e) => setRemoteMCPSecretFiles((current) => current.map((item, itemIndex) => itemIndex === index ? { ...item, name: e.target.value } : item))}
                            placeholder={t('Variable name for file path, for example SIGNING_KEY_FILE')}
                            disabled={connectingRemoteMCP}
                            autoComplete="off"
                            aria-label={t('Private file path environment variable name')}
                            className="min-w-0 flex-1 min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                          />
                          {remoteMCPSecretFiles.length > 1 && (
                            <button
                              type="button"
                              onClick={() => setRemoteMCPSecretFiles((current) => current.filter((_, itemIndex) => itemIndex !== index))}
                              disabled={connectingRemoteMCP}
                              className="inline-flex min-h-11 min-w-11 items-center justify-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                              aria-label={t('Remove private credential file row')}
                            >
                              <Trash2 className="h-4 w-4" />
                            </button>
                          )}
                        </div>
                        <div className="min-w-0">
                          <input
                            id={`stdio-mcp-secret-file-value-${index}`}
                            type="file"
                            accept=".pem,.key,.pub,.crt,.cer,text/plain"
                            ref={(input) => { remoteMCPSecretFileInputs.current[index] = input }}
                            onClick={(event) => { event.currentTarget.value = '' }}
                            onChange={async (event) => {
                              const input = event.currentTarget
                              const selected = input.files?.[0]
                              if (!selected) return
                              if (selected.size > 64 * 1024) {
                                setRemoteMCPError(t('Private credential files must be 64 KB or smaller.'))
                                input.value = ''
                                return
                              }
                              try {
                                const value = await selected.text()
                                setRemoteMCPSecretFiles((current) => current.map((item, itemIndex) => itemIndex === index ? { ...item, fileName: selected.name, value } : item))
                                setRemoteMCPError(null)
                              } catch {
                                setRemoteMCPSecretFiles((current) => current.map((item, itemIndex) => itemIndex === index ? { ...item, fileName: '', value: '' } : item))
                                setRemoteMCPError(t('Cuan could not read this private file. Choose a text file and try again.'))
                              }
                            }}
                            disabled={connectingRemoteMCP}
                            aria-label={t('Choose private credential file')}
                            className="w-full min-w-0 text-xs text-muted-foreground file:mr-2 file:min-h-10 file:rounded-lg file:border-0 file:bg-muted file:px-3 file:text-xs file:font-medium file:text-foreground hover:file:bg-muted/70 disabled:opacity-50"
                          />
                        </div>
                        {file.fileName && (
                          <button
                            type="button"
                            onClick={() => {
                              const input = remoteMCPSecretFileInputs.current[index]
                              if (input) input.value = ''
                              setRemoteMCPSecretFiles((current) => current.map((item, itemIndex) => itemIndex === index ? { ...item, fileName: '', value: '' } : item))
                            }}
                            disabled={connectingRemoteMCP}
                            className="inline-flex min-h-9 items-center gap-1 rounded-md px-1.5 text-xs text-muted-foreground hover:bg-muted/60 hover:text-foreground disabled:opacity-50"
                            aria-label={t('Clear selected private file')}
                          >
                            <X className="h-3.5 w-3.5" />
                            {t('Clear selected private file')}
                          </button>
                        )}
                      </div>
                    ))}
                    <button
                      type="button"
                      onClick={() => setRemoteMCPSecretFiles((current) => current.length < 16 ? [...current, { name: '', fileName: '', value: '' }] : current)}
                      disabled={connectingRemoteMCP || remoteMCPSecretFiles.length >= 16}
                      className="inline-flex min-h-9 items-center gap-1.5 rounded-md px-1.5 text-xs font-medium text-muted-foreground hover:bg-muted/60 hover:text-foreground disabled:opacity-50"
                    >
                      <Plus className="h-3.5 w-3.5" />
                      {t('Add private credential file')}
                    </button>
                    {editingRemoteMCPId && (
                      <p className="text-xs leading-relaxed text-muted-foreground">
                        {t('Saved private files stay hidden. Leave a row unchanged to keep its saved value; deleting the connector removes its saved files.')}
                      </p>
                    )}
                  </div>
                </>
              ) : null}

              {remoteMCPTransport !== 'stdio' && <div className="space-y-1.5">
                <label htmlFor="remote-mcp-auth-mode" className="block text-xs font-semibold text-foreground">
                  {t('Sign-in method')}
                </label>
                <select
                  id="remote-mcp-auth-mode"
                  value={remoteMCPAuthMode}
                  onChange={(e) => {
                    const mode = e.target.value as 'manual' | 'oauth'
                    setRemoteMCPAuthMode(mode)
                    if (mode === 'oauth') setRemoteMCPTransport('http')
                    setRemoteMCPError(null)
                    setRemoteMCPAuthCallbackURL('')
                    if (mode === 'oauth') {
                      setLoadingRemoteMCPAuthMetadata(true)
                      void appsSkillsApi.getRemoteMCPAuthMetadata()
                        .then((metadata) => setRemoteMCPAuthCallbackURL(metadata.redirect_uris[0] || ''))
                        .catch(() => setRemoteMCPError(t('The callback URL could not be loaded. Check the Cuan public URL setting and try again.')))
                        .finally(() => setLoadingRemoteMCPAuthMetadata(false))
                    } else {
                      setLoadingRemoteMCPAuthMetadata(false)
                    }
                  }}
                  disabled={connectingRemoteMCP}
                  className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                >
                  <option value="manual">{t('Token or custom headers')}</option>
                  <option value="oauth">{t('Sign in with the provider')}</option>
                </select>
              </div>}

              {remoteMCPTransport === 'stdio' ? null : remoteMCPAuthMode === 'oauth' ? (
                <div className="space-y-3 text-xs leading-relaxed text-muted-foreground">
                  <p className="rounded-lg bg-muted/40 px-3 py-2.5">
                    {t('Cuan will open the provider sign-in page. Access is saved securely for this Cuan installation.')}
                  </p>
                  <details className="border-t border-border/60 pt-2" data-testid="remote-mcp-oauth-client-setup">
                    <summary className="min-h-10 cursor-pointer font-medium text-foreground">
                      {t('Use a pre-registered OAuth app')}
                    </summary>
                    <div className="space-y-3 pb-1 pt-2">
                      <p>
                        {t('Use this when the MCP provider requires an OAuth app you created there. Cuan encrypts the secret and stores it in this installation. Leave both fields blank for standard MCP sign-in.')}
                      </p>
                      {loadingRemoteMCPAuthMetadata ? (
                        <p role="status">{t('Loading the callback URL...')}</p>
                      ) : remoteMCPAuthCallbackURL ? (
                        <label className="block space-y-1.5" htmlFor="remote-mcp-oauth-callback-url">
                          <span className="font-medium text-foreground">{t('Register this callback URL with the OAuth provider.')}</span>
                          <input
                            id="remote-mcp-oauth-callback-url"
                            type="url"
                            readOnly
                            value={remoteMCPAuthCallbackURL}
                            className="min-h-11 w-full rounded-md border border-border bg-muted/40 px-3 text-xs font-mono text-foreground"
                            data-testid="remote-mcp-oauth-callback-url"
                          />
                        </label>
                      ) : null}
                      <label className="block space-y-1.5" htmlFor="remote-mcp-oauth-client-id">
                        <span className="font-medium text-foreground">{t('OAuth client ID')}</span>
                        <input
                          id="remote-mcp-oauth-client-id"
                          type="text"
                          autoComplete="off"
                          value={remoteMCPOAuthClientID}
                          onChange={(event) => {
                            setRemoteMCPOAuthClientID(event.target.value)
                            setRemoteMCPError(null)
                          }}
                          disabled={connectingRemoteMCP || remoteMCPClearOAuthClient}
                          placeholder={editingRemoteMCPId ? t('Leave blank to keep the saved client ID') : undefined}
                          className="min-h-11 w-full rounded-md border border-border bg-background px-3 text-sm text-foreground focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50"
                          data-testid="remote-mcp-oauth-client-id"
                        />
                      </label>
                      <label className="block space-y-1.5" htmlFor="remote-mcp-oauth-client-secret">
                        <span className="font-medium text-foreground">{t('OAuth client secret')}</span>
                        <input
                          id="remote-mcp-oauth-client-secret"
                          type="password"
                          autoComplete="new-password"
                          value={remoteMCPOAuthClientSecret}
                          onChange={(event) => {
                            setRemoteMCPOAuthClientSecret(event.target.value)
                            setRemoteMCPError(null)
                          }}
                          disabled={connectingRemoteMCP || remoteMCPClearOAuthClient}
                          placeholder={editingRemoteMCPId ? t('Leave blank to keep the saved secret') : undefined}
                          className="min-h-11 w-full rounded-md border border-border bg-background px-3 text-sm text-foreground focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50"
                          data-testid="remote-mcp-oauth-client-secret"
                        />
                      </label>
                      {editingRemoteMCPId && (
                        <label className="flex min-h-10 cursor-pointer items-start gap-2 text-foreground">
                          <input
                            type="checkbox"
                            checked={remoteMCPClearOAuthClient}
                            onChange={(event) => {
                              setRemoteMCPClearOAuthClient(event.target.checked)
                              if (event.target.checked) {
                                setRemoteMCPOAuthClientID('')
                                setRemoteMCPOAuthClientSecret('')
                              }
                            }}
                            disabled={connectingRemoteMCP}
                            className="mt-1 h-4 w-4 shrink-0 accent-primary"
                            data-testid="remote-mcp-oauth-clear-client"
                          />
                          <span>{t('Clear saved OAuth client and use standard registration')}</span>
                        </label>
                      )}
                    </div>
                  </details>
                </div>
              ) : (
                <>
                  <div className="space-y-1.5">
                    <label
                      htmlFor="remote-mcp-apikey"
                      className="block text-xs font-semibold text-foreground"
                    >
                      {t('Bearer token (Optional)')}
                    </label>
                    <input
                      id="remote-mcp-apikey"
                      type="password"
                      value={remoteMCPAPIKey}
                      onChange={(e) => setRemoteMCPAPIKey(e.target.value)}
                      placeholder={
                        editingRemoteMCPId
                          ? t('Leave blank to keep existing key')
                          : t('Enter token without the Bearer prefix')
                      }
                      disabled={connectingRemoteMCP}
                      className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                    />
                  </div>

                  <div className="space-y-2 border-t border-border/60 pt-3" data-testid="remote-mcp-headers">
                    <p className="text-xs font-semibold text-foreground">
                      {t('Additional authentication headers (Optional)')}
                    </p>
                    <div className="space-y-2">
                      {remoteMCPHeaders.map((header, index) => (
                        <div key={index} className="flex items-start gap-2" data-testid="remote-mcp-header-row">
                          <div className="min-w-0 flex-1 space-y-2">
                            <input
                              id={`remote-mcp-header-name-${index}`}
                              type="text"
                              value={header.name}
                              onChange={(e) => {
                                setRemoteMCPHeaders((current) => current.map((item, itemIndex) => itemIndex === index ? { ...item, name: e.target.value } : item))
                                setRemoteMCPError(null)
                              }}
                              placeholder={t('Header name, for example X-API-Key')}
                              disabled={connectingRemoteMCP}
                              autoComplete="off"
                              aria-label={t('Header name')}
                              className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                            />
                            <input
                              id={`remote-mcp-header-value-${index}`}
                              type="password"
                              value={header.value}
                              onChange={(e) => {
                                setRemoteMCPHeaders((current) => current.map((item, itemIndex) => itemIndex === index ? { ...item, value: e.target.value } : item))
                                setRemoteMCPError(null)
                              }}
                              placeholder={editingRemoteMCPId ? t('Leave blank to keep existing headers') : t('Header value')}
                              disabled={connectingRemoteMCP}
                              autoComplete="new-password"
                              aria-label={t('Header value')}
                              className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                            />
                          </div>
                          {remoteMCPHeaders.length > 1 && (
                            <button
                              type="button"
                              onClick={() => {
                                setRemoteMCPHeaders((current) => current.filter((_, itemIndex) => itemIndex !== index))
                                setRemoteMCPError(null)
                              }}
                              disabled={connectingRemoteMCP}
                              className="mt-1 inline-flex min-h-11 min-w-11 items-center justify-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"
                              aria-label={t('Remove header')}
                            >
                              <Trash2 className="h-4 w-4" />
                            </button>
                          )}
                        </div>
                      ))}
                    </div>
                    <button
                      type="button"
                      onClick={() => setRemoteMCPHeaders((current) => current.length < 64 ? [...current, { name: '', value: '' }] : current)}
                      disabled={connectingRemoteMCP || remoteMCPHeaders.length >= 64}
                      className="inline-flex min-h-9 items-center gap-1.5 rounded-md px-1.5 text-xs font-medium text-muted-foreground hover:bg-muted/60 hover:text-foreground disabled:opacity-50"
                    >
                      <Plus className="h-3.5 w-3.5" />
                      {t('Add another header')}
                    </button>
                  </div>
                </>
              )}
                </div>
              )}
            </div>

            <div className="z-10 -mx-5 -mb-5 flex shrink-0 flex-col-reverse items-center justify-end gap-2 border-t border-border/60 bg-card px-5 pb-5 pt-3 sm:flex-row">
              <button
                type="button"
                onClick={() => connectingRemoteMCP && remoteMCPAuthMode === 'oauth' ? void handleCancelRemoteMCPConnect() : handleCloseRemoteMCPModal()}
                disabled={connectingRemoteMCP && remoteMCPAuthMode === 'manual'}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center rounded-lg border border-border bg-background px-4 py-2 text-xs font-medium text-foreground hover:bg-muted transition-colors disabled:opacity-50 cursor-pointer"
              >
                {t('Cancel')}
              </button>
              <button
                type="button"
                onClick={handleConnectRemoteMCP}
                disabled={connectingRemoteMCP || !remoteMCPName.trim() || (remoteMCPTransport === 'stdio'
                  ? !remoteMCPCommand.trim() && !(editingRemoteMCPId && remoteMCPBaseURL.startsWith('stdio://'))
                  : !remoteMCPBaseURL.trim() || (remoteMCPAuthMode === 'oauth' && (loadingRemoteMCPAuthMetadata || !remoteMCPAuthCallbackURL)))}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center gap-1.5 rounded-lg bg-primary px-5 py-2 text-xs font-semibold text-primary-foreground hover:bg-primary/90 transition-colors shadow-xs disabled:opacity-50 cursor-pointer"
                data-testid="submit-remote-mcp-btn"
              >
                {connectingRemoteMCP ? (
                  <>
                    <RefreshCw className="h-3.5 w-3.5 animate-spin" />
                    <span>{t('Connecting...')}</span>
                  </>
                ) : (
                  <>
                    <Check className="h-3.5 w-3.5" />
                    <span>
                      {remoteMCPTransport !== 'stdio' && remoteMCPAuthMode === 'oauth'
                        ? t('Sign in and connect')
                        : editingRemoteMCPId
                          ? t('Save & Reconnect')
                          : t('Connect service')}
                    </span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* ==================================================================== */}
      {/* UNREGISTER REMOTE MCP CONFIRMATION MODAL */}
      {/* ==================================================================== */}
      {unregisteringAppId && (
        <div
          role="dialog"
          aria-modal="true"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs animate-in fade-in"
        >
          <div className="w-full max-w-md rounded-xl border border-border bg-card p-5 shadow-xl space-y-4">
            <div className="flex items-center gap-2 text-destructive">
              <AlertCircle className="h-5 w-5" />
              <h3 className="text-sm font-bold text-foreground">
                {t('Unregister Remote MCP?')}
              </h3>
            </div>

            <p className="text-xs text-muted-foreground leading-relaxed">
              {t(
                'Are you sure you want to remove this custom MCP connector? Its tools will no longer be available to agents.'
              )}
            </p>

            <div className="flex flex-col-reverse sm:flex-row items-center justify-end gap-2 pt-2 border-t border-border/60">
              <button
                type="button"
                onClick={() => setUnregisteringAppId(null)}
                disabled={unregistering}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center rounded-lg border border-border bg-background px-4 py-2 text-xs font-medium text-foreground hover:bg-muted transition-colors disabled:opacity-50 cursor-pointer"
              >
                {t('Cancel')}
              </button>
              <button
                type="button"
                onClick={handleConfirmUnregisterRemoteMCP}
                disabled={unregistering}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center gap-1.5 rounded-lg bg-destructive px-5 py-2 text-xs font-semibold text-destructive-foreground hover:bg-destructive/90 transition-colors shadow-xs disabled:opacity-50 cursor-pointer"
                data-testid="confirm-remove-mcp-btn"
              >
                {unregistering ? (
                  <>
                    <RefreshCw className="h-3.5 w-3.5 animate-spin" />
                    <span>{t('Removing...')}</span>
                  </>
                ) : (
                  <>
                    <Trash2 className="h-3.5 w-3.5" />
                    <span>{t('Yes, Remove')}</span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* ==================================================================== */}
      {/* INSTALL CUSTOM SKILL MODAL */}
      {/* ==================================================================== */}
      {isInstallSkillModalOpen && (
        <div
          role="dialog"
          aria-modal="true"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs animate-in fade-in"
        >
          <div className="w-full max-w-lg rounded-xl border border-border bg-card p-5 shadow-xl space-y-4">
            <div className="flex items-center justify-between pb-2 border-b border-border/60">
              <div className="flex items-center gap-2">
                <Sparkles className="h-4 w-4 text-primary" />
                <h3 className="text-sm font-bold text-foreground">
                  {t('Install Custom Skill')}
                </h3>
              </div>
              <button
                type="button"
                onClick={() => setIsInstallSkillModalOpen(false)}
                disabled={installingSkill}
                className="p-1 rounded text-muted-foreground hover:text-foreground cursor-pointer"
                aria-label={t('Close')}
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <p className="text-xs text-muted-foreground leading-relaxed">
              {t(
                'Install skill from a Git repository or SKILL.md URL, or write custom markdown instructions.'
              )}
            </p>

            {/* Mode Switch: URL / Direct */}
            <div className="flex items-center gap-2 p-1 rounded-lg bg-muted/60 border border-border/40">
              <button
                type="button"
                onClick={() => setInstallSkillMode('url')}
                className={`flex-1 min-h-8 text-xs font-semibold rounded-md transition-colors cursor-pointer ${
                  installSkillMode === 'url'
                    ? 'bg-background text-foreground shadow-2xs'
                    : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                {t('From URL / Git')}
              </button>
              <button
                type="button"
                onClick={() => setInstallSkillMode('content')}
                className={`flex-1 min-h-8 text-xs font-semibold rounded-md transition-colors cursor-pointer ${
                  installSkillMode === 'content'
                    ? 'bg-background text-foreground shadow-2xs'
                    : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                {t('Direct Markdown')}
              </button>
            </div>

            <div className="space-y-3">
              {installSkillMode === 'url' ? (
                <>
                  <div className="space-y-1.5">
                    <label
                      htmlFor="skill-url"
                      className="block text-xs font-semibold text-foreground"
                    >
                      {t('Skill URL (Git or SKILL.md)')}
                    </label>
                    <input
                      id="skill-url"
                      type="url"
                      value={skillURL}
                      onChange={(e) => setSkillURL(e.target.value)}
                      placeholder="https://raw.githubusercontent.com/.../SKILL.md or https://github.com/..."
                      disabled={installingSkill}
                      className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                    />
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div className="space-y-1.5">
                      <label
                        htmlFor="skill-name-url"
                        className="block text-xs font-semibold text-foreground"
                      >
                        {t('Skill Name')} ({t('Optional')})
                      </label>
                      <input
                        id="skill-name-url"
                        type="text"
                        value={skillName}
                        onChange={(e) => setSkillName(e.target.value)}
                        placeholder="e.g. Market Research"
                        disabled={installingSkill}
                        className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                      />
                    </div>
                    <div className="space-y-1.5">
                      <label
                        htmlFor="skill-cat-url"
                        className="block text-xs font-semibold text-foreground"
                      >
                        {t('Category')}
                      </label>
                      <select
                        id="skill-cat-url"
                        value={skillCategory}
                        onChange={(e) => setSkillCategory(e.target.value)}
                        disabled={installingSkill}
                        className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                      >
                        <option value="productivity">{t('Productivity')}</option>
                        <option value="vision">{t('Vision & OCR')}</option>
                        <option value="finance">{t('Finance & Accounting')}</option>
                        <option value="automation">{t('Automation')}</option>
                      </select>
                    </div>
                  </div>
                </>
              ) : (
                <>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div className="space-y-1.5">
                      <label
                        htmlFor="skill-name-direct"
                        className="block text-xs font-semibold text-foreground"
                      >
                        {t('Skill Name')}
                      </label>
                      <input
                        id="skill-name-direct"
                        type="text"
                        value={skillName}
                        onChange={(e) => setSkillName(e.target.value)}
                        placeholder="e.g. Market Research"
                        disabled={installingSkill}
                        className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                      />
                    </div>
                    <div className="space-y-1.5">
                      <label
                        htmlFor="skill-cat-direct"
                        className="block text-xs font-semibold text-foreground"
                      >
                        {t('Category')}
                      </label>
                      <select
                        id="skill-cat-direct"
                        value={skillCategory}
                        onChange={(e) => setSkillCategory(e.target.value)}
                        disabled={installingSkill}
                        className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                      >
                        <option value="productivity">{t('Productivity')}</option>
                        <option value="vision">{t('Vision & OCR')}</option>
                        <option value="finance">{t('Finance & Accounting')}</option>
                        <option value="automation">{t('Automation')}</option>
                      </select>
                    </div>
                  </div>
                  <div className="space-y-1.5">
                    <label
                      htmlFor="skill-content"
                      className="block text-xs font-semibold text-foreground"
                    >
                      {t('SKILL.md Markdown Content')}
                    </label>
                    <textarea
                      id="skill-content"
                      rows={6}
                      value={skillContent}
                      onChange={(e) => setSkillContent(e.target.value)}
                      placeholder={`---\nname: my_skill\ndescription: How this skill works\n---\n\n## Instructions\n...`}
                      disabled={installingSkill}
                      className="w-full font-mono text-xs rounded-lg border border-border bg-background px-3 py-2 text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50 resize-y"
                    />
                  </div>
                </>
              )}
            </div>

            {apps.some((app) => app.is_custom && app.status === 'connected') && (
              <div className="space-y-1.5 border-t border-border/60 pt-3">
                <label htmlFor="skill-mcp-app" className="block text-xs font-semibold text-foreground">
                  {t('Use tools from a connected MCP server')} ({t('Optional')})
                </label>
                <select
                  id="skill-mcp-app"
                  value={skillMCPAppID}
                  onChange={(e) => setSkillMCPAppID(e.target.value)}
                  disabled={installingSkill}
                  className="w-full min-h-11 rounded-lg border border-border bg-background px-3 py-2 text-sm text-foreground focus:outline-none focus:ring-2 focus:ring-primary/20 focus:border-primary disabled:opacity-50"
                >
                  <option value="">{t('Instructions only')}</option>
                  {apps.filter((app) => app.is_custom && app.status === 'connected').map((app) => (
                    <option key={app.id} value={app.id}>{app.name}</option>
                  ))}
                </select>
                <p className="text-xs text-muted-foreground leading-relaxed">
                  {t('The skill will use this connector’s tools. Its endpoint and credentials stay with the connector.')}
                </p>
              </div>
            )}

            <div className="flex flex-col-reverse sm:flex-row items-center justify-end gap-2 pt-2 border-t border-border/60">
              <button
                type="button"
                onClick={() => setIsInstallSkillModalOpen(false)}
                disabled={installingSkill}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center rounded-lg border border-border bg-background px-4 py-2 text-xs font-medium text-foreground hover:bg-muted transition-colors disabled:opacity-50 cursor-pointer"
              >
                {t('Cancel')}
              </button>
              <button
                type="button"
                onClick={handleInstallSkill}
                disabled={
                  installingSkill ||
                  (installSkillMode === 'url'
                    ? !skillURL.trim()
                    : !skillName.trim() || !skillContent.trim())
                }
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center gap-1.5 rounded-lg bg-primary px-5 py-2 text-xs font-semibold text-primary-foreground hover:bg-primary/90 transition-colors shadow-xs disabled:opacity-50 cursor-pointer"
                data-testid="submit-install-skill-btn"
              >
                {installingSkill ? (
                  <>
                    <RefreshCw className="h-3.5 w-3.5 animate-spin" />
                    <span>{t('Installing Skill...')}</span>
                  </>
                ) : (
                  <>
                    <Check className="h-3.5 w-3.5" />
                    <span>{t('Install Skill')}</span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* ==================================================================== */}
      {/* UNINSTALL SKILL CONFIRMATION MODAL */}
      {/* ==================================================================== */}
      {uninstallingSkillId && (
        <div
          role="dialog"
          aria-modal="true"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs animate-in fade-in"
        >
          <div className="w-full max-w-md rounded-xl border border-border bg-card p-5 shadow-xl space-y-4">
            <div className="flex items-center gap-2 text-destructive">
              <AlertCircle className="h-5 w-5" />
              <h3 className="text-sm font-bold text-foreground">
                {t('Uninstall Skill?')}
              </h3>
            </div>

            <p className="text-xs text-muted-foreground leading-relaxed">
              {t(
                'Are you sure you want to uninstall this skill? It will be removed from all agents.'
              )}
            </p>

            <div className="flex flex-col-reverse sm:flex-row items-center justify-end gap-2 pt-2 border-t border-border/60">
              <button
                type="button"
                onClick={() => setUninstallingSkillId(null)}
                disabled={uninstalling}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center rounded-lg border border-border bg-background px-4 py-2 text-xs font-medium text-foreground hover:bg-muted transition-colors disabled:opacity-50 cursor-pointer"
              >
                {t('Cancel')}
              </button>
              <button
                type="button"
                onClick={handleConfirmUninstallSkill}
                disabled={uninstalling}
                className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center gap-1.5 rounded-lg bg-destructive px-5 py-2 text-xs font-semibold text-destructive-foreground hover:bg-destructive/90 transition-colors shadow-xs disabled:opacity-50 cursor-pointer"
                data-testid="confirm-uninstall-skill-btn"
              >
                {uninstalling ? (
                  <>
                    <RefreshCw className="h-3.5 w-3.5 animate-spin" />
                    <span>{t('Uninstalling...')}</span>
                  </>
                ) : (
                  <>
                    <Trash2 className="h-3.5 w-3.5" />
                    <span>{t('Yes, Uninstall')}</span>
                  </>
                )}
              </button>
            </div>
          </div>
        </div>
      )}
      {/* ==================================================================== */}
      {/* APP & CAPABILITIES DETAIL SLIDE DRAWER (Progressive Disclosure) */}
      {/* ==================================================================== */}
      <SlideDrawer
        isOpen={Boolean(detailApp)}
        onClose={() => setDetailAppId(null)}
        title={detailApp?.name}
        description={detailApp?.description}
        badge={
          detailApp ? (
            <span className="inline-flex items-center gap-1.5 text-xs">
              <StatusDot
                status={
                  detailApp.status === 'connected'
                    ? 'healthy'
                    : detailApp.status === 'error'
                    ? 'exception'
                    : 'neutral'
                }
                size="xs"
              />
              <span
                className={
                  detailApp.status === 'connected'
                    ? 'font-medium text-emerald-600 dark:text-emerald-400'
                    : detailApp.status === 'error'
                    ? 'font-medium text-destructive'
                    : 'font-medium text-muted-foreground'
                }
              >
                {detailApp.status === 'connected'
                  ? t('Connected')
                  : detailApp.status === 'error'
                  ? t('Connection Error')
                  : t('Disconnected')}
              </span>
            </span>
          ) : undefined
        }
        size="md"
        data-testid="app-detail-drawer"
      >
        {detailApp && (
          <div className="space-y-6">
            {/* Connection & Technical Details */}
            <section className="space-y-2">
              <h3 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                {t('Connection Details')}
              </h3>
              <dl className="divide-y divide-border/30 text-xs">
                {detailApp.is_custom && (
                  <div className="flex items-center justify-between gap-4 py-2.5">
                    <dt className="text-muted-foreground shrink-0">{t('Connector Type')}</dt>
                    <dd className="font-medium text-foreground text-right">{t('Custom MCP')}</dd>
                  </div>
                )}
                {detailApp.category && (
                  <div className="flex items-center justify-between gap-4 py-2.5">
                    <dt className="text-muted-foreground shrink-0">{t('Category')}</dt>
                    <dd className="font-medium text-foreground capitalize text-right">
                      {detailApp.category}
                    </dd>
                  </div>
                )}
                {detailApp.base_url && (
                  <div className="flex items-start justify-between gap-4 py-2.5">
                    <dt className="text-muted-foreground shrink-0">{t('Server URL')}</dt>
                    <dd className="font-mono text-foreground break-all text-right">
                      {detailApp.base_url}
                    </dd>
                  </div>
                )}
                {detailApp.transport && (
                  <div className="flex items-center justify-between gap-4 py-2.5">
                    <dt className="text-muted-foreground shrink-0">{t('Transport Protocol')}</dt>
                    <dd className="font-mono uppercase text-foreground text-right">
                      {detailApp.transport}
                    </dd>
                  </div>
                )}
                {detailApp.status === 'connected' && detailApp.account && (
                  <div className="flex items-center justify-between gap-4 py-2.5">
                    <dt className="text-muted-foreground shrink-0">{t('Connected Account')}</dt>
                    <dd className="font-mono text-foreground text-right break-all">
                      {detailApp.account}
                    </dd>
                  </div>
                )}
              </dl>
              {detailApp.status === 'error' && detailApp.error && (
                <p className="text-xs text-destructive leading-relaxed pt-1">
                  {detailApp.error}
                </p>
              )}
            </section>

            {/* Full Capabilities List */}
            <section className="space-y-2">
              <div className="flex items-center justify-between gap-2">
                <h3 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                  {detailApp.is_custom ? t('Executable tools') : t('Capabilities')}
                </h3>
                <span className="text-xs font-mono tabular-nums text-muted-foreground">
                  {detailApp.capabilities?.length ?? 0}
                </span>
              </div>

              {detailApp.capabilities && detailApp.capabilities.length > 0 ? (
                <ul
                  className="divide-y divide-border/30"
                  data-testid="app-detail-capabilities-list"
                >
                  {detailApp.capabilities.map((cap) => (
                    <li
                      key={cap}
                      className="py-2 font-mono text-xs text-foreground/90 break-words"
                    >
                      {cap}
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="py-2 text-xs text-muted-foreground">
                  {detailApp.is_custom && detailApp.status === 'connected'
                    ? t('This connector provides resources or prompts.')
                    : t('No capabilities listed yet.')}
                </p>
              )}
            </section>
          </div>
        )}
      </SlideDrawer>
    </div>
  )
}
