import { useEffect, useMemo, useState } from 'react'
import { api, type EntityType, type Profile } from '../api'
import type { Obj } from './doc'

// ConnectionTest checks an entry as it is in the form (saved or not) and
// shows the outcome. The outcome is cleared when the entry changes.
export function ConnectionTest({ type, config, ready }: { type: EntityType; config: unknown; ready: boolean }) {
  const key = JSON.stringify(config)
  const [state, setState] = useState<{ key: string; running?: boolean; ok?: boolean; message?: string }>({ key })
  const current = state.key === key ? state : { key }

  const run = async () => {
    setState({ key, running: true })
    try {
      const r = await api.testConnection(type, config)
      setState({ key, ok: r.ok, message: r.message })
    } catch (e) {
      setState({ key, ok: false, message: (e as Error).message })
    }
  }

  return (
    <div className="test-row">
      <button
        type="button"
        className="btn"
        disabled={!ready || current.running}
        title={ready ? 'Connect with these settings, saved or not' : 'Fill in the connection settings first'}
        onClick={run}
      >
        <PlugIcon />
        {current.running ? 'Testing…' : 'Test connection'}
      </button>
      {current.message !== undefined && (
        <span className={`test-result ${current.ok ? 'ok' : 'bad'}`} role="status">
          {current.ok ? '✓' : '✕'} {current.message}
        </span>
      )}
    </div>
  )
}

function PlugIcon() {
  return (
    <svg viewBox="0 0 24 24" aria-hidden="true" className="icon">
      <path d="M9 2v6M15 2v6M6 8h12v3a6 6 0 0 1-12 0V8zM12 17v5" />
    </svg>
  )
}

// A Sonarr/Radarr instance whose quality profiles can be listed.
export interface ProfileSource {
  name: string
  kind: 'sonarr' | 'radarr'
  config: Obj
}

export type ProfileState = { loading: true } | { loading: false; profiles?: Profile[]; error?: string }

// Lists are cached for the page's lifetime, per instance address and key.
const cache = new Map<string, Promise<Profile[]>>()
const cacheKey = (s: ProfileSource) => JSON.stringify([s.kind, s.config.url, s.config.api_key, s.config.api_key_file])

export const canList = (s: ProfileSource) => !!String(s.config.url ?? '').trim() && (!!s.config.api_key || !!String(s.config.api_key_file ?? '').trim())

// useProfiles fetches each source's quality profiles. reload drops the cache.
export function useProfiles(sources: ProfileSource[]) {
  const usable = sources.filter(canList)
  const keys = usable.map(cacheKey).join('\n')
  const [states, setStates] = useState<Record<string, ProfileState>>({})
  const [gen, setGen] = useState(0)

  useEffect(() => {
    let live = true
    for (const s of usable) {
      const k = cacheKey(s)
      let p = cache.get(k)
      if (!p) {
        p = api.profiles(s.kind, s.config).then((r) => r.profiles)
        cache.set(k, p)
        p.catch(() => cache.delete(k)) // retry next time
      }
      setStates((st) => ({ ...st, [k]: { loading: true } }))
      p.then(
        (profiles) => live && setStates((st) => ({ ...st, [k]: { loading: false, profiles } })),
        (e: Error) => live && setStates((st) => ({ ...st, [k]: { loading: false, error: e.message } })),
      )
    }
    return () => {
      live = false
    }
  }, [keys, gen])

  const bySource = useMemo(
    () => sources.map((s) => ({ source: s, state: canList(s) ? (states[cacheKey(s)] ?? { loading: true }) : undefined })),
    [sources, states],
  )
  const reload = () => {
    for (const s of usable) cache.delete(cacheKey(s))
    setGen((g) => g + 1)
  }
  return { bySource, reload }
}
