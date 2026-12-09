// Image watches: how a watch and each app in its last check look.
export const appStatus = {
  current: { label: 'Current', tone: 'text-ok bg-ok/10', dot: 'bg-ok' },
  update: { label: 'Update', tone: 'text-info bg-info/10', dot: 'bg-info' },
  rollout: { label: 'Rolling out', tone: 'text-info bg-info/10', dot: 'bg-info animate-pulse' },
  failed: { label: 'Failed', tone: 'text-bad bg-bad/10', dot: 'bg-bad' },
  skipped: { label: 'Skipped', tone: 'text-muted bg-surface-2', dot: 'bg-faint' },
}

export const policies = [
  { value: 'patch', title: 'Patch', example: '5.120.0 → 5.120.3', hint: 'Bug fixes only.' },
  { value: 'minor', title: 'Minor', example: '5.120.0 → 5.121.0', hint: 'New features, same major version.' },
  { value: 'major', title: 'Major', example: '5.120.0 → 6.0.1', hint: 'Anything newer. Also what a floating 5-alpine → 6-alpine needs.' },
]

export const actions = [
  { value: 'notify', title: 'Notify', icon: 'bell', hint: 'Sends “update available” to channels that subscribe to it, once per app and tag.' },
  { value: 'rollout', title: 'Roll out', icon: 'rollout', hint: 'Starts a rollout to the new tag, as you, with the pace below.' },
]

// every_minutes → "every 6 h"
export function every(m) {
  if (!m) return ''
  if (m % 1440 === 0) return m === 1440 ? 'daily' : m === 10080 ? 'weekly' : `every ${m / 1440} days`
  if (m % 60 === 0) return m === 60 ? 'hourly' : `every ${m / 60} h`
  return `every ${m} min`
}
export const intervals = [15, 30, 60, 180, 360, 720, 1440, 10080]

export function counts(w) {
  const n = { current: 0, update: 0, rollout: 0, failed: 0, skipped: 0 }
  for (const a of w.apps ?? []) n[a.status] = (n[a.status] ?? 0) + 1
  return n
}

// image "ghost:5.120.0-alpine" + tag "5.121.0-alpine" → "ghost:5.121.0-alpine"
export const withTag = (image, tag) => image.replace(/:[^:/@]+$/, '') + ':' + tag
