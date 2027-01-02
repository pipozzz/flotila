// Structured log lines (#746): a line of an app's or database's output
// parsed in the browser into a level, a message and fields. JSON lines
// (pino, zap, logrus, slog, bunyan, Serilog's compact form…) and logfmt
// (key=value pairs) are recognised; anything else stays text with a level
// guessed from words like ERROR or WARN. Nothing is stored and nothing is
// rendered as HTML: callers print the strings as text, so masked secrets
// (••••KEY from the server) stay exactly as they came.

// Levels from the least to the most severe; '' = unknown.
export const LEVELS = ['trace', 'debug', 'info', 'warn', 'error', 'fatal']
export const rank = (lv) => LEVELS.indexOf(lv)

const levelNames = {
  trace: 'trace', trc: 'trace', verbose: 'trace', vrb: 'trace',
  debug: 'debug', dbg: 'debug', dbug: 'debug',
  info: 'info', inf: 'info', information: 'info', notice: 'info', informational: 'info',
  warn: 'warn', warning: 'warn', wrn: 'warn',
  error: 'error', err: 'error', eror: 'error',
  fatal: 'fatal', ftl: 'fatal', panic: 'fatal', dpanic: 'fatal', critical: 'fatal', crit: 'fatal', emerg: 'fatal', emergency: 'fatal', alert: 'fatal',
}

// normLevel maps a level as loggers write it ("WARNING", 40 from pino,
// "E" from glog-style single letters) to one of LEVELS, or ''.
export function normLevel(v) {
  if (typeof v === 'number' && Number.isFinite(v)) {
    // pino/bunyan: 10 trace … 60 fatal; syslog severities 0-7.
    if (v >= 10) return v >= 60 ? 'fatal' : v >= 50 ? 'error' : v >= 40 ? 'warn' : v >= 30 ? 'info' : v >= 20 ? 'debug' : 'trace'
    return ['fatal', 'fatal', 'fatal', 'error', 'warn', 'info', 'info', 'debug'][Math.trunc(v)] ?? ''
  }
  if (typeof v !== 'string') return ''
  const s = v.trim().toLowerCase()
  if (/^\d+$/.test(s)) return normLevel(+s)
  return levelNames[s] ?? { t: 'trace', d: 'debug', i: 'info', w: 'warn', e: 'error', f: 'fatal' }[s] ?? ''
}

const levelKeys = ['level', 'lvl', 'severity', 'levelname', 'loglevel', 'log.level', '@l', 'severity_text']
const msgKeys = ['msg', 'message', '@m', 'event', 'text', 'log', '@mt']
const timeKeys = ['time', 'ts', 'timestamp', '@t', 't', '@timestamp', 'datetime', 'date']
const MAX = 64 << 10 // longer lines are not parsed (still shown)

// A line's text as a field value: strings as they are, the rest as JSON.
const show = (v) => typeof v === 'string' ? v : v === undefined ? '' : JSON.stringify(v)

// flatten puts nested objects' leaves under dotted keys (one level of
// arrays kept as JSON), at most 200 fields.
function flatten(o, prefix, out) {
  for (const [k, v] of Object.entries(o)) {
    if (out.length >= 200) return out
    const key = prefix ? `${prefix}.${k}` : k
    if (v && typeof v === 'object' && !Array.isArray(v) && Object.keys(v).length && prefix.split('.').length < 4) flatten(v, key, out)
    else out.push([key, show(v)])
  }
  return out
}

// toTime reads a timestamp: an RFC 3339 string or epoch seconds/ms/ns.
function toTime(v) {
  if (typeof v === 'number' && Number.isFinite(v)) {
    const ms = v > 1e17 ? v / 1e6 : v > 1e14 ? v / 1e3 : v > 1e11 ? v : v * 1e3
    const d = new Date(ms)
    return isNaN(d) ? '' : d.toISOString()
  }
  if (typeof v === 'string' && /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}/.test(v)) {
    const d = new Date(v.replace(' ', 'T').replace(',', '.').replace(/(\.\d{3})\d+/, '$1'))
    return isNaN(d) ? '' : d.toISOString()
  }
  if (typeof v === 'string' && /^\d{10,19}(\.\d+)?$/.test(v)) return toTime(+v)
  return ''
}

// pick takes the first of keys present in fields (removing it).
function pick(fields, keys, ok = () => true) {
  for (const k of keys) {
    const i = fields.findIndex(([f]) => f.toLowerCase() === k)
    if (i >= 0 && ok(fields[i][1])) return fields.splice(i, 1)[0][1]
  }
  return undefined
}

// logfmt: every space-separated token is key=value (or a bare key), with
// values optionally "quoted" with \" escapes. null when it is not logfmt.
export function parseLogfmt(s) {
  const out = []
  let i = 0
  const n = s.length
  while (i < n) {
    while (i < n && s[i] === ' ') i++
    if (i >= n) break
    const ks = i
    while (i < n && s[i] !== '=' && s[i] !== ' ') i++
    const key = s.slice(ks, i)
    if (!/^[A-Za-z_@][\w.\-/@]*$/.test(key)) return null
    if (s[i] !== '=') { out.push([key, 'true']); continue }
    i++
    let val = ''
    if (s[i] === '"') {
      i++
      let closed = false
      while (i < n) {
        if (s[i] === '\\' && i + 1 < n) { const c = s[i + 1]; val += c === 'n' ? '\n' : c === 't' ? '\t' : c; i += 2; continue }
        if (s[i] === '"') { closed = true; i++; break }
        val += s[i++]
      }
      if (!closed || (i < n && s[i] !== ' ')) return null
    } else {
      const vs = i
      while (i < n && s[i] !== ' ') i++
      val = s.slice(vs, i)
      if (val.includes('"')) return null
    }
    out.push([key, val])
  }
  return out
}

// guessLevel finds a level word in plain text: "ERROR", "[warn]", "level=…"
// shapes the structured parsers missed, then softer words (exception,
// panic) anywhere.
export function guessLevel(s) {
  const head = s.slice(0, 200)
  const m = head.match(/(?:^|[\s[(|:])(TRACE|DEBUG|INFO|NOTICE|WARN(?:ING)?|ERROR|ERR|FATAL|PANIC|CRIT(?:ICAL)?)(?=$|[\s\]):|,])/) ||
    head.match(/^\[?(trace|debug|info|warn(?:ing)?|error|fatal)\]?[\s:]/i) ||
    head.match(/^([TDIWEF])\d{4} \d{2}:\d{2}/) // glog / klog: E0102 15:04:05
  if (m) return normLevel(m[1])
  if (/\b(fatal|panic|exception|traceback)\b/i.test(head)) return 'error'
  if (/\berror\b/i.test(head)) return 'error'
  if (/\bwarn(ing)?\b/i.test(head)) return 'warn'
  return ''
}

// parseLine: {raw, format: json|logfmt|text, level, msg, time, fields:[[k,v]]}.
// msg is the message alone (for plain text: the line without a leading
// timestamp); fields are the rest, in the line's order.
export function parseLine(raw) {
  const text = String(raw ?? '')
  const base = { raw: text, format: 'text', level: '', msg: text, time: '', fields: [] }
  if (text.length > MAX) return { ...base, level: guessLevel(text) }
  const t = text.trim()
  if (t.length > 1 && t[0] === '{' && t.at(-1) === '}') {
    let o
    try { o = JSON.parse(t) } catch {}
    if (o && typeof o === 'object' && !Array.isArray(o)) return structured(text, 'json', flatten(o, '', []))
  }
  if (t.includes('=') && !t.startsWith('{')) {
    const kv = parseLogfmt(t)
    // Two pairs or more, one of them a level or message key: plain text
    // with a stray "a=b" in it stays text.
    if (kv && kv.length >= 2 && kv.filter(([, v]) => v !== 'true').length >= 2 &&
      kv.some(([k]) => levelKeys.includes(k.toLowerCase()) || msgKeys.includes(k.toLowerCase()))) return structured(text, 'logfmt', kv)
  }
  // Plain text that starts with a timestamp: the time apart, the rest as
  // the message. A time without a zone is read as UTC (containers' clocks).
  const m = text.match(stampRe)
  if (m) {
    const iso = toTime(/[zZ]|[+-]\d{2}:?\d{2}$/.test(m[1]) ? m[1] : m[1] + 'Z')
    if (iso) return { ...base, msg: text.slice(m[0].length), time: iso, level: guessLevel(text.slice(m[0].length)) }
  }
  return { ...base, level: guessLevel(text) }
}

const stampRe = /^\[?(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d{1,9})?(?:[zZ]|[+-]\d{2}:?\d{2})?)\]?\s+/

function structured(raw, format, fields) {
  const lv = pick(fields, levelKeys, (v) => normLevel(v) !== '')
  const msg = pick(fields, msgKeys, (v) => v !== '')
  const tv = pick(fields, timeKeys, (v) => toTime(v) !== '')
  let level = normLevel(lv ?? '')
  if (!level) {
    // zap/slog/logrus all name it "level", but some put a number in "severity".
    const e = fields.find(([k]) => k === 'error' || k === 'err' || k === 'exception' || k === 'stack')
    if (e) level = 'error'
  }
  return { raw, format, level, msg: msg ?? '', time: tv ? toTime(tv) : '', fields }
}

// inherit gives a line without a level the level of the line before it
// when it looks like a continuation (indented, a stack frame, "Caused
// by"), so a level filter keeps a stack trace with its error. Mutates and
// returns lines (parsed entries in order, oldest first).
export function inherit(lines) {
  let prev = ''
  for (const l of lines) {
    if (!l.level && prev && l.format === 'text' && /^(\s|at |Caused by|\.\.\. \d+ more|Traceback|File ")/.test(l.raw)) l.level = prev, l.inherited = true
    else if (l.level) prev = l.level
    else prev = ''
  }
  return lines
}

// atLeast: does a line pass a minimum level filter ('' = all)? Lines with
// no level pass only "all".
export const atLeast = (lv, min) => !min || (lv !== '' && rank(lv) >= rank(min))

// matches: the text filter over the raw line, any case.
export const matches = (l, q) => !q || l.raw.toLowerCase().includes(q)

// Times: absolute in the viewer's zone or relative to now ("3m ago").
export function fmtTime(iso, mode, now = Date.now()) {
  if (!iso) return ''
  const d = new Date(iso)
  if (isNaN(d)) return ''
  if (mode === 'relative') {
    const s = Math.round((now - d) / 1000)
    if (s < 0) return 'now'
    if (s < 60) return `${s}s ago`
    if (s < 3600) return `${Math.floor(s / 60)}m ago`
    if (s < 86400) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m ago`
    return `${Math.floor(s / 86400)}d ago`
  }
  const p = (n, w = 2) => String(n).padStart(w, '0')
  const sameDay = new Date(now).toDateString() === d.toDateString()
  const day = sameDay ? '' : d.toLocaleDateString([], { month: 'short', day: 'numeric' }) + ' '
  return `${day}${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}.${p(d.getMilliseconds(), 3)}`
}

// A few fields shown after the message on a collapsed line.
export function preview(fields, max = 4) {
  return fields.slice(0, max).map(([k, v]) => `${k}=${v.length > 60 ? v.slice(0, 59) + '…' : v}`).join(' ')
}

// Viewer options kept per browser (wrap, time mode, level); never needed.
const KEY = 'flotila.logview2' // saved only when the user changes one
// Until the user chooses, lines wrap on a phone: a cut line shows nothing there.
export function loadView(store = globalThis.localStorage, narrow = !!globalThis.matchMedia?.('(width < 40rem)').matches) {
  try { const v = JSON.parse(store?.getItem(KEY) ?? '{}'); return { wrap: v.wrap == null ? narrow : !!v.wrap, time: v.time === 'relative' ? 'relative' : 'absolute' } } catch { return { wrap: narrow, time: 'absolute' } }
}
export function saveView(v, store = globalThis.localStorage) {
  try { store?.setItem(KEY, JSON.stringify({ wrap: !!v.wrap, time: v.time })) } catch {}
}
