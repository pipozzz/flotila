import { traceFor } from './tracelinks.js'

export const toasts = $state({ list: [] })
let seq = 0
// action: {label, run} shows a button (Undo); it closes the toast.
// A failure whose request named its trace (admins) offers it.
export function toast(message, tone = 'ok', ms = 3500, action) {
  const id = ++seq
  const trace = tone === 'bad' && !action ? traceFor(message) : ''
  if (trace) { action = { label: 'Trace', run: () => { location.hash = `#/traces?trace=${trace}` } }; ms = Math.max(ms, 8000) }
  toasts.list.push({ id, message, tone, action })
  setTimeout(() => dismiss(id), ms)
  return id
}
export function dismiss(id) {
  toasts.list = toasts.list.filter((t) => t.id !== id)
}
