// Shared bits for the rollout pages: status look, short summaries.
export const rolloutStatus = {
  running: { label: 'Running', tone: 'text-info bg-info/10', dot: 'bg-info animate-pulse' },
  paused: { label: 'Paused', tone: 'text-warn bg-warn/10', dot: 'bg-warn' },
  succeeded: { label: 'Succeeded', tone: 'text-ok bg-ok/10', dot: 'bg-ok' },
  failed: { label: 'Failed', tone: 'text-bad bg-bad/10', dot: 'bg-bad' },
  aborted: { label: 'Aborted', tone: 'text-muted bg-surface-2', dot: 'bg-faint' },
}
export const targetStatus = {
  pending: { label: 'Pending', tone: 'text-faint', icon: '' },
  backing_up: { label: 'Backing up', tone: 'text-info', icon: 'shield' },
  releasing: { label: 'Releasing', tone: 'text-info', icon: 'terminal' },
  deploying: { label: 'Deploying', tone: 'text-info', icon: 'rocket' },
  healthy: { label: 'Healthy', tone: 'text-ok', icon: 'check' },
  unchanged: { label: 'Unchanged', tone: 'text-muted', icon: 'check' },
  failed: { label: 'Failed', tone: 'text-bad', icon: 'alert' },
}
export const done = (t) => ['healthy', 'unchanged', 'failed'].includes(t.status)
export const active = (r) => r && ['running', 'paused'].includes(r.status)

// {image:"ghost:5", env:{A:"***"}, services:{web:{count:3}}} → ["image → ghost:5", "env A", "web: count 3"]
export function patchSummary(p = {}) {
  const out = []
  for (const [k, v] of Object.entries(p)) {
    if (k === 'image') out.push(`image → ${v}`)
    else if (k === 'env') {
      const set = Object.keys(v ?? {}).filter((x) => v[x] !== null), del = Object.keys(v ?? {}).filter((x) => v[x] === null)
      if (set.length) out.push(`set ${set.join(', ')}`)
      if (del.length) out.push(`unset ${del.join(', ')}`)
    } else if (k === 'services' && v && typeof v === 'object')
      for (const [s, c] of Object.entries(v)) out.push(`${s}: ${Object.entries(c ?? {}).map(([a, b]) => `${a} ${JSON.stringify(b)}`).join(', ')}`)
    else if (k === 'labels') out.push(`labels ${Object.entries(v ?? {}).map(([a, b]) => (b === null ? `-${a}` : `${a}=${b}`)).join(' ')}`)
    else out.push(`${k} → ${typeof v === 'string' ? v : JSON.stringify(v)}`)
  }
  return out
}
export const selectorParts = (s = {}) => [
  ...Object.entries(s.labels ?? {}).map(([k, v]) => (v ? `${k}=${v}` : k)),
  ...(s.project ? [`project ${s.project}`] : []), ...(s.environment ? [`env ${s.environment}`] : []),
]
// Targets grouped by batch, in order. The API counts batches from 0; `n`
// is the 1-based number shown, and the first batch is the canary.
export function batches(targets = []) {
  const m = new Map()
  for (const t of targets) { if (!m.has(t.batch)) m.set(t.batch, []); m.get(t.batch).push(t) }
  return [...m.entries()].sort((a, b) => a[0] - b[0]).map(([b, ts], i) => ({ batch: b, n: i + 1, canary: i === 0, targets: ts }))
}
