// Credentials in env values (#753): the same formats the control plane
// checks (internal/app security.go secretContentRes), so a form can say
// "looks like a GitHub token" before saving. The server decides; this
// only hints. Never sends or stores a value.

const kinds = [
  [/-----BEGIN [A-Z ]*PRIVATE KEY-----/, 'a private key'],
  [/\b(AKIA|ASIA)[0-9A-Z]{16}\b/, 'an AWS access key'],
  [/\b(gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})/, 'a GitHub token'],
  [/\bgl(pat|dt|rt|ptt|cbt|oas|ft)-[A-Za-z0-9_-]{20,}/, 'a GitLab token'],
  [/\bxox[abprs]-[A-Za-z0-9-]{10,}/, 'a Slack token'],
  [/https:\/\/hooks\.slack\.com\/services\/T[A-Za-z0-9_/]{20,}/, 'a Slack webhook URL'],
  [/\b[sr]k_(live|test)_[A-Za-z0-9]{16,}/, 'a Stripe key'],
  [/\bwhsec_[A-Za-z0-9+/=]{24,}/, 'a webhook signing secret'],
  [/\bAIza[0-9A-Za-z_-]{35}\b/, 'a Google API key'],
  [/\bsk-(ant|proj)-[A-Za-z0-9_-]{20,}/, 'an AI API key'],
  [/\bnpm_[A-Za-z0-9]{36}\b/, 'an npm token'],
  [/\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}/, 'a SendGrid key'],
  [/\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}/, 'a JWT'],
  [/[a-z][a-z0-9+.-]*:\/\/[^\s:/@]+:([^\s@/]{3,})@/, 'a password in a URL', true],
  [/(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key)[\w-]*["']?\s*[:=]\s*["']?([^\s"',;#]{8,})/i, 'a password or key', true],
]
const placeholder = /^(\$|\{\{|<|%|\/|\.\/|changeme|change_me|example|placeholder|xxx|\*\*\*|true|false|null|none|required|optional|[0-9.]+$)/i

// credentialKind: what kind of credential a value looks like ('' none).
export function credentialKind(v) {
  v = String(v ?? '').trim()
  if (v.length < 8 || v.includes('${{') || v.startsWith('sealed:')) return ''
  for (let line of v.slice(0, 64 << 10).split('\n')) {
    line = line.slice(0, 4096)
    for (const [re, kind, last] of kinds) {
      const m = line.match(re)
      if (!m) continue
      if (last && placeholder.test(m[m.length - 1])) continue
      return kind
    }
  }
  return ''
}

// The default secret key patterns (app.DefaultSecretPatterns).
export const defaultSecretPatterns = ['*_KEY', '*_SECRET', '*_TOKEN', '*PASSWORD*']

// namedSecret: a key the patterns name (globs, * and ?, any case).
export function namedSecret(key, patterns = defaultSecretPatterns) {
  const k = String(key).toUpperCase()
  return patterns.some((p) => new RegExp('^' + p.toUpperCase().replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.') + '$').test(k))
}

// secretKeyRe: an override entry, KEY or <service>:KEY.
export const secretKeyRe = /^([a-z0-9]([a-z0-9-]*[a-z0-9])?:)?[A-Za-z_][A-Za-z0-9_]{0,63}$/
