// How the UI looks (#758): the theme (system → light → dark), the contrast
// (system follows prefers-contrast: more; high; normal) and motion (system
// follows prefers-reduced-motion; reduce). "system" follows the OS live.
// Kept in localStorage for the first paint (public/theme.js reads the same
// keys) and, for a user account, in the server's user preferences
// (lib/pins.svelte.js registers that as the sync and adopts what the
// server has after sign-in). Classes on <html>: dark, hc, reduce-motion.
const read = (k) => { try { return localStorage.getItem(k) ?? 'system' } catch { return 'system' } }
// force: 'dark' or 'light' over the mode while a page needs it (TV mode), never stored.
export const theme = $state({ mode: read('theme'), contrast: read('contrast'), motion: read('motion'), force: null })
const mq = matchMedia('(prefers-color-scheme: dark)')
const mqContrast = matchMedia('(prefers-contrast: more)')
const mqMotion = matchMedia('(prefers-reduced-motion: reduce)')

const keep = (k, v) => { try { v === 'system' ? localStorage.removeItem(k) : localStorage.setItem(k, v) } catch {} }

// What applies now, the OS's answers included.
export const isDark = () => (theme.force ? theme.force === 'dark' : theme.mode === 'dark' || (theme.mode === 'system' && mq.matches))
export const isHighContrast = () => theme.contrast === 'high' || (theme.contrast === 'system' && mqContrast.matches)
export const reducedMotion = () => theme.motion === 'reduce' || mqMotion.matches
// scrollIntoView/scrollTo's behavior: no smooth scrolling under reduced motion.
export const smooth = () => (reducedMotion() ? 'auto' : 'smooth')

export function applyTheme() {
  const html = document.documentElement
  html.classList.toggle('dark', isDark())
  html.classList.toggle('hc', isHighContrast())
  html.classList.toggle('reduce-motion', theme.motion === 'reduce')
  keep('theme', theme.mode); keep('contrast', theme.contrast); keep('motion', theme.motion)
}

// The server's copy: fn({theme, contrast, motion}) stores a change.
let sync = null
export function onAppearanceChange(fn) { sync = fn }
export const appearance = () => ({ theme: theme.mode, contrast: theme.contrast, motion: theme.motion })

const valid = { mode: ['system', 'light', 'dark'], contrast: ['system', 'high', 'normal'], motion: ['system', 'reduce'] }
// Change one or more of mode/contrast/motion; save: false when the change
// comes from the server.
export function setAppearance(patch, save = true) {
  let changed = false
  for (const [k, v] of Object.entries(patch)) {
    if (valid[k]?.includes(v) && theme[k] !== v) { theme[k] = v; changed = true }
  }
  applyTheme()
  if (changed && save) sync?.(appearance())
}
// What the server has: empty values mean system.
export function adoptAppearance(a) {
  if (!a) return
  setAppearance({ mode: a.theme || 'system', contrast: a.contrast || 'system', motion: a.motion || 'system' }, false)
}
export function setTheme(m) { setAppearance({ mode: m }) }
export function cycleTheme() { setTheme({ system: 'light', light: 'dark', dark: 'system' }[theme.mode]) }
mq.addEventListener('change', applyTheme)
mqContrast.addEventListener('change', applyTheme)
