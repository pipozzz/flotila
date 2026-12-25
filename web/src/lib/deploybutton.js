// The deploy button (#750): README snippets and labels for GET /api/detect.

// SITE hosts the button's image and a page that asks the reader for their
// flotila's address, then opens #/new?repo=… there (docs/public/deploy.html).
export const SITE = 'https://flotila.dev'

// The query of #/new for a repository (and a directory in it).
export function deployQuery(repo, path) {
  const q = new URLSearchParams({ repo })
  if (path) q.set('path', path)
  return q.toString()
}

// Markdown and HTML for a README, and this cluster's own link.
export function badgeSnippets(repo, path, origin) {
  const q = deployQuery(repo, path)
  const link = `${SITE}/deploy.html?${q}`
  const image = `${SITE}/deploy-button.svg`
  return {
    image: 'deploy-button.svg', // the same picture, served by this UI
    markdown: `[![Deploy to flotila](${image})](${link})`,
    html: `<a href="${link.replaceAll('&', '&amp;')}"><img src="${image}" alt="Deploy to flotila"></a>`,
    direct: `${origin}/#/new?${q}`,
  }
}

const STACKS = { dockerfile: 'Dockerfile', node: 'Node.js', go: 'Go', python: 'Python', ruby: 'Ruby', php: 'PHP', static: 'Static site', unknown: 'Unknown (Railpack)' }

export const stackLabel = (st) => STACKS[st?.kind] ?? st?.kind ?? ''

export function viaLabel(d) {
  if (d.via === 'github') return `GitHub App connection ${d.connection}`
  if (d.via === 'git') return `git connection ${d.connection}`
  return 'publicly (no connection)'
}
