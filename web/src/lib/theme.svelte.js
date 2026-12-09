// system → light → dark. "system" follows the OS live.
const read = () => { try { return localStorage.getItem('theme') ?? 'system' } catch { return 'system' } }
export const theme = $state({ mode: read() })
const mq = matchMedia('(prefers-color-scheme: dark)')

export function applyTheme() {
  const dark = theme.mode === 'dark' || (theme.mode === 'system' && mq.matches)
  document.documentElement.classList.toggle('dark', dark)
  try { theme.mode === 'system' ? localStorage.removeItem('theme') : localStorage.setItem('theme', theme.mode) } catch {}
}
export function setTheme(m) { theme.mode = m; applyTheme() }
export function cycleTheme() { setTheme({ system: 'light', light: 'dark', dark: 'system' }[theme.mode]) }
mq.addEventListener('change', applyTheme)
