// Diagnose an app (#724): how the checklist's statuses look, their order
// (failures first) and the Markdown a support ticket gets.

export const diagIcon = { ok: 'check', warn: 'alert', fail: 'x', unknown: 'info' }
export const diagTone = { ok: 'text-ok', warn: 'text-warn', fail: 'text-bad', unknown: 'text-faint' }
export const diagWord = { ok: 'OK', warn: 'Warning', fail: 'Failing', unknown: 'Unknown' }
const rank = { fail: 0, warn: 1, unknown: 2, ok: 3 }

export const sortChecks = (checks) => [...(checks ?? [])].sort((a, b) => (rank[a.status] ?? 9) - (rank[b.status] ?? 9))

// diagMarkdown: the report as Markdown; base: the UI's address for links.
export function diagMarkdown(r, base = '') {
  const out = [`## Diagnose ${r.project}/${r.environment}/${r.name}: ${String(r.status).toUpperCase()}`, '',
    `Checked ${r.checked}. ${r.counts?.ok ?? 0} ok, ${r.counts?.warn ?? 0} warning(s), ${r.counts?.fail ?? 0} failure(s), ${r.counts?.unknown ?? 0} unknown.`, '']
  for (const c of sortChecks(r.checks)) {
    out.push(`- **${diagWord[c.status] ?? c.status}** ${c.title}: ${c.finding}`)
    if (c.status === 'ok') continue
    for (const it of c.items ?? []) out.push(`  - ${it}`)
    if (c.why) out.push(`  - Why: ${c.why}`)
    if (c.action) out.push(`  - What to do: ${c.action}`)
    if (c.link && base) out.push(`  - ${base}${c.link}`)
  }
  return out.join('\n') + '\n'
}
