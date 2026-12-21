// A small Markdown subset as tokens, rendered by Markdown.svelte with
// Svelte elements (never as HTML): headings, paragraphs, lists, fenced
// code, and inline bold, italics, code and http(s)/mailto links.

// inline splits a line into [{t: 'text'|'b'|'i'|'code'|'a', v, href}].
export function inline(s) {
  const out = []
  const re = /(`[^`]+`)|(\*\*[^*]+\*\*|__[^_]+__)|(\*[^*\s][^*]*\*|_[^_\s][^_]*_)|(\[[^\]]+\]\([^)\s]+\))/g
  let last = 0, m
  while ((m = re.exec(s))) {
    if (m.index > last) out.push({ t: 'text', v: s.slice(last, m.index) })
    const x = m[0]
    if (m[1]) out.push({ t: 'code', v: x.slice(1, -1) })
    else if (m[2]) out.push({ t: 'b', v: x.slice(2, -2) })
    else if (m[3]) out.push({ t: 'i', v: x.slice(1, -1) })
    else {
      const [, text, href] = x.match(/^\[([^\]]+)\]\(([^)\s]+)\)$/)
      out.push(/^(https?:|mailto:)/i.test(href) ? { t: 'a', v: text, href } : { t: 'text', v: x })
    }
    last = re.lastIndex
  }
  if (last < s.length) out.push({ t: 'text', v: s.slice(last) })
  return out
}

// blocks parses text into [{type: 'h', level, inl} | {type: 'p', inl} |
// {type: 'ul'|'ol', items: [inl]} | {type: 'code', text}].
export function blocks(src) {
  const out = []
  const lines = (src ?? '').replace(/\r\n?/g, '\n').split('\n')
  let para = [], list = null
  const flush = () => {
    if (para.length) out.push({ type: 'p', inl: inline(para.join(' ')) })
    para = []
    if (list) out.push(list)
    list = null
  }
  for (let i = 0; i < lines.length; i++) {
    const l = lines[i]
    if (/^```/.test(l)) {
      flush()
      const code = []
      for (i++; i < lines.length && !/^```/.test(lines[i]); i++) code.push(lines[i])
      out.push({ type: 'code', text: code.join('\n') })
      continue
    }
    let m
    if ((m = l.match(/^(#{1,6})\s+(.*)$/))) { flush(); out.push({ type: 'h', level: Math.min(m[1].length, 4), inl: inline(m[2]) }); continue }
    if ((m = l.match(/^\s*[-*+]\s+(.*)$/)) || (m = l.match(/^\s*\d+[.)]\s+(.*)$/))) {
      const type = /^\s*\d/.test(l) ? 'ol' : 'ul'
      if (para.length || (list && list.type !== type)) flush()
      list ??= { type, items: [] }
      list.items.push(inline(m[1]))
      continue
    }
    if (!l.trim()) { flush(); continue }
    if (list) flush()
    para.push(l.trim())
  }
  flush()
  return out
}
