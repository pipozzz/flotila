# flotila brand

- **Mark**: a hull carrying three containers (your apps) on the water, on a
  sea-glass gradient tile (`#5eead4` → `#0d9488`), ink `#04201d`.
  `../public/logo.svg` (with the waterline) is the logo; `../public/favicon.svg`
  drops the waterline for 16–32 px. The UI draws the same mark
  (`web/src/components/Logo.svelte`, favicon `web/public/favicon.svg`).
- **Type**: Geist (wordmark: lowercase `flotila`, semibold, tight tracking)
  and Geist Mono.
- **Colors**: the UI's tokens in `web/src/app.css` (accent `#0d9488` light,
  `#2dd4bf` dark); the docs theme maps them in `../.vitepress/theme/style.css`.
- **Social preview** (`../public/og.png`, 1280×640): rendered from `og.svg`
  with headless Chrome and the Geist fonts from `docs/node_modules`:

  ```sh
  (cd docs && npm ci) && docs/brand/render-og.sh
  ```

  The same image is the repository's social preview on GitHub (Settings →
  Social preview). GitHub has no API for it: upload a changed `og.png` there
  by hand.
- **Screenshots** on the home page (`../public/screenshots/<page>-<light|dark>.webp`,
  1440×900 at 2×): the UI on its demo data (`?mock`), shot in both themes by
  headless Chrome:

  ```sh
  (cd web && npm ci && npm run build) && node docs/brand/screenshots.mjs
  ```

  The page list is at the top of `screenshots.mjs`; rerun it after UI changes.
