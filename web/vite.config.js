import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import tailwindcss from '@tailwindcss/vite'
import { existsSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { buildIndex, checkHelp, unknownKeys } from './docs-index.js'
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

// Production build lands in internal/server/ui/dist, which go:embed picks up.
// Dev: `FLOTILA_URL=https://flotila.example.com npm run dev` proxies /api to a
// real control plane (FLOTILA_INSECURE=1 for a self-signed certificate);
// without it the UI runs on mock data (?mock).
export default defineConfig({
  plugins: [svelte(), tailwindcss(), docsIndex()],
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
