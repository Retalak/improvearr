declare global {
  interface Window {
    __IMPROVEARR__?: { apiKey: string }
  }
}

// The Go server injects the API key into index.html. In `npm run dev`, set
// VITE_API_KEY in web/.env.local instead.
const apiKey = window.__IMPROVEARR__?.apiKey ?? import.meta.env.VITE_API_KEY ?? ''

export type Status = 'held' | 'pushed' | 'rejected' | 'superseded' | 'expired' | 'failed'

export interface Candidate {
  id: number
  instance: string
  source: string
  title: string
  protocol: string
  indexer: string
  size: number
  publishDate: string
  mediaTitle: string
  itemLabel: string
  quality: string
  formatScore: number
  current: string
  status: Status
  reason: string
  firstSeen: string
  holdUntil: string
  decidedAt?: string
}

export interface StatusResponse {
  version: string
  counts: Partial<Record<Status, number>>
  instances: { name: string; kind: string; ok: boolean; error?: string }[]
}

async function req<T>(method: string, path: string): Promise<T> {
  const res = await fetch(path, { method, headers: { 'X-Api-Key': apiKey } })
  if (!res.ok) {
    const body = await res.json().catch(() => ({}))
    throw new Error(body.error ?? res.statusText)
  }
  return res.status === 204 ? (undefined as T) : res.json()
}

export const api = {
  status: () => req<StatusResponse>('GET', '/api/v1/status'),
  candidates: (status?: Status) =>
    req<Candidate[]>('GET', `/api/v1/candidates${status ? `?status=${status}` : ''}`),
  push: (id: number) => req<Candidate>('POST', `/api/v1/candidates/${id}/push`),
  reject: (id: number) => req<void>('POST', `/api/v1/candidates/${id}/reject`),
  config: () => req<unknown>('GET', '/api/v1/config'),
}
