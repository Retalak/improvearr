// Helpers for editing the config document: immutable get/set/delete by path,
// secret placeholders and client-side validation.

export type Path = (string | number)[]
export type Obj = Record<string, any>

const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)

export function getIn(o: unknown, path: Path): unknown {
  let cur = o
  for (const p of path) {
    if (cur == null || typeof cur !== 'object') return undefined
    cur = (cur as Obj)[p as string]
  }
  return cur
}

export const has = (o: unknown, path: Path) => {
  const parent = getIn(o, path.slice(0, -1))
  return parent != null && typeof parent === 'object' && Object.prototype.hasOwnProperty.call(parent, path[path.length - 1])
}

// setIn returns a copy of o with value at path, creating maps along the way.
// An existing key keeps its place, so the saved file keeps its order.
export function setIn<T>(o: T, path: Path, value: unknown): T {
  if (path.length === 0) return value as T
  const [head, ...rest] = path
  if (Array.isArray(o)) {
    const out = [...o]
    out[head as number] = setIn(out[head as number], rest, value)
    return out as T
  }
  const base: Obj = isObj(o) ? o : {}
  return { ...base, [head]: setIn(base[head as string], rest, value) } as T
}

// delIn removes the key at path. Maps it leaves empty at path[pruneFrom] or
// deeper are removed too, so clearing an instance's last rule override drops
// its `rules:` altogether.
export function delIn<T>(o: T, path: Path, pruneFrom = Infinity): T {
  const prune = pruneFrom
  if (path.length === 0 || o == null || typeof o !== 'object') return o
  const [head, ...rest] = path
  if (Array.isArray(o)) {
    if (rest.length === 0) return o.filter((_, i) => i !== head) as T
    const out = [...o]
    out[head as number] = delIn(out[head as number], rest, prune - 1)
    return out as T
  }
  const out: Obj = { ...(o as Obj) }
  if (rest.length === 0) delete out[head as string]
  else {
    const child = delIn(out[head as string], rest, prune - 1)
    if (prune <= 0 && isObj(child) && Object.keys(child).length === 0) delete out[head as string]
    else out[head as string] = child
  }
  return out as T
}

export const pathKey = (p: Path) => p.join('.')

// Secrets are sent as "<secret:path>": the server keeps the saved value.
export const isSecretPlaceholder = (v: unknown) => typeof v === 'string' && v.startsWith('<secret:') && v.endsWith('>')

// secretFile is the file a secret field is read from (its *_file setting), or "".
export function secretFile(doc: unknown, path: Path): string {
  const last = path[path.length - 1]
  const v = getIn(doc as Obj, [...path.slice(0, -1), `${String(last)}_file`])
  return typeof v === 'string' ? v.trim() : ''
}
const hasSecretFile = (doc: unknown, path: Path) => secretFile(doc, path) !== ''

// Go duration syntax ("90m", "1h30m", "0").
const durationRe = /^(0|(([0-9]+(\.[0-9]*)?|\.[0-9]+)(ns|us|µs|ms|s|m|h))+)$/
export const validDuration = (s: string) => durationRe.test(s.trim())

// durationMs parses a Go duration; NaN if it isn't one.
export function durationMs(s: unknown): number {
  if (typeof s === 'number') return s === 0 ? 0 : NaN
  if (typeof s !== 'string' || !validDuration(s)) return NaN
  const units: Record<string, number> = { ns: 1e-6, us: 1e-3, µs: 1e-3, ms: 1, s: 1e3, m: 6e4, h: 3.6e6 }
  let ms = 0
  for (const m of s.trim().matchAll(/([0-9.]+)(ns|us|µs|ms|s|m|h)/g)) ms += parseFloat(m[1]) * units[m[2]]
  return ms
}

export type Errors = Record<string, string>

const kinds = ['sonarr', 'radarr'] as const

const normURL = (v: unknown) => (typeof v === 'string' ? v.trim().replace(/\/+$/, '').toLowerCase() : '')

// secretMoved reports whether the saved secret a placeholder stands for came
// from an entry with a different URL than the one it is in now (path). The
// server never sends a saved secret to another URL, so it must be typed again.
function secretMoved(doc: Obj, saved: Obj, path: Path, v: unknown): boolean {
  if (!isSecretPlaceholder(v)) return false
  const ref = String(v).slice('<secret:'.length, -1).split('.').map((p) => (/^\d+$/.test(p) ? Number(p) : p))
  const urlOf = (o: Obj, p: Path) => normURL(getIn(o, [...p.slice(0, -1), 'url']))
  return urlOf(doc, path) !== urlOf(saved, ref)
}

// validate catches the mistakes the server would reject, so they can be
// shown next to the field. The server validates everything again. saved is
// the document as loaded, for saved secrets whose entry's URL has changed.
export function validate(doc: Obj, saved?: Obj): Errors {
  const errs: Errors = {}
  const secretPaths: Path[] = [
    ...kinds.flatMap((k) => ((doc[k] as Obj[] | undefined) ?? []).map((_, i): Path => [k, i, 'api_key'])),
    ...((doc.download_clients as Obj[] | undefined) ?? []).flatMap((_, i): Path[] => [
      ['download_clients', i, 'password'],
      ['download_clients', i, 'api_key'],
    ]),
    ['prowlarr', 'api_key'],
    ['tracearr', 'api_key'],
  ]
  if (saved)
    for (const p of secretPaths)
      if (secretMoved(doc, saved, p, getIn(doc, p)))
        errs[pathKey(p)] = 'The URL changed: enter this again (a saved secret is only sent to the URL it was saved with)'

  const req = (path: Path, what: string) => {
    const v = getIn(doc, path)
    if (v == null || String(v).trim() === '') errs[pathKey(path)] = `${what} is required`
  }
  // A secret can come from a file instead (its *_file setting).
  const reqSecret = (path: Path, what: string) => {
    if (!hasSecretFile(doc, path)) req(path, what)
  }
  const dur = (path: Path) => {
    const v = getIn(doc, path)
    if (v != null && v !== '' && !validDuration(String(v)))
      errs[pathKey(path)] = 'Use a duration such as 90m, 6h or 1h30m (no d unit)'
  }

  dur(['tick_interval'])
  const hosts = getIn(doc, ['server', 'allowed_hosts'])
  if (Array.isArray(hosts))
    for (const h of hosts.map((v) => String(v).trim())) {
      const name = h.replace(/^\*\./, '')
      const msg = /:\/\/|[/?#@\s]/.test(h)
        ? `${h}: give the host name only, such as improvearr.example.com`
        : name.includes('*')
          ? `${h}: a wildcard can only be a leading *., as in *.example.com`
          : name.includes(':') && !h.includes('[')
            ? `${h}: leave out the port`
            : ''
      if (msg) {
        errs[pathKey(['server', 'allowed_hosts'])] = msg
        break
      }
    }
  const proxies = getIn(doc, ['server', 'trusted_proxies'])
  if (Array.isArray(proxies))
    for (const p of proxies.map((v) => String(v).trim())) {
      const [addr, bits, extra] = p.split('/')
      const v4 = /^\d{1,3}(\.\d{1,3}){3}$/.test(addr)
      const v6 = !v4 && addr.includes(':') && /^\[?[0-9a-fA-F:.]+\]?$/.test(addr)
      const max = v4 ? 32 : 128
      const msg =
        !p || (!v4 && !v6) || extra !== undefined || (bits !== undefined && !(/^\d+$/.test(bits) && +bits <= max))
          ? `${p}: give an IP address or CIDR range, such as 172.16.0.0/12`
          : bits !== undefined && +bits === 0
            ? `${p}: trusting every address would let any client choose its address; list your proxy's address or network`
            : ''
      if (msg) {
        errs[pathKey(['server', 'trusted_proxies'])] = msg
        break
      }
    }
  const names = new Map<string, number>()
  for (const kind of kinds) {
    const list = (doc[kind] as Obj[] | undefined) ?? []
    list.forEach((inst, i) => {
      req([kind, i, 'name'], 'Name')
      req([kind, i, 'url'], 'URL')
      reqSecret([kind, i, 'api_key'], 'API key')
      const n = String(inst?.name ?? '').trim()
      if (n) names.set(n, (names.get(n) ?? 0) + 1)
      rulesErrors(inst?.rules, [kind, i, 'rules'], errs)
    })
  }
  for (const kind of kinds)
    ((doc[kind] as Obj[] | undefined) ?? []).forEach((inst, i) => {
      if ((names.get(String(inst?.name ?? '').trim()) ?? 0) > 1)
        errs[pathKey([kind, i, 'name'])] = 'Another Sonarr/Radarr instance has this name'
    })

  const clientNames = new Map<string, number>()
  const clients = (doc.download_clients as Obj[] | undefined) ?? []
  clients.forEach((c, i) => {
    req(['download_clients', i, 'name'], 'Name')
    req(['download_clients', i, 'url'], 'URL')
    const n = String(c?.name ?? '').trim()
    if (n) clientNames.set(n, (clientNames.get(n) ?? 0) + 1)
    ;((c?.path_mappings as Obj[] | undefined) ?? []).forEach((_, j) => {
      req(['download_clients', i, 'path_mappings', j, 'from'], 'From')
      req(['download_clients', i, 'path_mappings', j, 'to'], 'To')
    })
  })
  clients.forEach((c, i) => {
    if ((clientNames.get(String(c?.name ?? '').trim()) ?? 0) > 1)
      errs[pathKey(['download_clients', i, 'name'])] = 'Another download client has this name'
  })
  const importInstances = kinds.flatMap((k) => ((doc[k] as Obj[] | undefined) ?? []).filter((i) => (i?.mode ?? 'import') === 'import'))
  if (importInstances.length > 0 && clients.length === 0)
    errs['download_clients'] = 'Instances in import mode need at least one download client'

  if (doc.prowlarr != null) {
    req(['prowlarr', 'url'], 'URL')
    reqSecret(['prowlarr', 'api_key'], 'API key')
    dur(['prowlarr', 'interval'])
    const cats = getIn(doc, ['prowlarr', 'categories'])
    if (Array.isArray(cats)) {
      const bad = cats.find((c) => !/^[25]\d{3}$/.test(String(c)))
      if (bad !== undefined)
        errs[pathKey(['prowlarr', 'categories'])] = `${bad}: use a movie (2000-2999) or TV (5000-5999) category`
    }
  }
  if (doc.tracearr != null) {
    req(['tracearr', 'url'], 'URL')
    reqSecret(['tracearr', 'api_key'], 'API key')
    dur(['tracearr', 'cache_ttl'])
  }
  rulesErrors(doc.rules, ['rules'], errs)
  return errs
}

function rulesErrors(rules: unknown, base: Path, errs: Errors) {
  if (!isObj(rules)) return
  for (const k of ['delay', 'max_hold', 'download_timeout', 'fallback_delay']) {
    const v = rules[k]
    if (v != null && v !== '' && !validDuration(String(v)))
      errs[pathKey([...base, k])] = 'Use a duration such as 90m, 6h or 1h30m (no d unit)'
  }
  const f = rules.delay_factor
  if (f != null && (typeof f !== 'number' || f < 0.01 || f > 10)) errs[pathKey([...base, 'delay_factor'])] = 'Between 0.01 and 10'
  const pct = rules.pack_min_upgrade_percent
  if (pct != null && (typeof pct !== 'number' || !Number.isInteger(pct) || pct < 1 || pct > 100))
    errs[pathKey([...base, 'pack_min_upgrade_percent'])] = 'A whole number from 1 to 100'
  const windows = getIn(rules, ['schedule', 'windows'])
  if (Array.isArray(windows))
    windows.forEach((w: Obj, i) => {
      for (const k of ['start', 'end'])
        if (!/^([01]?\d|2[0-3]):[0-5]\d$/.test(String(w?.[k] ?? '')))
          errs[pathKey([...base, 'schedule', 'windows', i, k])] = 'HH:MM'
    })
}
