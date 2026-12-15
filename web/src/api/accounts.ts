import { apiFetch } from './client'
import type { HarnessAuth, ModelInfo } from './agents'

export interface ProviderAccount {
  agent_id?: string
  connection_id?: string
  allow_failover?: boolean
  allow_model_fallback?: boolean
  fallback_model_id?: string
  quota_retry_at?: string
  // Binding subscription-window remaining percent, present only when the
  // list was fetched with quota enrichment. Absent/null = unknown, never 0.
  quota_remaining_percent?: number | null
  id: string
  label: string
  email?: string
  account_identifier?: string
  provider: string
  auth_type?: 'subscription' | 'byok' | 'oauth' | 'cli_login' | string
  auth_mode?: string
  model_id?: string
  reasoning_effort?: string
  base_url?: string
  api_key_masked?: string
  legacy: boolean
  credentials_present: boolean
  state:
    | 'unknown'
    | 'verified'
    | 'login_required'
    | 'quota_limited'
    | 'unavailable'
  message?: string
  last_checked_at?: string
  verified_at?: string
}
export interface AccountUsage {
  available: boolean
  checked_at: string
  message?: string
  models: { model: string; remaining_percent: number; reset_at?: string }[]
  windows?: {
    bucket: string
    name?: string
    window: 'primary' | 'secondary'
    duration_minutes?: number
    remaining_percent: number
    reset_at?: string
  }[]
}
const base = '/api/v1/provider-accounts'
export const accountsApi = {
  checkCodexReply: (id: string, requestID: string) =>
    apiFetch<{ room_id: string }>(`${base}/${encodeURIComponent(id)}/reply-check`, {
      method: 'POST',
      body: JSON.stringify({ request_id: requestID }),
    }),
  models: async (id: string): Promise<ModelInfo[]> =>
    (await apiFetch<{ models: ModelInfo[] }>(`${base}/${encodeURIComponent(id)}/models`)).models,
  update: async (id: string, data: { label: string; model_id: string; reasoning_effort?: string; api_key?: string; base_url?: string }) => (await apiFetch<{ account: ProviderAccount }>(`${base}/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(data) })).account,
  usage: (id: string) =>
    apiFetch<AccountUsage>(`${base}/${encodeURIComponent(id)}/usage`),
  // `model` undefined leaves the saved fallback alone; an empty string clears it.
  // Sending nothing on a clear left the old id in place, so the field looked
  // emptied while switching stayed enabled against the stale model.
  modelFallback: async (id: string, enabled: boolean, model?: string) =>
    (
      await apiFetch<{ account: ProviderAccount }>(
        `${base}/${encodeURIComponent(id)}/model-fallback`,
        { method: 'PATCH', body: JSON.stringify(model === undefined ? { enabled } : { enabled, model_id: model }) },
      )
    ).account,
  failover: async (id: string, enabled: boolean) =>
    (
      await apiFetch<{ account: ProviderAccount }>(
        `${base}/${encodeURIComponent(id)}/failover`,
        { method: 'PATCH', body: JSON.stringify({ enabled }) },
      )
    ).account,
  list: async (withQuota = false) =>
    (await apiFetch<{ accounts: ProviderAccount[] }>(`${base}${withQuota ? '?quota=1' : ''}`)).accounts,
  create: async (label: string) =>
    (
      await apiFetch<{ account: ProviderAccount }>(base, {
        method: 'POST',
        body: JSON.stringify({ label }),
      })
    ).account,
  login: (id: string) =>
    apiFetch<HarnessAuth>(`${base}/${encodeURIComponent(id)}/auth-init`, {
      method: 'POST',
    }),
  code: async (id: string, session_id: string, code: string, accept_provider_terms = false) =>
    (
      await apiFetch<{ account: ProviderAccount }>(
        `${base}/${encodeURIComponent(id)}/auth-code`,
        { method: 'POST', body: JSON.stringify({ session_id, code, accept_provider_terms }) },
      )
    ).account,
  cancel: (id: string, session_id: string) =>
    apiFetch(`${base}/${encodeURIComponent(id)}/auth-code?cancel=true`, {
      method: 'POST',
      body: JSON.stringify({ session_id, code: '' }),
    }),
  finishSetup: async (id: string) =>
    (await apiFetch<{ account: ProviderAccount }>(`${base}/${encodeURIComponent(id)}/verify`, {
      method: 'POST', body: JSON.stringify({ finish_setup: true, accept_provider_terms: true }),
    })).account,
  verify: async (id: string) =>
    (
      await apiFetch<{ account: ProviderAccount }>(
        `${base}/${encodeURIComponent(id)}/verify`,
        { method: 'POST' },
      )
    ).account,
  delete: async (id: string, force?: boolean) =>
    apiFetch<{ status: string; id: string }>(
      `${base}/${encodeURIComponent(id)}${force ? '?force=true' : ''}`,
      { method: 'DELETE' },
    ),
}
