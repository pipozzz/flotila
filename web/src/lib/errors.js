// What an API error means for the person looking at it (ErrorState.svelte,
// and anyone who wants a title and a next step for an error). The API's own
// message is always kept as `message`; `title` and `hint` say what it means
// and what to do. Errors come from api.js (HttpError: status, body,
// .readOnly, .conflict, .held) or are plain strings.

const roles = { viewer: 'viewer', deployer: 'deployer', admin: 'admin' }

export function explain(e) {
  if (e == null || e === '') return null
  const status = typeof e === 'object' ? (e.status ?? 0) : 0
  const message = typeof e === 'object' ? (e.message ?? String(e)) : String(e)
  const body = typeof e === 'object' ? e.body : undefined
  const out = { status, message, title: '', hint: '', kind: 'error', trace: (typeof e === 'object' && e.trace) || '' }
  let m
  if (status === 403) {
    out.kind = 'forbidden'
    if ((m = message.match(/role "(\w*)" cannot do this \(needs (\w+)\)/))) {
      out.need = roles[m[2]] ?? m[2]
      out.title = `Needs the ${out.need} role`
      out.hint = `Your role here is ${m[1] || 'none'}. An admin of the project can give you the ${out.need} role, or you can ask for it for a few hours on the Access page.`
      out.access = true
    } else if ((m = message.match(/the token's scopes \((.*)\) do not include (\w+)/))) {
      out.title = `The token lacks the ${m[2]} scope`
      out.hint = `This API token may only use ${m[1]}. Sign in with your account, or use a token with the ${m[2]} scope.`
    } else if (/not open to tokens with scopes/.test(message)) {
      out.title = 'Not open to tokens with scopes'
      out.hint = 'Sign in with your account, or use a token without scopes.'
    } else if (/not in your projects/.test(message)) {
      out.title = 'Not in your projects'
      out.hint = 'An admin can add you to this project.'
    } else if (body?.code === 'break_glass_required') {
      out.title = 'Break-glass reason needed'
      out.hint = 'The install token is for emergencies here: sign in again and give a reason.'
    } else {
      out.title = 'Not allowed'
    }
  } else if (status === 412 || e?.conflict) {
    out.kind = 'conflict'
    out.title = 'Changed since you opened it'
    out.hint = 'Somebody saved it meanwhile. Reload to see their change, then make yours again.'
  } else if (status === 409) {
    out.kind = 'conflict'
    out.title = 'Conflict'
    out.hint = 'It clashes with something that exists or runs right now. Reload, check the state and try again.'
  } else if (status === 423) {
    out.kind = 'frozen'
    out.title = 'Deploy freeze'
    out.hint = 'Changes wait until the window ends. An admin of the project can override the freeze from its banner.'
  } else if (status === 503 && e?.readOnly) {
    out.kind = 'readonly'
    out.title = 'Read-only for now'
    out.hint = 'Flotila is being upgraded or restored: everything can be viewed, saving works again in a moment.'
  } else if (status === 503) {
    out.kind = 'unavailable'
    out.title = 'Temporarily unavailable'
    out.hint = 'A part flotila needs did not answer (Nomad without a leader, or a component that is not running). Try again shortly.'
  } else if (status === 404) {
    out.title = 'Not found'
    out.hint = 'It may have been deleted or renamed.'
  } else if (status === 202 && e?.held) {
    out.kind = 'held'
    out.title = 'Waiting for an approval'
  } else if (status >= 500) {
    out.title = 'The server could not do this'
    out.hint = 'Try again; if it keeps failing, the control plane\'s logs say more.'
  } else if (!status && (e instanceof TypeError || /Failed to fetch|NetworkError|Load failed/.test(message))) {
    out.kind = 'offline'
    out.title = 'Cannot reach flotila'
    out.hint = 'The connection to the control plane failed. Check the network and try again.'
  } else if (status === 400 || status === 422) {
    out.title = 'Not accepted'
  }
  return out
}
