// The public demo, https://flotila.dev/demo/: the UI of this commit on its
// demo data, under any path. `npm run demo-site` → dist-site/; the docs
// build copies it to /demo/ (docs/.vitepress/config.mts, pages.yml).
// The one-file demo to open from disk is vite.demo.config.js.
import { defineConfig, mergeConfig } from 'vite'
import base from './vite.config.js'

// connect-src 'none': whatever is typed into the demo cannot leave the
// browser. Images are the demo's own.
const policy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'none'; object-src 'none'; base-uri 'self'; form-action 'none'"

const page = {
  name: 'flotila-demo-page',
  transformIndexHtml: {
    order: 'pre',
    handler(html) {
      const edit = (from, to) => {
        if (!html.includes(from)) throw new Error(`web/index.html has no ${from}: update vite.site.config.js`)
        html = html.replace(from, to)
      }
      edit('<meta charset="utf-8" />', `<meta charset="utf-8" />
  <meta http-equiv="Content-Security-Policy" content="${policy}" />
  <meta name="description" content="The flotila UI on sample data, in your browser: nothing to install, nothing is saved." />`)
      edit('<title>flotila</title>', '<title>flotila demo</title>')
      // Not an app to install: that would be the demo, not the user's cluster.
      edit('  <link rel="manifest" href="/manifest.webmanifest" />\n', '')
      return html
    },
  },
}

export default mergeConfig(base, defineConfig({
  plugins: [page],
  define: { 'import.meta.env.VITE_MOCK': '"1"', 'import.meta.env.VITE_DEMO_SITE': '"1"' },
  build: { outDir: 'dist-site' },
}))
