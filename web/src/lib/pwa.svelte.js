// The installable UI (#833): the service worker's registration, the
// "Reload to update" toast when a release brings a new one, and the
// browser's install prompt for Account → Install as an app.
// The worker itself is web/sw.js (docs/guide/ui.md#install-as-an-app).
import { isMock } from './api.js'
import { toast } from './toast.svelte.js'

export const pwa = $state({ prompt: null, standalone: false, worker: false })

let asked = false // the user chose Reload: only then does a new controller reload the page

function offer(worker) {
  toast('A new version of flotila is ready', 'ok', 24 * 3600 * 1000, {
    label: 'Reload to update',
    run: () => { asked = true; worker.postMessage({ type: 'skip-waiting' }) },
  })
}

export function initPWA() {
  try { pwa.standalone = matchMedia('(display-mode: standalone)').matches || navigator.standalone === true } catch {}
  addEventListener('beforeinstallprompt', (e) => { e.preventDefault(); pwa.prompt = e })
  addEventListener('appinstalled', () => { pwa.prompt = null })
  // Not in the mock (the demo and the UI tests), nor `vite dev`.
  if (isMock || !import.meta.env.PROD || !('serviceWorker' in navigator)) return
  const sw = navigator.serviceWorker
  sw.addEventListener('controllerchange', () => { if (asked) location.reload() })
  sw.register('/sw.js', { scope: '/' }).then((reg) => {
    pwa.worker = true
    const watch = (w) => w?.addEventListener('statechange', () => { if (w.state === 'installed' && sw.controller) offer(w) })
    if (reg.waiting && sw.controller) offer(reg.waiting)
    else watch(reg.installing) // an update found before the listener below
    reg.addEventListener('updatefound', () => watch(reg.installing))
    // A tab left open (the installed app) looks for a release now and then.
    setInterval(() => reg.update().catch(() => {}), 30 * 60 * 1000)
  }).catch(() => {})
}

// install shows the browser's own install dialog; true when accepted.
export async function install() {
  const p = pwa.prompt
  if (!p) return false
  pwa.prompt = null
  p.prompt()
  const { outcome } = await p.userChoice
  return outcome === 'accepted'
}
