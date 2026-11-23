import { useCallback, useEffect, useState } from 'react'
import { api, type Candidate, type Service, type Status, type StatusResponse } from './api'
import Logs from './Logs'

type Tab = 'queue' | 'active' | 'done' | 'rejected' | 'all' | 'logs' | 'config'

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
  { id: 'config', label: 'Config', hint: 'Effective configuration (secrets hidden).' },
]

const fmtSize = (b: number) => (b > 0 ? `${(b / 1024 ** 3).toFixed(2)} GB` : '—')
const fmtTime = (s?: string) => (s && !s.startsWith('0001') ? new Date(s).toLocaleString() : '—')

function relative(s: string) {
  const diff = new Date(s).getTime() - Date.now()
  if (diff <= 0) return 'due'
  const m = Math.round(diff / 60000)
  return m < 60 ? `in ${m}m` : `in ${Math.floor(m / 60)}h ${m % 60}m`
}

function when(c: Candidate) {
  switch (c.status) {
    case 'held':
      return relative(c.holdUntil)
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

function Services({ title, items }: { title: string; items?: Service[] | null }) {
  if (!items?.length) return null
  return (
    <div className="instances">
      <h2>{title}</h2>
      {items.map((i) => (
        <div key={i.name} title={i.error ?? 'connected'}>
          <span className={`dot ${i.ok ? 'ok' : 'bad'}`} /> {i.name}{' '}
          <small>
            {i.kind}
            {i.mode ? ` · ${i.mode}` : ''}
          </small>
          {i.dryRun && <span className="tag">dry run</span>}
        </div>
      ))}
    </div>
  )
}

export default function App() {
  const [tab, setTab] = useState<Tab>(() => (location.hash.slice(1) as Tab) || 'queue')
  const [status, setStatus] = useState<StatusResponse>()
  const [rows, setRows] = useState<Candidate[]>([])
  const [config, setConfig] = useState<unknown>()
  const [error, setError] = useState<string>()
  const current = tabs.find((t) => t.id === tab)!

  const load = useCallback(async () => {
    try {
      setError(undefined)
      setStatus(await api.status())
      if (tab === 'config') setConfig(await api.config())
      else if (tab !== 'logs') setRows(await api.candidates(tabs.find((t) => t.id === tab)?.statuses))
    } catch (e) {
      setError((e as Error).message)
    }
  }, [tab])

  useEffect(() => {
    location.hash = tab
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

  const count = (t: (typeof tabs)[number]) =>
    t.statuses && t.id !== 'rejected' ? t.statuses.reduce((n, s) => n + (status?.counts[s] ?? 0), 0) : 0

  return (
    <div className="layout">
      <aside>
        <h1>
          <img src="/logo.svg" alt="" />
          <span>
            improve<span className="arr">arr</span>
          </span>
        </h1>
        <nav>
          {tabs.map((t) => (
            <button key={t.id} className={tab === t.id ? 'active' : ''} onClick={() => setTab(t.id)}>
              {t.label}
              {count(t) ? <span className="badge">{count(t)}</span> : null}
            </button>
          ))}
        </nav>
        <Services title="Apps" items={status?.instances} />
        <Services title="Download clients" items={status?.downloadClients} />
        <footer>{status?.version}</footer>
      </aside>

      <main>
        {dryRun.size > 0 && (
          <div className="dryrun">
            <strong>Dry run</strong> is on for {[...dryRun].join(', ')}: releases are evaluated and held, but nothing
            is downloaded, pushed or imported automatically. Each held release shows what would happen.{' '}
            <em>Grab now</em> and <em>Import now</em> still work, so you can test single releases for real. Set{' '}
            <code>dry_run: false</code> and restart to go live.
          </div>
        )}
        <p className="hint">{current.hint}</p>
        {error && <div className="error">{error}</div>}
        {tab === 'logs' ? (
          <Logs />
        ) : tab === 'config' ? (
          <pre className="config">{JSON.stringify(config, null, 2)}</pre>
        ) : rows.length === 0 ? (
          <p className="empty">Nothing here yet.</p>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Media</th>
                <th>Release</th>
                <th>Quality</th>
                <th>Score</th>
                <th>Current</th>
                <th>When</th>
                <th>Status</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.map((c) => (
                <tr key={c.id}>
                  <td>
                    <strong>{c.mediaTitle || '—'}</strong> {c.itemLabel}
                    <div className="sub">{c.instance}</div>
                  </td>
                  <td className="title">
                    {c.title}
                    <div className="sub">
                      {c.indexer || '—'} · {c.source} · {c.protocol} · {fmtSize(c.size)}
                    </div>
                  </td>
                  <td>{c.quality}</td>
                  <td>{c.formatScore}</td>
                  <td>{c.current || '—'}</td>
                  <td>{when(c)}</td>
                  <td>
                    <span className={`status ${c.status}`}>{c.status}</span>
                    {c.manual && <span className="tag manual" title="Forced with Grab now / Import now">manual</span>} {c.reason}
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
                      <button className="danger" onClick={() => act(() => api.reject(c.id))} title="Drop (and delete the download)">
                        Reject
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </main>
    </div>
  )
}
