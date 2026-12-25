// The control plane's Content-Security-Policy for the UI, read from the Go
// source (internal/server/secheaders.go: uiCSP), so the headless Chrome
// tests serve the build under the same policy as a real cluster, and a
// script that turns every securitypolicyviolation into an uncaught error
// (Runtime.exceptionThrown) the tests already fail on.
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const src = readFileSync(join(dirname(fileURLToPath(import.meta.url)), '../../internal/server/secheaders.go'), 'utf8')
const m = src.match(/^const uiCSP = "([^"]+)"$/m)
if (!m) throw new Error('internal/server/secheaders.go: const uiCSP = "..." not found')

// uiCSP: the policy as the control plane sends it.
export const uiCSP = m[1]

// The headers of a page served like the control plane does.
export const cspHeaders = { 'content-security-policy': uiCSP }

// cspWatch: for Page.addScriptToEvaluateOnNewDocument.
export const cspWatch = `document.addEventListener('securitypolicyviolation', (e) => {
  setTimeout(() => { throw new Error('CSP violation: ' + e.violatedDirective + ' blocked ' + (e.blockedURI || 'inline') + (e.sourceFile ? ' at ' + e.sourceFile + ':' + e.lineNumber : '') + (e.sample ? ' (' + e.sample + ')' : '')) })
}, true)`
