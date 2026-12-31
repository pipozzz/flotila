// The releases of CHANGELOG.md for "What's new" on the Features page: the
// newest minor releases with the sentence under their heading. The site is
// rebuilt after each release (release.yml), so the list follows by itself.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

export interface Release { version: string; date: string; text: string; link: string }
declare const data: Release[]
export { data }

export function releases(md: string, max = 6): Release[] {
  const out: Release[] = []
  for (const m of md.matchAll(/^## \[(\d+\.\d+\.\d+)\] - (\S+)\n([\s\S]*?)(?=^## \[|(?![\s\S]))/gm)) {
    const [, version, date, body] = m
    const text = body.split(/^###/m)[0].trim().split(/\n\s*\n/)[0].replace(/\s+/g, ' ').replace(/\*\*|`/g, '')
    if (!version.endsWith('.0') || !text) continue // fixes only, or nothing to say
    // VitePress's heading id: "_0-88-0-2026-12-30".
    out.push({ version, date, text, link: `/changelog#_${`${version}-${date}`.replaceAll('.', '-')}` })
    if (out.length === max) break
  }
  return out
}

export default {
  watch: ['../CHANGELOG.md'],
  load: () => releases(readFileSync(fileURLToPath(new URL('../CHANGELOG.md', import.meta.url)), 'utf8')),
}
