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

// Cloud providers of accounts and groups: name, monogram and its colour.
export const providers = {
  hetzner: { name: 'Hetzner Cloud', short: 'H', color: '#d50c2d', server: 'server' },
  digitalocean: { name: 'DigitalOcean', short: 'DO', color: '#0069ff', server: 'droplet' },
}
export const groupProvider = (g) => (g?.digitalocean ? 'digitalocean' : 'hetzner')

// How a group's servers are made, in one line (sizes or types in order).
export function serversLine(g, sep = ', ') {
  const d = g?.digitalocean
  if (d) return [d.sizes?.join(sep), d.region, d.image].filter(Boolean).join(' · ')
  const h = g?.hetzner
  return [h?.server_types?.join(sep), h?.location, h?.image].filter(Boolean).join(' · ')
}

// DigitalOcean tags a group may add (flotila's own are refused).
export const doTagError = (t) =>
  !/^[A-Za-z0-9_:-]{1,64}$/.test(t) ? 'Letters, digits, :, - and _, at most 64.'
    : /^flotila/i.test(t) ? 'Tags starting with flotila are flotila\'s own.' : ''
