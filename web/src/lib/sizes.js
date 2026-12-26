// Size presets (#834): named CPU/memory sizes from GET /api/size-presets.
// The forms pick one and send its numbers; records never store the name.
import { api } from './api.js'

// The server's defaults (app.DefaultSizePresets), used until the list loads.
export const defaultPresets = [
  { name: 'xs', cpu: 100, memory_mb: 128, memory_max_mb: 256 },
  { name: 's', cpu: 200, memory_mb: 256, memory_max_mb: 512 },
  { name: 'm', cpu: 500, memory_mb: 512, memory_max_mb: 1024 },
  { name: 'l', cpu: 1000, memory_mb: 1024, memory_max_mb: 2048 },
  { name: 'xl', cpu: 2000, memory_mb: 2048, memory_max_mb: 4096 },
]

// matchPreset: the preset cpu/memory/limit match (app.SizePreset.Matches):
// the same reservation and a limit no higher than the preset's.
export function matchPreset(ps, cpu, mem, max = 0) {
  return (ps ?? []).find((p) => p.cpu === +cpu && p.memory_mb === +mem && Math.max(+max || 0, +mem) <= Math.max(p.memory_max_mb || 0, p.memory_mb)) ?? null
}

// nearestPreset: the smallest preset holding cpu and mem (else the largest).
export function nearestPreset(ps, cpu, mem) {
  if (!ps?.length) return null
  const fit = ps.filter((p) => p.cpu >= cpu && p.memory_mb >= mem).sort((a, b) => a.cpu + a.memory_mb - (b.cpu + b.memory_mb))
  return fit[0] ?? ps[ps.length - 1]
}

export function presetLabel(p) {
  return `${p.cpu} MHz · ${p.memory_mb}${p.memory_max_mb > p.memory_mb ? `–${p.memory_max_mb}` : ''} MB`
}

export function presetCost(p, currency) {
  if (p?.monthly == null) return ''
  try { return new Intl.NumberFormat(undefined, { style: 'currency', currency: currency || 'EUR', maximumFractionDigits: 2 }).format(p.monthly) } catch { return `${p.monthly.toFixed(2)} ${currency ?? ''}` }
}

const cache = new Map()

// loadPresets: a project's presets (cached for the page's life; a failure
// falls back to the defaults).
export function loadPresets(project = '') {
  if (!cache.has(project)) {
    cache.set(project, api.sizePresets(project).catch(() => ({ presets: defaultPresets, defaults: true })))
  }
  return cache.get(project)
}

export function forgetPresets() { cache.clear() }
