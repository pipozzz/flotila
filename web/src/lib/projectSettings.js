// The sections of a project's settings (#/p/<project>/settings/<section>
// [/<card>]), each with the cards it shows. Project.svelte renders a
// section's cards; the command palette finds every section and card by
// name (settingsPages). Keep a new card in exactly one section.
import { href, go } from './router.svelte.js'
import { api } from './api.js'

// card: id (the element id ps-<id> it scrolls to), title (as its heading
// says), find (more words the palette matches). A card with `add` is a
// feature a project may not use: it shows only while in use, else the
// section lists it by that line under "More features". In use is what
// `used` reads from the project, or `load` asks the server for.
export const settingsSections = [
  { id: 'general', title: 'General & environments', short: 'General', icon: 'layers', cards: [
    { id: 'description', title: 'Description' },
    { id: 'environments', title: 'Environments', find: 'add, copy, expire, tear down' },
    { id: 'compare', title: 'Compare and promote', find: 'environments diff' },
    { id: 'service-map', title: 'Service map' },
    { id: 'schedules', title: 'Environment schedules', find: 'pause resume',
      add: 'Pause an environment at night or on weekends', load: async (n) => (await api.envSchedules(n)).schedules },
    { id: 'build-pool', title: 'Build nodes', find: 'builds node pool',
      add: "Run this project's builds in a node pool of their own", used: (p) => p.builds?.pool },
    { id: 'pinned-backups', title: 'Pinned backups',
      add: 'Change how many backups may be pinned (10)', used: (p) => p.backups?.max_pinned },
    { id: 'backup-anomalies', title: 'Backup anomalies', find: 'backup shrink slow failing alert thresholds',
      add: 'Change when a backup counts as unusual; the check itself is on', used: (p) => p.backups?.anomaly },
  ] },
  { id: 'domains', title: 'Domains & certificates', short: 'Domains', icon: 'globe', cards: [
    { id: 'domains', title: 'Domains', find: 'verification DNS records' },
    { id: 'certificates', title: 'Certificates', find: 'TLS',
      add: 'Use your own TLS certificate for a domain', load: (n) => api.certificates(n) },
  ] },
  { id: 'env', title: 'Env & secrets', short: 'Env & secrets', icon: 'key', cards: [
    { id: 'env-groups', title: 'Env groups', find: 'variables' },
    { id: 'env-matrix', title: 'Env matrix', find: 'variables across environments missing copy' },
    { id: 'secret-stores', title: 'Secret stores', find: 'Vault 1Password Infisical',
      add: 'Read secrets from Vault, 1Password or Infisical', load: (n) => api.secretStores(n) },
    { id: 'sealed', title: 'Sealed values' },
    { id: 'stale-secrets', title: 'Stale secrets',
      add: 'Get reminders about secrets nobody changed for long', used: (p) => p.secrets?.max_age_days },
    { id: 'secret-rotation', title: 'Scheduled rotation', find: 'rotate secrets automatically schedule auto_rotate',
      add: 'Let flotila change secrets on a schedule', used: (p) => p.secrets?.auto_rotate },
  ] },
  { id: 'safety', title: 'Deploy safety', short: 'Deploy safety', icon: 'shieldCheck', cards: [
    { id: 'security', title: 'Security score', find: 'checklist hardening non-root' },
    { id: 'approvals', title: 'Deploy approvals', find: 'protected environments',
      add: 'Have an admin approve what deployers change', used: (p) => p.protected },
    { id: 'freezes', title: 'Deploy freezes',
      add: 'Stop deploys at certain times', used: (p) => p.freezes },
    { id: 'policies', title: 'Policies', find: 'guardrails',
      add: 'Set rules every app and add-on must follow', used: (p) => p.policies },
    { id: 'signatures', title: 'Image signatures', find: 'cosign',
      add: 'Deploy only signed images', used: (p) => p.signatures },
    { id: 'pipeline', title: 'Release pipeline',
      add: 'Promote images between environments by themselves', used: (p) => p.pipeline },
    { id: 'access', title: 'Just-in-time access', find: 'access policy',
      add: 'Let people ask for a higher role for a while', used: (p) => p.access },
    { id: 'access-review', title: 'Access review', find: 'who has access audit attest SOC 2 tokens stale' },
    { id: 'terminal', title: 'Terminal sessions',
      add: 'Record terminals, or ask for a reason or an approval', used: (p) => p.terminal },
  ] },
  { id: 'previews', title: 'Previews', short: 'Previews', icon: 'branch', cards: [
    { id: 'previews', title: 'Pull request previews', find: 'branch previews' },
  ] },
  { id: 'cost', title: 'Cost & usage', short: 'Cost & usage', icon: 'chart', cards: [
    { id: 'usage', title: 'Quota and usage', find: 'quotas' },
    { id: 'live-usage', title: 'Live usage' },
    { id: 'costs', title: 'Cost estimate', find: 'budget' },
    { id: 'cost-reports', title: 'Monthly cost reports' },
    { id: 'rightsizing', title: 'Right-sizing' },
    { id: 'size-presets', title: 'Size presets', find: 'sizes cpu memory' },
    { id: 'idle', title: 'Idle apps' },
    { id: 'traffic', title: 'Traffic' },
    { id: 'dora', title: 'Delivery performance', find: 'DORA' },
  ] },
  { id: 'notify', title: 'Notifications & reports', short: 'Notifications', icon: 'send', cards: [
    { id: 'digest', title: 'Digest',
      add: 'Send a daily or weekly summary', used: (p) => p.digest },
    { id: 'webhooks', title: 'Webhooks',
      add: 'Send events to your own URL', load: (n) => api.webhooks(n) },
    { id: 'badges', title: 'Status badges',
      add: 'Show a deploy or uptime badge in a README', load: (n) => api.badges(n) },
    { id: 'shares', title: 'Share links', find: 'snapshot logs trace deploy error public link',
      add: 'See and revoke links to logs, traces and deploys', load: async (n) => (await api.projectShares(n)).shares },
  ] },
  { id: 'integrations', title: 'Integrations', short: 'Integrations', icon: 'code', cards: [
    { id: 'ci', title: 'CI deploys without a stored token', find: 'CI trust OIDC',
      add: 'Deploy from GitHub Actions or GitLab CI', load: (n) => api.ciTrust(n) },
    { id: 'log-drains', title: 'Log drains',
      add: 'Send logs to Loki, Datadog, syslog and others', load: async (n) => (await api.logDrains(n)).drains },
    { id: 'gitops', title: 'GitOps',
      add: 'Follow a flotila.yaml in a repository', load: async (n) => (await api.gitops(n)).config },
    { id: 'registry', title: 'Build registry logins' },
  ] },
  { id: 'danger', title: 'Danger zone', short: 'Danger zone', icon: 'alert', cards: [
    { id: 'archive', title: 'Archive project', find: 'archive unarchive park read-only' },
    { id: 'trash', title: 'Trash' },
    { id: 'delete', title: 'Delete project' },
  ] },
]

// The section shown for a route's section (an unknown or missing one:
// General).
export const settingsSection = (id) => settingsSections.find((s) => s.id === id) ?? settingsSections[0]

// The section a card is in.
export const sectionOfCard = (card) => settingsSections.find((s) => s.cards.some((c) => c.id === card))

// Whether a setting holds anything: not null, false, 0, '' or a list or
// object with only those.
export const holds = (v) => (v && typeof v === 'object' ? Object.values(v).some(holds) : !!v)

// Palette items for the projects the caller administers: one per section
// and per card, group "Project settings". `title` is what is matched.
export function settingsPages(projects) {
  const out = []
  const many = projects.length > 1
  for (const p of projects)
    for (const s of settingsSections) {
      const of = many ? ` · ${p}` : ''
      out.push({ group: 'Project settings', icon: 'settings', title: `${s.title}${of}`, sub: `${p} settings`, run: () => go(href.project(p, s.id)) })
      for (const c of s.cards)
        if (!(s.cards.length === 1 && c.title === s.title))
          out.push({ group: 'Project settings', icon: 'settings', title: `${c.title}${c.find ? ` (${c.find})` : ''}${of}`, sub: `${p} settings → ${s.short}`, run: () => go(href.project(p, s.id, c.id)) })
    }
  return out
}
