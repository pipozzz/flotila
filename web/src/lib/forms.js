// Shared validation and conversions for the app and database forms. The
// regexes mirror internal/app (segRe, domainRe, volNameRe, HostPathRe).
export const segRe = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/
export const domainRe = /^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/
export const volNameRe = /^[a-z][a-z0-9-]{0,30}$/
// A config file's path (app.filePathRe).
export const filePathRe = /^(\/[A-Za-z0-9._@+=-]+)+$/
export const envKeyRe = /^[A-Za-z_][A-Za-z0-9_]*$/

export const nameError = (n, what = 'Name') =>
  !n ? `${what} is required.` : n.length > 30 ? `${what} can be at most 30 characters.`
    : !segRe.test(n) ? 'Lowercase letters, digits and dashes; starts with a letter.' : ''

export const domainError = (d) => (domainRe.test(d) ? '' : `“${d}” is not a valid domain.`)
// An IPv4/IPv6 address or CIDR range (the server checks it exactly).
const ipRe = /^(\d{1,3}(\.\d{1,3}){3}|[0-9a-f:]*:[0-9a-f:.]*)(\/\d{1,3})?$/i
export const ipError = (v) => (ipRe.test(v) ? '' : `“${v}” is not an IP address or CIDR range.`)
export const authUserRe = /^[A-Za-z0-9._@+-]{1,64}$/

// A command as shell words ⇄ its arguments: "bundle exec 'my arg'" ⇄
// ["bundle","exec","my arg"]. Nothing is expanded. Quotes join ('a b'c is
// one word), a backslash escapes only what needs it (\d and C:\dir stay),
// a quote that is never closed is a letter.
export function parseCommand(s = '') {
  const out = []
  let cur = null
  for (let i = 0; i < s.length; i++) {
    const c = s[i]
    if (/\s/.test(c)) {
      if (cur !== null) out.push(cur)
      cur = null
    } else if (c === '\\' && /[\s'"\\]/.test(s[i + 1] ?? '')) {
      cur = (cur ?? '') + s[++i]
    } else if (c === "'" || c === '"') {
      let j = i + 1, t = ''
      while (j < s.length && s[j] !== c) {
        if (c === '"' && s[j] === '\\' && /["\\$`]/.test(s[j + 1] ?? '')) j++
        t += s[j++]
      }
      if (j >= s.length) { cur = (cur ?? '') + c; continue }
      cur = (cur ?? '') + t
      i = j
    } else cur = (cur ?? '') + c
  }
  if (cur !== null) out.push(cur)
  return out
}
export const formatCommand = (c) => (c ?? []).map((a) => {
  if (a && !/[\s'"\\]/.test(a)) return a
  if (!/["\\$`]/.test(a)) return `"${a}"`
  return `'${a.replaceAll("'", "'\\''")}'`
}).join(' ')

// KEY=value lines (a pasted .env) → rows. Ignores comments and blanks.
export function parseEnv(text) {
  const rows = []
  for (const line of text.split(/\r?\n/)) {
    const l = line.trim()
    if (!l || l.startsWith('#')) continue
    const i = l.indexOf('=')
    if (i <= 0) continue
    let v = l.slice(i + 1)
    if (/^(['"]).*\1$/.test(v)) v = v.slice(1, -1)
    rows.push({ k: l.slice(0, i).replace(/^export\s+/, '').trim(), v })
  }
  return rows
}

export const schedules = [
  { label: 'Daily at 3:00', cron: '0 3 * * *' },
  { label: 'Every 6 hours', cron: '0 */6 * * *' },
  { label: 'Hourly', cron: '0 * * * *' },
  { label: 'Weekly (Sunday)', cron: '0 3 * * 0' },
]

export const roles = [
  { value: 'viewer', title: 'Viewer', sub: 'Reads everything except secrets', icon: 'eye' },
  { value: 'deployer', title: 'Deployer', sub: 'Deploys apps, creates databases, opens shells in apps', icon: 'rocket' },
  { value: 'admin', title: 'Admin', sub: 'Everything, including users and restores', icon: 'shield' },
]

// API token scopes (internal/server/scopes.go): what a token is for. None
// = everything its role allows; read comes with any scope.
export const tokenScopes = [
  { value: 'read', title: 'Read', sub: 'Lists, status, metrics, settings' },
  { value: 'deploy', title: 'Deploy', sub: 'Save apps and databases, builds, redeploys, rollbacks' },
  { value: 'env', title: 'Env', sub: 'Change env values and env groups' },
  { value: 'logs', title: 'Logs', sub: 'App and build logs, log search, traces' },
  { value: 'exec', title: 'Exec', sub: 'Terminal, files, one-off runs, proxy' },
  { value: 'addons', title: 'Add-ons', sub: 'Console, dumps, credentials, backups, restore' },
  { value: 'admin', title: 'Admin', sub: 'Every other change: settings, users, tokens, checks' },
]

// App labels: "key=value" chips ⇄ {key: value}. Mirrors internal/app.
export const labelKeyRe = /^[a-z0-9][a-z0-9._/-]{0,62}$/
export const labelValRe = /^[A-Za-z0-9._-]{0,63}$/
export const maxLabels = 20
export const splitLabel = (s) => { const i = s.indexOf('='); return i < 0 ? [s, ''] : [s.slice(0, i), s.slice(i + 1)] }
export const labelsToTags = (l) => Object.entries(l ?? {}).map(([k, v]) => (v ? `${k}=${v}` : k))
export const tagsToLabels = (t) => Object.fromEntries(t.map(splitLabel))
export function labelError(s, tags = []) {
  const [k, v] = splitLabel(s)
  if (!labelKeyRe.test(k)) return `“${k}”: a key is lowercase letters, digits and . _ / - (up to 63).`
  if (!labelValRe.test(v)) return `“${v}”: a value is letters, digits and . _ - (up to 63).`
  if (tags.some((t) => splitLabel(t)[0] === k)) return `“${k}” is already set; remove it first.`
  return ''
}

// An IPv4/IPv6 address or CIDR range for allowlists (allow_ips); the
// server checks it exactly.
export function ipRangeError(v) {
  const m = /^([0-9a-f:.]+)(?:\/(\d{1,3}))?$/i.exec(v)
  const ok = m && (m[1].includes(':') ? +(m[2] ?? 128) <= 128 : /^\d{1,3}(\.\d{1,3}){3}$/.test(m[1]) && +(m[2] ?? 32) <= 32)
  return ok ? '' : 'An IPv4/IPv6 address or CIDR range, e.g. 203.0.113.0/24.'
}
