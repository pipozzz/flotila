import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import tailwindcss from '@tailwindcss/vite'
import { existsSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { createHash } from 'node:crypto'
import { fileURLToPath } from 'node:url'
import { buildIndex, checkHelp, unknownKeys } from './docs-index.js'
import { undefinedNamesPlugin } from './undefined-names.js'
import { spaces } from './spaces.js'
import { help } from './src/lib/help.js'

// The docs index of the command palette (virtual:docs-index, a chunk loaded
// when the palette first opens) and the check of lib/help.js's anchors (#798); both
// from ../docs, absent in a build of web/ alone: an empty index, no check.
const docsDir = fileURLToPath(new URL('../docs', import.meta.url))
function docsIndex() {
  const id = 'virtual:docs-index', rid = '\0' + id
  return {
    name: 'flotila-docs-index',
    buildStart() {
      const keys = unknownKeys(help, fileURLToPath(new URL('./src', import.meta.url)))
      if (keys.length) this.error('help keys missing from web/src/lib/help.js:\n  ' + keys.join('\n  '))
      if (!existsSync(docsDir)) { this.warn('no ../docs: the command palette gets no docs index'); return }
      const bad = checkHelp(help, docsDir)
      if (bad.length) this.error('web/src/lib/help.js points at docs that do not exist:\n  ' + bad.join('\n  '))
      for (const d of ['guide', 'reference']) this.addWatchFile(`${docsDir}/${d}`)
    },
    resolveId: (s) => (s === id ? rid : null),
    load(s) {
      if (s !== rid) return null
      return `export default ${JSON.stringify(existsSync(docsDir) ? buildIndex(docsDir) : [])}`
    },
  }
}

// The service worker (#833): web/sw.js written to dist/sw.js with the
// build's hashed files and a version from them in front, so each release
// installs a new worker (docs/guide/ui.md#install-as-an-app).
function serviceWorker() {
  let demo = false // the one-file demo (vite.demo.config.js) has no worker
  return {
    name: 'flotila-sw',
    apply: 'build',
    configResolved(c) { demo = c.define?.['import.meta.env.VITE_MOCK'] === '"1"' },
    // writeBundle: the bundle as written (Vite drops CSS-only chunks late),
    // so every listed file exists and the worker's install cannot fail on one.
    writeBundle(out, bundle) {
      if (demo) return
      const src = readFileSync(new URL('./sw.js', import.meta.url), 'utf8')
      // The mock (?mock, the demo) is never needed by a real cluster's UI.
      const assets = Object.keys(bundle).filter((f) => f.startsWith('assets/') && !(bundle[f].type === 'chunk' && bundle[f].name === 'mock'))
        .sort().map((f) => '/' + f)
      // The files of public/ the worker caches under fixed names (theme.js,
      // the manifest, icons, the offline page) count too: a release that
      // changes only one of them still gets a new worker.
      const h = createHash('sha256').update(src).update(assets.join('\n'))
      const pub = fileURLToPath(new URL('./public/', import.meta.url))
      for (const f of readdirSync(pub, { recursive: true }).map(String).sort()) {
        try { h.update(f).update(readFileSync(join(pub, f))) } catch { /* a directory */ }
      }
      const version = h.digest('hex').slice(0, 12)
      writeFileSync(join(out.dir, 'sw.js'), `self.FLOTILA_BUILD = ${JSON.stringify({ version, assets })}\n${src}`)
    },
  }
}

// Production build lands in internal/server/ui/dist, which go:embed picks up.
// Dev: `FLOTILA_URL=https://flotila.example.com npm run dev` proxies /api to a
// real control plane (FLOTILA_INSECURE=1 for a self-signed certificate);
// without it the UI runs on mock data (?mock).
export default defineConfig({
  plugins: [svelte({ preprocess: [spaces] }), tailwindcss(), docsIndex(), undefinedNamesPlugin(), serviceWorker()],
  base: './',
  build: {
    outDir: '../internal/server/ui/dist',
    emptyOutDir: true,
    assetsDir: 'assets',
    target: 'es2022',
  },
  server: {
    proxy: process.env.FLOTILA_URL
      ? { '/api': { target: process.env.FLOTILA_URL, changeOrigin: true, ws: true, secure: !process.env.FLOTILA_INSECURE } }
      : undefined,
  },
})
