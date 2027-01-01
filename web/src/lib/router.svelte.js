// Hash router. Routes:
//   #/                       overview
//   #/p/<project>/<env>[?view=list&cols=…&sort=…&group=…&scope=project&q=…&saved=…]
//                            environment map, or its list with a view (lib/listviews.js)
//   #/apps/<id>[/<tab>]      app detail (?note=<anchor>: scrolled to that heading of the notes, a runbook link)
//   #/addons/<id>[/<tab>]       database detail
//   #/addons/<id>?move=<node>[&member=N]  the Move dialog with the node chosen
//   #/p/<p>/<e>/new|newaddon create app / add-on
//   #/apps|addons/<id>/edit     edit
//   #/apps/<id>/edit?section=source|services|cron|addons|env|backup  the form scrolled to a section
//   #/users[/security]       users (admin); sign-in policies, hardening, lockdown
//   #/account                own password and API tokens
//   #/inbox                  the in-app inbox: what concerns the signed-in user
//   #/invite/<token>         accept an invite (no sign-in)
//   #/cli-auth?code=<code>   approve a browser login of the CLI (flotila login)
//   #/notifications          channels (admin)
//   #/logs[?project=…&…]     central logs: search and live tail
//   #/traces[?project=…&…|?trace=<id>]  traces: search, one trace's waterfall
//   #/p/<project>/settings[/<section>[/<card>]]  project settings (admin): sections of lib/projectSettings.js, General without one; ?all shows the cards of unused features too
//                            (?app=<name> picks the env matrix's app)
//   #/dashboards/<project>[/<id>]  project dashboards (viewers read, deployers edit)
//   #/tv/<project>[/<id>][?rotate=a,b&every=30s&theme=light]  a dashboard full screen for a TV (no sidebar)
//   #/rollouts[/new|/<id>]   batch changes across apps
//   #/plan                   plan/apply a flotila.yaml
//   #/import[/<p>/<e>][?from=docker-run|heroku|render]  docker-compose, docker run, Heroku or Render → flotila.yaml (then plan)
//   #/watches[/new|/<n>[/edit]]  image watches
//   #/uptime[/checks/<id>|/pages/<n>]  uptime checks and status pages
//   #/oncall                          on-call schedules, escalation, incidents
//   #/incidents[?project=…&state=…&days=…|/<id>]  incidents with MTTA/MTTR; one with its timeline and postmortem
//   #/events[?project=…&type=…]  the event log
//   #/approvals              changes waiting in protected environments
//   #/access                 just-in-time access requests
//   #/security               image vulnerabilities of every app, scanning settings
//   #/cluster                nodes, servers, drain, add node (admin)
//   #/components             flotila's own jobs: state, remove (admin)
//   #/edge                   edge nodes, certificates, routes, settings (admin)
//   #/storage                shared storage: database servers, volumes, nodes (admin)
//   #/autoscaling[/new|/<n>[/edit]]  cluster autoscaling groups (admin)
//   #/setup                  first-run setup: admin, backups, notifications, registry, project (admin)
//   #/system                 release, data schema, upgrade backups (admin)
//   #/templates[?deploy=<ref>]  app templates (admins manage custom ones); deploy opens Use… for
//                            that template (links from the template registry's website)
//   #/p/<p>/<e>/template[/<t>]  deploy a template into an environment
//   #/new[/<p>/<e>][?repo=<url>&ref=&path=]  deploy a repository (the deploy button): detect, then create
// Hash routing keeps the Go side trivial: one index.html, no SPA fallback.
function parse(h) {
  const [path, qs = ''] = h.split('?')
  const parts = path.replace(/^#\/?/, '').split('/').filter(Boolean).map(decodeURIComponent)
  switch (parts[0]) {
    case 'p':
      if (parts[3] === 'new') return { name: 'appForm', project: parts[1], env: parts[2] }
      if (parts[3] === 'template') return { name: 'tplDeploy', project: parts[1], env: parts[2], template: parts[4] }
      if (parts[3] === 'newaddon') return { name: 'dbForm', project: parts[1], env: parts[2], kind: new URLSearchParams(qs).get('kind') ?? '' }
      if (parts[2] === 'settings') return { name: 'project', project: parts[1], section: parts[3] ?? '', card: parts[4] ?? '', app: new URLSearchParams(qs).get('app') ?? '', copy: new URLSearchParams(qs).get('copy') ?? '', all: new URLSearchParams(qs).has('all') }
      return { name: 'env', project: parts[1], env: parts[2], query: Object.fromEntries(new URLSearchParams(qs)) }
    case 'apps': return parts[2] === 'edit' ? { name: 'appForm', id: parts[1], section: new URLSearchParams(qs).get('section') ?? '' } : { name: 'app', id: parts[1], tab: parts[2] === 'settings' ? 'config' : parts[2] ?? 'overview', note: new URLSearchParams(qs).get('note') ?? '' }
    case 'addons': return parts[2] === 'edit' ? { name: 'dbForm', id: parts[1], section: new URLSearchParams(qs).get('section') ?? '' } : { name: 'db', id: parts[1], tab: parts[2] ?? 'overview', note: new URLSearchParams(qs).get('note') ?? '', move: new URLSearchParams(qs).get('move') ?? '', member: +(new URLSearchParams(qs).get('member') ?? 0) || 0 }
    case 'dashboards': return { name: 'dashboards', project: parts[1] ?? '', id: parts[2] ?? '' }
    case 'tv': { const q = new URLSearchParams(qs); return { name: 'tv', project: parts[1] ?? '', id: parts[2] ?? '', rotate: (q.get('rotate') ?? '').split(',').map((x) => x.trim()).filter(Boolean), every: q.get('every') ?? '', theme: q.get('theme') ?? '' } }
    case 'users': return { name: 'users', tab: parts[1] === 'security' ? 'security' : 'people' }
    case 'invite': return { name: 'invite', token: parts[1] ?? '' }
    case 'account': return { name: 'account' }
    case 'inbox': return { name: 'inbox' }
    case 'cli-auth': return { name: 'cliAuth', code: new URLSearchParams(qs).get('code') ?? parts[1] ?? '' }
    case 'notifications': return { name: 'notifications' }
    case 'logs': return { name: 'logs', query: Object.fromEntries(new URLSearchParams(qs)) }
    case 'traces': return { name: 'traces', query: Object.fromEntries(new URLSearchParams(qs)) }
    case 'rollouts': return parts[1] === 'new' ? { name: 'rolloutForm' } : parts[1] ? { name: 'rollout', id: parts[1] } : { name: 'rollouts' }
    case 'plan': return { name: 'plan' }
    case 'import': return { name: 'importCompose', project: parts[1], env: parts[2], from: new URLSearchParams(qs).get('from') ?? 'compose' }
    case 'new': { const q = new URLSearchParams(qs); return { name: 'deployRepo', project: parts[1] ?? '', env: parts[2] ?? '', repo: q.get('repo') ?? '', ref: q.get('ref') ?? '', path: q.get('path') ?? '' } }
    case 'templates': return { name: 'templates', deploy: new URLSearchParams(qs).get('deploy') ?? '' }
    case 'system': return { name: 'system' }
    case 'setup': return { name: 'setup', step: parts[1] }
    case 'cluster': return { name: 'cluster' }
    case 'edge': return { name: 'edge' }
    case 'storage': return { name: 'storage' }
    case 'components': return { name: 'components' }
    case 'autoscaling':
      if (parts[1] === 'new') return { name: 'groupForm' }
      if (parts[2] === 'edit') return { name: 'groupForm', id: parts[1] }
      return parts[1] ? { name: 'group', id: parts[1] } : { name: 'groups' }
    case 'security': return { name: 'security' }
    case 'events': return { name: 'events', query: Object.fromEntries(new URLSearchParams(qs)) }
    case 'approvals': return { name: 'approvals' }
    case 'oncall': return { name: 'oncall' }
    case 'incidents': return parts[1] ? { name: 'incident', id: parts[1] } : { name: 'incidents', query: Object.fromEntries(new URLSearchParams(qs)) }
    case 'access': return { name: 'access' }
    case 'uptime':
      if (parts[1] === 'checks' && parts[2]) return { name: 'check', id: parts[2] }
      if (parts[1] === 'pages' && parts[2]) return { name: 'statusPage', id: parts[2] }
      return { name: 'uptime' }
    case 'watches':
      if (parts[1] === 'new') return { name: 'watchForm' }
      if (parts[2] === 'edit') return { name: 'watchForm', id: parts[1] }
      return parts[1] ? { name: 'watch', id: parts[1] } : { name: 'watches' }
    default: return { name: 'overview' }
  }
}

export const route = $state({ current: parse(location.hash) })
// Leave guards (#733): a form with unsaved changes registers one; a hash
// change it objects to is undone (the address goes back without a new
// history entry) and leave.pending holds the target until LeaveGuard's
// dialog answers Leave (leaveNow) or Stay (stay).
const guards = new Set()
export const leave = $state({ pending: '' })
export function guardLeave(fn) { guards.add(fn); return () => guards.delete(fn) }
let shown = location.hash, pass = false
addEventListener('hashchange', () => {
  const next = location.hash
  if (!pass && [...guards].some((g) => g(next))) {
    history.replaceState(history.state, '', shown || location.pathname + location.search)
    leave.pending = next
    return
  }
  pass = false
  shown = next
  leave.pending = '' // the form saved meanwhile and moved on
  route.current = parse(next); window.scrollTo({ top: 0 })
})
export function leaveNow() {
  const to = leave.pending
  leave.pending = ''
  if (!to || to === location.hash) return
  pass = true
  location.hash = to
}
export function stay() { leave.pending = '' }
// replaceHash: a new address for the page shown (a list's view) without a
// history entry, a hashchange or a scroll.
export function replaceHash(h) {
  if (h === location.hash) return
  history.replaceState(history.state, '', h)
  shown = location.hash
}

export const href = {
  overview: () => '#/',
  env: (p, e, query) => { const q = new URLSearchParams(query ?? {}).toString(); return `#/p/${encodeURIComponent(p)}/${encodeURIComponent(e)}${q ? '?' + q : ''}` },
  app: (id, tab) => `#/apps/${encodeURIComponent(id)}${tab && tab !== 'overview' ? '/' + tab : ''}`,
  newApp: (p, e) => `#/p/${encodeURIComponent(p)}/${encodeURIComponent(e)}/new`,
  newDB: (p, e, kind = '') => `#/p/${encodeURIComponent(p)}/${encodeURIComponent(e)}/newaddon${kind ? `?kind=${kind}` : ''}`,
  editApp: (id, section) => `#/apps/${encodeURIComponent(id)}/edit${section ? `?section=${encodeURIComponent(section)}` : ''}`,
  editDB: (id, section) => `#/addons/${encodeURIComponent(id)}/edit${section ? `?section=${encodeURIComponent(section)}` : ''}`,
  users: (tab = '') => `#/users${tab ? `/${tab}` : ''}`,
  account: () => '#/account',
  inbox: () => '#/inbox',
  notifications: () => '#/notifications',
  // params: URLSearchParams or an object of filters
  logs: (params) => { const q = new URLSearchParams(params ?? {}).toString(); return '#/logs' + (q ? '?' + q : '') },
  traces: (params) => { const q = new URLSearchParams(params ?? {}).toString(); return '#/traces' + (q ? '?' + q : '') },
  rollouts: () => '#/rollouts',
  rollout: (id) => `#/rollouts/${encodeURIComponent(id)}`,
  newRollout: () => '#/rollouts/new',
  plan: () => '#/plan',
  importCompose: (p, e, from) => `#/import${p ? `/${encodeURIComponent(p)}/${encodeURIComponent(e)}` : ''}${from && from !== 'compose' ? `?from=${from}` : ''}`,
  templates: () => '#/templates',
  deployRepo: (p, e, repo) => `#/new${p ? `/${encodeURIComponent(p)}/${encodeURIComponent(e)}` : ''}${repo ? `?repo=${encodeURIComponent(repo)}` : ''}`,
  system: () => '#/system',
  setup: (step) => '#/setup' + (step ? '/' + encodeURIComponent(step) : ''),
  cluster: () => '#/cluster',
  edge: () => '#/edge',
  storage: () => '#/storage',
  components: () => '#/components',
  groups: () => '#/autoscaling',
  group: (n) => `#/autoscaling/${encodeURIComponent(n)}`,
  newGroup: () => '#/autoscaling/new',
  editGroup: (n) => `#/autoscaling/${encodeURIComponent(n)}/edit`,
  uptime: () => '#/uptime',
  oncall: () => '#/oncall',
  incidents: (params) => { const q = new URLSearchParams(params ?? {}).toString(); return '#/incidents' + (q ? '?' + q : '') },
  incident: (id) => `#/incidents/${encodeURIComponent(id)}`,
  security: () => '#/security',
  approvals: () => '#/approvals',
  access: () => '#/access',
  events: (params) => { const q = new URLSearchParams(params ?? {}).toString(); return '#/events' + (q ? '?' + q : '') },
  check: (id) => `#/uptime/checks/${encodeURIComponent(id)}`,
  statusPage: (n) => `#/uptime/pages/${encodeURIComponent(n)}`,
  watches: () => '#/watches',
  watch: (n) => `#/watches/${encodeURIComponent(n)}`,
  newWatch: () => '#/watches/new',
  editWatch: (n) => `#/watches/${encodeURIComponent(n)}/edit`,
  fromTemplate: (p, e, t) => `#/p/${encodeURIComponent(p)}/${encodeURIComponent(e)}/template${t ? '/' + encodeURIComponent(t) : ''}`,
  project: (p, section, card) => `#/p/${encodeURIComponent(p)}/settings${section ? '/' + encodeURIComponent(section) + (card ? '/' + encodeURIComponent(card) : '') : ''}`,
  dashboards: (p, id) => `#/dashboards/${encodeURIComponent(p)}${id ? '/' + encodeURIComponent(id) : ''}`,
  tv: (p, id) => `#/tv/${encodeURIComponent(p)}${id ? '/' + encodeURIComponent(id) : ''}`,
  moveDb: (id, node = '') => `#/addons/${encodeURIComponent(id)}?move=${encodeURIComponent(node || '*')}`,
  db: (id, tab) => `#/addons/${encodeURIComponent(id)}${tab && tab !== 'overview' ? '/' + tab : ''}`,
}
export const go = (h) => { location.hash = h }
