// WebAuthn in the browser: flotila's options come with base64url fields;
// the answers go back the same way. Registration sends the public key the
// browser exports (getPublicKey, SPKI), so the server needs no CBOR.
import { isMock } from './api.js'

const toBuf = (s) => {
  const b = atob(s.replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(s.length / 4) * 4, '='))
  return Uint8Array.from(b, (c) => c.charCodeAt(0)).buffer
}
const toB64 = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')

export const passkeysSupported = () => isMock || (typeof window !== 'undefined' && !!window.PublicKeyCredential && !!navigator.credentials)

// The demo has no authenticator: pretend one answered.
const fake = (o) => ({ id: 'demo-' + Math.random().toString(36).slice(2, 8), client_data_json: '', authenticator_data: '', public_key: '', public_key_algorithm: -7, signature: '', user_handle: '', ...o })

// create: creation options → the body for POST /api/me/passkeys.
export async function createPasskey(options) {
  if (isMock) return fake()
  const pk = {
    ...options,
    challenge: toBuf(options.challenge),
    user: { ...options.user, id: toBuf(options.user.id) },
    excludeCredentials: (options.excludeCredentials ?? []).map((c) => ({ ...c, id: toBuf(c.id) })),
  }
  const cred = await navigator.credentials.create({ publicKey: pk })
  const r = cred.response
  if (!r.getPublicKey || !r.getPublicKey()) throw new Error('This browser cannot export the passkey’s public key; use a current Chrome, Edge, Safari or Firefox.')
  return {
    id: toB64(cred.rawId),
    client_data_json: toB64(r.clientDataJSON),
    authenticator_data: toB64(r.getAuthenticatorData()),
    public_key: toB64(r.getPublicKey()),
    public_key_algorithm: r.getPublicKeyAlgorithm(),
  }
}

// get: request options → the body for POST /api/login/passkey.
export async function getPasskey(options, signal) {
  if (isMock) return fake()
  const pk = {
    ...options,
    challenge: toBuf(options.challenge),
    allowCredentials: (options.allowCredentials ?? []).map((c) => ({ ...c, id: toBuf(c.id) })),
  }
  const cred = await navigator.credentials.get({ publicKey: pk, signal })
  const r = cred.response
  return {
    id: toB64(cred.rawId),
    client_data_json: toB64(r.clientDataJSON),
    authenticator_data: toB64(r.authenticatorData),
    signature: toB64(r.signature),
    user_handle: r.userHandle ? toB64(r.userHandle) : '',
  }
}

// A cancelled or timed-out browser prompt is not worth a red error.
export const cancelled = (e) => e?.name === 'NotAllowedError' || e?.name === 'AbortError'
