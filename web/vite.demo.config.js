// Self-contained demo: one HTML file with mock data, fonts and code inlined.
// `npm run demo` → dist-demo/index.html (open from disk or share as a file).
import { defineConfig, mergeConfig } from 'vite'
import { viteSingleFile } from 'vite-plugin-singlefile'
import base from './vite.config.js'

export default mergeConfig(base, defineConfig({
  plugins: [viteSingleFile()],
  define: { 'import.meta.env.VITE_MOCK': '"1"' },
  build: { outDir: 'dist-demo', assetsInlineLimit: 100_000_000 },
}))
