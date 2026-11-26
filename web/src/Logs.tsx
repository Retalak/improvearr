import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { apiURL, getApiKey, type LogCategory, type LogEntry } from './api'

const categories: { id: LogCategory; label: string }[] = [
  { id: 'QUEUED', label: 'Queued' },
  { id: 'ACTIVE', label: 'Active' },
  { id: 'UPGRADED', label: 'Upgraded' },
  { id: 'RSS', label: 'RSS' },
  { id: 'ERROR', label: 'Errors' },
  { id: 'INFO', label: 'Info' },
]

const MAX = 2000 // entries kept in the browser

type Conn = 'connecting' | 'live' | 'reconnecting'

export default function Logs() {
  const [entries, setEntries] = useState<LogEntry[]>([])
  const [conn, setConn] = useState<Conn>('connecting')
  const [shown, setShown] = useState<Set<LogCategory>>(() => new Set(categories.map((c) => c.id)))
  const [query, setQuery] = useState('')
  const [follow, setFollow] = useState(true)
  const box = useRef<HTMLDivElement>(null)

  useEffect(() => {
    // EventSource cannot send headers, so the API key goes in the query string.
    const es = new EventSource(apiURL(`/api/v1/logs/stream?lines=${MAX}&apikey=${encodeURIComponent(getApiKey())}`))
    es.addEventListener('reset', (ev) => {
      setEntries(JSON.parse((ev as MessageEvent).data) ?? [])
      setConn('live')
    })
    es.addEventListener('entry', (ev) => {
      const e = JSON.parse((ev as MessageEvent).data) as LogEntry
      setEntries((prev) => (prev.length >= MAX ? [...prev.slice(prev.length - MAX + 1), e] : [...prev, e]))
    })
    es.onerror = () => setConn('reconnecting') // EventSource retries by itself; "reset" resends the backlog
    return () => es.close()
  }, [])

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase()
    return entries.filter((e) => shown.has(e.category) && (!q || e.message.toLowerCase().includes(q)))
  }, [entries, shown, query])

  // Stay pinned to the newest line while following.
  useLayoutEffect(() => {
    if (follow && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [visible, follow])

  // Scrolling up stops following; scrolling back to the bottom resumes it.
  const onScroll = () => {
    const el = box.current
    if (!el) return
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24
    if (atBottom !== follow) setFollow(atBottom)
  }

  const toggle = (c: LogCategory) =>
    setShown((s) => {
      const n = new Set(s)
      if (n.has(c)) n.delete(c)
      else n.add(c)
      return n
    })

  return (
    <div className="logs">
      <div className="logbar">
        <span className={`conn ${conn}`} title={conn === 'live' ? 'Receiving new lines live' : 'Connecting…'}>
          <span className={`dot ${conn === 'live' ? 'ok' : 'bad'}`} /> {conn}
        </span>
        <div className="chips">
          {categories.map((c) => (
            <button
              key={c.id}
              className={`chip cat-${c.id} ${shown.has(c.id) ? 'on' : ''}`}
              onClick={() => toggle(c.id)}
              title={shown.has(c.id) ? `Hide ${c.label}` : `Show ${c.label}`}
            >
              {c.label}
            </button>
          ))}
        </div>
        <input type="search" placeholder="Filter…" value={query} onChange={(e) => setQuery(e.target.value)} />
        <label className="follow">
          <input type="checkbox" checked={follow} onChange={(e) => setFollow(e.target.checked)} /> Follow
        </label>
      </div>
      <div className="logbox" ref={box} onScroll={onScroll}>
        {visible.length === 0 ? (
          <p className="empty">{entries.length === 0 ? 'No activity yet.' : 'No lines match the filter.'}</p>
        ) : (
          visible.map((e, i) => (
            <div key={i} className={`logline cat-${e.category}`}>
              <span className="ts">{e.time}</span>
              <span className="cat">{e.category}</span>
              <span className="msg">{e.message}</span>
            </div>
          ))
        )}
      </div>
    </div>
  )
}
