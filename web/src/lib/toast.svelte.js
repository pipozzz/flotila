export const toasts = $state({ list: [] })
let seq = 0
// action: {label, run} shows a button (Undo); it closes the toast.
export function toast(message, tone = 'ok', ms = 3500, action) {
  const id = ++seq
  toasts.list.push({ id, message, tone, action })
  setTimeout(() => dismiss(id), ms)
  return id
}
export function dismiss(id) {
  toasts.list = toasts.list.filter((t) => t.id !== id)
}
