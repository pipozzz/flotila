// Unit tests of the log line parser (web/src/lib/logline.js, #746).
//
//   node --test test/ui/logline.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { parseLine, parseLogfmt, normLevel, guessLevel, inherit, atLeast, matches, fmtTime, preview, loadView, saveView } from '../../web/src/lib/logline.js'

test('JSON lines: level, message, time and the rest as fields', () => {
  const l = parseLine('{"level":"warn","msg":"slow query","time":"2026-12-25T10:00:00.5Z","table":"orders","took_ms":412,"ctx":{"user":{"id":7}},"tags":["a","b"]}')
  assert.equal(l.format, 'json')
  assert.equal(l.level, 'warn')
  assert.equal(l.msg, 'slow query')
  assert.equal(l.time, '2026-12-25T10:00:00.500Z')
  assert.deepEqual(l.fields, [['table', 'orders'], ['took_ms', '412'], ['ctx.user.id', '7'], ['tags', '["a","b"]']])
})

test('logger dialects', () => {
  // pino: numeric levels, epoch ms
  let l = parseLine('{"level":50,"time":1766656800000,"msg":"boom","pid":1}')
  assert.equal(l.level, 'error'); assert.equal(l.msg, 'boom'); assert.equal(l.time, '2025-12-25T10:00:00.000Z')
  // zap: ts in seconds, "M"/"L" not used; slog: "level":"WARN"
  l = parseLine('{"ts":1766656800.25,"level":"WARN","message":"disk"}')
  assert.equal(l.level, 'warn'); assert.equal(l.time, '2025-12-25T10:00:00.250Z')
  // Serilog compact
  l = parseLine('{"@t":"2026-01-02T03:04:05Z","@l":"Error","@m":"failed","Id":3}')
  assert.equal(l.level, 'error'); assert.equal(l.msg, 'failed'); assert.deepEqual(l.fields, [['Id', '3']])
  // no level but an error field
  l = parseLine('{"msg":"oops","error":"EOF"}')
  assert.equal(l.level, 'error')
  // a JSON array or scalar is text
  assert.equal(parseLine('[1,2]').format, 'text')
  assert.equal(parseLine('{not json}').format, 'text')
})

test('logfmt lines', () => {
  const l = parseLine('time=2026-12-25T10:00:00Z level=info msg="request done" path=/x status=200 cached')
  assert.equal(l.format, 'logfmt')
  assert.equal(l.level, 'info'); assert.equal(l.msg, 'request done')
  assert.deepEqual(l.fields, [['path', '/x'], ['status', '200'], ['cached', 'true']])
  assert.deepEqual(parseLogfmt('a="x \\"y\\"" b=2'), [['a', 'x "y"'], ['b', '2']])
  assert.equal(parseLogfmt('a="open b=2'), null)
  // text that happens to hold a=b stays text
  assert.equal(parseLine('GET /search?q=a&page=2 200 3ms').format, 'text')
  assert.equal(parseLine('retrying with timeout=5s and attempts=3').format, 'text')
  assert.equal(parseLine('a=1 b=2').format, 'text') // no level or message key
})

test('levels from plain text', () => {
  assert.equal(guessLevel('2026-12-25 10:00:00 ERROR payment failed'), 'error')
  assert.equal(guessLevel('[warn] cache miss'), 'warn')
  assert.equal(guessLevel('E1225 10:00:00.000 1 main.go:12] bad'), 'error')
  assert.equal(guessLevel('INFO started'), 'info')
  assert.equal(guessLevel('Unhandled exception in worker'), 'error')
  assert.equal(guessLevel('GET / 200 3ms'), '')
  assert.equal(normLevel('WARNING'), 'warn')
  assert.equal(normLevel(60), 'fatal')
  assert.equal(normLevel(3), 'error') // syslog
  assert.equal(normLevel('nope'), '')
  assert.equal(normLevel(null), '')
})

test('stack traces inherit their error\'s level; filters', () => {
  const ls = inherit(['ERROR boom', '    at f (x.js:1)', 'Caused by: y', 'GET / 200', '  indented but alone'].map(parseLine))
  assert.deepEqual(ls.map((l) => l.level), ['error', 'error', 'error', '', ''])
  assert.ok(atLeast('error', 'warn'))
  assert.ok(!atLeast('info', 'warn'))
  assert.ok(!atLeast('', 'debug'))
  assert.ok(atLeast('', ''))
  assert.ok(matches(parseLine('Hello World'), 'world'))
})

test('nothing is turned into markup; masked secrets stay', () => {
  const l = parseLine('{"msg":"<img src=x onerror=alert(1)>","key":"••••API_KEY"}')
  assert.equal(l.msg, '<img src=x onerror=alert(1)>')
  assert.deepEqual(l.fields, [['key', '••••API_KEY']])
  assert.equal(parseLine('<b>hi</b>').raw, '<b>hi</b>')
})

test('very long lines are not parsed', () => {
  const big = '{"msg":"' + 'x'.repeat(70 << 10) + '"}'
  assert.equal(parseLine(big).format, 'text')
})

test('times and previews', () => {
  const now = Date.parse('2026-12-25T12:00:00Z')
  assert.equal(fmtTime('2026-12-25T11:59:30Z', 'relative', now), '30s ago')
  assert.equal(fmtTime('2026-12-25T11:00:00Z', 'relative', now), '1h 0m ago')
  assert.equal(fmtTime('2026-12-22T12:00:00Z', 'relative', now), '3d ago')
  assert.match(fmtTime('2026-12-25T11:59:30.042Z', 'absolute', now), /:59:30\.042$/)
  assert.equal(fmtTime('', 'absolute'), '')
  assert.equal(preview([['a', '1'], ['b', 'x'.repeat(80)]]), 'a=1 b=' + 'x'.repeat(59) + '…')
})

test('view options survive a blocked storage', () => {
  const m = new Map(), store = { getItem: (k) => m.get(k) ?? null, setItem: (k, v) => m.set(k, v) }
  saveView({ wrap: true, time: 'relative' }, store)
  assert.deepEqual(loadView(store), { wrap: true, time: 'relative' })
  const broken = { getItem() { throw new Error('x') }, setItem() { throw new Error('x') } }
  saveView({ wrap: true, time: 'relative' }, broken)
  assert.deepEqual(loadView(broken), { wrap: false, time: 'absolute' })
  // A phone wraps lines until the user chooses otherwise.
  const fresh = { getItem: () => null }
  assert.equal(loadView(fresh, true).wrap, true)
  assert.equal(loadView(fresh, false).wrap, false)
  saveView({ wrap: false, time: 'absolute' }, store)
  assert.equal(loadView(store, true).wrap, false)
})

test('plain text with a leading timestamp', () => {
  let l = parseLine('2026-12-01 10:00:00.123 WARN slow query 412ms')
  assert.equal(l.format, 'text'); assert.equal(l.time, '2026-12-01T10:00:00.123Z'); assert.equal(l.msg, 'WARN slow query 412ms'); assert.equal(l.level, 'warn')
  l = parseLine('[2026-12-01T10:00:00,5+01:00] started')
  assert.equal(l.time, '2026-12-01T09:00:00.500Z'); assert.equal(l.msg, 'started')
  l = parseLine('2026-12-01T10:00:00.123456789Z done')
  assert.equal(l.time, '2026-12-01T10:00:00.123Z')
  l = parseLine('GET / 200')
  assert.equal(l.time, ''); assert.equal(l.msg, 'GET / 200')
})
