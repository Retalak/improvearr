import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'

// Tooltip is a button whose tip shows on hover (mouse), focus or tap, so it
// works on touch screens where a title attribute never shows. Tapping it again,
// tapping elsewhere or pressing Escape closes it. The tip is fixed-positioned so
// panels can't clip it, and kept on screen.
export function Tooltip({
  tip,
  className,
  label,
  children,
}: {
  tip: ReactNode
  className?: string
  label?: string
  children: ReactNode
}) {
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<{ top: number; left: number; above: boolean }>()
  const btn = useRef<HTMLButtonElement>(null)
  const tipRef = useRef<HTMLSpanElement>(null)
  const pointer = useRef('')
  const id = useId()

  // Placed below the trigger (above when there's no room), kept on screen, and
  // moved with the page rather than closed, since tapping it on a phone can scroll.
  const place = useCallback(() => {
    if (!btn.current) return
    const r = btn.current.getBoundingClientRect()
    const w = tipRef.current?.offsetWidth ?? 300
    const h = tipRef.current?.offsetHeight ?? 80
    const left = Math.max(8, Math.min(r.left, window.innerWidth - w - 8))
    const above = r.bottom + h + 12 > window.innerHeight && r.top > h + 12
    setPos({ top: above ? r.top - h - 8 : r.bottom + 8, left, above })
  }, [])

  useLayoutEffect(() => {
    if (open) place()
  }, [open, place])

  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false)
    // Safari doesn't focus a tapped button, so blur alone can't close it.
    const onDown = (e: PointerEvent) => !btn.current?.contains(e.target as Node) && setOpen(false)
    window.addEventListener('scroll', place, true)
    window.addEventListener('resize', place)
    window.addEventListener('keydown', onKey)
    document.addEventListener('pointerdown', onDown)
    return () => {
      window.removeEventListener('scroll', place, true)
      window.removeEventListener('resize', place)
      window.removeEventListener('keydown', onKey)
      document.removeEventListener('pointerdown', onDown)
    }
  }, [open, place])

  return (
    <>
      <button
        ref={btn}
        type="button"
        className={className}
        aria-label={label}
        aria-describedby={open ? id : undefined}
        // Hover only for a mouse: a tap sends emulated mouse events that would close it again.
        onPointerEnter={(e) => e.pointerType === 'mouse' && setOpen(true)}
        onPointerLeave={(e) => e.pointerType === 'mouse' && setOpen(false)}
        onPointerDown={(e) => (pointer.current = e.pointerType)}
        // Keyboard focus opens it; a tap's focus is left to the click, which toggles.
        onFocus={() => !pointer.current && setOpen(true)}
        onBlur={() => setOpen(false)}
        onClick={(e) => {
          e.preventDefault()
          // A mouse click keeps it open (hover already opened it); a tap toggles it.
          if (pointer.current === 'mouse') setOpen(true)
          else if (pointer.current) setOpen((o) => !o)
          else setOpen(true) // keyboard
          pointer.current = ''
        }}
      >
        {children}
      </button>
      {open && (
        <span
          ref={tipRef}
          id={id}
          role="tooltip"
          className={`help-tip${pos?.above ? ' above' : ''}`}
          style={pos ? { top: pos.top, left: pos.left } : { visibility: 'hidden', top: 0, left: 0 }}
        >
          {tip}
        </span>
      )}
    </>
  )
}
