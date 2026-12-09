import { Fragment, useCallback, useEffect, useRef, useState, type CSSProperties } from 'react'
import { api, apiURL, login, type Candidate, type CandidatePage, type Service, type Status, type StatusResponse, type SyncStatus, type UpdateInfo } from './api'
import Filters, { defaultFilter, isDefaultFilter, type ReleaseFilter } from './Filters'
import Logs from './Logs'
import { Tooltip } from './Tooltip'
import Settings from './settings/Settings'

type Tab = 'queue' | 'active' | 'done' | 'rejected' | 'all' | 'logs' | 'settings'

// Every status a release can have, for the All releases tab's status filter.
const allStatuses: Status[] = [
  'held', 'downloading', 'downloaded', 'importing', 'imported', 'pushed', 'rejected', 'superseded', 'expired', 'failed',
]

// Tabs that list releases the *arr matched to nothing (they are only ever rejected).
const unmatchedTabs: Tab[] = ['rejected', 'all']

const tabs: { id: Tab; label: string; statuses?: Status[]; hint: string }[] = [
  { id: 'queue', label: 'Queue', statuses: ['held'], hint: 'Qualifying upgrades waiting for their delay or schedule.' },
  {
    id: 'active',
    label: 'Active',
    statuses: ['downloading', 'downloaded', 'importing'],
    hint: 'Downloading in improvearr’s category, or waiting to be imported.',
  },
  { id: 'done', label: 'Upgraded', statuses: ['imported', 'pushed'], hint: 'Imported (or pushed) upgrades.' },
  {
    id: 'rejected',
    label: 'Rejected',
    statuses: ['rejected', 'failed', 'expired'],
    hint: 'Releases that did not qualify, failed, or expired.',
  },
  { id: 'all', label: 'All releases', hint: 'Every release improvearr has seen.' },
  {
    id: 'logs',
    label: 'Logs',
    hint: 'Live activity log: queued releases, downloads, imports, upgrades, Prowlarr polls and errors.',
  },
  {
    id: 'settings',
    label: 'Settings',
    hint: 'Changes are saved to the config file and applied right away, unless marked as needing a restart.',
  },
]

const fmtSize = (b: number) => (b > 0 ? `${(b / 1024 ** 3).toFixed(2)} GB` : '—')

// Custom format scores: a + before positive values, so they read as a score at a glance.
const signed = (n: number) => (n > 0 ? `+${n}` : `${n}`)

// The server labels the existing file "Quality (score)", e.g. "WEBDL-1080p (35), HDTV-720p (0)".
const signScores = (s: string) => s.replace(/\((\d+)\)/g, (m, n) => (+n > 0 ? `(+${n})` : m))
// The release's current file(s): one "Quality (score)" per episode, so a season pack repeats the same
// entry many times. Identical entries collapse into one with a count; the full list opens as a tip
// (hover, tap or focus) when anything was collapsed.
function Current({ label }: { label: string }) {
  if (!label) return <>—</>
  const all = signScores(label).split(', ')
  const counts = new Map<string, number>()
  for (const q of all) counts.set(q, (counts.get(q) ?? 0) + 1)
  const list = [...counts].map(([q, n]) => (
    <span key={q} className="cur">
      {q}
      {n > 1 && <span className="cur-n"> ×{n}</span>}
    </span>
  ))
  if (counts.size === all.length) return <span className="cur-list">{list}</span>
  return (
    <Tooltip className="cur-list collapsed" tip={<span className="service-tip">{all.join('\n')}</span>}>
      {list}
    </Tooltip>
  )
}
const fmtTime = (s?: string) => (s && !s.startsWith('0001') ? new Date(s).toLocaleString() : '—')

function relative(s: string) {
  const diff = new Date(s).getTime() - Date.now()
  if (diff <= 0) return 'due'
  const m = Math.round(diff / 60000)
  return m < 60 ? `in ${m}m` : `in ${Math.floor(m / 60)}h ${m % 60}m`
}

// Hover text for a hold timer the delay_factor rule scaled, e.g. "Delay factor: 0.5".
const factorHint = (c: Candidate) => (c.delayFactor ? `Delay factor: ${c.delayFactor}` : undefined)

// When a hold's delay started: its group's timer starts with the first release
// that didn't skip the delay (see GroupHead), a lone release's with itself.
const delayStart = (rows: Candidate[]) => {
  const timed = rows.filter((c) => !c.skipDelay)
  return Math.min(...(timed.length ? timed : rows).map((c) => new Date(c.firstSeen).getTime()))
}

// A hold's countdown; hover, tap or focus shows when its delay started.
function HoldTime({ due, start, factor }: { due: string; start: number; factor?: string }) {
  const tip = [`Delay started: ${new Date(start).toLocaleString()}`, factor].filter(Boolean).join('\n')
  return (
    <Tooltip className="when-tip" tip={<span className="service-tip">{tip}</span>}>
      {relative(due)}
    </Tooltip>
  )
}

// start: the delay start of the release's group, when it's drawn in one.
function when(c: Candidate, start?: number) {
  switch (c.status) {
    case 'held':
      // A proper/repack that skips the delay has no delay of its own to have started.
      if (c.skipDelay) return <span title={factorHint(c)}>{relative(c.holdUntil)}</span>
      return <HoldTime due={c.holdUntil} start={start ?? delayStart([c])} factor={factorHint(c)} />
    case 'downloading':
      return (
        <div className="progress" title={`${Math.round(c.progress * 100)}%`}>
          <div style={{ width: `${Math.round(c.progress * 100)}%` }} />
        </div>
      )
    case 'downloaded':
    case 'importing':
      return `since ${new Date(c.stageAt).toLocaleTimeString()}`
    default:
      return fmtTime(c.decidedAt)
  }
}

// Held and in-flight releases that share an item (a season pack and episodes
// from it, say) share one delay timer on the backend (the group key). When it
// runs out the best of them is grabbed first; releases it covers are
// superseded, and the rest are grabbed too unless they share an item with one
// already on its way. The queue draws each such group inside a colored outline.
// Muted hues that sit with the theme. No reds or oranges: those mean trouble elsewhere in the UI.
const groupColors = ['#7d9cc9', '#9a8cc9', '#74b08a', '#6fa8c4', '#ad92b8', '#86ad7e']

interface Group {
  key: string
  rows: Candidate[] // the picks first; with a filter, also the releases it hides (filteredOut)
  picks: ReadonlySet<number> // ids of the releases expected to be grabbed
  color: string
}

// The releases of a group that win at least one episode: each episode goes to
// the best release covering it, as the engine shares a group's episodes out.
// The engine also checks that a release is still an upgrade for the episodes
// it wins (and a pack's share of them), so this is a preview of its choice.
function pickIds(sorted: Candidate[]): Set<number> {
  const owner = new Map<number, number>()
  for (const c of sorted) for (const id of c.itemIds ?? []) if (!owner.has(id)) owner.set(id, c.id)
  const picks = new Set(owner.values())
  if (picks.size === 0 && sorted.length) picks.add(sorted[0].id)
  return picks
}

// The order the engine tries a group's releases in (store.Held). On a tie, the release covering more items wins.
const byPick = (a: Candidate, b: Candidate) =>
  b.qualityRank - a.qualityRank ||
  b.formatScore - a.formatScore ||
  b.revision - a.revision ||
  (b.itemIds?.length ?? 0) - (a.itemIds?.length ?? 0) ||
  a.firstSeen.localeCompare(b.firstSeen)

function groupRows(rows: Candidate[]): Group[] {
  const byKey = new Map<string, Candidate[]>()
  for (const c of rows) {
    const key = c.groupKey || `#${c.id}`
    byKey.set(key, [...(byKey.get(key) ?? []), c])
  }
  // Colors go by age: the oldest group on screen gets the palette's first color,
  // the next oldest the second, and so on, cycling once the palette runs out.
  // Candidate ids grow as releases arrive, so a group's lowest id is its age.
  const groups = [...byKey].map(([key, rs]) => ({ key, rows: rs, oldest: Math.min(...rs.map((c) => c.id)) }))
  const rank = new Map(
    groups
      .filter((g) => g.rows.length > 1)
      .sort((a, b) => a.oldest - b.oldest)
      .map((g, i) => [g.key, groupColors[i % groupColors.length]]),
  )
  return groups.map(({ key, rows: rs }) => {
    if (rs.length < 2) return { key, rows: rs, picks: new Set([rs[0].id]), color: '' }
    // Picks come from every release of the group, including any the filters hide.
    const sorted = [...rs].sort(byPick)
    const picks = pickIds(sorted)
    return {
      key,
      rows: [...sorted.filter((c) => picks.has(c.id)), ...sorted.filter((c) => !picks.has(c.id))],
      picks,
      color: rank.get(key)!,
    }
  })
}

function GroupHead({ g, shown }: { g: Group; shown: number }) {
  // Name the group after its widest release: a season pack covers the episodes held with it.
  const first = g.rows.reduce((a, b) => ((b.itemIds?.length ?? 0) > (a.itemIds?.length ?? 0) ? b : a))
  const passthrough = g.key.startsWith('missing:')
  // Propers/repacks that skip the delay are due at once and don't set the shared timer.
  const timed = g.rows.filter((c) => !c.skipDelay)
  const timer = timed.length ? timed : g.rows
  const start = delayStart(g.rows)
  // The engine takes up the group once its earliest hold ends (store.DueGroups), and a
  // release joining the group takes that earliest hold too (store.GroupHoldUntil).
  // Holds can differ within a group (a wait on another release extends just that one),
  // so count down to the earliest, not to the best release's.
  const lead = timer.reduce((a, b) => (new Date(b.holdUntil).getTime() < new Date(a.holdUntil).getTime() ? b : a))
  const due = lead.holdUntil
  const factor = factorHint(lead)
  const end = new Date(due).getTime()
  const elapsed = end > start ? Math.min(1, Math.max(0, (Date.now() - start) / (end - start))) : 1
  return (
    <tr className="group-head">
      <td colSpan={8}>
        <div className="group-bar">
          <span className="group-chip" title={passthrough ? 'Missing item: passed through on the next check' : 'Shared delay timer: these releases share an episode'}>
            <svg viewBox="0 0 16 16" aria-hidden="true">
              <circle cx="8" cy="8" r="6.25" />
              <path d="M8 4.5V8l2.5 1.5" />
            </svg>
          </span>
          <span className="group-name">
            <strong>{first.mediaTitle || '—'}</strong> {first.itemLabel}
            <span className="sub">
              {shown < g.rows.length ? `${shown} of ${g.rows.length}` : g.rows.length} releases
            </span>
          </span>
          <span className="group-due">
            {passthrough ? <span title={factor}>{relative(due)}</span> : <HoldTime due={due} start={start} factor={factor} />}
          </span>
        </div>
        {!passthrough && (
          <div className="group-track" title={`${Math.round(elapsed * 100)}% of the delay elapsed`}>
            <div style={{ width: `${elapsed * 100}%` }} />
          </div>
        )}
      </td>
    </tr>
  )
}

// Sits at the bottom of a group: shows or hides the releases behind the top picks.
function GroupToggle({ open, hidden, onToggle }: { open: boolean; hidden: number; onToggle: () => void }) {
  const label = open ? 'Show only the top picks' : `Show ${hidden} more release${hidden === 1 ? '' : 's'}`
  return (
    <tr className="group-toggle">
      <td colSpan={8}>
        <button type="button" onClick={onToggle} aria-expanded={open} aria-label={label} title={label}>
          <svg viewBox="0 0 16 16" aria-hidden="true" className={open ? 'open' : undefined}>
            <path d="M4 6l4 4 4-4" />
          </svg>
        </button>
      </td>
    </tr>
  )
}

// How long a group's extra rows take to fade out on collapse; matches .cand.extra.leaving in styles.css.
const collapseMs = 110

const Spacer = () => (
  <tbody className="group-gap" aria-hidden="true">
    <tr>
      <td colSpan={8} />
    </tr>
  </tbody>
)

// A duration as "5m", "2h 5m" or "3d 4h"; under a minute is "<1m".
function fmtSpan(ms: number) {
  const m = Math.floor(ms / 60000)
  if (m < 1) return '<1m'
  if (m < 60) return `${m}m`
  const h = Math.floor(m / 60)
  if (h < 24) return `${h}h ${m % 60}m`
  return `${Math.floor(h / 24)}d ${h % 24}h`
}

// Prowlarr's tooltip, e.g. "Last sync: 50m ago - 569 releases, 569 new, 11 queued\nNext sync: 5m".
function syncTooltip(s: SyncStatus) {
  const now = Date.now()
  const since = (t: string) => fmtSpan(now - new Date(t).getTime())
  if (s.running) return `Sync in progress${s.last ? ` (started ${since(s.last)} ago)` : ''}`
  let last = 'never'
  if (s.last) {
    last = `${since(s.last)} ago`
    const r = s.result
    if (r?.error) last += ` - failed: ${r.error}`
    else if (r) last += ` - ${r.releases} releases, ${r.new} new, ${r.queued} queued`
  }
  const left = s.next ? new Date(s.next).getTime() - now : NaN
  const next = isNaN(left) ? '—' : left > 0 ? fmtSpan(left) : 'now'
  return `Last sync: ${last}\nNext sync: ${next}`
}

const installNames: Record<UpdateInfo['install'], string> = { docker: 'Docker', binary: 'Binary', source: 'Source build' }
const channelNames: Record<UpdateInfo['channel'], string> = {
  stable: 'Stable',
  prerelease: 'Pre-release',
  edge: 'Edge',
  dev: 'Development',
}

// The version as the sidebar shows it: "v0.3.0", or the commit for an edge build.
function shortVersion(u: UpdateInfo) {
  if (u.channel === 'edge' && u.commit) return u.commit
  return /^\d/.test(u.version) ? `v${u.version}` : u.version
}

function updateTooltip(u: UpdateInfo) {
  const lines = [`improvearr ${u.version}`, `${channelNames[u.channel]} · ${installNames[u.install]}`]
  if (u.channel === 'dev') lines.push('Development builds are not checked for updates.')
  else if (!u.enabled) lines.push('Update checks are turned off.')
  else {
    if (u.available) {
      lines.push(
        u.channel === 'edge'
          ? `${u.behind} new commit${u.behind === 1 ? '' : 's'} on main (${u.latest})`
          : `Version ${u.latest} is available`,
      )
      if (u.upgrade) lines.push(`To update: ${u.upgrade}`)
    } else if (u.checked) lines.push('Up to date')
    if (u.checked) lines.push(`Checked ${fmtSpan(Date.now() - new Date(u.checked).getTime())} ago`)
    else if (!u.error) lines.push('Checking for updates…')
    if (u.error) lines.push(`Last check failed: ${u.error}`)
  }
  return lines.join('\n')
}

// The sidebar's footer: an update notice when there is one, then the version
// (its tip has the details) and Sign out.
function Footer({ version, update, signOut }: { version?: string; update?: UpdateInfo | null; signOut: boolean }) {
  if (!version) return null
  const u: UpdateInfo = update ?? {
    version,
    channel: 'dev',
    install: 'source',
    enabled: false,
    available: false,
  }
  const state = u.available ? 'outdated' : u.enabled && u.checked && !u.error ? 'current' : 'unknown'
  return (
    <footer>
      {u.available && u.url && (
        <a className="update" href={u.url} target="_blank" rel="noreferrer">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M12 19V5M5 12l7-7 7 7" />
          </svg>
          <span>
            <strong>Update available</strong>
            <small>
              {u.channel === 'edge'
                ? `${u.behind} new commit${u.behind === 1 ? '' : 's'} on edge`
                : `v${u.latest} · see what's new`}
            </small>
          </span>
        </a>
      )}
      <div className="footer-row">
        <Tooltip
          className={`version ${state}`}
          label={`Version ${u.version}`}
          tip={<span className="service-tip">{updateTooltip(u)}</span>}
        >
          <span className="version-num">{shortVersion(u)}</span>
          {/* A pre-release's version already says so (-rc.1). */}
          {(u.channel === 'edge' || u.channel === 'dev') && <span className={`channel ${u.channel}`}>{u.channel}</span>}
        </Tooltip>
        {signOut ? (
          <form method="post" action={apiURL('/logout')}>
            <button type="submit" className="signout">
              Sign out
            </button>
          </form>
        ) : null}
      </div>
    </footer>
  )
}

function Services({ title, items }: { title: string; items?: Service[] | null }) {
  if (!items?.length) return null
  return (
    <div className="instances">
      <h2>{title}</h2>
      {items.map((i) => (
        <Tooltip
          key={i.name}
          className="service"
          tip={<span className="service-tip">{i.error ?? (i.sync ? syncTooltip(i.sync) : 'connected')}</span>}
        >
          <span className={`dot ${i.ok ? 'ok' : 'bad'}`} /> {i.name}{' '}
          <small>
            {i.kind}
            {i.mode ? ` · ${i.mode}` : ''}
          </small>
          {i.dryRun && <span className="tag">dry run</span>}
        </Tooltip>
      ))}
    </div>
  )
}

// Releases per page on the list tabs, remembered per browser.
const pageSizes = [25, 50, 100, 200]
const pageSizeKey = 'improvearr.pageSize'
function savedPageSize() {
  try {
    const n = Number(localStorage.getItem(pageSizeKey))
    if (pageSizes.includes(n)) return n
  } catch {
    // Storage blocked: use the default.
  }
  return 50
}

function Pager({
  page,
  size,
  total,
  unit,
  onPage,
  onSize,
}: {
  page: number
  size: number
  total: number
  unit: string
  onPage: (p: number) => void
  onSize: (n: number) => void
}) {
  const pages = Math.max(1, Math.ceil(total / size))
  const from = total ? (page - 1) * size + 1 : 0
  const to = Math.min(total, page * size)
  return (
    <div className="pager" role="navigation" aria-label="Pages">
      <span className="pager-range">
        {from}–{to} of {total} {unit}
      </span>
      <span className="pager-pages">
        <button onClick={() => onPage(1)} disabled={page <= 1} aria-label="First page" title="First page">
          «
        </button>
        <button onClick={() => onPage(page - 1)} disabled={page <= 1} aria-label="Previous page" title="Previous page">
          ‹
        </button>
        <span>
          Page {page} of {pages}
        </span>
        <button onClick={() => onPage(page + 1)} disabled={page >= pages} aria-label="Next page" title="Next page">
          ›
        </button>
        <button onClick={() => onPage(pages)} disabled={page >= pages} aria-label="Last page" title="Last page">
          »
        </button>
      </span>
      <label className="pager-size">
        Per page{' '}
        <select value={size} onChange={(e) => onSize(Number(e.target.value))}>
          {pageSizes.map((n) => (
            <option key={n} value={n}>
              {n}
            </option>
          ))}
        </select>
      </label>
    </div>
  )
}

// React 18 has no typed `inert` prop; it blocks keyboard focus where pointer-events: none can't.
const inert = { inert: '' } as object

export default function App() {
  const [tab, setTabState] = useState<Tab>(() => {
    const h = location.hash.slice(1).split('/')[0] as Tab
    return tabs.some((t) => t.id === h) ? h : 'queue'
  })
  // Leaving Settings with unsaved changes asks first.
  const settingsDirty = useRef(false)
  const onDirtyChange = useCallback((d: boolean) => {
    settingsDirty.current = d
  }, [])
  const setTab = (t: Tab) => {
    if (t === tab) return
    if (settingsDirty.current && !confirm('Leave Settings? Your unsaved changes will be lost.')) return
    settingsDirty.current = false
    setTabState(t)
    setPage(1)
    // The status filter's choices differ per tab; the rest carry over.
    setFilterState((f) => ({ ...f, status: '' }))
  }
  const [filter, setFilterState] = useState<ReleaseFilter>(defaultFilter)
  const setFilter = (f: ReleaseFilter) => {
    setFilterState(f)
    setPage(1)
  }
  const [status, setStatus] = useState<StatusResponse>()
  const [page, setPage] = useState(1)
  const [pageSize, setPageSizeState] = useState(savedPageSize)
  const setPageSize = (n: number) => {
    // Stay on the page that holds the first entry shown now.
    setPage(Math.floor(((page - 1) * pageSize) / n) + 1)
    setPageSizeState(n)
    try {
      localStorage.setItem(pageSizeKey, String(n))
    } catch {
      // Storage blocked: the choice lasts until reload.
    }
  }
  // Rows are tagged with the tab and page they were fetched for. While a newly opened tab or
  // page loads, the previous list stays up, dimmed and inert, laid out as the tab it came from.
  const view = `${tab}:${page}:${pageSize}:${JSON.stringify(filter)}`
  const [data, setData] = useState<{ tab: Tab; view: string } & CandidatePage>()
  const rows = data?.rows
  const rowsTab = data?.tab ?? tab
  const stale = data !== undefined && data.view !== view
  const viewRef = useRef(view)
  viewRef.current = view
  const [error, setError] = useState<string>()
  const [menuOpen, setMenuOpen] = useState(false)
  // Queue groups start collapsed to their top pick; these are the ones opened.
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set())
  // Groups playing their collapse animation: the extra rows stay mounted until it ends.
  const [collapsing, setCollapsing] = useState<ReadonlySet<string>>(new Set())
  const collapseTimers = useRef(new Map<string, number>())
  useEffect(() => () => collapseTimers.current.forEach((t) => clearTimeout(t)), [])
  const toggleGroup = (key: string) => {
    const edit = (set: typeof setExpanded, add: boolean) =>
      set((prev) => {
        const next = new Set(prev)
        if (add) next.add(key)
        else next.delete(key)
        return next
      })
    const timer = collapseTimers.current.get(key)
    if (timer !== undefined) {
      // Reopened mid-collapse: keep the rows.
      clearTimeout(timer)
      collapseTimers.current.delete(key)
      edit(setCollapsing, false)
    } else if (!expanded.has(key)) {
      edit(setExpanded, true)
    } else if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      edit(setExpanded, false)
    } else {
      edit(setCollapsing, true)
      collapseTimers.current.set(
        key,
        window.setTimeout(() => {
          collapseTimers.current.delete(key)
          edit(setCollapsing, false)
          edit(setExpanded, false)
        }, collapseMs),
      )
    }
  }
  const current = tabs.find((t) => t.id === tab)!

  const load = useCallback(async () => {
    try {
      setError(undefined)
      const [st, cands] = await Promise.all([
        api.status(),
        tab !== 'settings' && tab !== 'logs'
          ? api.candidates({
              statuses: filter.status ? [filter.status] : tabs.find((t) => t.id === tab)?.statuses,
              limit: pageSize,
              offset: (page - 1) * pageSize,
              // The queue pages by entry, so a group's releases stay on one page.
              grouped: tab === 'queue',
              q: filter.q,
              instance: filter.instance,
              protocol: filter.protocol,
              unmatched: unmatchedTabs.includes(tab) ? filter.unmatched : '',
            })
          : undefined,
      ])
      setStatus(st)
      // A response for a tab or page we've since left (slow request, or a poll in flight) is dropped.
      if (viewRef.current !== view) return
      if (cands) {
        // The list shrank under the current page (releases moved on): go to the last page left.
        const last = Math.max(1, Math.ceil(cands.total / pageSize))
        if (page > last) setPage(last)
        setData({ tab, view, ...cands })
      }
    } catch (e) {
      if (viewRef.current === view) setError((e as Error).message)
    }
  }, [tab, page, pageSize, view, filter])

  useEffect(() => {
    // Settings keeps its own sub-tab in the hash (#settings/rules).
    if (location.hash.slice(1).split('/')[0] !== tab) location.hash = tab
    load()
    const t = setInterval(load, 10000)
    return () => clearInterval(t)
  }, [tab, load])

  const act = async (fn: () => Promise<unknown>) => {
    try {
      await fn()
    } catch (e) {
      setError((e as Error).message)
    }
    load()
  }

  const dryRun = new Set(status?.instances?.filter((i) => i.dryRun).map((i) => i.name))

  // In dry run, a manual action is the only thing that really changes anything: confirm it.
  const force = (c: Candidate, what: string) => {
    if (dryRun.has(c.instance) && !confirm(`Dry run is on, but this will really ${what}:\n\n${c.title}\n\nContinue?`)) return
    act(() => api.force(c.id))
  }

  // On the Upgraded tab the release has already replaced what was there, so the old file is "Previous".
  const currentLabel = rowsTab === 'done' ? 'Previous' : 'Current'

  // start: the delay start of the group the release is drawn in.
  const row = (c: Candidate, pick = false, extra?: string, start?: number) => (
    <tr key={c.id} className={extra ? `cand ${extra}` : 'cand'}>
      <td className="media" data-label="Media">
        <strong>{c.mediaTitle || '—'}</strong> {c.itemLabel}
        <div className="sub">{c.instance}</div>
      </td>
      <td className="title">
        <span className="rel">{c.title}</span>
        <div className="sub">
          {c.indexer || '—'} · {c.source} · {c.protocol} · {fmtSize(c.size)}
          <span className="m-only"> · {c.instance}</span>
        </div>
      </td>
      <td className="quality" data-label="Quality">
        {c.quality} ({signed(c.formatScore)})
      </td>
      <td className="current" data-label={currentLabel}>
        <Current label={c.current} />
      </td>
      <td className="when" data-label="When">{when(c, start)}</td>
      <td className="st" data-label="Status">
        <span className={`status ${c.status}`}>{c.status}</span>
        {pick && (
          <span className="tag pick" title="Expected to be grabbed when the shared timer runs out: the best release for at least one of its episodes">
            top pick
          </span>
        )}
        {c.manual && <span className="tag manual" title="Forced with Grab now / Import now">manual</span>}
        {c.ownedLabel && (
          <span className="tag owned" title="Better releases held with it won its other episodes; only these are imported">
            only {c.ownedLabel}
          </span>
        )}{' '}
        {c.reason}
      </td>
      <td className="actions">
        {c.status === 'held' && (
          <button
            onClick={() => force(c, 'grab this release')}
            title="Grab now, skipping the delay and schedule"
          >
            Grab now
          </button>
        )}
        {c.status === 'downloaded' && (
          <button
            onClick={() => force(c, 'import this release and replace the existing file')}
            title="Import now, skipping the schedule and playback check"
          >
            Import now
          </button>
        )}
        {['held', 'downloading', 'downloaded'].includes(c.status) && (
          <button className="danger" onClick={() => act(() => api.reject(c.id))} title="Drop the release (the download is deleted only if Reject action is set to delete)">
            Reject
          </button>
        )}
      </td>
    </tr>
  )

  const hidingUnmatched = unmatchedTabs.includes(rowsTab) && filter.unmatched === 'exclude'
  // The Not in library choice counts only on the tabs that offer it.
  const filtered = !isDefaultFilter(
    unmatchedTabs.includes(rowsTab) ? filter : { ...filter, unmatched: defaultFilter.unmatched },
  )
  const emptyText = filtered
    ? 'No releases match the filters.'
    : hidingUnmatched
      ? 'Nothing here yet. Releases that match nothing in the library are hidden: set Not in library to Show to see them.'
      : 'Nothing here yet.'

  // The queue counts entries as it shows them: each group of releases once.
  const count = (t: (typeof tabs)[number]) =>
    t.id === 'queue' && status?.queued !== undefined
      ? status.queued
      : t.statuses && t.id !== 'rejected'
        ? t.statuses.reduce((n, s) => n + (status?.counts[s] ?? 0), 0)
        : 0

  return (
    <div className="layout">
      <aside className={menuOpen ? 'open' : ''}>
        <div className="brand">
          <h1>
            <a
              href="#queue"
              title="Go to the queue"
              onClick={(e) => {
                e.preventDefault()
                setTab('queue')
                setMenuOpen(false)
              }}
            >
              <img src="logo.svg" alt="" />
              <span>
                improve<span className="arr">arr</span>
              </span>
            </a>
          </h1>
          <button
            className="menu-toggle"
            aria-label={menuOpen ? 'Close menu' : 'Open menu'}
            aria-expanded={menuOpen}
            aria-controls="nav"
            onClick={() => setMenuOpen((o) => !o)}
          >
            <svg viewBox="0 0 24 24" aria-hidden="true">
              {menuOpen ? <path d="M6 6l12 12M18 6L6 18" /> : <path d="M4 7h16M4 12h16M4 17h16" />}
            </svg>
          </button>
        </div>
        <nav id="nav">
          {tabs.map((t) => (
            <button
              key={t.id}
              className={tab === t.id ? 'active' : ''}
              onClick={() => {
                // On mobile the collapsed menu shows only the current page: tapping it opens the menu.
                if (tab === t.id && !menuOpen) setMenuOpen(true)
                else {
                  setTab(t.id)
                  setMenuOpen(false)
                }
              }}
            >
              {t.label}
              {count(t) ? <span className="badge">{count(t)}</span> : null}
            </button>
          ))}
        </nav>
        <div className="services">
          <Services title="Apps" items={status?.instances} />
          <Services title="Download clients" items={status?.downloadClients} />
          <Services title="Monitoring" items={status?.monitoring} />
        </div>
        <Footer version={status?.version} update={status?.update} signOut={!!login} />
      </aside>

      <main>
        {dryRun.size > 0 && (
          <div className="dryrun">
            <strong>Dry run</strong> is on for {[...dryRun].join(', ')}: releases are evaluated and held, but nothing
            is downloaded, pushed or imported automatically. Each held release shows what would happen.{' '}
            <em>Grab now</em> and <em>Import now</em> still work, so you can test single releases for real. Turn dry
            run off in <em>Settings → General</em> (or per instance) to go live.
          </div>
        )}
        <p className="hint">{current.hint}</p>
        {error && <div className="error">{error}</div>}
        {tab === 'logs' ? (
          <Logs />
        ) : tab === 'settings' ? (
          <Settings onDirtyChange={onDirtyChange} onSaved={load} />
        ) : (
          <>
            <Filters
              value={filter}
              onChange={setFilter}
              // Releases belong to Sonarr and Radarr instances; the sidebar's Apps list also has Prowlarr.
              instances={status?.instances?.filter((i) => i.kind === 'sonarr' || i.kind === 'radarr').map((i) => i.name) ?? []}
              statuses={current.statuses ?? allStatuses}
              unmatched={unmatchedTabs.includes(tab)}
            />
            {!rows ? (
              <p className="empty">Loading…</p>
            ) : rows.length === 0 ? (
              <p className={stale ? 'empty stale' : 'empty'}>{emptyText}</p>
            ) : (
              <>
                <table className={stale ? 'stale' : undefined} aria-busy={stale || undefined} {...(stale && inert)}>
                  <thead>
                    <tr>
                      <th>Media</th>
                      <th>Release</th>
                      <th>Quality</th>
                      <th>{currentLabel}</th>
                      <th>When</th>
                      <th>Status</th>
                      <th />
                    </tr>
                  </thead>
                  {rowsTab === 'queue' ? (
                    groupRows(rows).map((g, i, all) => {
                      if (!g.color) return <tbody key={g.key}>{row(g.rows[0])}</tbody>
                      // With filters on, only the matching releases show. Collapsed, a group shows its
                      // picks that match, or else its first matching release (without the top pick tag).
                      const shown = g.rows.filter((c) => !c.filteredOut)
                      const head = Math.max(1, shown.filter((c) => g.picks.has(c.id)).length)
                      const open = expanded.has(g.key)
                      const start = delayStart(g.rows)
                      return (
                        <Fragment key={g.key}>
                          {i > 0 && !all[i - 1].color && <Spacer />}
                          <tbody className="group" style={{ '--group': g.color } as CSSProperties}>
                            <GroupHead g={g} shown={shown.length} />
                            {(open ? shown : shown.slice(0, head)).map((c, j) =>
                              row(c, g.picks.has(c.id), j < head ? undefined : collapsing.has(g.key) ? 'extra leaving' : 'extra', start),
                            )}
                            {shown.length > head && (
                              <GroupToggle
                                open={open && !collapsing.has(g.key)}
                                hidden={shown.length - head}
                                onToggle={() => toggleGroup(g.key)}
                              />
                            )}
                          </tbody>
                          {i < all.length - 1 && <Spacer />}
                        </Fragment>
                      )
                    })
                  ) : (
                    <tbody>{rows.map((c) => row(c))}</tbody>
                  )}
                </table>
                {data && (
                  <Pager
                    page={page}
                    size={pageSize}
                    total={data.total}
                    unit={rowsTab === 'queue' ? 'entries' : 'releases'}
                    onPage={(p) => {
                      setPage(p)
                      window.scrollTo(0, 0)
                    }}
                    onSize={setPageSize}
                  />
                )}
              </>
            )}
          </>
        )}
      </main>
    </div>
  )
}
