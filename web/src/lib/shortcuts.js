// Keyboard shortcuts of the whole UI: one table for the key handler in
// CommandPalette.svelte, the "?" help overlay (ShortcutHelp.svelte) and
// docs/guide/ui.md. Jump keys are two keys in a row ("g" then a letter
// within a second); none fires while typing in a field, with a modifier
// held (but Ctrl/⌘K) or while a dialog is open.
import { href } from './router.svelte.js'
import { fleet, can } from './data.svelte.js'

export const shortcuts = [
  { group: 'Anywhere', keys: ['⌘K'], alt: ['Ctrl', 'K'], label: 'Open or close the command palette' },
  { group: 'Anywhere', keys: ['/'], label: 'Search (the command palette)' },
  { group: 'Anywhere', keys: ['.'], label: 'Actions for this page (the palette, this page only)' },
  { group: 'Anywhere', keys: ['?'], label: 'This list of shortcuts' },
  { group: 'Go to', keys: ['g', 'o'], label: 'Overview' },
  { group: 'Go to', keys: ['g', 'p'], label: 'Projects (on the overview)' },
  { group: 'Go to', keys: ['g', 'l'], label: 'Logs of this app or database, else central logs' },
  { group: 'Go to', keys: ['g', 'e'], label: 'Events (of this project)' },
  { group: 'Go to', keys: ['g', 's'], label: 'Settings of this app, database or project' },
  { group: 'In the palette', keys: ['↑', '↓'], label: 'Move through the results' },
  { group: 'In the palette', keys: ['↵'], label: 'Open or run the result' },
  { group: 'In the palette', keys: ['Esc'], label: 'Close' },
]

// typing: keys go to a field (or an editor) now.
export function typing(el = document.activeElement) {
  if (!el || el === document.body) return false
  return /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName) || el.isContentEditable || !!el.closest?.('.xterm,[contenteditable=""],[contenteditable=true]')
}
// dialogOpen: a modal dialog (or the palette) has the keyboard.
export const dialogOpen = () => !!document.querySelector('dialog[open],[role=dialog][aria-modal=true]')

// The project, environment, app or database of the page open now.
export function pageContext(cur) {
  if ((cur.name === 'app' || cur.name === 'appForm') && cur.id) {
    const a = fleet.apps.find((x) => x.id === cur.id)
    return { kind: 'app', id: cur.id, app: a, project: a?.project, env: a?.environment }
  }
  if ((cur.name === 'db' || cur.name === 'dbForm') && cur.id) {
    const d = fleet.dbs.find((x) => x.id === cur.id)
    return { kind: 'db', id: cur.id, db: d, project: d?.project, env: d?.environment }
  }
  if (cur.project && ['env', 'appForm', 'dbForm', 'tplDeploy', 'importCompose'].includes(cur.name) && cur.env)
    return { kind: 'env', project: cur.project, env: cur.env }
  if (cur.project && (cur.name === 'project' || cur.name === 'dashboards')) return { kind: 'project', project: cur.project }
  return { kind: 'none' }
}

// jump: where "g <key>" goes from the page open now, or null: to (a
// hash) and focus (the id of a heading to focus there).
export function jump(key, cur) {
  const to = target(key, pageContext(cur))
  return to ? { to, focus: key === 'p' ? 'h-projects' : '' } : null
}
function target(key, c) {
  switch (key) {
    case 'o': return href.overview()
    case 'p': return href.overview()
    case 'l':
      if (c.kind === 'app') return href.app(c.id, 'logs')
      if (c.kind === 'db') return href.db(c.id, 'logs')
      return href.logs(c.project ? { project: c.project, ...(c.env ? { environment: c.env } : {}) } : {})
    case 'e': return href.events(c.project ? { project: c.project } : {})
    case 's':
      if (c.kind === 'app') return href.app(c.id, 'config')
      if (c.kind === 'db') return can.deploy(c.id) ? href.editDB(c.id) : null
      if (c.project && can.admin(c.project)) return href.project(c.project)
      return null
  }
  return null
}
