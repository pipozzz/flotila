// Fails the build on a name no scope declares, e.g. `project` where the
// component has only `where.project`: the Svelte compiler and Rollup take it
// for a global, and the page throws a ReferenceError when the line runs.
const isNode = (n) => n && typeof n === 'object' && typeof n.type === 'string'
const fn = /^(FunctionDeclaration|FunctionExpression|ArrowFunctionExpression)$/

export function undefinedNames(ast, known) {
  const refs = []
  const scope = (up, func) => ({ up, func, names: new Set() })
  const pattern = (p, sc) => {
    if (!p) return
    if (p.type === 'Identifier') sc.names.add(p.name)
    else if (p.type === 'ObjectPattern') for (const q of p.properties) pattern(q.type === 'RestElement' ? q.argument : q.value, sc)
    else if (p.type === 'ArrayPattern') for (const q of p.elements) pattern(q, sc)
    else if (p.type === 'AssignmentPattern') pattern(p.left, sc)
    else if (p.type === 'RestElement') pattern(p.argument, sc)
  }
  const visit = (n, sc, parent, key) => {
    if (n.type === 'Identifier') {
      const label = (parent.type === 'LabeledStatement' || parent.type === 'BreakStatement' || parent.type === 'ContinueStatement') && key === 'label'
      const prop = (parent.type === 'MemberExpression' && key === 'property' && !parent.computed) ||
        (key === 'key' && !parent.computed) || /^(Import|Export).*Specifier$/.test(parent.type) || parent.type === 'MetaProperty'
      if (!label && !prop) refs.push({ name: n.name, at: n.start, sc, soft: parent.type === 'UnaryExpression' && parent.operator === 'typeof' })
      return
    }
    if (/^Import/.test(n.type) && n.local) sc.names.add(n.local.name)
    if (fn.test(n.type)) {
      if (n.type === 'FunctionDeclaration' && n.id) sc.names.add(n.id.name)
      sc = scope(sc, true)
      sc.names.add('arguments')
      if (n.id) sc.names.add(n.id.name)
      for (const p of n.params) pattern(p, sc)
    } else if (n.type === 'ClassDeclaration' || n.type === 'ClassExpression') {
      if (n.id) sc.names.add(n.id.name)
    } else if (/^(BlockStatement|For\w*Statement|SwitchStatement|StaticBlock)$/.test(n.type)) sc = scope(sc, false)
    else if (n.type === 'CatchClause') { sc = scope(sc, false); pattern(n.param, sc) }
    else if (n.type === 'VariableDeclaration') {
      let to = sc
      if (n.kind === 'var') while (!to.func) to = to.up
      for (const d of n.declarations) pattern(d.id, to)
    }
    for (const k in n) {
      const v = n[k]
      if (Array.isArray(v)) { for (const c of v) if (isNode(c)) visit(c, sc, n, k) } else if (isNode(v)) visit(v, sc, n, k)
    }
  }
  visit(ast, scope(null, true), {}, '')
  return refs.filter((r) => {
    if (r.soft || known.has(r.name)) return false
    for (let s = r.sc; s; s = s.up) if (s.names.has(r.name)) return false
    return true
  })
}

// What a browser has besides the names Node shares with it.
const browser = `window document location history localStorage sessionStorage navigator screen self caches indexedDB
  requestAnimationFrame cancelAnimationFrame requestIdleCallback cancelIdleCallback matchMedia getComputedStyle getSelection
  innerWidth innerHeight scrollTo scrollY devicePixelRatio confirm alert prompt open print addEventListener removeEventListener dispatchEvent
  Node Element HTMLElement HTMLInputElement HTMLTextAreaElement HTMLSelectElement HTMLElement SVGElement Image Option DOMParser NodeFilter
  MutationObserver ResizeObserver IntersectionObserver FileReader File XMLHttpRequest WebSocket EventSource Worker Notification
  KeyboardEvent MouseEvent PointerEvent CustomEvent ClipboardItem PublicKeyCredential AuthenticatorAttestationResponse Path2D FontFace CSS
  undefined NaN Infinity`.split(/\s+/)
const known = new Set([...Object.getOwnPropertyNames(globalThis), ...browser])
for (const n of ['process', 'global', 'Buffer', 'require', 'module', 'exports', 'name', 'status', 'event']) known.delete(n)

export function undefinedNamesPlugin() {
  return {
    name: 'flotila-undefined-names',
    enforce: 'post',
    apply: 'build',
    transform(code, id) {
      const file = id.split('?')[0]
      if (file.includes('/node_modules/') || id.includes('type=style') || !/\/src\/.*\.(svelte|js)$/.test(file)) return null
      const bad = undefinedNames(this.parse(code), known)
      if (!bad.length) return null
      const lines = bad.map((r) => `${r.name}: ${code.slice(code.lastIndexOf('\n', r.at) + 1).split('\n')[0].trim().slice(0, 140)}`)
      this.error(`names that nothing declares in ${file}:\n  ` + [...new Set(lines)].join('\n  '))
    },
  }
}
