import { apiFetch } from './client'

export interface MediaItem {
  id: string
  name: string
  type: string
  size: number
  url: string
  public_url?: string
  created_at: string
  source: 'chat' | 'visitor' | 'task_artifact' | string
  room: { id: string; title: string }
  message_id?: string
  sender?: string
  project_id?: string
}

export interface MediaListParams {
  q?: string
  type?: '' | 'image' | 'document' | 'text'
  source?: '' | 'chat' | 'visitor' | 'task_artifact'
  room_id?: string
  project_id?: string
  limit?: number
  offset?: number
  sort?: 'newest' | 'name' | 'size'
}

export interface MediaListResponse {
  items: MediaItem[]
  total: number
  has_more: boolean
}

export const mediaApi = {
  list(params: MediaListParams, signal?: AbortSignal): Promise<MediaListResponse> {
    const search = new URLSearchParams()
    if (params.q?.trim()) search.set('q', params.q.trim())
    if (params.type) search.set('type', params.type)
    if (params.source) search.set('source', params.source)
    if (params.room_id) search.set('room_id', params.room_id)
    if (params.project_id) search.set('project_id', params.project_id)
    if (params.sort) search.set('sort', params.sort)
    search.set('limit', String(params.limit ?? 50))
    search.set('offset', String(params.offset ?? 0))
    return apiFetch<MediaListResponse>(`/api/v1/media?${search.toString()}`, { signal })
  },
}
