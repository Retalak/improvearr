import { useEffect, useState } from 'react'
import type { Status, UnmatchedFilter } from './api'

// What the release lists can be narrowed to. Everything but status carries over between tabs.
export interface ReleaseFilter {
  q: string // words that must all appear in the title, media, indexer, source or reason
  instance: string // '' = every app
  protocol: string // '' = both
  status: Status | '' // '' = every status the tab shows
  unmatched: UnmatchedFilter
}

// Releases that match nothing in an *arr's library are hidden until asked for.
export const defaultFilter: ReleaseFilter = { q: '', instance: '', protocol: '', status: '', unmatched: 'exclude' }

export const isDefaultFilter = (f: ReleaseFilter) =>
  (Object.keys(defaultFilter) as (keyof ReleaseFilter)[]).every((k) => f[k] === defaultFilter[k])

export default function Filters({
  value,
  onChange,
  instances,
  statuses,
  unmatched,
}: {
  value: ReleaseFilter
  onChange: (f: ReleaseFilter) => void
  instances: string[]
  statuses: Status[] // the tab's statuses; a status filter is offered when there are several
  unmatched: boolean // whether the tab can hold releases that matched nothing
}) {
  const set = (patch: Partial<ReleaseFilter>) => onChange({ ...value, ...patch })
  // The box updates at once; the search runs once typing pauses.
  const [q, setQ] = useState(value.q)
  useEffect(() => setQ(value.q), [value.q])
  useEffect(() => {
    if (q === value.q) return
    const t = setTimeout(() => set({ q }), 300)
    return () => clearTimeout(t)
  })

  return (
    <div className="filters" role="search">
      <input
        type="search"
        placeholder="Search title, media, indexer, reason…"
        aria-label="Search releases"
        value={q}
        onChange={(e) => setQ(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') set({ q })
        }}
      />
      {instances.length > 1 && (
        <select aria-label="App" value={value.instance} onChange={(e) => set({ instance: e.target.value })}>
          <option value="">All apps</option>
          {instances.map((n) => (
            <option key={n} value={n}>
              {n}
            </option>
          ))}
        </select>
      )}
      <select aria-label="Protocol" value={value.protocol} onChange={(e) => set({ protocol: e.target.value })}>
        <option value="">Any protocol</option>
        <option value="torrent">Torrent</option>
        <option value="usenet">Usenet</option>
      </select>
      {statuses.length > 1 && (
        <select aria-label="Status" value={value.status} onChange={(e) => set({ status: e.target.value as Status | '' })}>
          <option value="">Any status</option>
          {statuses.map((s) => (
            <option key={s} value={s}>
              {s}
            </option>
          ))}
        </select>
      )}
      {unmatched && (
        <label
          className="filter-label"
          title="Releases rejected because they do not match anything in a Sonarr or Radarr library"
        >
          Not in library
          <select value={value.unmatched} onChange={(e) => set({ unmatched: e.target.value as UnmatchedFilter })}>
            <option value="exclude">Hide</option>
            <option value="">Show</option>
            <option value="only">Only these</option>
          </select>
        </label>
      )}
      {!isDefaultFilter(value) || q !== value.q ? (
        <button
          type="button"
          className="filter-clear"
          onClick={() => {
            setQ('')
            onChange({ ...defaultFilter })
          }}
        >
          Clear filters
        </button>
      ) : null}
    </div>
  )
}
