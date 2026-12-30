import { plural } from './plural.js'
// A service's or sidecar's container block (app/container.go) in the app
// form: the form state, the body sent, a quick check and a summary for chips.

export const ulimitNames = ['nofile', 'nproc', 'memlock', 'core']
// cap_drop: ALL or Docker's default capabilities (app.CapNames).
export const capNames = ['AUDIT_WRITE', 'CHOWN', 'DAC_OVERRIDE', 'FOWNER', 'FSETID', 'KILL', 'MKNOD', 'NET_BIND_SERVICE', 'NET_RAW', 'SETFCAP', 'SETGID', 'SETPCAP', 'SETUID', 'SYS_CHROOT']
const userRe = /^([0-9]{1,10}|[a-z_][a-z0-9_.-]{0,31})(:([0-9]{1,10}|[a-z_][a-z0-9_.-]{0,31}))?$/
const pathRe = /^(\/[A-Za-z0-9._-]+)+$/
const hostRe = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$/
const reservedTmpfs = ['/proc', '/sys', '/dev', '/dev/shm', '/etc', '/alloc', '/local', '/secrets', '/usr', '/bin', '/sbin', '/lib']

// fresh: a service the app does not have yet; no_new_privileges defaults
// to on for it (the API's default too), else the stored value (unset = off).
export function containerState(c, fresh = false) {
  const nnpSet = c?.no_new_privileges !== undefined || fresh
  // The API's own default alone is not an option somebody set.
  const own = Object.keys(c ?? {}).some((k) => k !== 'no_new_privileges' || c[k] === false)
  return {
    read_only: !!c?.read_only, caps: (c?.cap_drop ?? []).join(' '),
    nnp: c?.no_new_privileges ?? fresh, nnpSet,
    on: own, kept: !!c && !own, user: c?.user ?? '', working_dir: c?.working_dir ?? '', init: !!c?.init, hostname: c?.hostname ?? '',
    shm: c?.shm_size_mb ?? '', tmpfs: (c?.tmpfs ?? []).map((t) => ({ path: t.path, size_mb: t.size_mb ?? 64 })),
    ulimits: Object.entries(c?.ulimits ?? {}).map(([name, value]) => ({ name, value })),
    hosts: (c?.extra_hosts ?? []).join('\n'),
  }
}

const capList = (st) => {
  const l = [...new Set(st.caps.split(/[\s,]+/).map((c) => c.trim().toUpperCase().replace(/^CAP_/, '')).filter(Boolean))]
  return l.includes('ALL') ? ['ALL'] : l
}
const hostLines = (st) => st.hosts.split('\n').map((l) => l.trim()).filter(Boolean)

// The body's container (undefined when off or empty).
export function containerBody(st) {
  if (!st.on) return st.kept ? { no_new_privileges: true } : undefined
  const o = {}
  if (st.user.trim()) o.user = st.user.trim()
  if (st.working_dir.trim()) o.working_dir = st.working_dir.trim()
  if (st.init) o.init = true
  if (st.hostname.trim()) o.hostname = st.hostname.trim().toLowerCase()
  if (+st.shm) o.shm_size_mb = +st.shm
  const tmpfs = st.tmpfs.filter((t) => t.path.trim()).map((t) => ({ path: t.path.trim(), size_mb: +t.size_mb || 64 }))
  if (tmpfs.length) o.tmpfs = tmpfs
  const ul = st.ulimits.filter((u) => u.name && String(u.value).trim())
  if (ul.length) o.ulimits = Object.fromEntries(ul.map((u) => [u.name, String(u.value).trim()]))
  const hosts = hostLines(st)
  if (hosts.length) o.extra_hosts = hosts
  if (st.read_only) o.read_only = true
  const caps = capList(st)
  if (caps.length) o.cap_drop = caps
  if (st.nnp) o.no_new_privileges = true
  else if (st.nnpSet) o.no_new_privileges = false
  return Object.keys(o).length ? o : undefined
}

// The first problem the API would refuse ('' when none).
export function containerError(st) {
  if (!st.on) return ''
  const user = st.user.trim(), u0 = user.split(':')[0]
  if (user && !userRe.test(user)) return 'User: uid[:gid] or a user[:group] of the image, like 1000:1000.'
  if (user && (u0 === 'root' || /^0+$/.test(u0))) return 'User: not root (an image that runs as root does so without it).'
  if (st.working_dir.trim() && !pathRe.test(st.working_dir.trim().replace(/\/+$/, ''))) return 'Working directory: an absolute path like /app.'
  const h = st.hostname.trim().toLowerCase()
  if (h && (h.length > 63 || !hostRe.test(h))) return 'Hostname: letters, digits, dashes and dots, at most 63 characters.'
  if (st.shm !== '' && !(Number.isInteger(+st.shm) && +st.shm >= 1 && +st.shm <= 4096)) return '/dev/shm: 1-4096 MB.'
  const tmpfs = st.tmpfs.filter((t) => t.path.trim())
  if (tmpfs.length > 4) return 'At most 4 tmpfs mounts.'
  for (const t of tmpfs) {
    const p = t.path.trim().replace(/\/+$/, '')
    if (!pathRe.test(p)) return `tmpfs ${t.path}: an absolute path like /tmp/cache.`
    if (reservedTmpfs.includes(p) || p.startsWith('/proc/') || p.startsWith('/sys/')) return `tmpfs ${p}: a system directory.`
    if (!(Number.isInteger(+t.size_mb) && +t.size_mb >= 1 && +t.size_mb <= 4096)) return `tmpfs ${p}: 1-4096 MB.`
  }
  const seen = new Set()
  for (const u of st.ulimits) {
    const v = String(u.value).trim()
    if (!u.name || !v) continue
    if (seen.has(u.name)) return `Ulimit ${u.name} twice.`
    seen.add(u.name)
    const bytes = u.name === 'memlock' || u.name === 'core'
    const num = (x) => (bytes && x === 'unlimited' ? -1 : /^-?\d+$/.test(x) ? +x : NaN)
    const [s, hd = s] = v.split(':').map((x) => num(x.trim()))
    const ok = (n) => (bytes ? n >= -1 && n <= 64 * 2 ** 30 : n >= 1 && n <= 2 ** 20)
    if (!ok(s) || !ok(hd)) return `Ulimit ${u.name}: ${bytes ? 'bytes up to 64 GiB, or -1 (unlimited)' : `1-${2 ** 20}`}, as soft:hard or one number.`
    if (hd !== -1 && (s === -1 || s > hd)) return `Ulimit ${u.name}: the soft limit is above the hard one.`
  }
  for (const c of capList(st)) if (c !== 'ALL' && !capNames.includes(c)) return `Drop capability ${c}: ALL or one of ${capNames.join(', ')}.`
  const hosts = hostLines(st)
  if (hosts.length > 20) return 'At most 20 extra hosts.'
  for (const l of hosts) {
    const m = l.match(/^([^:=\s]+)[:=](.+)$/)
    if (!m || !hostRe.test(m[1].toLowerCase())) return `Extra host ${l}: name:ip, like db.internal:10.0.0.5.`
    const ip = m[2].trim()
    if (!/^[0-9.]+$/.test(ip) && !/^[0-9a-f:]+$/i.test(ip)) return `Extra host ${l}: an IP address (names are not resolved).`
    if (/^(127\.|169\.254\.|0\.0\.0\.0$)/.test(ip) || /^(::1?|fe80:.*)$/i.test(ip)) return `Extra host ${l}: not a loopback or link-local address.`
  }
  return ''
}

// The hardening chip's text: "hardened" (read-only, ALL dropped,
// no-new-privileges), "read-only", or '' (app.Container.Hardened).
export function hardeningLabel(c) {
  if (!c?.read_only) return ''
  return c.cap_drop?.length === 1 && c.cap_drop[0] === 'ALL' && c.no_new_privileges ? 'hardened' : 'read-only'
}

// The hardening options in words, for the chip's title.
export function hardeningSummary(c) {
  if (!c) return ''
  const out = []
  if (c.read_only) out.push('read-only root filesystem')
  if (c.cap_drop?.length) out.push(`drops ${c.cap_drop.join(', ')}`)
  if (c.no_new_privileges) out.push('no-new-privileges')
  return out.join(' · ')
}

// A short summary for a chip: "uid 1000 · init · shm 1 GB" (without the
// hardening options: hardeningLabel).
export function containerSummary(c) {
  if (!c) return ''
  const out = []
  if (c.user) out.push(`user ${c.user}`)
  if (c.init) out.push('init')
  if (c.working_dir) out.push(c.working_dir)
  if (c.shm_size_mb) out.push(`shm ${c.shm_size_mb} MB`)
  if (c.tmpfs?.length) out.push(`${c.tmpfs.length} tmpfs`)
  if (c.ulimits && Object.keys(c.ulimits).length) out.push(Object.entries(c.ulimits).map(([k, v]) => `${k} ${v}`).join(', '))
  if (c.extra_hosts?.length) out.push(`${plural(c.extra_hosts.length, 'host')}`)
  if (c.hostname) out.push(`hostname ${c.hostname}`)
  return out.join(' · ')
}
