import { parse } from 'svelte/compiler'

// Svelte removes the whitespace at the start and end of every element and
// block, so `{ago(t)}{#if by} by {by}{/if}` renders "3 min agoby ada" and
// `1<span> of 100</span>` "1of 100". This preprocessor keeps the spaces
// written on the line itself, as HTML does, by turning them into {' '}.
// Whitespace with a line break is layout of the source and still goes.
const keep = "{' '}"
const verbatim = new Set(['pre', 'textarea', 'script', 'style', 'title', 'option', 'svg'])

export function keepSpaces(source) {
  const at = [] // [start, end) of the spaces to keep
  const visit = (n) => {
    if (!n || typeof n !== 'object') return
    if (Array.isArray(n)) { n.forEach(visit); return }
    if (n.name && verbatim.has(n.name)) return
    if (n.type === 'Fragment') {
      const first = n.nodes[0], last = n.nodes.at(-1)
      if (n !== root) {
        // Spaces alone count next to something else in the fragment.
        const more = n.nodes.length > 1
        const lead = first?.type === 'Text' && first.data.match(more ? /^ +(?!\s)/ : /^ +(?=\S)/)
        const trail = last?.type === 'Text' && last.data.match(more ? /(?<!\s) +$/ : /(?<=\S) +$/)
        if (lead) at.push([first.start, first.start + lead[0].length])
        if (trail) at.push([last.end - trail[0].length, last.end])
      }
      n.nodes.forEach(visit)
      return
    }
    for (const k of ['fragment', 'consequent', 'alternate', 'body', 'fallback', 'pending', 'then', 'catch']) visit(n[k])
  }
  const root = parse(source, { modern: true }).fragment
  visit(root)
  return at.sort((a, b) => b[0] - a[0]).reduce((s, [from, to]) => s.slice(0, from) + keep + s.slice(to), source)
}

export const spaces = { name: 'flotila-spaces', markup: ({ content }) => ({ code: keepSpaces(content) }) }
