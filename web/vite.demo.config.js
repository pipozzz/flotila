// Self-contained demo: one HTML file with mock data, fonts and code inlined.
// `npm run demo` → dist-demo/index.html (open from disk or share as a file).
import { defineConfig, mergeConfig } from 'vite'
import { viteSingleFile } from 'vite-plugin-singlefile'
import { readFileSync } from 'node:fs'
import base from './vite.config.js'

// The demo is opened from disk: public/theme.js goes inline (the control
// plane serves it as a file for its CSP).
const inlineTheme = {
  name: 'inline-theme',
  transformIndexHtml: {
    order: 'pre',
    handler: (html) => html.replace('<script src="/theme.js"></script>',
      () => `<script>${readFileSync(new URL('./public/theme.js', import.meta.url), 'utf8')}</script>`),
  },
}

export default mergeConfig(base, defineConfig({
  plugins: [inlineTheme, viteSingleFile()],
  define: { 'import.meta.env.VITE_MOCK': '"1"' },
  build: { outDir: 'dist-demo', assetsInlineLimit: 100_000_000 },
}))
