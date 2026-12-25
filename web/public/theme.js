// Set the theme before first paint so dark mode never flashes. A file, not
// an inline script: the control plane's CSP allows scripts from 'self' only.
// The same keys as web/src/lib/theme.svelte.js: theme, contrast, motion.
try {
  const t = localStorage.getItem('theme'), c = localStorage.getItem('contrast')
  const h = document.documentElement.classList
  if (t === 'dark' || (!t && matchMedia('(prefers-color-scheme: dark)').matches)) h.add('dark')
  if (c === 'high' || (!c && matchMedia('(prefers-contrast: more)').matches)) h.add('hc')
  if (localStorage.getItem('motion') === 'reduce') h.add('reduce-motion')
} catch {}
