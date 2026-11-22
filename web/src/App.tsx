import { useCallback, useEffect, useState } from 'react'
import { api, type Candidate, type Status, type StatusResponse } from './api'

type Tab = 'queue' | 'history' | 'rejected' | 'all' | 'config'

const tabs: { id: Tab; label: string; status?: Status }[] = [
  { id: 'queue', label: 'Queue', status: 'held' },
  { id: 'history', label: 'Pushed', status: 'pushed' },
  { id: 'rejected', label: 'Rejected', status: 'rejected' },
  { id: 'all', label: 'All releases' },
  { id: 'config', label: 'Config' },
]

const fmtSize = (b: number) => (b > 0 ? `${(b / 1024 ** 3).toFixed(2)} GB` : '—')
const fmtTime = (s?: string) => (s && !s.startsWith('0001') ? new Date(s).toLocaleString() : '—')

function relative(s: string) {
  const diff = new Date(s).getTime() - Date.now()
  if (diff <= 0) return 'due'
  const m = Math.round(diff / 60000)
  return m < 60 ? `in ${m}m` : `in ${Math.floor(m / 60)}h ${m % 60}m`
}

export default function App() {
  const [tab, setTab] = useState<Tab>(() => (location.hash.slice(1) as Tab) || 'queue')
  const [status, setStatus] = useState<StatusResponse>()
  const [rows, setRows] = useState<Candidate[]>([])
  const [config, setConfig] = useState<unknown>()
  const [error, setError] = useState<string>()

  const load = useCallback(async () => {
    try {
      setError(undefined)
      setStatus(await api.status())
      if (tab === 'config') setConfig(await api.config())
      else setRows(await api.candidates(tabs.find((t) => t.id === tab)?.status))
    } catch (e) {
      setError((e as Error).message)
    }
  }, [tab])

  useEffect(() => {
    location.hash = tab
    load()
    const t = setInterval(load, 15000)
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

  return (
    <div className="layout">
      <aside>
        <h1>improvearr</h1>
        <nav>
          {tabs.map((t) => (
            <button key={t.id} className={tab === t.id ? 'active' : ''} onClick={() => setTab(t.id)}>
              {t.label}
              {t.status && status?.counts[t.status] ? <span className="badge">{status.counts[t.status]}</span> : null}
            </button>
          ))}
        </nav>
        <div className="instances">
          {status?.instances?.map((i) => (
            <div key={i.name} title={i.error ?? 'connected'}>
              <span className={`dot ${i.ok ? 'ok' : 'bad'}`} /> {i.name} <small>{i.kind}</small>
            </div>
          ))}
        </div>
        <footer>{status?.version}</footer>
      </aside>

      <main>
        {error && <div className="error">{error}</div>}
        {tab === 'config' ? (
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
                <th>{tab === 'queue' ? 'Push' : 'Decided'}</th>
                <th>Reason</th>
                {tab === 'queue' && <th />}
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
                      {c.indexer} · {c.source} · {fmtSize(c.size)}
                    </div>
                  </td>
                  <td>{c.quality}</td>
                  <td>{c.formatScore}</td>
                  <td>{c.current || '—'}</td>
                  <td>{tab === 'queue' ? relative(c.holdUntil) : fmtTime(c.decidedAt)}</td>
                  <td>
                    {tab === 'all' && <span className={`status ${c.status}`}>{c.status}</span>} {c.reason}
                  </td>
                  {tab === 'queue' && (
                    <td className="actions">
                      <button onClick={() => act(() => api.push(c.id))} title="Push now, bypassing delay/schedule/playback">
                        Push
                      </button>
                      <button className="danger" onClick={() => act(() => api.reject(c.id))}>
                        Reject
                      </button>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </main>
    </div>
  )
}
