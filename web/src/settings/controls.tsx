import { useEffect, useState, type ReactNode } from 'react'
import { isSecretPlaceholder, validDuration } from './doc'
import { Tooltip } from '../Tooltip'

// Help is a "?" icon whose explanation shows on hover, focus or tap.
export function Help({ children }: { children: ReactNode }) {
  return (
    <span className="help">
      <Tooltip tip={children} className="help-btn" label="Help">
        ?
      </Tooltip>
    </span>
  )
}

export const RestartTag = () => (
  <span className="tag restart" title="Takes effect after improvearr restarts">
    restart
  </span>
)

// Field is one labelled setting: label (with help and tags) on the left, the
// control and its error or hint on the right.
export function Field({
  label,
  help,
  restart,
  error,
  hint,
  aside,
  muted,
  children,
}: {
  label: ReactNode
  help?: ReactNode
  restart?: boolean
  error?: string
  hint?: ReactNode
  aside?: ReactNode
  muted?: boolean
  children: ReactNode
}) {
  return (
    <div className={`field${error ? ' invalid' : ''}${muted ? ' muted' : ''}`}>
      <div className="field-label">
        <label>{label}</label>
        {help && <Help>{help}</Help>}
        {restart && <RestartTag />}
      </div>
      <div className="field-control">
        <div className="field-row">
          <div className="field-input">{children}</div>
          {aside}
        </div>
        {error ? <div className="field-error">{error}</div> : hint ? <div className="field-hint">{hint}</div> : null}
      </div>
    </div>
  )
}

export function Section({
  title,
  help,
  actions,
  description,
  children,
}: {
  title: ReactNode
  help?: ReactNode
  actions?: ReactNode
  description?: ReactNode
  children: ReactNode
}) {
  return (
    <section className="panel">
      <header className="panel-head">
        <h3>
          {title}
          {help && <Help>{help}</Help>}
        </h3>
        {actions && <div className="panel-actions">{actions}</div>}
      </header>
      {description && <p className="panel-desc">{description}</p>}
      <div className="panel-body">{children}</div>
    </section>
  )
}

type InputProps = {
  value: string | number | undefined | null
  onChange: (v: string) => void
  placeholder?: string
  disabled?: boolean
  mono?: boolean
  type?: string
  invalid?: boolean
  list?: string
  autoComplete?: string
}

export function TextInput({ value, onChange, placeholder, disabled, mono, type = 'text', invalid, list, autoComplete }: InputProps) {
  return (
    <input
      className={`input${mono ? ' mono' : ''}${invalid ? ' invalid' : ''}`}
      type={type}
      value={value ?? ''}
      placeholder={placeholder}
      disabled={disabled}
      list={list}
      spellCheck={false}
      autoComplete={autoComplete ?? 'off'}
      onChange={(e) => onChange(e.target.value)}
    />
  )
}

// NumberInput reports undefined for an empty box.
export function NumberInput({
  value,
  onChange,
  min,
  max,
  step,
  placeholder,
  disabled,
  invalid,
}: {
  value: number | undefined | null
  onChange: (v: number | undefined) => void
  min?: number
  max?: number
  step?: number | 'any'
  placeholder?: string
  disabled?: boolean
  invalid?: boolean
}) {
  // Keep what's typed ("0." on the way to "0.5") while the parsed value drives the document.
  const [text, setText] = useState(value == null ? '' : String(value))
  useEffect(() => {
    if (value == null ? text !== '' : Number(text) !== value) setText(value == null ? '' : String(value))
  }, [value])
  return (
    <input
      className={`input num${invalid ? ' invalid' : ''}`}
      type="number"
      inputMode="decimal"
      value={text}
      min={min}
      max={max}
      step={step}
      placeholder={placeholder}
      disabled={disabled}
      onChange={(e) => {
        setText(e.target.value)
        const t = e.target.value.trim()
        if (t === '') onChange(undefined)
        else if (!isNaN(Number(t))) onChange(Number(t))
      }}
    />
  )
}

export function Toggle({
  checked,
  onChange,
  disabled,
  label,
}: {
  checked: boolean
  onChange: (v: boolean) => void
  disabled?: boolean
  label?: ReactNode
}) {
  return (
    <label className={`toggle${disabled ? ' disabled' : ''}`}>
      <input type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span className="toggle-track" aria-hidden="true">
        <span className="toggle-thumb" />
      </span>
      {label && <span className="toggle-label">{label}</span>}
    </label>
  )
}

export function Select<T extends string>({
  value,
  onChange,
  options,
  disabled,
}: {
  value: T
  onChange: (v: T) => void
  options: { value: T; label: string }[]
  disabled?: boolean
}) {
  return (
    <select className="input" value={value} disabled={disabled} onChange={(e) => onChange(e.target.value as T)}>
      {options.map((o) => (
        <option key={o.value} value={o.value}>
          {o.label}
        </option>
      ))}
    </select>
  )
}

// DurationInput edits a Go duration string. Empty reports undefined.
export function DurationInput({
  value,
  onChange,
  placeholder,
  disabled,
}: {
  value: unknown
  onChange: (v: string | undefined) => void
  placeholder?: string
  disabled?: boolean
}) {
  const s = value == null ? '' : String(value)
  return (
    <TextInput
      mono
      value={s}
      placeholder={placeholder}
      disabled={disabled}
      invalid={s !== '' && !validDuration(s)}
      onChange={(v) => onChange(v.trim() === '' ? undefined : v.trim())}
    />
  )
}

// SecretInput edits an API key or password. A saved secret comes as a
// placeholder: the box shows it as saved, and typing replaces it. A secret
// read from a file (the field's *_file setting) can only be changed there.
export function SecretInput({
  value,
  onChange,
  placeholder,
  invalid,
  file,
}: {
  value: unknown
  onChange: (v: string | undefined) => void
  placeholder?: string
  invalid?: boolean
  file?: unknown
}) {
  const saved = isSecretPlaceholder(value)
  const [show, setShow] = useState(false)
  if (typeof file === 'string' && file.trim() !== '')
    return (
      <div className="secret">
        <input className="input mono" readOnly value={`Read from ${file}`} title="Set by a *_file setting in the config file: change the secret in that file" />
      </div>
    )
  return (
    <div className="secret">
      <input
        className={`input mono${invalid ? ' invalid' : ''}`}
        type={show ? 'text' : 'password'}
        value={saved ? '' : String(value ?? '')}
        placeholder={saved ? '•••••••• saved; type to replace' : placeholder}
        autoComplete="new-password"
        spellCheck={false}
        onChange={(e) => onChange(e.target.value === '' ? undefined : e.target.value)}
      />
      {!saved && value ? (
        <button type="button" className="icon-btn" onClick={() => setShow((s) => !s)} title={show ? 'Hide' : 'Show'}>
          <EyeIcon off={show} />
        </button>
      ) : null}
      {saved && (
        <button type="button" className="link-btn" onClick={() => onChange(undefined)} title="Remove the saved value">
          Clear
        </button>
      )}
    </div>
  )
}

export function EyeIcon({ off }: { off?: boolean }) {
  return (
    <svg viewBox="0 0 24 24" aria-hidden="true" className="icon">
      <path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12z" />
      <circle cx="12" cy="12" r="3" />
      {off && <path d="M4 4l16 16" />}
    </svg>
  )
}

export function CopyIcon() {
  return (
    <svg viewBox="0 0 24 24" aria-hidden="true" className="icon">
      <rect x="9" y="9" width="11" height="11" rx="2" />
      <path d="M5 15V5a2 2 0 0 1 2-2h8" />
    </svg>
  )
}

// TagsInput edits a list of short values: Enter or comma adds one.
export function TagsInput({
  value,
  onChange,
  numeric,
  placeholder,
  disabled,
  flag,
}: {
  value: (string | number)[]
  onChange: (v: (string | number)[]) => void
  numeric?: boolean
  placeholder?: string
  disabled?: boolean
  // flag returns a warning for a value (shown on hover), or undefined.
  flag?: (v: string | number) => string | undefined
}) {
  const [text, setText] = useState('')
  const add = () => {
    const parts = text
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean)
    if (!parts.length) return
    const vals = parts.map((p) => (numeric || /^\d+$/.test(p) ? (isNaN(Number(p)) ? p : Number(p)) : p))
    if (numeric && vals.some((v) => typeof v !== 'number')) return
    onChange([...value, ...vals.filter((v) => !value.includes(v))])
    setText('')
  }
  return (
    <div className={`tags input${disabled ? ' disabled' : ''}`}>
      {value.map((v, i) => (
        <span key={`${v}-${i}`} className={`tag-chip${flag?.(v) ? ' flagged' : ''}`} title={flag?.(v)}>
          {flag?.(v) && <span aria-hidden="true">⚠ </span>}
          {v}
          {!disabled && (
            <button type="button" aria-label={`Remove ${v}`} onClick={() => onChange(value.filter((_, j) => j !== i))}>
              ×
            </button>
          )}
        </span>
      ))}
      {!disabled && (
        <input
          value={text}
          inputMode={numeric ? 'numeric' : undefined}
          placeholder={value.length ? '' : placeholder}
          onChange={(e) => setText(e.target.value)}
          onBlur={add}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ',') {
              e.preventDefault()
              add()
            } else if (e.key === 'Backspace' && text === '' && value.length) onChange(value.slice(0, -1))
          }}
        />
      )}
    </div>
  )
}

// copyText copies to the clipboard, falling back to execCommand where the
// Clipboard API is unavailable (plain http on a LAN address).
export async function copyText(s: string) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(s)
      return true
    }
  } catch {
    /* fall through */
  }
  const ta = document.createElement('textarea')
  ta.value = s
  ta.setAttribute('readonly', '')
  ta.style.position = 'fixed'
  ta.style.opacity = '0'
  document.body.appendChild(ta)
  ta.select()
  let ok = false
  try {
    ok = document.execCommand('copy')
  } catch {
    ok = false
  }
  ta.remove()
  return ok
}

// CopyButton copies a value and briefly confirms it.
export function CopyButton({ get, label = 'Copy', disabled }: { get: () => string | Promise<string>; label?: string; disabled?: boolean }) {
  const [state, setState] = useState<'idle' | 'ok' | 'fail'>('idle')
  useEffect(() => {
    if (state === 'idle') return
    const t = setTimeout(() => setState('idle'), 1500)
    return () => clearTimeout(t)
  }, [state])
  return (
    <button
      type="button"
      className="btn"
      disabled={disabled}
      onClick={async () => setState((await copyText(await get())) ? 'ok' : 'fail')}
    >
      <CopyIcon />
      {state === 'ok' ? 'Copied' : state === 'fail' ? 'Copy failed' : label}
    </button>
  )
}
