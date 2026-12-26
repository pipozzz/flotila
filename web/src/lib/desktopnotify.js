// Desktop notifications (#800): the plain rules, kept apart from the
// browser so node tests can check them (test/ui/desktopnotify.test.mjs).
// Which event tells whom, what the notification says, the watches of the
// "Notify me when done" toggle, the log that keeps two tabs (or an event
// and a watch) from showing the same thing twice, and the leader lease.
// The runtime is desktopnotify.svelte.js.

// Kinds a user can turn off (store.DesktopKinds on the server).
export const KINDS = [
  { key: 'build', label: 'Builds', hint: 'a build you started finished or failed' },
  { key: 'deploy', label: 'Deploys', hint: 'a deploy you started is healthy, failed or was rolled back' },
  { key: 'run', label: 'One-off runs', hint: 'a run you started here finished' },
  { key: 'approval', label: 'Approvals', hint: 'someone asks you to approve a change' },
]

// The event types the notifier follows in the event log.
export const EVENT_TYPES = ['build_succeeded', 'build_failed', 'deploy_succeeded', 'deploy_failed', 'deploy_rolled_back']

// The last part(s) of an app ID: shop--prod--web → shop/prod/web.
export const shortName = (id) => String(id ?? '').split('--').filter(Boolean).join('/')

// on: the user's prefs allow notifications of this kind.
export function kindOn(desktop, kind) {
  return !!desktop?.enabled && !(desktop.off ?? []).includes(kind)
}

// notificationFor turns an event of the log into a notification for user
// me, or null: only events of what me started (the event's user: the
// deploy record's `by`, the build job's starter), and kinds left on.
export function notificationFor(e, me, desktop) {
  if (!e || !me || e.user !== me || !EVENT_TYPES.includes(e.type)) return null
  const kind = e.type.startsWith('build_') ? 'build' : 'deploy'
  if (!kindOn(desktop, kind)) return null
  const name = shortName(e.name)
  const link = e.name ? `#/apps/${e.name}` : '#/events'
  const body = (e.detail ?? '').slice(0, 200)
  // A deploy's event and a "Notify me when done" watch of the same deploy
  // are one piece of news: the event marks e:…, a watch's w:… skips it.
  const outcome = `deploy:${e.name}:${e.type.endsWith('_succeeded') ? 'ok' : 'bad'}`
  const key = `deploy:${e.name}:${e.seq}`
  const pair = { mark: `e:${outcome}`, skipIf: `w:${outcome}` }
  switch (e.type) {
    case 'build_succeeded':
      return { kind, key: `build:${e.name}:${e.seq}`, tag: `flotila-build:${e.name}`, title: `Build finished: ${name}`, body, link, tone: 'ok' }
    case 'build_failed':
      return { kind, key: `build:${e.name}:${e.seq}`, tag: `flotila-build:${e.name}`, title: `Build failed: ${name}`, body, link, tone: 'bad' }
    case 'deploy_succeeded':
      return { kind, key, ...pair, tag: `flotila-deploy:${e.name}`, title: `Deployed: ${name}`, body: body || 'The new version is healthy.', link, tone: 'ok' }
    case 'deploy_rolled_back': // an alert fired after the deploy (verify.alerts)
      return { kind, key, ...pair, tag: `flotila-deploy:${e.name}`, title: `Deploy rolled back: ${name}`, body, link, tone: 'bad' }
    case 'deploy_failed':
      return /rolled back/i.test(body)
        ? { kind, key, ...pair, tag: `flotila-deploy:${e.name}`, title: `Deploy rolled back: ${name}`, body, link, tone: 'bad' }
        : { kind, key, ...pair, tag: `flotila-deploy:${e.name}`, title: `Deploy failed: ${name}`, body, link, tone: 'bad' }
  }
  return null
}

// approvalNotification: an inbox item waiting for the user's approval.
export function approvalNotification(it, desktop) {
  if (!it?.waiting || it.kind !== 'approval_waiting' || !kindOn(desktop, 'approval')) return null
  return { kind: 'approval', key: it.id, tag: `flotila-${it.id}`, title: 'Approval waits for you', body: (it.detail ?? '').slice(0, 200), link: it.link || '#/approvals', tone: 'info' }
}

// ---- watches: "Notify me when done" and runs started in this browser ----
// A watch: { kind: 'deploy'|'run', app, key (deploy: the progress key;
// run: the run ID), at (ms) }. Kept in localStorage so every tab sees it;
// the leader resolves them.
export const WATCH_TTL = 6 * 3600e3

export const watchId = (w) => `${w.kind}:${w.app}:${w.key}`

export function liveWatches(list, now) {
  return (Array.isArray(list) ? list : []).filter((w) => w && typeof w.app === 'string' && (w.kind === 'deploy' || w.kind === 'run') && now - (w.at ?? 0) < WATCH_TTL)
}

// deployWatchResult: the notification once the watched deploy ended (the
// app's progress, GET /api/apps/{id}/progress), else null. The toggle is
// offered only while a deploy is active, and the progress only moves on
// to a newer deploy (a build's key b<id> becomes the deployment's v<n>),
// so the first finished state seen is the watched deploy's end. No clock
// is compared: the browser's may differ from the server's.
export function deployWatchResult(w, p) {
  if (!p || p.active || (p.status !== 'succeeded' && p.status !== 'failed')) return null
  const name = shortName(w.app)
  const link = `#/apps/${w.app}`
  const id = `watch:${watchId(w)}`
  if (p.status === 'succeeded') {
    return { kind: 'deploy', key: id, mark: `w:deploy:${w.app}:ok`, skipIf: `e:deploy:${w.app}:ok`, tag: `flotila-deploy:${w.app}`, title: `Deployed: ${name}`, body: p.version ? `Version ${p.version} is healthy.` : 'The new version is healthy.', link, tone: 'ok', explicit: true }
  }
  const failed = (p.steps ?? []).find((s) => s.status === 'failed')
  const rolled = (p.steps ?? []).some((s) => /rolled back/i.test(s.detail ?? ''))
  return { kind: 'deploy', key: id, mark: `w:deploy:${w.app}:bad`, skipIf: `e:deploy:${w.app}:bad`, tag: `flotila-deploy:${w.app}`, title: `${rolled ? 'Deploy rolled back' : 'Deploy failed'}: ${name}`,
    body: (failed?.detail ?? '').slice(0, 200), link, tone: 'bad', explicit: true }
}

// runWatchResult: the notification once the watched run ended.
export function runWatchResult(w, run) {
  if (!run || !['succeeded', 'failed', 'stopped'].includes(run.status)) return null
  const name = shortName(w.app)
  const cmd = (run.command ?? []).join(' ').slice(0, 120)
  const what = run.status === 'succeeded' ? 'Run finished' : run.status === 'stopped' ? 'Run stopped' : 'Run failed'
  const code = run.exit_code != null ? ` (exit ${run.exit_code})` : ''
  return { kind: 'run', key: `run:${w.app}:${w.key}`, tag: `flotila-run:${w.key}`, title: `${what}: ${name}`, body: `${cmd}${code}${run.error ? ': ' + run.error : ''}`.slice(0, 200),
    link: `#/apps/${w.app}/runs`, tone: run.status === 'succeeded' ? 'ok' : 'bad' }
}

// ---- the sent log: shown once across tabs, events and watches ----
// { key: ms }. Keys of single news are kept a day. The pair marks e:/w:
// <deploy:app:outcome> say a deploy's event or watch was shown: the other
// one within DEDUPE_MS is the same news and is skipped.
export const DEDUPE_MS = 3 * 60e3
const SENT_KEEP = 24 * 3600e3

export function wasSent(log, key, now) {
  const at = log?.[key]
  if (!at) return false
  return key.startsWith('e:') || key.startsWith('w:') ? now - at < DEDUPE_MS : true
}

export function markSent(log, key, now) {
  const out = {}
  for (const [k, t] of Object.entries(log ?? {})) if (now - t < SENT_KEEP) out[k] = t
  out[key] = now
  return out
}

// ---- leader lease (where the Web Locks API is missing) ----
// A lease { tab, until } in localStorage: a tab takes it when it is free,
// expired or its own. The lock API, where present, is used instead.
export const LEASE_MS = 15000

export function mayLead(lease, tab, now) {
  return !lease || typeof lease.until !== 'number' || lease.until <= now || lease.tab === tab
}

// What the browser allows: unsupported, default (not asked), granted or denied.
export function permissionState(win) {
  if (!win || typeof win.Notification === 'undefined') return 'unsupported'
  return win.Notification.permission ?? 'default'
}
