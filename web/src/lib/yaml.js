// A small YAML emitter for plain JSON data (export previews, templates).
// Strings that YAML would read as something else are double-quoted (JSON
// strings are valid YAML).
const plain = /^[\w./:@-][\w ./:@*-]*$/
const special = /^(y|n|yes|no|on|off|true|false|null|~|\d.*)$/i
const scalar = (x) => x === null || x === undefined ? 'null'
  : typeof x === 'string' && plain.test(x) && !special.test(x) && !x.endsWith(' ') ? x : JSON.stringify(x)

export function toYAML(v, ind = '') {
  if (Array.isArray(v)) return v.map((x) => typeof x === 'object' && x ? `${ind}- ${toYAML(x, ind + '  ').trimStart()}` : `${ind}- ${scalar(x)}\n`).join('')
  return Object.entries(v).map(([k, x]) => {
    const kk = scalar(k)
    if (x && typeof x === 'object') return Object.keys(x).length ? `${ind}${kk}:\n${toYAML(x, Array.isArray(x) ? ind : ind + '  ')}` : `${ind}${kk}: ${Array.isArray(x) ? '[]' : '{}'}\n`
    return `${ind}${kk}: ${scalar(x)}\n`
  }).join('')
}
