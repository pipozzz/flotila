// A local estimate of a new password's strength for the meter next to
// password fields: no network, no list download. The server's rules
// (internal/auth/password.go: an embedded list of 75,000 common passwords
// and base words) decide; this mirrors their shape with a short list of
// the most common base words, so the meter warns early and rarely
// disagrees.

const common = new Set(('password passw0rd qwerty qwertyuiop asdfghjkl zxcvbnm letmein welcome admin administrator ' +
  'login master monkey dragon football baseball basketball soccer hockey sunshine princess iloveyou trustno1 ' +
  'shadow superman batman starwars whatever freedom secret abc123 changeme default flotila access summer winter ' +
  'spring autumn michael jennifer jordan hunter ranger buster thomas robert charlie daniel jessica ashley ' +
  'computer internet samsung google apple orange banana cookie cheese pepper ginger chocolate killer mustang ' +
  'harley matrix hello helloworld test testing guest root toor love lovely angel family friends forever').split(' '))

const rows = ['abcdefghijklmnopqrstuvwxyz', '01234567890', 'qwertyuiop', 'asdfghjkl', 'zxcvbnm', 'qwertzuiop', 'yxcvbnm',
  'azertyuiop', 'qsdfghjklm', 'wxcvbn', '1qaz2wsx3edc4rfv5tgb6yhn7ujm8ik9ol0p', '!@#$%^&*()']
const leetMap = { 0: 'o', 1: 'i', 3: 'e', 4: 'a', 5: 's', 7: 't', '@': 'a', $: 's', '!': 'i' }
const leet = (s) => s.replace(/[013457@$!]/g, (c) => leetMap[c])

function neighbours(a, b) {
  if (a === b) return true
  return rows.some((r) => { const i = r.indexOf(a); return i >= 0 && (r[i + 1] === b || (i > 0 && r[i - 1] === b)) })
}

export function trivial(low) {
  const rs = [...low]
  if (!rs.length || new Set(rs).size < 4) return true
  for (let u = 1; u <= Math.min(5, rs.length / 2); u++) {
    if (rs.every((c, i) => i < u || c === rs[i - u])) return true
  }
  let breaks = 0
  for (let i = 1; i < rs.length; i++) if (!neighbours(rs[i - 1], rs[i])) breaks++
  return breaks <= 1
}

// Bits of a brute-force guess by the character classes used.
function entropy(pw) {
  let pool = 0
  if (/[a-z]/.test(pw)) pool += 26
  if (/[A-Z]/.test(pw)) pool += 26
  if (/[0-9]/.test(pw)) pool += 10
  if (/[^a-zA-Z0-9]/.test(pw)) pool += 33
  return [...pw].length * Math.log2(Math.max(pool, 10))
}

// strength(pw, {min, personal}) → {score 0-4, label, reason, ok}: ok is
// false for what the server refuses for sure (length, the short list,
// patterns, personal terms).
export function strength(pw, { min = 10, personal = [] } = {}) {
  if (!pw) return { score: 0, label: '', reason: '', ok: false }
  const n = [...pw].length
  const low = pw.toLowerCase()
  const bad = (reason) => ({ score: 0, label: 'Too weak', reason, ok: false })
  if (n < min) return { score: Math.min(1, Math.floor(n / min * 2)), label: 'Too short', reason: `At least ${min} characters (${n} so far).`, ok: false }
  if (common.has(low) || common.has(leet(low))) return bad('One of the most common passwords.')
  const trimmed = low.replace(/^[^\p{L}]+|[^\p{L}]+$/gu, '')
  const core = leet(trimmed)
  if (n - [...trimmed].length <= 6 && [...core].length >= 4 && common.has(core)) return bad('A common word with a few digits or symbols added.')
  if (trivial(low)) return bad('A repeat or a keyboard or alphabet sequence.')
  let rest = low, found = false
  for (let t of ['flotila', ...personal]) {
    t = String(t || '').trim().toLowerCase().split('@')[0]
    if ([...t].length >= 3 && rest.includes(t)) { found = true; rest = rest.split(t).join('') }
  }
  if (found && ([...rest].length < 8 || trivial(rest))) return bad('Mostly your username, email or the word flotila.')
  const bits = entropy(pw) - (/(.)\1\1/.test(pw) ? 10 : 0) - (/^[a-z]+\d{1,4}$/i.test(pw) ? 15 : 0)
  if (bits < 50) return { score: 1, label: 'Weak', reason: 'Easy to guess: make it longer.', ok: true }
  if (bits < 65) return { score: 2, label: 'Fair', reason: 'A few more words or characters make it much stronger.', ok: true }
  if (bits < 80) return { score: 3, label: 'Good', reason: '', ok: true }
  return { score: 4, label: 'Strong', reason: '', ok: true }
}
