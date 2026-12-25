// Set the theme before first paint so dark mode never flashes. A file, not
// an inline script: the control plane's CSP allows scripts from 'self' only.
try {
  const t = localStorage.getItem('theme')
  if (t === 'dark' || (!t && matchMedia('(prefers-color-scheme: dark)').matches))
    document.documentElement.classList.add('dark')
} catch {}
