// Formatting for the metrics history charts (units from the API).
import { bytes } from './format.js'

export const ranges = ['1h', '6h', '24h', '7d', '15d']

function num(v) {
  if (v === 0) return '0'
  const a = Math.abs(v)
  if (a >= 1e6) return (v / 1e6).toFixed(1).replace(/\.0$/, '') + 'M'
  if (a >= 1e3) return (v / 1e3).toFixed(1).replace(/\.0$/, '') + 'k'
  if (a >= 10) return v.toFixed(0)
  if (a >= 1) return v.toFixed(1).replace(/\.0$/, '')
  return v.toPrecision(2).replace(/0+$/, '').replace(/\.$/, '')
}

// short: axis labels.
export function fmtValue(v, unit, short = false) {
  switch (unit) {
    case 'percent': return `${short ? Math.round(v) : v.toFixed(1)}%`
    case 'bytes': return short ? bytes(v).replace('.0 ', ' ') : bytes(v)
    case 'bytes_per_second': return `${short ? bytes(v).replace('.0 ', ' ') : bytes(v)}/s`
    case 'per_second': return `${num(v)}/s`
    case 'seconds': return v >= 1 ? `${num(v)} s` : `${num(v * 1000)} ms`
    case 'count': return short ? num(v) : String(Math.round(v * 100) / 100)
    case 'burn': return `${num(v)}×`
    default: return num(v)
  }
}

// span: the chart's range in seconds (time only under a day, date beyond);
// 0 for a tooltip (date and time).
export function fmtTime(t, span) {
  const d = new Date(t * 1000)
  const time = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  const date = d.toLocaleDateString([], { day: 'numeric', month: 'short' })
  if (span === 0) return `${date} ${time}`
  return span > 86400 ? date : time
}
