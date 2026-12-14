// Image scanning: severities, most severe first, and how they look.
export const severities = ['CRITICAL', 'HIGH', 'MEDIUM', 'LOW']

export const sevTone = {
  CRITICAL: 'bg-bad/10 text-bad',
  HIGH: 'bg-warn/10 text-warn',
  MEDIUM: 'bg-info/10 text-info',
  LOW: 'bg-surface-2 text-muted',
  UNKNOWN: 'bg-surface-2 text-faint',
}

export const sevLabel = (s) => (s ? s[0] + s.slice(1).toLowerCase() : '')
