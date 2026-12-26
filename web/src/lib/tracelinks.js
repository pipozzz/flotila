// The trace IDs of failed requests (X-Flotila-Trace, sent to admins while
// the control plane traces itself): api.js notes them, error displays link
// the trace (ErrorState, toasts with the same message).
const recent = []

export function noteTrace(message, trace) {
  if (!trace) return
  recent.unshift({ message, trace, at: Date.now() })
  recent.length = Math.min(recent.length, 5)
}

// traceFor: the trace of a failure with this message in the last 5 s.
export function traceFor(message) {
  const now = Date.now()
  return recent.find((r) => r.message === message && now - r.at < 5000)?.trace ?? ''
}
