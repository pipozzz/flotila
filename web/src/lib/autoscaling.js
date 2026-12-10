// Cluster autoscaling groups: how a group, its nodes and events look.
export const nodeStatus = {
  ready: { label: 'Ready', tone: 'text-ok bg-ok/10', dot: 'bg-ok' },
  joining: { label: 'Joining', tone: 'text-info bg-info/10', dot: 'bg-info animate-pulse' },
  draining: { label: 'Draining', tone: 'text-warn bg-warn/10', dot: 'bg-warn animate-pulse' },
  ineligible: { label: 'Ineligible', tone: 'text-muted bg-surface-2', dot: 'bg-faint' },
  initializing: { label: 'Initializing', tone: 'text-info bg-info/10', dot: 'bg-info animate-pulse' },
  down: { label: 'Down', tone: 'text-bad bg-bad/10', dot: 'bg-bad' },
  disconnected: { label: 'Disconnected', tone: 'text-bad bg-bad/10', dot: 'bg-bad' },
}

export const eventTone = {
  scale_up: { icon: 'plus', tone: 'text-ok' },
  scale_down: { icon: 'down', tone: 'text-warn' },
  removed: { icon: 'x', tone: 'text-muted' },
  error: { icon: 'alert', tone: 'text-bad' },
  config: { icon: 'settings', tone: 'text-muted' },
}

// "up: 1 node(s), desired 2 (...)" → { action: 'up', text: '1 node(s), desired 2 (...)' }
export function decision(g) {
  const d = g?.status?.decision ?? ''
  const i = d.indexOf(': ')
  return i < 0 ? { action: '', text: d } : { action: d.slice(0, i), text: d.slice(i + 2) }
}

export const pct = (v) => `${Math.round(v ?? 0)}%`

// a meter tone: over the up threshold → warn
export const loadTone = (v, up) => (v >= up ? 'bg-warn' : 'bg-accent')

export const madeByGroup = (g) => (g.status?.nodes ?? []).filter((n) => n.server_id).length
