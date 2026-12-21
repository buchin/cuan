import { useEffect, useRef, useState } from 'react'
import {
  X,
  Bot,
  Sparkles,
  Sliders,
  Cpu,
  ShieldCheck,
  Check,
  AlertCircle,
  RefreshCw,
  Eye,
  FileText,
  Star,
  Info,
  Boxes,
  Receipt,
  Table,
} from 'lucide-react'
import { useLanguage } from '../../context/LanguageContext'
import {
  agentsApi,
  isModelVisionCapable,
  type Agent,
  type AgentModelConfig,
  type ModelInfo,
} from '../../api/agents'
import { appsSkillsApi, type AgentSkillView } from '../../api/appsSkills'
import {
  aiProvidersApi,
  getDefaultStoreProvider,
  type AIProviderDTO,
} from '../../api/aiProviders'
import { FormField, Input, Select, Textarea } from '../../components/ui/forms'

export interface EditAgentModalProps {
  agent: Agent
  open: boolean
  onClose: () => void
  onSaved: (updatedAgent: Agent) => void
}

interface PromptPreset {
  label: string
  prompt: string
}

const PROMPT_PRESETS: PromptPreset[] = [
  {
    label: 'Work Coordinator',
    prompt:
      'You are the Work Coordinator. Lead refinement, assign work clearly, coordinate execution, verify acceptance criteria, and enforce definition of done.',
  },
  {
    label: 'Senior Developer',
    prompt:
      'You are the Senior Software Engineer. Implement clean, modular, tested, and reliable code according to project conventions, ensuring zero regressions and safe deployments.',
  },
  {
    label: 'Customer Support',
    prompt:
      'You are the Customer Experience & Support Specialist. Assist users promptly with empathy, clarity, step-by-step guidance, and escalate operational issues accurately.',
  },
  {
    label: 'Precise Code Reviewer',
    prompt:
      'You are a rigorous code reviewer. Analyze logic, security vulnerabilities, edge cases, type safety, performance, and compliance with architectural principles.',
  },
]

export function EditAgentModal({
  agent,
  open,
  onClose,
  onSaved,
}: EditAgentModalProps) {
  const { t } = useLanguage()
  const modalRef = useRef<HTMLDivElement>(null)

  const [loadingConfig, setLoadingConfig] = useState(false)
  const [refreshingCatalog, setRefreshingCatalog] = useState(false)
  const [saving, setSaving] = useState(false)
  const [feedback, setFeedback] = useState<{ type: 'success' | 'error'; message: string } | null>(null)

  // AI Provider & Form State
  const [selectedProvider, setSelectedProvider] = useState<string>(
    agent.provider && agent.provider !== 'google' ? agent.provider : 'default'
  )
  const [availableProviders, setAvailableProviders] = useState<AIProviderDTO[]>([])
  const [modelId, setModelId] = useState<string>(agent.model_id || 'gemini-1.5-pro')
  const [fallbackModelId, setFallbackModelId] = useState<string>(agent.fallback_model_id || '')
  const [isCustomPrimary, setIsCustomPrimary] = useState(false)
  const [isCustomFallback, setIsCustomFallback] = useState(false)
  const [temperature, setTemperature] = useState<number>(agent.temperature ?? 0.7)
  const [tokenBudget, setTokenBudget] = useState<string>(
    agent.token_budget !== undefined && agent.token_budget !== null ? String(agent.token_budget) : '8192'
  )
  const [systemPrompt, setSystemPrompt] = useState<string>(agent.system_prompt || '')
  const [role, setRole] = useState<string>(agent.role || '')
  const [supportedModels, setSupportedModels] = useState<ModelInfo[]>([])

  // Skills State
  const [skills, setSkills] = useState<AgentSkillView[]>([])
  const [loadingSkills, setLoadingSkills] = useState(false)
  const [togglingSkillId, setTogglingSkillId] = useState<string | null>(null)

  // Load config on mount or open
  useEffect(() => {
    if (!open) return
    let active = true

    setFeedback(null)
    setLoadingConfig(true)
    setLoadingSkills(true)
    setIsCustomPrimary(false)
    setIsCustomFallback(false)

    // Load agent skills configuration
    appsSkillsApi.getAgentSkills(agent.id)
      .then((res) => {
        if (active && res.skills) {
          setSkills(res.skills)
        }
      })
      .catch(() => {})
      .finally(() => {
        if (active) setLoadingSkills(false)
      })

    // Load AI Provider Binding from GET /api/v1/agents/{id}/provider
    aiProvidersApi.getAgentProvider(agent.id)
      .then((binding) => {
        if (!active) return
        if (binding.provider) {
          if (binding.provider === 'default' || !binding.provider) {
            setSelectedProvider('default')
          } else {
            setSelectedProvider(binding.provider)
          }
        }
      })
      .catch(() => {})

    // Load AI Providers catalog
    aiProvidersApi.list()
      .then((catalog) => {
        if (!active) return
        setAvailableProviders(catalog)
      })
      .catch(() => {})

    agentsApi
      .getModelConfig(agent.id, false)
      .then((cfg: AgentModelConfig) => {
        if (!active) return
        if (cfg.model_id) setModelId(cfg.model_id)
        if (cfg.fallback_model_id !== undefined) setFallbackModelId(cfg.fallback_model_id || '')
        if (cfg.temperature !== undefined && cfg.temperature !== null) setTemperature(cfg.temperature)
        if (cfg.token_budget !== undefined && cfg.token_budget !== null) setTokenBudget(String(cfg.token_budget))
        if (cfg.system_prompt !== undefined) setSystemPrompt(cfg.system_prompt || '')
        if (cfg.role) setRole(cfg.role)
        if (cfg.supported_models && cfg.supported_models.length > 0) {
          setSupportedModels(cfg.supported_models)
        } else {
          // If supported_models was empty, fetch provider catalog
          agentsApi
            .listModels(agent.provider || 'google', false)
            .then((list) => {
              if (active && list.length > 0) setSupportedModels(list)
            })
            .catch(() => {})
        }
      })
      .catch(() => {
        // Fallback to provider catalog query if model-config endpoint fails
        if (!active) return
        agentsApi
          .listModels(agent.provider || 'google', false)
          .then((list) => {
            if (active && list.length > 0) setSupportedModels(list)
          })
          .catch(() => {})
      })
      .finally(() => {
        if (active) setLoadingConfig(false)
      })

    return () => {
      active = false
    }
  }, [agent.id, agent.provider, open])

  // Keyboard navigation & accessibility focus trap
  useEffect(() => {
    if (!open) return

    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onClose()
        return
      }

      if (e.key === 'Tab' && modalRef.current) {
        const focusable = modalRef.current.querySelectorAll<HTMLElement>(
          'button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])'
        )
        if (focusable.length === 0) return
        const first = focusable[0]
        const last = focusable[focusable.length - 1]

        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault()
          last?.focus()
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault()
          first?.focus()
        }
      }
    }

    document.addEventListener('keydown', handleKeyDown)
    return () => document.removeEventListener('keydown', handleKeyDown)
  }, [open, onClose])

  if (!open) return null

  const handleApplyPresetPrompt = (preset: PromptPreset) => {
    setSystemPrompt(preset.prompt)
  }

  const handleApplyTemperaturePreset = (value: number) => {
    setTemperature(value)
  }

  const handleProviderChange = (newProvider: string) => {
    setSelectedProvider(newProvider)
    setIsCustomPrimary(false)
    const targetProviderId = newProvider === 'default' ? getDefaultStoreProvider() : newProvider
    const prov = availableProviders.find((p) => p.id === targetProviderId)

    if (prov && prov.models && prov.models.length > 0) {
      setSupportedModels(prov.models)
      if (prov.default_model) {
        setModelId(prov.default_model)
      } else {
        setModelId(prov.models[0].id)
      }
    } else {
      agentsApi
        .listModels(targetProviderId, false)
        .then((list) => {
          if (list.length > 0) {
            setSupportedModels(list)
            setModelId(list[0].id)
          }
        })
        .catch(() => {})
    }
  }

  const handleRefreshCatalog = async () => {
    if (refreshingCatalog || saving) return
    setRefreshingCatalog(true)
    setFeedback(null)
    try {
      const cfg = await agentsApi.getModelConfig(agent.id, true)
      if (cfg.supported_models && cfg.supported_models.length > 0) {
        setSupportedModels(cfg.supported_models)
      } else {
        const list = await agentsApi.listModels(agent.provider || 'google', true)
        if (list && list.length > 0) {
          setSupportedModels(list)
        }
      }
      setFeedback({
        type: 'success',
        message: t('Model catalog refreshed successfully'),
      })
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : t('Failed to refresh model catalog')
      setFeedback({ type: 'error', message: msg })
    } finally {
      setRefreshingCatalog(false)
    }
  }

  const handleToggleSkill = async (skillId: string, currentEnabled: boolean) => {
    if (togglingSkillId) return
    const newEnabled = !currentEnabled
    setTogglingSkillId(skillId)
    // Optimistic update
    setSkills((prev) =>
      prev.map((s) => (s.skill_id === skillId ? { ...s, enabled: newEnabled } : s))
    )

    try {
      const res = await appsSkillsApi.updateAgentSkills(agent.id, [
        { skill_id: skillId, enabled: newEnabled },
      ])
      if (res && res.skills) {
        setSkills(res.skills)
      }
      setFeedback({
        type: 'success',
        message: newEnabled
          ? t('Skill enabled for this agent')
          : t('Skill disabled for this agent'),
      })
    } catch (err: unknown) {
      // Revert optimistic update
      setSkills((prev) =>
        prev.map((s) => (s.skill_id === skillId ? { ...s, enabled: currentEnabled } : s))
      )
      const msg = err instanceof Error ? err.message : t('Failed to update skill')
      setFeedback({ type: 'error', message: msg })
    } finally {
      setTogglingSkillId(null)
    }
  }

  const handleToggleRemoteTool = async (skillId: string, toolName: string, currentEnabled: boolean) => {
    if (togglingSkillId) return
    const skill = skills.find((item) => item.skill_id === skillId)
    if (!skill) return
    const allowedTools = (skill.tool_permissions || [])
      .filter((tool) => tool.enabled)
      .map((tool) => tool.name)
    const nextAllowedTools = currentEnabled
      ? allowedTools.filter((name) => name !== toolName)
      : [...new Set([...allowedTools, toolName])]
    setTogglingSkillId(skillId)
    setSkills((prev) => prev.map((item) => item.skill_id === skillId
      ? {
          ...item,
          tool_permissions: item.tool_permissions?.map((tool) =>
            tool.name === toolName ? { ...tool, enabled: !currentEnabled } : tool
          ),
        }
      : item))

    try {
      const res = await appsSkillsApi.updateAgentSkills(agent.id, [{
        skill_id: skillId,
        enabled: skill.enabled,
        allowed_tools: nextAllowedTools,
      }])
      if (res.skills) setSkills(res.skills)
      setFeedback({ type: 'success', message: t('MCP tool access updated') })
    } catch (err: unknown) {
      setSkills((prev) => prev.map((item) => item.skill_id === skillId ? skill : item))
      const msg = err instanceof Error ? err.message : t('Failed to update MCP tool access')
      setFeedback({ type: 'error', message: msg })
    } finally {
      setTogglingSkillId(null)
    }
  }

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault()
    setFeedback(null)

    // Form validations
    if (!modelId.trim()) {
      setFeedback({ type: 'error', message: t('AI model cannot be empty') })
      return
    }

    if (temperature < 0.0 || temperature > 2.0 || isNaN(temperature)) {
      setFeedback({ type: 'error', message: t('Temperature must be between 0.0 and 2.0') })
      return
    }

    let parsedBudget: number | undefined
    if (tokenBudget.trim() !== '') {
      parsedBudget = parseInt(tokenBudget.trim(), 10)
      if (isNaN(parsedBudget) || parsedBudget < 0) {
        setFeedback({ type: 'error', message: t('Token budget must be 0 or a positive number') })
        return
      }
    }

    setSaving(true)
    try {
      // 1. Update per-agent AI provider binding via PUT /api/v1/agents/{id}/provider
      await aiProvidersApi.updateAgentProvider(agent.id, {
        provider: selectedProvider,
        harness:
          selectedProvider === 'default'
            ? undefined
            : selectedProvider === 'anthropic'
              ? 'claude'
              : selectedProvider === 'openai'
                ? 'codex'
                : selectedProvider === 'google'
                  ? 'agy'
                  : undefined,
        model_id: modelId.trim(),
        fallback_model_id: fallbackModelId.trim(),
      })

      // 2. Update model configuration & hyperparameters
      const res = await agentsApi.updateModelConfig(agent.id, {
        model_id: modelId.trim(),
        fallback_model_id: fallbackModelId.trim(),
        temperature,
        token_budget: parsedBudget,
        system_prompt: systemPrompt.trim(),
        role: role.trim(),
      })

      setFeedback({
        type: 'success',
        message: res.message || t('Agent model configuration saved successfully'),
      })

      const effectiveSavedProvider = selectedProvider === 'default' ? '' : selectedProvider
      if (res.agent) {
        onSaved({
          ...res.agent,
          provider: effectiveSavedProvider,
          model_id: modelId.trim(),
          fallback_model_id: fallbackModelId.trim(),
        })
      } else {
        onSaved({
          ...agent,
          provider: effectiveSavedProvider,
          model_id: modelId.trim(),
          fallback_model_id: fallbackModelId.trim(),
          temperature,
          token_budget: parsedBudget,
          system_prompt: systemPrompt.trim(),
          role: role.trim(),
        })
      }

      // Close modal smoothly after brief feedback
      setTimeout(() => {
        onClose()
      }, 700)
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : 'Failed to save agent model configuration'
      setFeedback({ type: 'error', message: msg })
    } finally {
      setSaving(false)
    }
  }

  const storeDefaultId = getDefaultStoreProvider()
  const defaultProviderObj = availableProviders.find((p) => p.id === storeDefaultId)
  const defaultProviderName = defaultProviderObj ? defaultProviderObj.name : 'Google Gemini'
  const effectiveProvider = selectedProvider === 'default' ? storeDefaultId : selectedProvider

  // Dynamic Catalog Models without static hardcoded options
  const catalogModels = [...supportedModels]
  // Preserve existing model if not in fetched catalog (100% backward compatibility)
  if (modelId && !isCustomPrimary && !catalogModels.some((m) => m.id === modelId)) {
    catalogModels.push({
      id: modelId,
      name: modelId,
      display_name: `${modelId} (${t('Preserved')})`,
      preserved: true,
      supports_vision: isModelVisionCapable(modelId, effectiveProvider),
    })
  }
  if (
    fallbackModelId &&
    !isCustomFallback &&
    fallbackModelId !== modelId &&
    !catalogModels.some((m) => m.id === fallbackModelId)
  ) {
    catalogModels.push({
      id: fallbackModelId,
      name: fallbackModelId,
      display_name: `${fallbackModelId} (${t('Preserved')})`,
      preserved: true,
      supports_vision: isModelVisionCapable(fallbackModelId, effectiveProvider),
    })
  }

  const activeModel =
    catalogModels.find((m) => m.id === modelId) ||
    (modelId
      ? {
          id: modelId,
          name: modelId,
          display_name: modelId,
          supports_vision: isModelVisionCapable(modelId, effectiveProvider),
        }
      : null)

  const activeFallbackModel = fallbackModelId
    ? catalogModels.find((m) => m.id === fallbackModelId) || {
        id: fallbackModelId,
        name: fallbackModelId,
        display_name: fallbackModelId,
        supports_vision: isModelVisionCapable(fallbackModelId, effectiveProvider),
      }
    : null

  return (
    <div
      className="fixed inset-0 z-50 flex items-end sm:items-center justify-center bg-black/60 backdrop-blur-xs p-0 sm:p-4 overflow-y-auto"
      onClick={(e) => {
        if (e.target === e.currentTarget && !saving) onClose()
      }}
      role="presentation"
    >
      <div
        ref={modalRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="edit-agent-title"
        className="w-full sm:max-w-xl max-h-[92dvh] sm:max-h-[85dvh] flex flex-col rounded-t-2xl sm:rounded-xl border border-border bg-card text-card-foreground shadow-2xl overflow-hidden animate-in fade-in zoom-in-95 duration-200"
      >
        {/* Header */}
        <div className="flex items-center justify-between border-b border-border/80 px-5 py-3.5 bg-muted/20 shrink-0">
          <div className="flex items-center gap-2.5 min-w-0">
            <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <Bot className="h-5 w-5" />
            </div>
            <div className="min-w-0">
              <h2 id="edit-agent-title" className="text-base font-semibold leading-tight truncate">
                {t('Configure Agent')} : {agent.name}
              </h2>
              <p className="text-xs text-muted-foreground truncate">
                {t('AI model selection, fallback routing, and prompt behavior')}
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            disabled={saving}
            className="inline-flex min-h-11 min-w-11 items-center justify-center rounded-lg border border-border/40 hover:bg-muted text-muted-foreground hover:text-foreground transition-colors disabled:opacity-50"
            aria-label={t('Close')}
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Form Body */}
        <form onSubmit={handleSave} className="flex-1 overflow-y-auto p-5 space-y-5">
          {/* Feedback Banner */}
          {feedback && (
            <div
              className={`flex items-start gap-2.5 p-3 rounded-lg text-xs font-medium border ${
                feedback.type === 'success'
                  ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border-emerald-500/20'
                  : 'bg-destructive/10 text-destructive border-destructive/20'
              }`}
              role="alert"
            >
              {feedback.type === 'success' ? (
                <Check className="h-4 w-4 shrink-0 mt-0.5" />
              ) : (
                <AlertCircle className="h-4 w-4 shrink-0 mt-0.5" />
              )}
              <span className="flex-1 break-words">{feedback.message}</span>
            </div>
          )}

          {loadingConfig && (
            <div className="flex items-center justify-center gap-2 py-4 text-xs text-muted-foreground">
              <RefreshCw className="h-4 w-4 animate-spin text-primary" />
              <span>{t('Loading agent configuration...')}</span>
            </div>
          )}

          {/* Section 1: AI Model & Fallback Routing */}
          <div className="space-y-4 rounded-lg border border-border/60 bg-muted/30 p-4">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                <Cpu className="h-4 w-4 text-primary" />
                <span>{t('Model & Failover Configuration')}</span>
              </div>
              <button
                type="button"
                onClick={handleRefreshCatalog}
                disabled={refreshingCatalog || saving}
                className="inline-flex min-h-11 sm:min-h-8 items-center gap-1.5 rounded-md border border-border/60 bg-background px-2.5 py-1 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground active:scale-[0.98] transition-colors disabled:opacity-50"
                title={t('Refresh model catalog from provider')}
              >
                <RefreshCw className={`h-3.5 w-3.5 text-primary ${refreshingCatalog ? 'animate-spin' : ''}`} />
                <span>{refreshingCatalog ? t('Refreshing...') : t('Refresh Catalog')}</span>
              </button>
            </div>

            {/* AI Provider & Engine Selection */}
            <FormField
              label={t('AI Provider & Engine')}
              required
              htmlFor="agent-ai-provider"
              helperText={
                selectedProvider === 'default'
                  ? t('Agen akan otomatis mengikuti penyedia AI utama yang Anda jadikan Default Ruang Kerja di Pengaturan.')
                  : t('Penyedia AI khusus untuk agen ini (override dari default ruang kerja).')
              }
            >
              <Select
                id="agent-ai-provider"
                value={selectedProvider}
                onChange={(e) => handleProviderChange(e.target.value)}
                disabled={saving || loadingConfig}
              >
                <option value="default">
                  ⭐ {t('Ikuti Default Ruang Kerja ({provider})').replace('{provider}', defaultProviderName)}
                </option>
                {availableProviders.length > 0
                  ? availableProviders.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name} {p.id === 'deepseek' ? `(${t('Paling Hemat')})` : ''}
                      </option>
                    ))
                  : [
                      { id: 'google', name: 'Google (Antigravity)' },
                      { id: 'anthropic', name: 'Anthropic (Claude)' },
                      { id: 'openai', name: 'OpenAI' },
                      { id: 'deepseek', name: 'DeepSeek' },
                      { id: 'grok', name: 'xAI (Grok)' },
                      { id: 'openrouter', name: 'OpenRouter' },
                    ].map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name} {p.id === 'deepseek' ? `(${t('Paling Hemat')})` : ''}
                      </option>
                    ))}
              </Select>
            </FormField>

            {/* Primary Model */}
            <div className="space-y-1.5">
              <FormField
                label={t('Primary AI Model')}
                required
                htmlFor={isCustomPrimary ? 'agent-custom-primary-model' : 'agent-primary-model'}
                accessory={
                  isCustomPrimary ? (
                    <button
                      type="button"
                      onClick={() => {
                        setIsCustomPrimary(false)
                        if (catalogModels.length > 0) {
                          setModelId(catalogModels[0].id)
                        }
                      }}
                      className="text-[11px] text-primary hover:underline font-medium"
                    >
                      {t('Use catalog model')}
                    </button>
                  ) : undefined
                }
              >
              {!isCustomPrimary ? (
                <Select
                  id="agent-primary-model"
                  value={modelId}
                  onChange={(e) => {
                    if (e.target.value === '__custom_entry__') {
                      setIsCustomPrimary(true)
                    } else {
                      setModelId(e.target.value)
                    }
                  }}
                  disabled={saving || loadingConfig}
                >
                  {loadingConfig && catalogModels.length === 0 ? (
                    <option value="" disabled>{t('Loading models catalog...')}</option>
                  ) : catalogModels.length === 0 ? (
                    <option value="" disabled>{t('No models found. Click Refresh Catalog to reload.')}</option>
                  ) : (
                    catalogModels.map((m) => {
                      const isVision = isModelVisionCapable(m.id, effectiveProvider, m)
                      const capLabel = isVision ? t('Vision') : t('Text-only')
                      const defLabel = m.is_default ? ` [${t('Default')}]` : ''
                      return (
                        <option key={m.id} value={m.id}>
                          {m.display_name || m.name || m.id} [{capLabel}]{defLabel}
                        </option>
                      )
                    })
                  )}
                  <option value="__custom_entry__">
                    ✨ -- {t('Custom Model ID / Manual Entry')} --
                  </option>
                </Select>
              ) : (
                <div className="space-y-1.5 animate-in fade-in duration-150">
                  <Input
                    id="agent-custom-primary-model"
                    type="text"
                    value={modelId}
                    onChange={(e) => setModelId(e.target.value)}
                    placeholder={t('e.g. gpt-4o, claude-3-5-sonnet-20241022, mistral-large-latest')}
                    disabled={saving}
                    mono
                  />
                  <p className="text-[11px] text-muted-foreground">
                    {t('Enter a custom AI model identifier supported by your provider.')}
                  </p>
                </div>
              )}
            </FormField>

              {/* Active Model Capabilities Badge Card */}
              {activeModel && (
                <div className="mt-2 p-2.5 rounded-lg border border-border/50 bg-background/60 space-y-1.5 text-xs">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="font-semibold text-foreground">{activeModel.display_name || activeModel.name || activeModel.id}</span>
                    {isModelVisionCapable(activeModel.id, effectiveProvider, activeModel) ? (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[10px] font-semibold bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border border-emerald-500/20">
                        <Eye className="h-3 w-3" />
                        <span>{t('Vision')}</span>
                      </span>
                    ) : (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[10px] font-medium bg-muted text-muted-foreground border border-border/40">
                        <FileText className="h-3 w-3" />
                        <span>{t('Text-only')}</span>
                      </span>
                    )}
                    {activeModel.is_default && (
                      <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-medium bg-primary/10 text-primary border border-primary/20">
                        <Star className="h-3 w-3" />
                        <span>{t('Default')}</span>
                      </span>
                    )}
                    {isCustomPrimary && (
                      <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-medium bg-amber-500/10 text-amber-600 dark:text-amber-400 border border-amber-500/20">
                        <span>{t('Custom')}</span>
                      </span>
                    )}
                  </div>
                  {activeModel.description && (
                    <p className="text-[11px] text-muted-foreground leading-normal">
                      {activeModel.description}
                    </p>
                  )}
                  <p className={`text-[11px] font-medium flex items-center gap-1.5 ${
                    isModelVisionCapable(activeModel.id, effectiveProvider, activeModel)
                      ? 'text-emerald-600 dark:text-emerald-400'
                      : 'text-muted-foreground'
                  }`}>
                    {isModelVisionCapable(activeModel.id, effectiveProvider, activeModel) ? (
                      <>
                        <Check className="h-3.5 w-3.5 shrink-0" />
                        <span>{t('Supports image and document analysis (receipts, transfer proof, menus, etc.)')}</span>
                      </>
                    ) : (
                      <>
                        <Info className="h-3.5 w-3.5 shrink-0" />
                        <span>{t('Text processing only (no image analysis)')}</span>
                      </>
                    )}
                  </p>
                </div>
              )}

              <p className="text-[11px] text-muted-foreground">
                {t('Default primary model utilized by this agent for tasks and chat generation.')}
              </p>
            </div>

            {/* Fallback Model */}
            <div className="space-y-1.5">
              <FormField
                label={t('Fallback Model (Auto-Routing)')}
                htmlFor={isCustomFallback ? 'agent-custom-fallback-model' : 'agent-fallback-model'}
                accessory={
                  <div className="flex items-center gap-2">
                    {isCustomFallback && (
                      <button
                        type="button"
                        onClick={() => {
                          setIsCustomFallback(false)
                          setFallbackModelId('')
                        }}
                        className="text-[11px] text-primary hover:underline font-medium"
                      >
                        {t('Use catalog model')}
                      </button>
                    )}
                    <span className="inline-flex items-center gap-1 text-[11px] text-muted-foreground">
                      <ShieldCheck className="h-3 w-3 text-emerald-500" />
                      {t('High Availability')}
                    </span>
                  </div>
                }
              >
                {!isCustomFallback ? (
                  <Select
                    id="agent-fallback-model"
                    value={fallbackModelId}
                    onChange={(e) => {
                      if (e.target.value === '__custom_fallback__') {
                        setIsCustomFallback(true)
                      } else {
                        setFallbackModelId(e.target.value)
                      }
                    }}
                    disabled={saving || loadingConfig}
                  >
                    <option value="">{t('No fallback model (disable auto-routing)')}</option>
                    {catalogModels
                      .filter((m) => m.id !== modelId)
                      .map((m) => {
                        const isVision = isModelVisionCapable(m.id, effectiveProvider, m)
                        const capLabel = isVision ? t('Vision') : t('Text-only')
                        const defLabel = m.is_default ? ` [${t('Default')}]` : ''
                        return (
                          <option key={`fallback-${m.id}`} value={m.id}>
                            {m.display_name || m.name || m.id} [{capLabel}]{defLabel}
                          </option>
                        )
                      })}
                    <option value="__custom_fallback__">
                      ✨ -- {t('Custom Fallback Model ID / Manual Entry')} --
                    </option>
                  </Select>
                ) : (
                  <div className="space-y-1.5 animate-in fade-in duration-150">
                    <Input
                      id="agent-custom-fallback-model"
                      type="text"
                      value={fallbackModelId}
                      onChange={(e) => setFallbackModelId(e.target.value)}
                      placeholder={t('e.g. gemini-1.5-flash, claude-3-haiku-20240307')}
                      disabled={saving}
                      mono
                    />
                  </div>
                )}
              </FormField>

              {/* Active Fallback Model Details and Smart Guidance */}
              {activeFallbackModel && (
                <div className="mt-2 p-2.5 rounded-lg border border-border/50 bg-background/60 space-y-1.5 text-xs">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="font-semibold text-foreground">{activeFallbackModel.display_name || activeFallbackModel.name || activeFallbackModel.id}</span>
                    {isModelVisionCapable(activeFallbackModel.id, effectiveProvider, activeFallbackModel) ? (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[10px] font-semibold bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border border-emerald-500/20">
                        <Eye className="h-3 w-3" />
                        <span>{t('Vision')}</span>
                      </span>
                    ) : (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[10px] font-medium bg-muted text-muted-foreground border border-border/40">
                        <FileText className="h-3 w-3" />
                        <span>{t('Text-only')}</span>
                      </span>
                    )}
                  </div>
                  {/* Smart Fallback Advice */}
                  {isModelVisionCapable(modelId, effectiveProvider, activeModel) &&
                    !isModelVisionCapable(activeFallbackModel.id, effectiveProvider, activeFallbackModel) && (
                      <p className="text-[11px] text-amber-600 dark:text-amber-400 font-medium leading-normal flex items-start gap-1 mt-1">
                        <AlertCircle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
                        <span>{t('Recommendation: Choose a Vision-capable fallback model so your agent can continue processing receipts/images during failover.')}</span>
                      </p>
                    )}
                </div>
              )}

              <p className="text-[11px] text-muted-foreground">
                {t('Automatically routes queries to this model if the primary model encounters rate limits or quota errors.')}
              </p>
            </div>
          </div>

          {/* Section 2: Generation Hyperparameters */}
          <div className="space-y-4 rounded-lg border border-border/60 bg-muted/30 p-4">
            <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
              <Sliders className="h-4 w-4 text-primary" />
              <span>{t('Generation Parameters')}</span>
            </div>

            {/* Temperature */}
            <div className="space-y-2">
              <div className="flex items-center justify-between text-xs">
                <label htmlFor="agent-temperature" className="font-medium text-foreground">
                  {t('Temperature')}: <span className="font-mono text-primary font-semibold">{temperature.toFixed(2)}</span>
                </label>
                <span className="text-[11px] text-muted-foreground">
                  {temperature <= 0.3
                    ? t('Precise / Deterministic')
                    : temperature <= 0.8
                      ? t('Balanced')
                      : t('Creative')}
                </span>
              </div>
              <input
                id="agent-temperature"
                type="range"
                min="0.0"
                max="2.0"
                step="0.05"
                value={temperature}
                onChange={(e) => setTemperature(parseFloat(e.target.value))}
                disabled={saving}
                className="w-full accent-primary h-2 bg-muted rounded-lg cursor-pointer"
              />
              {/* Presets */}
              <div className="flex flex-wrap gap-1.5 pt-1">
                {[
                  { label: t('Precise (0.2)'), val: 0.2 },
                  { label: t('Balanced (0.7)'), val: 0.7 },
                  { label: t('Creative (1.0)'), val: 1.0 },
                ].map((p) => (
                  <button
                    key={p.val}
                    type="button"
                    onClick={() => handleApplyTemperaturePreset(p.val)}
                    disabled={saving}
                    className={`inline-flex min-h-11 sm:min-h-9 items-center rounded-md px-3 py-1.5 text-xs font-medium border transition-colors ${
                      Math.abs(temperature - p.val) < 0.05
                        ? 'border-primary bg-primary/10 text-primary'
                        : 'border-border/60 bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
                    }`}
                  >
                    {p.label}
                  </button>
                ))}
              </div>
            </div>

            {/* Token Budget */}
            <FormField
              label={t('Token Budget (Max Output Tokens)')}
              htmlFor="agent-token-budget"
              helperText={t('Limits the maximum tokens per completion response. Set 0 or leave empty for default.')}
            >
              <Input
                id="agent-token-budget"
                type="number"
                min="0"
                step="256"
                value={tokenBudget}
                onChange={(e) => setTokenBudget(e.target.value)}
                placeholder="8192"
                disabled={saving}
              />
            </FormField>
          </div>

          {/* Section 3: Agent Persona & Prompting */}
          <div className="space-y-4 rounded-lg border border-border/60 bg-muted/30 p-4">
            <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
              <Sparkles className="h-4 w-4 text-primary" />
              <span>{t('Persona & System Prompt')}</span>
            </div>

            {/* Role */}
            <FormField label={t('Agent Role / Title')} htmlFor="agent-role">
              <Input
                id="agent-role"
                type="text"
                value={role}
                onChange={(e) => setRole(e.target.value)}
                placeholder={t('e.g. Work Coordinator, Senior Engineer, Support Specialist')}
                disabled={saving}
              />
            </FormField>

            {/* System Prompt Presets */}
            <div className="space-y-1.5">
              <div className="flex flex-wrap gap-1.5 mb-2">
                {PROMPT_PRESETS.map((preset) => (
                  <button
                    key={preset.label}
                    type="button"
                    onClick={() => handleApplyPresetPrompt(preset)}
                    disabled={saving}
                    className="inline-flex min-h-11 sm:min-h-9 items-center rounded-md border border-border/60 bg-background px-3 py-1.5 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground active:scale-[0.98] transition-colors"
                  >
                    <span>{preset.label}</span>
                  </button>
                ))}
              </div>
              <FormField label={t('System Prompt')} htmlFor="agent-system-prompt">
                <Textarea
                  id="agent-system-prompt"
                  rows={4}
                  value={systemPrompt}
                  onChange={(e) => setSystemPrompt(e.target.value)}
                  placeholder={t('Enter custom system instructions for this agent...')}
                  disabled={saving}
                  className="min-h-[110px]"
                />
              </FormField>
            </div>
          </div>

          {/* Section 4: Modular Skills & Capabilities Binding */}
          <div className="space-y-4 rounded-lg border border-border/60 bg-muted/30 p-4" data-testid="agent-skills-section">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                <Boxes className="h-4 w-4 text-primary" />
                <span>{t('Modular Skills & Capabilities')}</span>
              </div>
              <span className="text-[10px] font-medium text-primary bg-primary/10 px-2 py-0.5 rounded border border-primary/20">
                {t('Real-Time Toggle')}
              </span>
            </div>

            <p className="text-xs text-muted-foreground">
              {t('Assign intelligent modular capabilities and external tool integrations to this agent in real-time.')}
            </p>

            {loadingSkills && skills.length === 0 ? (
              <div className="py-6 flex items-center justify-center gap-2 text-xs text-muted-foreground">
                <RefreshCw className="h-4 w-4 animate-spin text-primary" />
                <span>{t('Loading agent skills...')}</span>
              </div>
            ) : skills.length === 0 ? (
              <div className="py-4 text-center text-xs text-muted-foreground bg-background/50 rounded-lg border border-border/40">
                <span>{t('No modular skills available.')}</span>
              </div>
            ) : (
              <div className="space-y-2.5">
                {skills.map((skill) => {
                  const isVision = skill.category === 'vision' || skill.skill_id.includes('vision') || skill.skill_id.includes('receipt')
                  const isSheet = skill.category === 'productivity' || skill.skill_id.includes('sheet')
                  const isToggling = togglingSkillId === skill.skill_id

                  return (
                    <div
                      key={skill.skill_id}
                      className="p-3 rounded-lg border border-border/60 bg-background flex flex-col sm:flex-row sm:items-center justify-between gap-3 shadow-xs hover:border-border transition-colors"
                      data-testid={`skill-binding-${skill.skill_id}`}
                    >
                      <div className="flex items-start gap-3 min-w-0">
                        <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary mt-0.5">
                          {isVision ? (
                            <Receipt className="h-4 w-4" />
                          ) : isSheet ? (
                            <Table className="h-4 w-4" />
                          ) : (
                            <Boxes className="h-4 w-4" />
                          )}
                        </div>
                        <div className="min-w-0 space-y-1">
                          <div className="flex items-center gap-2 flex-wrap">
                            <span className="text-xs font-bold text-foreground">
                              {skill.name}
                            </span>
                            <span className="px-1.5 py-0.5 rounded text-[10px] font-medium bg-secondary text-secondary-foreground uppercase">
                              {skill.category}
                            </span>
                            {skill.enabled && (
                              <span className="inline-flex items-center gap-0.5 text-[10px] font-semibold text-emerald-600 dark:text-emerald-400">
                                <Check className="h-3 w-3" />
                                <span>{t('Active')}</span>
                              </span>
                            )}
                          </div>
                          <p className="text-[11px] text-muted-foreground leading-normal line-clamp-2">
                            {skill.description}
                          </p>
                          {skill.tools && skill.tools.length > 0 && (
                            <div className="flex items-center gap-1.5 text-[10px] font-mono text-muted-foreground">
                              <span className="font-semibold text-foreground/70">Tools:</span>
                              <span className="truncate">{skill.tools.join(', ')}</span>
                            </div>
                          )}
                          {skill.remote_mcp && skill.tool_permissions && skill.tool_permissions.length > 0 && (
                            <details className="pt-1">
                              <summary className="cursor-pointer text-[11px] font-medium text-muted-foreground hover:text-foreground">
                                {t('Per-tool access')} ({skill.tool_permissions.filter((tool) => tool.enabled).length}/{skill.tool_permissions.length})
                              </summary>
                              <div className="mt-2 space-y-1.5 border-l border-border/60 pl-3">
                                <p className="text-[10px] leading-normal text-muted-foreground">
                                  {t('Choose which MCP actions this agent can use.')}
                                </p>
                                {skill.tool_permissions.map((tool) => (
                                  <label key={tool.name} className="flex min-h-11 cursor-pointer items-center justify-between gap-3 py-1">
                                    <span className="min-w-0 truncate font-mono text-[10px] text-foreground/80" title={tool.description || tool.name}>
                                      {tool.name}
                                    </span>
                                    <span className="relative inline-flex h-6 w-11 shrink-0 items-center">
                                      <input
                                        type="checkbox"
                                      role="switch"
                                      aria-checked={tool.enabled}
                                      aria-label={`${t('Allow')} ${tool.name}`}
                                      disabled={saving || isToggling}
                                        checked={tool.enabled}
                                        onChange={() => handleToggleRemoteTool(skill.skill_id, tool.name, tool.enabled)}
                                        className="peer sr-only"
                                      />
                                      <span aria-hidden="true" className={`pointer-events-none absolute inset-0 rounded-full border border-transparent transition-colors peer-focus-visible:outline peer-focus-visible:outline-2 peer-focus-visible:outline-ring peer-disabled:opacity-50 ${
                                        tool.enabled ? 'bg-primary' : 'bg-muted-foreground/30'
                                      }`} />
                                      <span aria-hidden="true" className={`pointer-events-none absolute left-0.5 inline-block h-5 w-5 transform rounded-full bg-background shadow-sm transition duration-200 ease-in-out ${
                                        tool.enabled ? 'translate-x-5' : 'translate-x-0'
                                      }`} />
                                    </span>
                                  </label>
                                ))}
                              </div>
                            </details>
                          )}
                        </div>
                      </div>

                      {/* Real-time Toggle Switch */}
                      <div className="flex items-center justify-between sm:justify-end gap-2.5 shrink-0 pt-2 sm:pt-0 border-t sm:border-t-0 border-border/40">
                        <span className={`text-[11px] font-medium ${skill.enabled ? 'text-primary' : 'text-muted-foreground'}`}>
                          {skill.enabled ? t('Enabled') : t('Disabled')}
                        </span>
                        <button
                          type="button"
                          role="switch"
                          aria-checked={skill.enabled}
                          aria-label={`${t('Toggle')} ${skill.name}`}
                          disabled={saving || isToggling}
                          onClick={() => handleToggleSkill(skill.skill_id, skill.enabled)}
                          className={`relative inline-flex min-h-11 min-w-[44px] h-6 w-11 shrink-0 cursor-pointer items-center rounded-full border-2 border-transparent transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50 ${
                            skill.enabled ? 'bg-primary' : 'bg-muted-foreground/30'
                          }`}
                        >
                          <span
                            className={`pointer-events-none inline-block h-5 w-5 transform rounded-full bg-background shadow-lg ring-0 transition duration-200 ease-in-out ${
                              skill.enabled ? 'translate-x-5' : 'translate-x-0'
                            }`}
                          />
                        </button>
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
          </div>

          {/* Action Buttons */}
          <div className="flex flex-col-reverse sm:flex-row items-center justify-end gap-2.5 pt-2 border-t border-border/60">
            <button
              type="button"
              onClick={onClose}
              disabled={saving}
              className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center rounded-lg border border-border bg-background px-4 py-2 text-xs font-medium text-foreground hover:bg-muted transition-colors disabled:opacity-50"
            >
              {t('Cancel')}
            </button>
            <button
              type="submit"
              disabled={saving}
              className="w-full sm:w-auto inline-flex min-h-11 items-center justify-center rounded-lg bg-primary px-5 py-2 text-xs font-semibold text-primary-foreground hover:bg-primary/90 transition-colors shadow-sm disabled:opacity-50"
            >
              {saving ? (
                <>
                  <RefreshCw className="mr-1.5 h-3.5 w-3.5 animate-spin" />
                  <span>{t('Saving...')}</span>
                </>
              ) : (
                <>
                  <Check className="mr-1.5 h-3.5 w-3.5" />
                  <span>{t('Save Configuration')}</span>
                </>
              )}
            </button>
          </div>
        </form>
      </div>
    </div>
  )
}
