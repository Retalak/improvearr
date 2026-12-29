import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, ApiError, setApiKey, urlBase, type SaveResult, type SettingsSnapshot } from '../api'
import {
  CopyButton,
  DurationInput,
  EyeIcon,
  Field,
  Help,
  NumberInput,
  Section,
  SecretInput,
  Select,
  TagsInput,
  TextInput,
  Toggle,
} from './controls'
import { delIn, durationMs, getIn, pathKey, secretFile, setIn, validate, type Errors, type Obj, type Path } from './doc'
import { countOverrides, RulesEditor } from './Rules'
import { Login } from './Login'
import { ConnectionTest, type ProfileSource } from './remote'

type TabId = 'general' | 'security' | 'rules' | 'instances' | 'clients' | 'prowlarr' | 'tracearr'

const tabs: { id: TabId; label: string; sections: string[] }[] = [
  { id: 'general', label: 'General', sections: ['dry_run', 'tick_interval', 'activity_log', 'database'] },
  { id: 'security', label: 'Security', sections: ['server'] },
  { id: 'rules', label: 'Rules', sections: ['rules'] },
  { id: 'instances', label: 'Sonarr & Radarr', sections: ['sonarr', 'radarr'] },
  { id: 'clients', label: 'Download clients', sections: ['download_clients'] },
  { id: 'prowlarr', label: 'Prowlarr', sections: ['prowlarr'] },
  { id: 'tracearr', label: 'Tracearr', sections: ['tracearr'] },
]

const tabOf = (key: string) => tabs.find((t) => t.sections.includes(key.split('.')[0]))?.id ?? 'general'

type Update = (fn: (d: Obj) => Obj) => void
interface TabProps {
  doc: Obj
  update: Update
  errors: Errors
}

// Field helpers bound to a path in the document.
function bind(doc: Obj, update: Update, errors: Errors, path: Path) {
  return {
    value: getIn(doc, path),
    error: errors[pathKey(path)],
    set: (v: unknown) => update((d) => (v === undefined ? delIn(d, path) : setIn(d, path, v))),
  }
}

const readHash = (): TabId => {
  const sub = location.hash.slice(1).split('/')[1] as TabId
  return tabs.some((t) => t.id === sub) ? sub : 'general'
}

// onSaved runs after a save, so the rest of the page (dry run banner,
// sidebar services) can catch up without waiting for its next poll.
export default function Settings({ onDirtyChange, onSaved }: { onDirtyChange?: (dirty: boolean) => void; onSaved?: () => void }) {
  const [snap, setSnap] = useState<SettingsSnapshot>()
  const [doc, setDoc] = useState<Obj>()
  const [tab, setTab] = useState<TabId>(readHash)
  const [loadError, setLoadError] = useState<string>()
  const [saveError, setSaveError] = useState<{ message: string; conflict: boolean }>()
  const [saved, setSaved] = useState<SaveResult>()
  const [saving, setSaving] = useState(false)
  const [showErrors, setShowErrors] = useState(false)

  const load = useCallback(async () => {
    try {
      const s = await api.settings()
      setSnap(s)
      setDoc(s.config)
      setLoadError(undefined)
      setSaveError(undefined)
      setShowErrors(false)
    } catch (e) {
      setLoadError((e as Error).message)
    }
  }, [])
  useEffect(() => {
    load()
  }, [load])

  useEffect(() => {
    history.replaceState(null, '', `#settings/${tab}`)
  }, [tab])

  const dirty = useMemo(() => !!snap && !!doc && JSON.stringify(doc) !== JSON.stringify(snap.config), [snap, doc])
  useEffect(() => {
    onDirtyChange?.(dirty)
    if (!dirty) return
    const warn = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty, onDirtyChange])
  useEffect(() => () => onDirtyChange?.(false), [onDirtyChange])

  const errors = useMemo(() => (doc ? validate(doc, snap?.config) : {}), [doc, snap])
  const shownErrors = showErrors ? errors : {}
  const errorTabs = useMemo(() => {
    const m = new Map<TabId, number>()
    for (const k of Object.keys(errors)) m.set(tabOf(k), (m.get(tabOf(k)) ?? 0) + 1)
    return m
  }, [errors])

  const update: Update = useCallback((fn) => {
    setDoc((d) => (d ? fn(d) : d))
    setSaved(undefined)
  }, [])

  const save = async () => {
    if (!snap || !doc) return
    if (Object.keys(errors).length) {
      setShowErrors(true)
      const first = tabOf(Object.keys(errors)[0])
      if (!errorTabs.has(tab)) setTab(first)
      setSaveError({ message: `Fix the ${Object.keys(errors).length === 1 ? 'highlighted setting' : `${Object.keys(errors).length} highlighted settings`} before saving.`, conflict: false })
      return
    }
    setSaving(true)
    setSaveError(undefined)
    try {
      const res = await api.saveSettings(snap.version, doc)
      setSaved(res)
      onSaved?.()
      const s = await api.settings()
      setSnap(s)
      setDoc(s.config)
      setShowErrors(false)
    } catch (e) {
      setSaveError({ message: (e as Error).message, conflict: e instanceof ApiError && e.status === 409 })
    } finally {
      setSaving(false)
    }
  }

  const discard = () => {
    if (snap) setDoc(snap.config)
    setSaveError(undefined)
    setShowErrors(false)
  }

  if (loadError && !snap)
    return (
      <div className="error">
        Couldn’t load the settings: {loadError}{' '}
        <button className="btn small" onClick={load}>
          Retry
        </button>
      </div>
    )
  if (!snap || !doc) return <p className="empty">Loading…</p>

  const props: TabProps = { doc, update, errors: shownErrors }
  const restart = snap.restart ?? []

  return (
    <div className="settings">
      {restart.length > 0 && (
        <div className="banner warn" role="alert">
          <strong>Restart required.</strong> These settings are saved but only take effect after improvearr restarts:
          <ul>
            {restart.map((r) => (
              <li key={r}>{r}</li>
            ))}
          </ul>
          Until then improvearr keeps using the running values.
        </div>
      )}
      {saveError && (
        <div className="banner bad" role="alert">
          <strong>Not saved.</strong> {saveError.message}
          {saveError.conflict && (
            <>
              {' '}
              <button className="btn small" onClick={load}>
                Reload settings
              </button>
            </>
          )}
        </div>
      )}
      {saved && !dirty && (
        <div className="banner ok" role="status">
          <strong>Saved.</strong>{' '}
          {saved.changes.length ? <>Applied: {saved.changes.join('; ')}.</> : 'Nothing that the running app uses changed.'}
        </div>
      )}

      <div className="settings-bar">
        <div className="subtabs" role="tablist">
          {tabs.map((t) => (
            <button
              key={t.id}
              role="tab"
              aria-selected={tab === t.id}
              className={tab === t.id ? 'active' : ''}
              onClick={() => setTab(t.id)}
            >
              {t.label}
              {showErrors && errorTabs.get(t.id) ? <span className="err-dot" title={`${errorTabs.get(t.id)} problem(s)`} /> : null}
            </button>
          ))}
        </div>
        <div className="settings-actions">
          {dirty && <span className="unsaved">Unsaved changes</span>}
          <button className="btn" disabled={!dirty || saving} onClick={discard}>
            Discard
          </button>
          <button className="btn primary" disabled={!dirty || saving} onClick={save}>
            {saving ? 'Saving…' : 'Save'}
          </button>
        </div>
      </div>

      <div className="settings-body" role="tabpanel">
        {tab === 'general' && <General {...props} path={snap.path} />}
        {tab === 'security' && <Security {...props} snap={snap} />}
        {tab === 'rules' && (
          <>
            <p className="panel-intro">
              Global rules apply to every Sonarr and Radarr instance. Each instance can override any of them on the{' '}
              <a href="#settings/instances" onClick={(e) => (e.preventDefault(), setTab('instances'))}>
                Sonarr &amp; Radarr
              </a>{' '}
              tab.
            </p>
            <RulesEditor
              value={doc.rules}
              onChange={(r) => update((d) => (r ? setIn(d, ['rules'], r) : delIn(d, ['rules'])))}
              errors={shownErrors}
              base={['rules']}
              tracearr={doc.tracearr != null}
              profileSources={(['sonarr', 'radarr'] as const).flatMap((kind) =>
                ((doc[kind] as Obj[] | undefined) ?? []).map((c): ProfileSource => ({ name: String(c?.name ?? ''), kind, config: c ?? {} })),
              )}
            />
          </>
        )}
        {tab === 'instances' && <Instances {...props} />}
        {tab === 'clients' && <Clients {...props} />}
        {tab === 'prowlarr' && <Prowlarr {...props} />}
        {tab === 'tracearr' && <Tracearr {...props} />}
      </div>
    </div>
  )
}

function General({ doc, update, errors, path }: TabProps & { path: string }) {
  const b = (p: Path) => bind(doc, update, errors, p)
  const dry = b(['dry_run'])
  const tick = b(['tick_interval'])
  const file = b(['activity_log', 'file'])
  const retain = b(['activity_log', 'retain_days'])
  const db = b(['database'])
  return (
    <>
      <Section title="Behaviour">
        <Field
          label="Dry run"
          help="Evaluate and hold releases as usual, but never download, push or import anything automatically. Grab now and Import now still work, so single releases can be tested for real. Instances can override this. Turning it off lets due holds move on straight away."
        >
          <Toggle checked={!!dry.value} onChange={dry.set} label={dry.value ? 'On: nothing is changed automatically' : 'Off: improvearr is live'} />
        </Field>
        <Field
          label="Check interval"
          help="How often held releases, downloads and imports are checked (tick_interval)."
          error={tick.error}
        >
          <DurationInput value={tick.value} placeholder="30s" onChange={tick.set} />
        </Field>
      </Section>
      <Section title="Activity log" description="The log on the Logs page. It rotates daily to name.YYYY-MM-DD.log.">
        <Field label="Log file" help="Path of the activity log file. A relative path is relative to improvearr’s working directory. A new file gets the entries from then on; the old one stays where it is.">
          <TextInput mono value={file.value as string} placeholder="improvearr.log" onChange={(v) => file.set(v || undefined)} />
        </Field>
        <Field label="Days to keep" help="How many rotated daily files to keep. 0 = keep all.">
          <NumberInput value={retain.value as number} min={0} step={1} placeholder="14" onChange={retain.set} />
        </Field>
      </Section>
      <Section title="Storage">
        <Field
          label="Database"
          restart
          help="Path of the SQLite database holding the queue, upgrade history, blocklist and the generated API key. Changing it starts from an empty database unless you move the file."
          error={db.error}
        >
          <TextInput mono value={db.value as string} placeholder="improvearr.db" onChange={(v) => db.set(v || undefined)} />
        </Field>
        <Field label="Config file" hint="Settings are saved here and applied right away. The previous version is kept as a .bak file next to it.">
          <code className="path">{path}</code>
        </Field>
      </Section>
    </>
  )
}

const sourceText: Record<string, string> = {
  config: 'Set by server.api_key in the config file.',
  file: 'Read from the file named by server.api_key_file.',
  env: 'Set by the IMPROVEARR_API_KEY environment variable.',
  database: 'Generated by improvearr and saved in its database.',
}

function ApiKey({ snap }: { snap: SettingsSnapshot }) {
  const [key, setKey] = useState<string>()
  const [revealed, setRevealed] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [regenerated, setRegenerated] = useState(false)
  const { source, regenerable, ignored } = snap.apiKey

  const fetchKey = async () => {
    if (key) return key
    const k = (await api.apiKey()).key
    setKey(k)
    return k
  }
  const reveal = async () => {
    if (revealed) return setRevealed(false)
    try {
      await fetchKey()
      setRevealed(true)
    } catch (e) {
      setError((e as Error).message)
    }
  }
  const regenerate = async () => {
    if (!confirm('Generate a new API key?\n\nautobrr, webhooks and anything else using the current key stop working until you give them the new one. Other open improvearr tabs need a reload.')) return
    setBusy(true)
    try {
      const k = (await api.regenerateApiKey()).key
      setApiKey(k)
      setKey(k)
      setRevealed(true)
      setRegenerated(true)
      setError(undefined)
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  const lockReason = source === 'config' ? 'The key is set in the config file (server.api_key): change it there.' : source === 'file' ? 'The key is read from a file (server.api_key_file): change it there.' : source === 'env' ? 'The key is set by the IMPROVEARR_API_KEY environment variable: change it there.' : ''

  return (
    <Section
      title="API key"
      help="autobrr, webhooks and this UI authenticate with this key, sent as the X-Api-Key header or ?apikey=. It is 32 hex characters, the same format as Sonarr and Radarr keys."
    >
      <Field label="Key" hint={sourceText[source] ?? ''} error={error}>
        <div className="apikey">
          <input className="input mono" readOnly value={revealed && key ? key : '•'.repeat(32)} aria-label="API key" onFocus={(e) => revealed && e.target.select()} />
          <div className="btn-group">
            <button type="button" className="btn" onClick={reveal}>
              <EyeIcon off={revealed} />
              {revealed ? 'Hide' : 'Reveal'}
            </button>
            <CopyButton get={fetchKey} />
            <span title={regenerable ? 'Replace the key with a new random one' : lockReason}>
              <button type="button" className="btn danger-outline" disabled={!regenerable || busy} onClick={regenerate}>
                {busy ? 'Regenerating…' : 'Regenerate'}
              </button>
            </span>
          </div>
        </div>
      </Field>
      {regenerated && (
        <div className="note ok">New key in use. Update autobrr (Sonarr/Radarr actions and webhooks) with it.</div>
      )}
      {ignored?.map((m) => (
        <div key={m} className="note warn">
          {m}; using the key saved in the database instead.
        </div>
      ))}
    </Section>
  )
}

function Security({ doc, update, errors, snap }: TabProps & { snap: SettingsSnapshot }) {
  const b = (p: Path) => bind(doc, update, errors, p)
  const listen = b(['server', 'listen'])
  const base = b(['server', 'url_base'])
  const hosts = b(['server', 'allowed_hosts'])
  const proxies = b(['server', 'trusted_proxies'])
  return (
    <>
      <Login />
      <ApiKey snap={snap} />
      <Section title="Server">
        <Field label="Listen address" restart help='Address and port improvearr listens on, e.g. ":7979" for every interface or "127.0.0.1:7979" for this machine only.'>
          <TextInput mono value={listen.value as string} placeholder=":7979" onChange={(v) => listen.set(v || undefined)} />
        </Field>
        <Field
          label="URL base"
          restart
          help={
            <>
              Serve improvearr under a sub path such as /improvearr behind a reverse proxy that passes the path through unchanged.
              The UI, API and compat URLs all move under it. Can also be set with IMPROVEARR_URL_BASE.
            </>
          }
        >
          <TextInput mono value={base.value as string} placeholder="/ (none)" onChange={(v) => base.set(v || undefined)} />
        </Field>
        <Field
          label="Allowed host names"
          error={hosts.error}
          help={
            <>
              The names improvearr is reached by, such as improvearr.example.com, or *.example.com for every name below one. Requests
              for any other name are refused, which stops a web page on another site from reading improvearr through DNS rebinding.
              IP addresses and localhost always work. Include the names your reverse proxy and autobrr use (e.g. the container name
              improvearr). Empty allows any name.
            </>
          }
        >
          <TagsInput
            value={Array.isArray(hosts.value) ? (hosts.value as string[]) : []}
            placeholder={`Any name (e.g. ${location.hostname || 'improvearr.example.com'})`}
            onChange={(v) => hosts.set(v.length ? v.map(String) : undefined)}
          />
        </Field>
        <Field
          label="Trusted proxies"
          error={proxies.error}
          help={
            <>
              Addresses or ranges of your reverse proxies, such as 172.18.0.5 or 172.16.0.0/12 for a Docker network. Requests from them
              are taken to come from the client named in X-Forwarded-For (or X-Real-IP), so failed sign-ins are limited and logged per
              client instead of per proxy. List only your proxies: anyone on a listed address can claim to be any client. Empty trusts
              none.
            </>
          }
        >
          <TagsInput
            value={Array.isArray(proxies.value) ? (proxies.value as string[]) : []}
            placeholder="None"
            onChange={(v) => proxies.set(v.length ? v.map(String) : undefined)}
          />
        </Field>
      </Section>
    </>
  )
}

const modes = [
  { value: 'import', label: 'Import (improvearr downloads)' },
  { value: 'push', label: 'Push (the *arr downloads)' },
]
const importModes = [
  { value: 'auto', label: 'Auto (copy/hardlink torrents, move usenet)' },
  { value: 'copy', label: 'Copy' },
  { value: 'move', label: 'Move' },
]

function clientsOf(doc: Obj, type: string) {
  return ((doc.download_clients as Obj[] | undefined) ?? []).filter((c) => c?.type === type).map((c) => String(c.name ?? ''))
}

function Instances({ doc, update, errors }: TabProps) {
  const [open, setOpen] = useState<Set<string>>(new Set())
  const toggle = (k: string) => setOpen((o) => (o.has(k) ? new Set([...o].filter((x) => x !== k)) : new Set(o).add(k)))
  const add = (kind: 'sonarr' | 'radarr') => {
    const list = (doc[kind] as Obj[] | undefined) ?? []
    const taken = new Set([...((doc.sonarr as Obj[]) ?? []), ...((doc.radarr as Obj[]) ?? [])].map((i) => i?.name))
    let name: string = kind
    for (let n = 2; taken.has(name); n++) name = `${kind}${n}`
    const url = kind === 'sonarr' ? 'http://sonarr:8989' : 'http://radarr:7878'
    update((d) => setIn(d, [kind], [...list, { name, url, api_key: '' }]))
    setOpen((o) => new Set(o).add(`${kind}.${list.length}`))
  }
  const remove = (kind: string, i: number) => {
    const name = getIn(doc, [kind, i, 'name'])
    if (!confirm(`Remove ${name || 'this instance'}?\n\nThis is refused on save while it still has queued or in-flight releases.`)) return
    update((d) => delIn(d, [kind, i]))
    setOpen(new Set())
  }
  const all = (['sonarr', 'radarr'] as const).flatMap((kind) => ((doc[kind] as Obj[] | undefined) ?? []).map((inst, i) => ({ kind, inst, i })))
  return (
    <>
      <div className="list-head">
        <p className="panel-intro">The Sonarr and Radarr instances improvearr upgrades for, with their own settings and rule overrides.</p>
        <div className="btn-group">
          <button className="btn primary" onClick={() => add('sonarr')}>
            + Add Sonarr
          </button>
          <button className="btn primary" onClick={() => add('radarr')}>
            + Add Radarr
          </button>
        </div>
      </div>
      {all.length === 0 && <div className="empty-card">No Sonarr or Radarr instances yet.</div>}
      {all.map(({ kind, inst, i }) => {
        const k = `${kind}.${i}`
        const hasErr = Object.keys(errors).some((e) => e.startsWith(`${k}.`))
        const mode = String(inst?.mode ?? 'import')
        const overrides = countOverrides(inst?.rules)
        return (
          <div key={k} className={`item${open.has(k) ? ' open' : ''}${hasErr ? ' has-error' : ''}`}>
            <button type="button" className="item-head" onClick={() => toggle(k)} aria-expanded={open.has(k)}>
              <span className={`kind kind-${kind}`}>{kind}</span>
              <span className="item-name">
                <strong>{inst?.name || <em>unnamed</em>}</strong>
                <span className="sub">{inst?.url}</span>
              </span>
              <span className="item-tags">
                <span className="pill">{mode}</span>
                {inst?.dry_run === true && <span className="tag">dry run</span>}
                {inst?.dry_run === false && <span className="pill">live</span>}
                {overrides > 0 && <span className="pill">{overrides} rule override{overrides > 1 ? 's' : ''}</span>}
              </span>
              <Chevron open={open.has(k)} />
            </button>
            {open.has(k) && <InstanceForm doc={doc} update={update} errors={errors} kind={kind} i={i} onRemove={() => remove(kind, i)} />}
          </div>
        )
      })}
    </>
  )
}

function InstanceForm({ doc, update, errors, kind, i, onRemove }: TabProps & { kind: 'sonarr' | 'radarr'; i: number; onRemove: () => void }) {
  const [tab, setTab] = useState<'connection' | 'rules'>('connection')
  const p = (k: string) => bind(doc, update, errors, [kind, i, k])
  const name = p('name')
  const url = p('url')
  const key = p('api_key')
  const keyFile = secretFile(doc, [kind, i, 'api_key'])
  const mode = p('mode')
  const importMode = p('import_mode')
  const torrent = p('torrent_client')
  const usenet = p('usenet_client')
  const dcid = p('download_client_id')
  const dry = p('dry_run')
  const isImport = (mode.value ?? 'import') === 'import'
  const app = kind === 'sonarr' ? 'Sonarr' : 'Radarr'
  const rename = (v: string) =>
    update((d) => {
      const old = getIn(d, [kind, i, 'name'])
      let out = setIn(d, [kind, i, 'name'], v)
      // Path mappings limited to this instance follow the rename.
      ;((out.download_clients as Obj[] | undefined) ?? []).forEach((c, ci) =>
        ((c?.path_mappings as Obj[] | undefined) ?? []).forEach((m, mi) => {
          if (old && m?.instance === old) out = setIn(out, ['download_clients', ci, 'path_mappings', mi, 'instance'], v)
        }),
      )
      return out
    })
  const clientOptions = (type: string, label: string) => [
    { value: '', label: `Default (first ${label} client)` },
    ...clientsOf(doc, type).map((n) => ({ value: n, label: n })),
  ]
  const compat = `${location.origin}${urlBase}/compat/${name.value || '<name>'}`
  const globalDry = !!doc.dry_run
  const overrides = countOverrides(getIn(doc, [kind, i, 'rules']))
  return (
    <div className="item-body">
      <div className="inner-tabs">
        <button className={tab === 'connection' ? 'active' : ''} onClick={() => setTab('connection')}>
          Settings
        </button>
        <button className={tab === 'rules' ? 'active' : ''} onClick={() => setTab('rules')}>
          Rule overrides{overrides ? <span className="badge">{overrides}</span> : null}
        </button>
        <button className="btn danger-outline small push-right" onClick={onRemove}>
          Remove
        </button>
      </div>
      {tab === 'connection' ? (
        <>
          <Section title="Connection">
            <Field label="Name" error={name.error} help={`A unique name for this ${app} instance. It appears in the queue and logs, and in the URL autobrr uses to send releases to it.`}>
              <TextInput value={name.value as string} invalid={!!name.error} onChange={rename} />
            </Field>
            <Field label="URL" error={url.error} help={`${app}’s address as improvearr reaches it, e.g. http://${kind}:${kind === 'sonarr' ? 8989 : 7878}. Include ${app}’s own URL base if it has one.`}>
              <TextInput mono value={url.value as string} invalid={!!url.error} onChange={url.set} />
            </Field>
            <Field label="API key" error={key.error} help={`${app} → Settings → General → API Key.`}>
              <SecretInput value={key.value} invalid={!!key.error} file={keyFile} onChange={(v) => key.set(v ?? '')} />
            </Field>
            <Field label="autobrr host" help={`For autobrr’s ${app} action: use this as the host and improvearr’s API key as the key. improvearr answers the connection test and release pushes that autobrr would send to ${app}.`}>
              <div className="apikey">
                <code className="path">{compat}</code>
                <CopyButton get={() => compat} />
              </div>
            </Field>
            <ConnectionTest type={kind} config={getIn(doc, [kind, i])} ready={!!url.value && (!!key.value || !!keyFile)} />
          </Section>
          <Section title="Upgrades">
            <Field
              label="Mode"
              help={
                <>
                  <strong>Import</strong>: improvearr downloads upgrades into its own category and has the *arr import them when the
                  rules allow, so you can turn “Upgrades Allowed” off in your profiles. <strong>Push</strong>: releases go to the
                  *arr’s release push and the *arr downloads them; keep Upgrades Allowed on and make improvearr its only release
                  source.
                </>
              }
            >
              <Select value={String(mode.value ?? 'import')} options={modes} onChange={(v) => mode.set(v === 'import' && mode.value === undefined ? undefined : v)} />
            </Field>
            <Field
              label="Dry run"
              help="Override the global dry run for this instance, e.g. to let one instance go live while the others stay in dry run."
            >
              <Select
                value={dry.value === undefined ? 'inherit' : dry.value ? 'on' : 'off'}
                options={[
                  { value: 'inherit', label: `Use global (${globalDry ? 'on' : 'off'})` },
                  { value: 'on', label: 'On' },
                  { value: 'off', label: 'Off (live)' },
                ]}
                onChange={(v) => dry.set(v === 'inherit' ? undefined : v === 'on')}
              />
            </Field>
            {isImport ? (
              <>
                <Field label="Import mode" help="How the *arr imports improvearr’s downloads. Auto copies torrents (a hardlink when the *arr’s “Use Hardlinks instead of Copy” is on) so they keep seeding, and moves usenet downloads. Move also removes the torrent from the client, since its files are gone.">
                  <Select value={String(importMode.value ?? 'auto')} options={importModes} onChange={(v) => importMode.set(v === 'auto' && importMode.value === undefined ? undefined : v)} />
                </Field>
                <Field label="Torrent client" help="The download client used for torrents. Default: the first qBittorrent client.">
                  <Select value={String(torrent.value ?? '')} options={clientOptions('qbittorrent', 'qBittorrent')} onChange={(v) => torrent.set(v || undefined)} />
                </Field>
                <Field label="Usenet client" help="The download client used for usenet. Default: the first SABnzbd client.">
                  <Select value={String(usenet.value ?? '')} options={clientOptions('sabnzbd', 'SABnzbd')} onChange={(v) => usenet.set(v || undefined)} />
                </Field>
              </>
            ) : (
              <Field label="*arr download client ID" help={`Optionally force which of ${app}’s own download clients grabs pushed releases, by its ID in ${app}. Empty = ${app} decides.`}>
                <NumberInput value={dcid.value as number} min={1} step={1} placeholder={`${app} decides`} onChange={dcid.set} />
              </Field>
            )}
          </Section>
        </>
      ) : (
        <>
          <p className="panel-intro">
            Tick <em>Override</em> to set a rule for {String(name.value || 'this instance')} only. Other rules follow the global rules.
          </p>
          <RulesEditor
            value={getIn(doc, [kind, i, 'rules'])}
            inherited={doc.rules ?? {}}
            onChange={(r) => update((d) => (r ? setIn(d, [kind, i, 'rules'], r) : delIn(d, [kind, i, 'rules'])))}
            errors={errors}
            base={[kind, i, 'rules']}
            tracearr={doc.tracearr != null}
            profileSources={[{ name: String(name.value ?? ''), kind, config: (getIn(doc, [kind, i]) as Obj) ?? {} }]}
          />
        </>
      )}
    </div>
  )
}

function Chevron({ open }: { open: boolean }) {
  return (
    <svg viewBox="0 0 24 24" className={`icon chevron${open ? ' open' : ''}`} aria-hidden="true">
      <path d="M8 10l4 4 4-4" />
    </svg>
  )
}

function Clients({ doc, update, errors }: TabProps) {
  const [open, setOpen] = useState<Set<number>>(new Set())
  const list = (doc.download_clients as Obj[] | undefined) ?? []
  const toggle = (i: number) => setOpen((o) => (o.has(i) ? new Set([...o].filter((x) => x !== i)) : new Set(o).add(i)))
  const add = (type: 'qbittorrent' | 'sabnzbd') => {
    const taken = new Set(list.map((c) => c?.name))
    let name: string = type
    for (let n = 2; taken.has(name); n++) name = `${type}${n}`
    const c = type === 'qbittorrent' ? { name, type, url: 'http://qbittorrent:8080', username: 'admin', category: 'improvearr' } : { name, type, url: 'http://sabnzbd:8080', api_key: '', category: 'improvearr' }
    update((d) => setIn(d, ['download_clients'], [...list, c]))
    setOpen((o) => new Set(o).add(list.length))
  }
  const remove = (i: number) => {
    const name = list[i]?.name
    if (!confirm(`Remove ${name || 'this download client'}?\n\nThis is refused on save while releases are still downloading or importing through it.`)) return
    update((d) => {
      let out = delIn(d, ['download_clients', i])
      // Instances that picked this client go back to the default one.
      for (const kind of ['sonarr', 'radarr'])
        ((out[kind] as Obj[] | undefined) ?? []).forEach((inst, j) => {
          for (const k of ['torrent_client', 'usenet_client']) if (name && inst?.[k] === name) out = delIn(out, [kind, j, k])
        })
      return out
    })
    setOpen(new Set())
  }
  return (
    <>
      <div className="list-head">
        <p className="panel-intro">
          Clients improvearr downloads upgrades with in import mode. Their category must not be one Sonarr or Radarr watch, and its
          folder must be reachable from Sonarr/Radarr.
        </p>
        <div className="btn-group">
          <button className="btn primary" onClick={() => add('qbittorrent')}>
            + Add qBittorrent
          </button>
          <button className="btn primary" onClick={() => add('sabnzbd')}>
            + Add SABnzbd
          </button>
        </div>
      </div>
      {errors['download_clients'] && <div className="note warn">{errors['download_clients']}</div>}
      {list.length === 0 && <div className="empty-card">No download clients. Instances in push mode don’t need one.</div>}
      {list.map((c, i) => {
        const hasErr = Object.keys(errors).some((e) => e.startsWith(`download_clients.${i}.`))
        return (
          <div key={i} className={`item${open.has(i) ? ' open' : ''}${hasErr ? ' has-error' : ''}`}>
            <button type="button" className="item-head" onClick={() => toggle(i)} aria-expanded={open.has(i)}>
              <span className={`kind kind-${c?.type}`}>{c?.type === 'sabnzbd' ? 'usenet' : 'torrent'}</span>
              <span className="item-name">
                <strong>{c?.name || <em>unnamed</em>}</strong>
                <span className="sub">{c?.url}</span>
              </span>
              <span className="item-tags">
                <span className="pill">{c?.type}</span>
                <span className="pill">category: {c?.category || 'improvearr'}</span>
              </span>
              <Chevron open={open.has(i)} />
            </button>
            {open.has(i) && <ClientForm doc={doc} update={update} errors={errors} i={i} onRemove={() => remove(i)} />}
          </div>
        )
      })}
    </>
  )
}

function ClientForm({ doc, update, errors, i, onRemove }: TabProps & { i: number; onRemove: () => void }) {
  const p = (k: string) => bind(doc, update, errors, ['download_clients', i, k])
  const name = p('name')
  const type = p('type')
  const url = p('url')
  const user = p('username')
  const pass = p('password')
  const key = p('api_key')
  const cat = p('category')
  const qb = type.value !== 'sabnzbd'
  const mappings = (getIn(doc, ['download_clients', i, 'path_mappings']) as Obj[] | undefined) ?? []
  const setMappings = (m: Obj[]) => update((d) => (m.length ? setIn(d, ['download_clients', i, 'path_mappings'], m) : delIn(d, ['download_clients', i, 'path_mappings'])))
  const instances = ['sonarr', 'radarr'].flatMap((k) => ((doc[k] as Obj[] | undefined) ?? []).map((x) => String(x?.name ?? ''))).filter(Boolean)
  const rename = (v: string) =>
    update((d) => {
      const old = getIn(d, ['download_clients', i, 'name'])
      let out = setIn(d, ['download_clients', i, 'name'], v)
      // Instances that picked this client by name follow the rename.
      for (const kind of ['sonarr', 'radarr'])
        ((out[kind] as Obj[] | undefined) ?? []).forEach((inst, j) => {
          for (const k of ['torrent_client', 'usenet_client']) if (old && inst?.[k] === old) out = setIn(out, [kind, j, k], v)
        })
      return out
    })
  return (
    <div className="item-body">
      <div className="inner-tabs">
        <span className="sub">{qb ? 'qBittorrent' : 'SABnzbd'}</span>
        <button className="btn danger-outline small push-right" onClick={onRemove}>
          Remove
        </button>
      </div>
      <Section title="Connection">
        <Field label="Name" error={name.error} help="A unique name. Instances pick their torrent or usenet client by it.">
          <TextInput value={name.value as string} invalid={!!name.error} onChange={rename} />
        </Field>
        <Field label="Type">
          <Select
            value={String(type.value ?? 'qbittorrent')}
            options={[
              { value: 'qbittorrent', label: 'qBittorrent' },
              { value: 'sabnzbd', label: 'SABnzbd' },
            ]}
            onChange={type.set}
          />
        </Field>
        <Field label="URL" error={url.error} help={`The client’s web UI address as improvearr reaches it, e.g. ${qb ? 'http://qbittorrent:8080' : 'http://sabnzbd:8080'}.`}>
          <TextInput mono value={url.value as string} invalid={!!url.error} onChange={url.set} />
        </Field>
        {qb ? (
          <>
            <Field label="Username">
              <TextInput value={user.value as string} onChange={(v) => user.set(v || undefined)} />
            </Field>
            <Field label="Password" error={pass.error} help="After a rejected login improvearr stops contacting the client until its settings change, so a wrong password doesn’t get improvearr’s IP banned.">
              <SecretInput value={pass.value} invalid={!!pass.error} file={secretFile(doc, ['download_clients', i, 'password'])} onChange={pass.set} />
            </Field>
          </>
        ) : (
          <Field label="API key" error={key.error} help="SABnzbd → Config → General → API Key.">
            <SecretInput value={key.value} invalid={!!key.error} file={secretFile(doc, ['download_clients', i, 'api_key'])} onChange={key.set} />
          </Field>
        )}
        <Field
          label="Category"
          help={
            qb
              ? 'improvearr’s category in qBittorrent, created if missing. It must NOT be a category any *arr download client uses, so the *arrs never import these downloads on their own.'
              : 'improvearr’s category in SABnzbd. Create it in SABnzbd yourself. It must NOT be a category any *arr download client uses.'
          }
        >
          <TextInput value={cat.value as string} placeholder="improvearr" onChange={(v) => cat.set(v || undefined)} />
        </Field>
        <ConnectionTest type="download_client" config={getIn(doc, ['download_clients', i])} ready={!!url.value} />
      </Section>
      <Section
        title="Path mappings"
        help="Translate paths as this client reports them into the paths Sonarr/Radarr see. Only needed when their containers mount the downloads at different paths."
        actions={
          <button type="button" className="btn small" onClick={() => setMappings([...mappings, { from: '', to: '' }])}>
            + Add mapping
          </button>
        }
      >
        {mappings.length === 0 ? (
          <div className="field-hint">No mappings: the client and the *arrs see the same paths.</div>
        ) : (
          <div className="mappings">
            <div className="mapping head">
              <span>Client path</span>
              <span>*arr path</span>
              <span>
                Instance <Help>Limit the mapping to one instance. Default: every instance.</Help>
              </span>
              <span />
            </div>
            {mappings.map((m, j) => {
              const set = (k: string, v: unknown) => setMappings(mappings.map((x, n) => (n === j ? (v === undefined ? delIn(x, [k]) : setIn(x, [k], v)) : x)))
              const err = (k: string) => !!errors[pathKey(['download_clients', i, 'path_mappings', j, k])]
              return (
                <div key={j} className="mapping">
                  <TextInput mono value={m?.from} placeholder="/downloads" invalid={err('from')} onChange={(v) => set('from', v)} />
                  <TextInput mono value={m?.to} placeholder="/data/downloads" invalid={err('to')} onChange={(v) => set('to', v)} />
                  <Select
                    value={String(m?.instance ?? '')}
                    options={[{ value: '', label: 'All instances' }, ...[...new Set([...instances, ...(m?.instance ? [String(m.instance)] : [])])].map((n) => ({ value: n, label: n }))]}
                    onChange={(v) => set('instance', v || undefined)}
                  />
                  <button type="button" className="icon-btn danger" title="Remove mapping" onClick={() => setMappings(mappings.filter((_, n) => n !== j))}>
                    ×
                  </button>
                </div>
              )
            })}
          </div>
        )}
      </Section>
    </div>
  )
}

function Optional({
  doc,
  update,
  section,
  title,
  description,
  initial,
  children,
}: {
  doc: Obj
  update: Update
  section: string
  title: string
  description: ReactNode
  initial: Obj
  children: ReactNode
}) {
  if (doc[section] == null)
    return (
      <div className="empty-card">
        <p>{description}</p>
        <button className="btn primary" onClick={() => update((d) => setIn(d, [section], initial))}>
          Set up {title}
        </button>
      </div>
    )
  return (
    <>
      <div className="list-head">
        <p className="panel-intro">{description}</p>
        <button
          className="btn danger-outline"
          onClick={() => confirm(`Remove ${title} from the settings?`) && update((d) => delIn(d, [section]))}
        >
          Remove {title}
        </button>
      </div>
      {children}
    </>
  )
}

function Prowlarr({ doc, update, errors }: TabProps) {
  const b = (k: string) => bind(doc, update, errors, ['prowlarr', k])
  const url = b('url')
  const key = b('api_key')
  const keyFile = secretFile(doc, ['prowlarr', 'api_key'])
  const interval = b('interval')
  const ids = b('indexer_ids')
  const cats = b('categories')
  const ms = durationMs(interval.value ?? '15m')
  return (
    <Optional
      doc={doc}
      update={update}
      section="prowlarr"
      title="Prowlarr"
      initial={{ url: 'http://prowlarr:9696', api_key: '', interval: '15m' }}
      description="improvearr polls Prowlarr for the latest releases across your indexers, like an RSS sync, and evaluates each one."
    >
      <Section title="Connection">
        <Field label="URL" error={url.error} help="Prowlarr’s address as improvearr reaches it, e.g. http://prowlarr:9696.">
          <TextInput mono value={url.value as string} invalid={!!url.error} onChange={url.set} />
        </Field>
        <Field label="API key" error={key.error} help="Prowlarr → Settings → General → API Key.">
          <SecretInput value={key.value} invalid={!!key.error} file={keyFile} onChange={(v) => key.set(v ?? '')} />
        </Field>
        <ConnectionTest type="prowlarr" config={doc.prowlarr} ready={!!url.value && (!!key.value || !!keyFile)} />
      </Section>
      <Section title="Polling">
        <Field
          label="Interval"
          error={interval.error}
          hint={ms > 0 && ms < 600000 ? <span className="warn-text">Below 10m risks rate limits or bans from your indexers.</span> : undefined}
          help="How often to poll. Each poll queries every indexer live, on top of the *arrs’ own RSS sync, and tracker limits are often per account. After a restart improvearr waits out the rest of the interval instead of polling straight away."
        >
          <DurationInput value={interval.value} placeholder="15m" onChange={interval.set} />
        </Field>
        <Field label="Indexer IDs" help="Only poll these Prowlarr indexers, by ID (the number in the indexer’s URL in Prowlarr). Empty = all indexers.">
          <TagsInput numeric value={Array.isArray(ids.value) ? ids.value : []} placeholder="All indexers" onChange={(v) => ids.set(v.length ? v : undefined)} />
        </Field>
        <Field
          label="Categories"
          error={cats.error}
          help="Only poll these Newznab categories: 2xxx are movies (for Radarr), 5xxx are TV (for Sonarr). 2000 and 5000 cover all of each; 2040 and 5040 are HD only. Once you list any, only those are polled, so include both kinds if you use both apps. Empty = 2000 and 5000."
        >
          <TagsInput numeric value={Array.isArray(cats.value) ? cats.value : []} placeholder="2000, 5000" onChange={(v) => cats.set(v.length ? v : undefined)} />
        </Field>
      </Section>
    </Optional>
  )
}

function Tracearr({ doc, update, errors }: TabProps) {
  const b = (k: string) => bind(doc, update, errors, ['tracearr', k])
  const url = b('url')
  const key = b('api_key')
  const keyFile = secretFile(doc, ['tracearr', 'api_key'])
  const server = b('server_id')
  const ttl = b('cache_ttl')
  return (
    <Optional
      doc={doc}
      update={update}
      section="tracearr"
      title="Tracearr"
      initial={{ url: 'http://tracearr:3000', api_key: '', cache_ttl: '15s' }}
      description="Tracearr tells improvearr whether anyone is watching, so the playback rule can hold off replacing a file until they stop."
    >
      <Section title="Connection">
        <Field label="URL" error={url.error} help="Tracearr’s address as improvearr reaches it, e.g. http://tracearr:3000.">
          <TextInput mono value={url.value as string} invalid={!!url.error} onChange={url.set} />
        </Field>
        <Field label="API key" error={key.error} help="A public API key from Tracearr → Settings. It starts with trr_pub_.">
          <SecretInput value={key.value} invalid={!!key.error} placeholder="trr_pub_…" file={keyFile} onChange={(v) => key.set(v ?? '')} />
        </Field>
        <Field label="Server ID" help="Only consider streams on this media server (its UUID in Tracearr). Empty = every server.">
          <TextInput mono value={server.value as string} placeholder="Every server" onChange={(v) => server.set(v || undefined)} />
        </Field>
        <Field label="Cache time" error={ttl.error} help="How long Tracearr’s list of streams is reused before asking again.">
          <DurationInput value={ttl.value} placeholder="15s" onChange={ttl.set} />
        </Field>
        <ConnectionTest type="tracearr" config={doc.tracearr} ready={!!url.value && !!key.value} />
      </Section>
      {!hasPlaybackRule(doc) && (
        <div className="note">
          The playback rule is off, so Tracearr isn’t consulted yet. Turn on <em>Wait while watched</em> under Rules → Playback (or
          per instance).
        </div>
      )}
    </Optional>
  )
}

function hasPlaybackRule(doc: Obj) {
  if (getIn(doc, ['rules', 'playback', 'enabled'])) return true
  return ['sonarr', 'radarr'].some((k) => ((doc[k] as Obj[] | undefined) ?? []).some((i) => getIn(i, ['rules', 'playback', 'enabled'])))
}
