import { useEffect, useState } from 'react'
import { api, type LoginMode } from '../api'
import { Field, Section, TextInput } from './controls'

// Login shows and changes the web UI login. It is kept in improvearr's
// database as a hash, not in config.yml, so it is changed here rather than
// through the settings document, and takes effect at once.
export function Login() {
  const [mode, setMode] = useState<LoginMode>()
  const [error, setError] = useState<string>()
  const [form, setForm] = useState<'change' | 'disable'>()

  useEffect(() => {
    api.loginState().then((r) => setMode(r.mode), (e) => setError((e as Error).message))
  }, [])

  const enabled = mode === 'enabled'
  return (
    <Section
      title="Login"
      description="The username and password for the web UI. They are stored in improvearr’s database as a hash, so improvearr can’t show them. Changing them signs everyone else out."
    >
      {mode === undefined && !error && <div className="sub">Loading…</div>}
      {error && !form && <div className="note warn">{error}</div>}
      {mode !== undefined && !enabled && (
        <div className="note warn">
          The web UI has no login. Anyone who can reach improvearr can use it, change these settings and read its API key. Only run it like this
          if improvearr is protected another way, such as a reverse proxy with its own login.
        </div>
      )}
      {enabled && !form && (
        <div className="btn-group" style={{ marginTop: 8 }}>
          <button type="button" className="btn" onClick={() => setForm('change')}>
            Change username or password
          </button>
          <button type="button" className="btn danger-outline" onClick={() => setForm('disable')}>
            Turn off login
          </button>
        </div>
      )}
      {mode !== undefined && (form === 'change' || !enabled) && (
        <LoginForm needCurrent={enabled} onCancel={enabled ? () => setForm(undefined) : undefined} />
      )}
      {enabled && form === 'disable' && <DisableForm onCancel={() => setForm(undefined)} />}
    </Section>
  )
}

function Current({ user, pass, setUser, setPass }: { user: string; pass: string; setUser: (v: string) => void; setPass: (v: string) => void }) {
  return (
    <>
      <Field label="Current username">
        <TextInput value={user} autoComplete="username" onChange={setUser} />
      </Field>
      <Field label="Current password">
        <TextInput type="password" value={pass} autoComplete="current-password" onChange={setPass} />
      </Field>
    </>
  )
}

// MIN_PASSWORD_LENGTH matches auth.MinPasswordLength on the server.
const MIN_PASSWORD_LENGTH = 8

function LoginForm({ needCurrent, onCancel }: { needCurrent: boolean; onCancel?: () => void }) {
  const [curUser, setCurUser] = useState('')
  const [curPass, setCurPass] = useState('')
  const [user, setUser] = useState('')
  const [pass, setPass] = useState('')
  const [confirm, setConfirm] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const mismatch = confirm !== '' && pass !== confirm
  const tooShort = pass !== '' && [...pass].length < MIN_PASSWORD_LENGTH
  const ready = user.trim() !== '' && pass !== '' && !tooShort && pass === confirm && (!needCurrent || (curUser !== '' && curPass !== ''))

  const submit = async () => {
    setBusy(true)
    try {
      await api.setLogin(needCurrent ? { current_username: curUser, current_password: curPass, username: user, password: pass } : { username: user, password: pass })
      // The reply signs this browser in with the new login; reload so the
      // page offers to sign out.
      location.reload()
    } catch (e) {
      setError((e as Error).message)
      setBusy(false)
    }
  }
  return (
    <>
      {needCurrent && <Current user={curUser} pass={curPass} setUser={setCurUser} setPass={setCurPass} />}
      <Field label={needCurrent ? 'New username' : 'Username'}>
        <TextInput value={user} autoComplete="off" onChange={setUser} />
      </Field>
      <Field
        label={needCurrent ? 'New password' : 'Password'}
        error={tooShort ? `At least ${MIN_PASSWORD_LENGTH} characters` : undefined}
      >
        <TextInput type="password" value={pass} invalid={tooShort} autoComplete="new-password" onChange={setPass} />
      </Field>
      <Field label="Repeat password" error={mismatch ? 'The passwords don’t match' : undefined}>
        <TextInput type="password" value={confirm} invalid={mismatch} autoComplete="new-password" onChange={setConfirm} />
      </Field>
      {error && <div className="note warn">{error}</div>}
      <div className="btn-group">
        <button type="button" className="btn primary" disabled={!ready || busy} onClick={submit}>
          {busy ? 'Saving…' : needCurrent ? 'Change login' : 'Set up login'}
        </button>
        {onCancel && (
          <button type="button" className="btn" disabled={busy} onClick={onCancel}>
            Cancel
          </button>
        )}
      </div>
    </>
  )
}

function DisableForm({ onCancel }: { onCancel: () => void }) {
  const [curUser, setCurUser] = useState('')
  const [curPass, setCurPass] = useState('')
  const [ack, setAck] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const submit = async () => {
    setBusy(true)
    try {
      await api.disableLogin({ current_username: curUser, current_password: curPass })
      location.reload()
    } catch (e) {
      setError((e as Error).message)
      setBusy(false)
    }
  }
  return (
    <>
      <div className="note warn">
        Without a login, anyone who can reach improvearr can use it: change its settings, grab and import releases, and read its API key. Only do
        this if improvearr is protected another way, such as a reverse proxy that asks for its own login, or a network only you can reach.
      </div>
      <Current user={curUser} pass={curPass} setUser={setCurUser} setPass={setCurPass} />
      <label className="check">
        <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} /> I understand the risk. improvearr is protected another way.
      </label>
      {error && <div className="note warn">{error}</div>}
      <div className="btn-group">
        <button type="button" className="btn danger-outline" disabled={!ack || !curUser || !curPass || busy} onClick={submit}>
          {busy ? 'Turning off…' : 'Turn off login'}
        </button>
        <button type="button" className="btn" disabled={busy} onClick={onCancel}>
          Cancel
        </button>
      </div>
    </>
  )
}
