// Saved queries of the SQL console: the :name parameters of a text (an
// approximation of the server's scanner for the save form: strings, quoted
// names and comments skipped, ::casts and user:42 left alone; the server
// checks it again) and CSV of a result for download.

export function queryParams(kind, text) {
  const redis = kind !== 'postgres' && kind !== 'mysql' && kind !== 'mariadb'
  const my = kind === 'mysql' || kind === 'mariadb'
  // Drop literals and comments, keeping the rest's positions loosely.
  let t = text
  t = t.replace(/'(?:[^'\\]|\\.|'')*'?/g, ' ').replace(/"(?:[^"\\]|\\.|"")*"?/g, ' ')
  if (!redis) t = t.replace(/\/\*[\s\S]*?(\*\/|$)/g, ' ').replace(/--[^\n]*/g, ' ')
  if (my) t = t.replace(/`[^`]*`?/g, ' ').replace(/#[^\n]*/g, ' ')
  if (kind === 'postgres') t = t.replace(/\$([A-Za-z_]\w*)?\$[\s\S]*?(\$\1\$|$)/g, ' ')
  const out = []
  for (const m of t.matchAll(/(^|[^\w:]):([A-Za-z_]\w*)/g)) if (!out.includes(m[2])) out.push(m[2])
  return out
}

// csvText: a result as CSV. Cells a spreadsheet would read as a formula
// (=, +, @, a tab, or - before a non-digit) get a leading ' in the file.
export function csvText(res) {
  const cell = (v) => {
    let s = String(v ?? '')
    if (/^[=+@\t\r]/.test(s) || /^-[^\d.]/.test(s)) s = "'" + s
    return /[",\n\r]/.test(s) ? `"${s.replaceAll('"', '""')}"` : s
  }
  return [res.columns, ...res.rows].map((r) => r.map(cell).join(',')).join('\r\n') + '\r\n'
}
