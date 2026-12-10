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
- **Social preview** (`../public/og.png`, 1280×640, also the repository's
  social preview image): rendered from `og.svg` with the Geist TTFs installed:

  ```sh
  rsvg-convert -w 1280 -h 640 docs/brand/og.svg -o docs/public/og.png
  ```
