import { useId, type ReactNode } from 'react'
import { DurationInput, Field, NumberInput, Section, Select, TagsInput, TextInput, Toggle } from './controls'
import { useProfiles, type ProfileSource } from './remote'
import { delIn, durationMs, getIn, has, pathKey, setIn, type Errors, type Obj, type Path } from './doc'

type Kind = 'bool' | 'int' | 'float' | 'duration' | 'select' | 'tags' | 'text' | 'score' | 'windows' | 'timezone'

interface Rule {
  path: string[]
  label: string
  kind: Kind
  help: ReactNode
  def: unknown // improvearr's default when unset
  options?: { value: string; label: string }[]
  placeholder?: string
  min?: number
  max?: number
  step?: number
}

const groups: { title: string; description?: string; rules: Rule[] }[] = [
  {
    title: 'Upgrade limits',
    rules: [
      {
        path: ['quality_profiles'],
        label: 'Quality profiles',
        kind: 'tags',
        def: [],
        placeholder: 'Every profile',
        help: (
          <>
            Only upgrade items that use one of these quality profiles, by name (case-insensitive) or ID. Empty means every
            profile. Profiles differ per instance, so this is usually set on an instance; an instance override with no
            profiles re-enables every profile. Items without a file are unaffected (see <em>Missing items</em>).
          </>
        ),
      },
      {
        path: ['max_upgrades'],
        label: 'Max upgrades',
        kind: 'int',
        def: 0,
        min: 0,
        help: 'Upgrade one episode or movie at most this many times through improvearr. 0 = unlimited.',
      },
      {
        path: ['repacks_bypass_max_upgrades'],
        label: 'Repacks bypass max upgrades',
        kind: 'bool',
        def: false,
        help: 'Let propers/repacks of the existing file’s quality through even once max upgrades is reached, and don’t count them toward it.',
      },
      {
        path: ['packs_bypass_max_upgrades'],
        label: 'Season packs bypass max upgrades',
        kind: 'bool',
        def: false,
        help: 'When a season pack is downloaded for episodes still under max upgrades, also import its files for episodes that reached it, as long as each is an upgrade. Those episodes don’t help the pack qualify. Import mode only.',
      },
      {
        path: ['min_format_score_gain'],
        label: 'Min custom format score gain',
        kind: 'int',
        def: 0,
        help: 'Require custom-format-only upgrades to gain at least this many points more than the quality profile’s own minimum increment.',
      },
      {
        path: ['pack_min_upgrade_percent'],
        label: 'Season pack min upgrade %',
        kind: 'int',
        def: 50,
        min: 1,
        max: 100,
        help: 'A season pack must be an upgrade for at least this percentage of its episodes that have a file. Only those episodes are imported; the others keep their files. Import mode only: in push mode every episode must be an upgrade. 1–100; 100 = every episode.',
      },
    ],
  },
  {
    title: 'Delay',
    description: 'Hold qualifying upgrades for a while so a better release can replace them.',
    rules: [
      {
        path: ['delay'],
        label: 'Delay',
        kind: 'duration',
        def: '0s',
        placeholder: '0 (no hold)',
        help: 'Hold a qualifying upgrade this long, counted from the first qualifying release for the item, so better releases can replace it. The best release is downloaded when the hold ends. Go duration syntax: 90m, 6h, 72h (no d unit).',
      },
      {
        path: ['delay_factor'],
        label: 'Delay factor',
        kind: 'float',
        def: 1,
        min: 0.01,
        max: 10,
        step: 0.05,
        help: 'Scale the delay by the existing file’s quality. A file in the profile’s top enabled quality waits the full delay, one in the bottom enabled quality waits delay × factor, and those in between are spaced evenly. Above 1, lower qualities wait longer. 0.01–10; 1 = off.',
      },
      {
        path: ['repacks_skip_delay'],
        label: 'Repacks skip the delay',
        kind: 'bool',
        def: false,
        help: 'Grab propers/repacks of the existing file’s quality right away. The schedule and playback check still apply.',
      },
      {
        path: ['delay_bypass_quality'],
        label: 'Bypass delay at quality',
        kind: 'text',
        def: '',
        placeholder: 'Off',
        help: 'Releases at or above this quality or quality group (as named in the item’s profile, e.g. Bluray-1080p) skip the delay. Ignored for profiles that don’t contain it. Empty = off.',
      },
      {
        path: ['delay_bypass_format_score'],
        label: 'Bypass delay at CF score',
        kind: 'score',
        def: null,
        placeholder: 'Off',
        help: 'Releases with at least this custom format score skip the delay. With a bypass quality also set, a release must meet both. Empty = off.',
      },
      {
        path: ['fallback_delay'],
        label: 'Fallback delay',
        kind: 'duration',
        def: '15m',
        placeholder: '15m',
        help: 'In import mode, releases beaten by a better one in the same hold stay held as fallbacks. When the release that beat them fails because of the download client (it couldn’t be added, disappeared, failed or hit the download timeout), wait this long before a fallback takes over its episodes. A failed or rejected import, or a manual reject, hands over at once. 0 = at once.',
      },
      {
        path: ['max_hold'],
        label: 'Max hold',
        kind: 'duration',
        def: '0s',
        placeholder: '0 (keep forever)',
        help: 'Give up on held releases still blocked by the schedule or playback this long after their delay ended. Time spent waiting for the *arr’s own download, or for another release of the same hold, doesn’t count. 0 = keep forever.',
      },
    ],
  },
  {
    title: 'Schedule',
    description: 'Limit when upgrades may download or be imported.',
    rules: [
      {
        path: ['schedule', 'gate'],
        label: 'Restrict',
        kind: 'select',
        def: 'import',
        options: [
          { value: 'import', label: 'Imports' },
          { value: 'download', label: 'Downloads' },
          { value: 'both', label: 'Downloads and imports' },
        ],
        help: 'What the time windows restrict: when upgrades are imported (replacing the file), when they start downloading, or both.',
      },
      {
        path: ['schedule', 'timezone'],
        label: 'Timezone',
        kind: 'timezone',
        def: '',
        placeholder: 'System local time',
        help: 'IANA timezone the windows are in, e.g. Europe/London. Empty = the system’s local time.',
      },
      {
        path: ['schedule', 'windows'],
        label: 'Allowed windows',
        kind: 'windows',
        def: [],
        help: 'Time windows when the restricted step is allowed. A window whose end is before its start wraps past midnight. No days selected = every day. No windows = any time.',
      },
    ],
  },
  {
    title: 'Playback',
    rules: [
      {
        path: ['playback', 'enabled'],
        label: 'Wait while watched',
        kind: 'bool',
        def: false,
        help: 'Ask Tracearr whether anyone is watching and don’t replace the file (or push) until they stop. If Tracearr can’t be reached, nothing is imported. Needs Tracearr to be set up.',
      },
      {
        path: ['playback', 'scope'],
        label: 'Counts as watched',
        kind: 'select',
        def: 'item',
        options: [
          { value: 'item', label: 'That episode or movie' },
          { value: 'series', label: 'Any episode of the show' },
          { value: 'any', label: 'Anything at all' },
        ],
        help: 'What has to be playing to hold off the import.',
      },
    ],
  },
  {
    title: 'Downloads',
    rules: [
      {
        path: ['download_timeout'],
        label: 'Download timeout',
        kind: 'duration',
        def: '24h',
        placeholder: '24h',
        help: 'Fail and blocklist downloads that haven’t finished in this time. 0 = never.',
      },
      {
        path: ['torrent_timeout_action'],
        label: 'Torrent timeout action',
        kind: 'select',
        def: 'delete_if_empty',
        options: [
          { value: 'delete', label: 'Delete and blocklist' },
          { value: 'delete_if_empty', label: 'Delete and blocklist if stalled at 0%' },
          { value: 'none', label: 'Keep waiting' },
        ],
        help: 'What to do with a torrent that reaches the download timeout. “Delete and blocklist if stalled at 0%” keeps torrents that have downloaded anything, which helps avoid hit-and-runs. Usenet downloads are always removed.',
      },
      {
        path: ['remove_after_import'],
        label: 'Remove torrents after import',
        kind: 'bool',
        def: false,
        help: 'Remove torrents from the client after import instead of letting them seed. Usenet jobs are always removed.',
      },
      {
        path: ['reject_action'],
        label: 'Reject action',
        kind: 'select',
        def: 'keep',
        options: [
          { value: 'keep', label: 'Keep the download' },
          { value: 'delete', label: 'Delete the download and its files' },
        ],
        help: 'What Reject does to a download improvearr already started. “Keep the download” only rejects the release in improvearr and leaves the download client alone.',
      },
    ],
  },
  {
    title: 'Missing items',
    rules: [
      {
        path: ['missing'],
        label: 'Releases for missing items',
        kind: 'select',
        def: 'ignore',
        options: [
          { value: 'ignore', label: 'Ignore (leave to the *arr)' },
          { value: 'passthrough', label: 'Pass through to the *arr' },
        ],
        help: 'What to do with releases for items that have no file yet: leave them to the *arr’s own RSS, or push them straight to the *arr. With ignore, a release that beats a first download the *arr is still fetching is held until that download is imported.',
      },
    ],
  },
]

// countOverrides counts the rules an instance sets itself.
export function countOverrides(rules: unknown) {
  return groups.reduce((n, g) => n + g.rules.filter((r) => has(rules, r.path)).length, 0)
}

const days = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun']

function Windows({ value, onChange, disabled, errors, base }: { value: Obj[]; onChange: (v: Obj[]) => void; disabled?: boolean; errors: Errors; base: Path }) {
  return (
    <div className="windows">
      {value.length === 0 && <div className="field-hint">No windows: any time.</div>}
      {value.map((w, i) => {
        const set = (k: string, v: unknown) => onChange(value.map((x, j) => (j === i ? setIn(x ?? {}, [k], v) : x)))
        const wd: string[] = Array.isArray(w?.days) ? w.days : []
        const wraps = w?.start && w?.end && String(w.end) < String(w.start)
        return (
          <div key={i} className="window">
            <div className="days" role="group" aria-label="Days">
              {days.map((d) => (
                <button
                  key={d}
                  type="button"
                  disabled={disabled}
                  className={`day${wd.includes(d) ? ' on' : ''}`}
                  aria-pressed={wd.includes(d)}
                  onClick={() => {
                    const next = wd.includes(d) ? wd.filter((x) => x !== d) : days.filter((x) => x === d || wd.includes(x))
                    onChange(value.map((x, j) => (j === i ? (next.length ? setIn(x, ['days'], next) : delIn(x, ['days'])) : x)))
                  }}
                >
                  {d.slice(0, 2)}
                </button>
              ))}
            </div>
            <div className="times">
              <input
                type="time"
                className={`input${errors[pathKey([...base, i, 'start'])] ? ' invalid' : ''}`}
                value={w?.start ?? ''}
                disabled={disabled}
                onChange={(e) => set('start', e.target.value)}
                aria-label="Start"
              />
              <span className="sub">to</span>
              <input
                type="time"
                className={`input${errors[pathKey([...base, i, 'end'])] ? ' invalid' : ''}`}
                value={w?.end ?? ''}
                disabled={disabled}
                onChange={(e) => set('end', e.target.value)}
                aria-label="End"
              />
              {wraps && <span className="sub">next day</span>}
              {!disabled && (
                <button type="button" className="icon-btn danger" title="Remove window" onClick={() => onChange(value.filter((_, j) => j !== i))}>
                  ×
                </button>
              )}
            </div>
            {wd.length === 0 && <div className="field-hint">Every day</div>}
          </div>
        )
      })}
      {!disabled && (
        <button type="button" className="btn small" onClick={() => onChange([...value, { start: '01:00', end: '07:00' }])}>
          + Add window
        </button>
      )}
    </div>
  )
}

// ProfilePicker edits quality_profiles: typed names or IDs, plus the
// profiles each instance actually has, one click to add. Entries that match no
// profile of any instance are flagged.
function ProfilePicker({
  value,
  onChange,
  disabled,
  placeholder,
  sources,
}: {
  value: string[]
  onChange: (v: string[]) => void
  disabled?: boolean
  placeholder?: string
  sources: ProfileSource[]
}) {
  const { bySource, reload } = useProfiles(sources)
  const loaded = bySource.flatMap((b) => (b.state && !b.state.loading && b.state.profiles ? b.state.profiles : []))
  const allLoaded = bySource.length > 0 && bySource.every((b) => b.state && !b.state.loading && b.state.profiles)
  const lower = new Set(value.map((v) => v.trim().toLowerCase()))
  const known = (v: string | number) => {
    const s = String(v).trim().toLowerCase()
    return loaded.some((p) => p.name.toLowerCase() === s || String(p.id) === s)
  }
  const many = bySource.length > 1
  return (
    <div className="profiles">
      <TagsInput
        value={value}
        disabled={disabled}
        placeholder={placeholder}
        onChange={(l) => onChange(l.map(String))}
        flag={allLoaded ? (v) => (known(v) ? undefined : 'No instance has a quality profile with this name or ID') : undefined}
      />
      {!disabled && (
        <div className="profile-sources">
          {bySource.length === 0 && <span className="sub">Add a Sonarr or Radarr instance to pick from its profiles.</span>}
          {bySource.map(({ source, state }) => {
            const avail = state && !state.loading ? (state.profiles ?? []).filter((p) => !lower.has(p.name.toLowerCase()) && !lower.has(String(p.id))) : []
            return (
              <div key={source.kind + source.name} className="profile-source">
                {many && <span className="sub source-name">{source.name || source.kind}:</span>}
                {!state ? (
                  <span className="sub">enter its URL and API key to list its profiles</span>
                ) : state.loading ? (
                  <span className="sub">loading profiles…</span>
                ) : state.error ? (
                  <span className="sub bad-text" title={state.error}>
                    couldn’t list profiles: {state.error.length > 80 ? state.error.slice(0, 80) + '…' : state.error}
                  </span>
                ) : avail.length === 0 ? (
                  <span className="sub">{state.profiles?.length ? 'all added' : 'no profiles'}</span>
                ) : (
                  avail.map((p) => (
                    <button key={p.id} type="button" className="chip" title={`Add ${p.name} (ID ${p.id})`} onClick={() => onChange([...value, p.name])}>
                      + {p.name}
                    </button>
                  ))
                )}
              </div>
            )
          })}
          {bySource.some((b) => b.state) && (
            <button type="button" className="link-btn" onClick={reload} title="List the profiles again">
              Refresh
            </button>
          )}
        </div>
      )}
    </div>
  )
}

let timezones: string[] | undefined
function timezoneList() {
  if (!timezones) {
    try {
      timezones = (Intl as unknown as { supportedValuesOf(k: string): string[] }).supportedValuesOf('timeZone')
    } catch {
      timezones = []
    }
  }
  return timezones
}

function fmtDuration(ms: number) {
  if (!isFinite(ms) || ms <= 0) return ''
  const m = Math.round(ms / 60000)
  if (m < 60) return ''
  const d = Math.floor(m / 1440)
  const h = Math.floor((m % 1440) / 60)
  const mm = m % 60
  return [d && `${d}d`, h && `${h}h`, mm && `${mm}m`].filter(Boolean).join(' ')
}

// RulesEditor edits a rules map. With `inherited` set (an instance), each
// rule is either inherited from the global rules (shown, read-only) or
// overridden; without it (global rules), unset rules show their default.
export function RulesEditor({
  value,
  onChange,
  inherited,
  errors,
  base,
  tracearr,
  profileSources = [],
}: {
  value: unknown
  onChange: (next: Obj | undefined) => void
  inherited?: unknown
  errors: Errors
  base: Path
  tracearr: boolean
  // Instances whose quality profiles are offered for the quality_profiles rule.
  profileSources?: ProfileSource[]
}) {
  const instance = inherited !== undefined
  const rules = (value && typeof value === 'object' ? value : {}) as Obj
  const tzId = useId()

  const commit = (next: Obj) => onChange(Object.keys(next).length ? next : undefined)
  const set = (r: Rule, v: unknown) => commit(setIn(rules, r.path, v))
  const clear = (r: Rule) => commit(delIn(rules, r.path, 0))

  const control = (r: Rule, v: unknown, disabled: boolean) => {
    const err = errors[pathKey([...base, ...r.path])]
    // Unset in the global rules removes the key; in an instance an override is
    // kept even when empty ("" / null / [] turn a rule off for the instance).
    const unset = (empty: unknown) => (instance ? set(r, empty) : clear(r))
    switch (r.kind) {
      case 'bool':
        return <Toggle checked={!!v} disabled={disabled} onChange={(b) => set(r, b)} />
      case 'int':
      case 'float':
        return (
          <NumberInput
            value={v as number}
            min={r.min}
            max={r.max}
            step={r.kind === 'float' ? (r.step ?? 'any') : 1}
            disabled={disabled}
            invalid={!!err}
            placeholder={String(r.def)}
            onChange={(n) => (n === undefined ? (instance ? set(r, r.def) : clear(r)) : set(r, r.kind === 'int' ? Math.trunc(n) : n))}
          />
        )
      case 'score':
        return (
          <NumberInput
            value={v as number | null}
            step={1}
            disabled={disabled}
            placeholder={r.placeholder}
            onChange={(n) => (n === undefined ? unset(null) : set(r, Math.trunc(n)))}
          />
        )
      case 'duration': {
        const human = fmtDuration(durationMs(v))
        return (
          <div className="with-suffix">
            <DurationInput value={v} disabled={disabled} placeholder={r.placeholder} onChange={(s) => (s === undefined ? (instance ? set(r, '0s') : clear(r)) : set(r, s))} />
            {human && human.replace(/ /g, '') !== String(v) && !err && <span className="sub">{human}</span>}
          </div>
        )
      }
      case 'select':
        return <Select value={String(v ?? r.def)} options={r.options!} disabled={disabled} onChange={(s) => set(r, s)} />
      case 'text':
        return <TextInput value={v as string} disabled={disabled} placeholder={r.placeholder} onChange={(s) => (s === '' ? unset('') : set(r, s))} />
      case 'timezone':
        return (
          <>
            <TextInput value={v as string} disabled={disabled} placeholder={r.placeholder} list={tzId} onChange={(s) => (s === '' ? unset('') : set(r, s))} />
            <datalist id={tzId}>
              {timezoneList().map((z) => (
                <option key={z} value={z} />
              ))}
            </datalist>
          </>
        )
      case 'tags':
        return (
          <ProfilePicker
            value={Array.isArray(v) ? v.map(String) : []}
            disabled={disabled}
            placeholder={instance && !disabled ? 'Every profile' : r.placeholder}
            sources={profileSources}
            onChange={(list) => (list.length === 0 ? unset([]) : set(r, list))}
          />
        )
      case 'windows':
        return (
          <Windows
            value={Array.isArray(v) ? v : []}
            disabled={disabled}
            errors={errors}
            base={[...base, ...r.path]}
            onChange={(list) => (list.length === 0 ? unset([]) : set(r, list))}
          />
        )
    }
  }

  return (
    <div className="rules">
      {groups.map((g) => (
        <Section key={g.title} title={g.title} description={g.description}>
          {g.title === 'Playback' && !tracearr && (
            <div className="note">Tracearr isn’t set up, so the playback check can’t run. Set it up on the Tracearr tab.</div>
          )}
          {g.rules.map((r) => {
            const overridden = has(rules, r.path)
            const inheritedValue = getIn(inherited, r.path)
            // Unset values show as a placeholder naming the default, except
            // toggles and menus, which always show a value.
            const orDefault = (x: unknown) => x ?? (r.kind === 'bool' || r.kind === 'select' ? r.def : undefined)
            const v = orDefault(instance && !overridden ? inheritedValue : getIn(rules, r.path))
            const err = errors[pathKey([...base, ...r.path])]
            return (
              <Field
                key={r.path.join('.')}
                label={r.label}
                help={r.help}
                error={err}
                muted={instance && !overridden}
                aside={
                  instance && (
                    <label className="override" title={overridden ? 'Use the global rule instead' : 'Set this rule for this instance only'}>
                      <input
                        type="checkbox"
                        checked={overridden}
                        onChange={(e) => (e.target.checked ? set(r, inheritedValue ?? r.def) : clear(r))}
                      />
                      Override
                    </label>
                  )
                }
              >
                {control(r, v, instance && !overridden)}
              </Field>
            )
          })}
        </Section>
      ))}
    </div>
  )
}
