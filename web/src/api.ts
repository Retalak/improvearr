declare global {
  interface Window {
    __IMPROVEARR__?: { apiKey: string; urlBase?: string; login?: boolean }
  }
}

// The Go server injects the API key into index.html. In `npm run dev`, set
// VITE_API_KEY in web/.env.local instead.
let apiKey: string = window.__IMPROVEARR__?.apiKey ?? import.meta.env.VITE_API_KEY ?? ''

// The key requests use. Settings → Security can regenerate it, after which
// this page switches to the new one (other open tabs need a reload).
export const getApiKey = () => apiKey
export const setApiKey = (k: string) => {
  apiKey = k
}

// server.url_base, e.g. "/improvearr" behind a reverse proxy; "" at the root.
export const urlBase = window.__IMPROVEARR__?.urlBase ?? ''

// login is true when the UI is behind improvearr's login form (a login is
// set up in Settings → Security), so the page offers to sign out.
export const login = window.__IMPROVEARR__?.login ?? false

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
  itemIds: number[] | null
  // The episodes a release won among those held with it, when not all of its own.
  ownedIds?: number[]
  ownedLabel?: string
  unmatched?: boolean // matched nothing in the *arr; purged after 7 days
  // Returned with its queue group but doesn't match the filters: counts toward the group's picks, isn't shown.
  filteredOut?: boolean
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

// The running build and the result of the last update check (see internal/update).
export interface UpdateInfo {
  version: string
  channel: 'stable' | 'prerelease' | 'edge' | 'dev'
  install: 'docker' | 'binary' | 'source'
  commit?: string
  enabled: boolean
  checked?: string
  available: boolean
  latest?: string
  behind?: number
  url?: string
  upgrade?: string
  error?: string
}

export interface StatusResponse {
  version: string
  update?: UpdateInfo | null
  counts: Partial<Record<Status, number>>
  // Held entries: each group of held releases counts once.
  queued?: number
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

// An API error, with the HTTP status (409: the config file changed underneath the Settings page).
export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message)
  }
}

async function send(method: string, path: string, body?: unknown): Promise<Response> {
  const headers: Record<string, string> = { 'X-Api-Key': apiKey }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const res = await fetch(apiURL(path), {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!res.ok) {
    const b = await res.json().catch(() => ({}))
    throw new ApiError(b.error ?? res.statusText, res.status)
  }
  return res
}

async function req<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await send(method, path, body)
  return res.status === 204 ? (undefined as T) : res.json()
}

// One page of a candidate list. total counts entries: releases, or with
// grouped, groups and lone releases (a page never splits a group).
export interface CandidatePage {
  rows: Candidate[]
  total: number
}

// exclude: only releases the *arr matched to something; only: only those it matched to nothing.
export type UnmatchedFilter = '' | 'exclude' | 'only'

interface PageQuery {
  statuses?: Status[]
  limit: number
  offset: number
  grouped?: boolean
  q?: string
  instance?: string
  protocol?: string
  unmatched?: UnmatchedFilter
}

// config.yml as the Settings page edits it: the file's own values (unset
// fields absent), secrets replaced by "<secret:path>" placeholders.
type ConfigDoc = Record<string, unknown>

export interface SettingsSnapshot {
  version: string
  path: string
  config: ConfigDoc
  restart: string[]
  apiKey: { source: 'config' | 'file' | 'env' | 'database' | ''; regenerable: boolean; ignored?: string[] }
}

// What a connection test or profile list is for: an instance, download client, Prowlarr or Tracearr.
export type EntityType = 'sonarr' | 'radarr' | 'download_client' | 'prowlarr' | 'tracearr'

interface TestResult {
  ok: boolean
  message: string
}

export interface Profile {
  id: number
  name: string
}

// The web UI login, kept in improvearr's database: unset until it is set
// up (or turned off) on the setup page.
export type LoginMode = 'unset' | 'enabled' | 'disabled'

interface LoginChange {
  current_username?: string
  current_password?: string
  username: string
  password: string
}

export interface SaveResult {
  version: string
  changes: string[]
  restart: string[]
}

export const api = {
  status: () => req<StatusResponse>('GET', '/api/v1/status'),
  candidates: async ({ statuses, limit, offset, grouped, ...filter }: PageQuery): Promise<CandidatePage> => {
    const q = new URLSearchParams({ limit: String(limit), offset: String(offset) })
    if (statuses?.length) q.set('status', statuses.join(','))
    if (grouped) q.set('group', '1')
    if (filter.q?.trim()) q.set('q', filter.q.trim())
    if (filter.instance) q.set('instance', filter.instance)
    if (filter.protocol) q.set('protocol', filter.protocol)
    if (filter.unmatched) q.set('unmatched', filter.unmatched)
    const res = await send('GET', `/api/v1/candidates?${q}`)
    const rows: Candidate[] = await res.json()
    const total = parseInt(res.headers.get('X-Total-Count') ?? '', 10)
    return { rows, total: Number.isNaN(total) ? rows.length : total }
  },
  force: (id: number) => req<Candidate>('POST', `/api/v1/candidates/${id}/force`),
  reject: (id: number) => req<void>('POST', `/api/v1/candidates/${id}/reject`),
  settings: () => req<SettingsSnapshot>('GET', '/api/v1/settings'),
  saveSettings: (version: string, config: ConfigDoc) => req<SaveResult>('PUT', '/api/v1/settings', { version, config }),
  apiKey: () => req<{ key: string }>('GET', '/api/v1/settings/apikey'),
  regenerateApiKey: () => req<{ key: string }>('POST', '/api/v1/settings/apikey/regenerate'),
  loginState: () => req<{ mode: LoginMode }>('GET', '/api/v1/settings/login'),
  setLogin: (body: LoginChange) => req<{ mode: LoginMode }>('PUT', '/api/v1/settings/login', body),
  disableLogin: (current: { current_username: string; current_password: string }) =>
    req<{ mode: LoginMode }>('POST', '/api/v1/settings/login/disable', current),
  // Both take an entry as it is in the Settings form, saved or not.
  testConnection: (type: EntityType, config: unknown) =>
    req<TestResult>('POST', '/api/v1/settings/test', { type, config }),
  profiles: (type: 'sonarr' | 'radarr', config: unknown) =>
    req<{ profiles: Profile[] }>('POST', '/api/v1/settings/profiles', { type, config }),
}
