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
  // Fetch one file by id regardless of list position. There is no
  // single-file endpoint, so page through the inventory (newest first,
  // max page size) until the id appears or the list is exhausted.
  async byId(id: string, signal?: AbortSignal): Promise<MediaItem | null> {
    const pageSize = 100
    for (let offset = 0; ; offset += pageSize) {
      const data = await this.list({ limit: pageSize, offset }, signal)
      const found = (data.items ?? []).find((item) => item.id === id)
      if (found) return found
      if (!data.has_more) return null
    }
  },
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
