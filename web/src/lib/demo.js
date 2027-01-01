// The public demo at https://flotila.dev/demo/ (#1054): the UI built by
// vite.site.config.js, always on the demo data of lib/mock.js. Nothing is
// sent anywhere: the page's policy refuses every connection.
export const isDemo = import.meta.env.VITE_DEMO_SITE === '1'

// sampleLink: why a link has nowhere to go from the demo, '' when it may
// open. Addresses of a control plane (a status page, a download) are not
// on the demo's site, and the apps' own domains are made up.
export function sampleLink(href, base) {
  let u, b
  try { b = new URL(base); u = new URL(href, b) } catch { return '' }
  if (!/^https?:$/.test(u.protocol)) return ''
  const dir = b.pathname.replace(/[^/]*$/, '')
  if (u.origin === b.origin) return u.pathname.startsWith(dir) ? '' : 'This page comes from the control plane; the demo has none'
  return /(^|\.)example\.(com|org|net)$/.test(u.hostname) ? `${u.hostname} is a made-up address` : ''
}
