// Continuous profiling helpers: value formatting by a profile's unit,
// labels of profile types and the functions table of a flame graph
// (Pyroscope's layout: per level, 4 numbers per node [x offset after the
// previous node, total, self, name index], 7 in a diff [left offset,
// left total, left self, right offset, right total, right self, name]).
import { bytes } from './format.js'

const num = (x) => (x >= 1e9 ? `${(x / 1e9).toFixed(1)}G` : x >= 1e6 ? `${(x / 1e6).toFixed(1)}M` : x >= 1e4 ? `${Math.round(x / 1e3)}k` : x >= 1e3 ? `${(x / 1e3).toFixed(1)}k` : String(Math.round(x)))

export function fmtValue(v, unit) {
  v = v ?? 0
  if (unit === 'nanoseconds') {
    if (v >= 60e9) return `${(v / 60e9).toFixed(1)} min`
    if (v >= 1e9) return `${(v / 1e9).toFixed(2)} s`
    if (v >= 1e6) return `${(v / 1e6).toFixed(1)} ms`
    if (v >= 1e3) return `${(v / 1e3).toFixed(0)} µs`
    return `${v} ns`
  }
  if (unit === 'bytes') return bytes(v)
  return `${num(v)}${unit && unit !== 'count' ? ' ' + unit : ''}`
}

const typeNames = {
  process_cpu: 'CPU', cpu: 'CPU', wall: 'Wall time', memory: 'Memory', goroutines: 'Goroutines', goroutine: 'Goroutines',
  block: 'Blocking', mutex: 'Mutex contention', exceptions: 'Exceptions',
}
const sampleNames = {
  cpu: '', alloc_space: 'allocated bytes', alloc_objects: 'allocated objects', inuse_space: 'in-use bytes', inuse_objects: 'in-use objects',
  goroutine: '', goroutines: '', contentions: 'contentions', delay: 'delay', samples: 'samples', wall: '',
}

// typeLabel: "Memory · allocated bytes" from memory:alloc_space:bytes:space:bytes.
export function typeLabel(t) {
  const base = typeNames[t.name] ?? t.name
  const s = t.sample_type in sampleNames ? sampleNames[t.sample_type] : t.sample_type.replaceAll('_', ' ')
  return s ? `${base} · ${s}` : base
}

// functions: per function name its self and total (a function that calls
// itself counted once), sorted by self; in a diff both sides.
export function functions(g, diff) {
  const per = diff ? 7 : 4
  const by = new Map()
  // The stack of names above each level, kept while walking in x order.
  const levels = g?.levels ?? []
  const nodes = []
  for (let L = 0; L < levels.length; L++) {
    const vals = levels[L]
    let pe = 0, pl = 0, pr = 0
    const row = []
    for (let i = 0; i + per <= vals.length; i += per) {
      const n = { name: g.names[vals[i + per - 1]] ?? '?' }
      if (diff) {
        const lx = pl + vals[i], rx = pr + vals[i + 3]
        Object.assign(n, { x: lx + rx, w: vals[i + 1] + vals[i + 4], lt: vals[i + 1], ls: vals[i + 2], rt: vals[i + 4], rs: vals[i + 5] })
        pl = lx + n.lt; pr = rx + n.rt
      } else {
        Object.assign(n, { x: pe + vals[i], w: vals[i + 1], lt: vals[i + 1], ls: vals[i + 2], rt: 0, rs: 0 })
        pe = n.x + n.w
      }
      row.push(n)
    }
    if (L > 0) {
      let p = 0
      const above = nodes[L - 1]
      for (const n of row) {
        while (p < above.length - 1 && above[p].x + above[p].w <= n.x) p++
        n.parent = above[p]
      }
    }
    nodes.push(row)
  }
  for (const row of nodes) {
    for (const n of row) {
      let e = by.get(n.name)
      if (!e) { e = { name: n.name, self: 0, total: 0, rself: 0, rtotal: 0 }; by.set(n.name, e) }
      e.self += n.ls; e.rself += n.rs
      let p = n.parent, rec = false
      while (p) { if (p.name === n.name) { rec = true; break } p = p.parent }
      if (!rec) { e.total += n.lt; e.rtotal += n.rt }
    }
  }
  const out = [...by.values()].filter((e) => e.name !== 'total')
  return out.sort((a, b) => (b.self + b.rself) - (a.self + a.rself))
}
