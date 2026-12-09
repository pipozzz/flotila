export const toasts = $state({ list: [] })
let seq = 0
export function toast(message, tone = 'ok', ms = 3500) {
  const id = ++seq
  toasts.list.push({ id, message, tone })
  setTimeout(() => (toasts.list = toasts.list.filter((t) => t.id !== id)), ms)
}
