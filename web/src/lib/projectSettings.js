// The sections of a project's settings (#/p/<project>/settings/<section>
// [/<card>]), each with the cards it shows. Project.svelte renders a
// section's cards; the command palette finds every section and card by
// name (settingsPages). Keep a new card in exactly one section.
import { href, go } from './router.svelte.js'

// card: id (the element id ps-<id> it scrolls to), title (as its heading
// says), find (more words the palette matches).
export const settingsSections = [
  { id: 'general', title: 'General & environments', short: 'General', icon: 'layers', cards: [
    { id: 'description', title: 'Description' },
    { id: 'environments', title: 'Environments', find: 'add, copy, expire, tear down' },
    { id: 'compare', title: 'Compare and promote', find: 'environments diff' },
    { id: 'service-map', title: 'Service map' },
    { id: 'schedules', title: 'Environment schedules', find: 'pause resume' },
    { id: 'pinned-backups', title: 'Pinned backups' },
    { id: 'backup-anomalies', title: 'Backup anomalies', find: 'backup shrink slow failing alert thresholds' },
  ] },
  { id: 'domains', title: 'Domains & certificates', short: 'Domains', icon: 'globe', cards: [
    { id: 'domains', title: 'Domains', find: 'verification DNS records' },
    { id: 'certificates', title: 'Certificates', find: 'TLS' },
  ] },
  { id: 'env', title: 'Env & secrets', short: 'Env & secrets', icon: 'key', cards: [
    { id: 'env-groups', title: 'Env groups', find: 'variables' },
    { id: 'env-matrix', title: 'Env matrix', find: 'variables across environments missing copy' },
    { id: 'secret-stores', title: 'Secret stores', find: 'Vault 1Password Infisical' },
    { id: 'sealed', title: 'Sealed values' },
    { id: 'stale-secrets', title: 'Stale secrets' },
    { id: 'secret-rotation', title: 'Scheduled rotation', find: 'rotate secrets automatically schedule auto_rotate' },
  ] },
  { id: 'safety', title: 'Deploy safety', short: 'Deploy safety', icon: 'shieldCheck', cards: [
    { id: 'security', title: 'Security score', find: 'checklist hardening non-root' },
    { id: 'approvals', title: 'Deploy approvals', find: 'protected environments' },
    { id: 'freezes', title: 'Deploy freezes' },
    { id: 'policies', title: 'Policies', find: 'guardrails' },
    { id: 'signatures', title: 'Image signatures', find: 'cosign' },
    { id: 'pipeline', title: 'Release pipeline' },
    { id: 'access', title: 'Just-in-time access', find: 'access policy' },
    { id: 'access-review', title: 'Access review', find: 'who has access audit attest SOC 2 tokens stale' },
    { id: 'terminal', title: 'Terminal sessions' },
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
    { id: 'digest', title: 'Digest' },
    { id: 'webhooks', title: 'Webhooks' },
    { id: 'badges', title: 'Status badges' },
    { id: 'shares', title: 'Share links', find: 'snapshot logs trace deploy error public link' },
  ] },
  { id: 'integrations', title: 'Integrations', short: 'Integrations', icon: 'code', cards: [
    { id: 'ci', title: 'CI deploys without a stored token', find: 'CI trust OIDC' },
    { id: 'log-drains', title: 'Log drains' },
    { id: 'gitops', title: 'GitOps' },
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
