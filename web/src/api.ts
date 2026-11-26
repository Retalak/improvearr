declare global {
  interface Window {
    __IMPROVEARR__?: { apiKey: string; urlBase?: string }
  }
}

// The Go server injects the API key into index.html. In `npm run dev`, set
// VITE_API_KEY in web/.env.local instead.
export const apiKey = window.__IMPROVEARR__?.apiKey ?? import.meta.env.VITE_API_KEY ?? ''

// server.url_base, e.g. "/improvearr" behind a reverse proxy; "" at the root.
export const urlBase = window.__IMPROVEARR__?.urlBase ?? ''

// apiURL turns an absolute API path such as "/api/v1/status" into one under urlBase.
export const apiURL = (path: string) => urlBase + path

export type Status =
  | 'held'
  | 'downloading'
  | 'downloaded'
  | 'importing'
  | 'imported'
  | 'pushed'
  | 'rejected'
  | 'superseded'
  | 'expired'
  | 'failed'

export interface Candidate {
  id: number
  instance: string
  groupKey: string
  source: string
  title: string
  protocol: string
  indexer: string
  size: number
  publishDate: string
  mediaTitle: string
  itemLabel: string
  quality: string
  qualityRank: number
  revision: number
  formatScore: number
  current: string
  status: Status
  reason: string
  firstSeen: string
  holdUntil: string
  decidedAt?: string
  downloadClient?: string
  progress: number
  stageAt: string
  manual: boolean
  skipDelay: boolean
  delayFactor?: number
}

export type LogCategory = 'QUEUED' | 'ACTIVE' | 'UPGRADED' | 'RSS' | 'ERROR' | 'INFO'

export interface LogEntry {
  time: string
  category: LogCategory
  message: string
}

export interface StatusResponse {
  version: string
  counts: Partial<Record<Status, number>>
  instances: Service[]
  downloadClients: Service[] | null
  monitoring: Service[] | null
}

export interface Service {
  name: string
  kind: string
  mode?: string
  dryRun?: boolean
  ok: boolean
  error?: string
  sync?: SyncStatus
}

// Prowlarr's last and next sync. Times are absent when not known yet.
export interface SyncStatus {
  last?: string
  next?: string
  running?: boolean
  result?: { releases: number; new: number; queued: number; error?: string }
}

async function req<T>(method: string, path: string): Promise<T> {
  const res = await fetch(apiURL(path), { method, headers: { 'X-Api-Key': apiKey } })
  if (!res.ok) {
    const body = await res.json().catch(() => ({}))
    throw new Error(body.error ?? res.statusText)
  }
  return res.status === 204 ? (undefined as T) : res.json()
}

export const api = {
  status: () => req<StatusResponse>('GET', '/api/v1/status'),
  candidates: (statuses?: Status[]) =>
    req<Candidate[]>('GET', `/api/v1/candidates${statuses?.length ? `?status=${statuses.join(',')}` : ''}`),
  force: (id: number) => req<Candidate>('POST', `/api/v1/candidates/${id}/force`),
  reject: (id: number) => req<void>('POST', `/api/v1/candidates/${id}/reject`),
  config: () => req<unknown>('GET', '/api/v1/config'),
}
