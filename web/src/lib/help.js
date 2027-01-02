// Contextual help (#798): one table of the places in the UI that link to
// the docs, as { topic, doc: 'guide/page#anchor' }. HelpLink.svelte draws
// the small "?" link of a place. vite.config.js checks every entry against
// docs/ at build time (web/docs-index.js: anchors slugged like VitePress),
// so a renamed docs heading fails the UI build instead of a dead link.
import { SITE } from './deploybutton.js'

export const help = {
  // Pages
  'page.access': { topic: 'Just-in-time access', doc: 'guide/access' },
  'page.account': { topic: 'Users, sign-in and API tokens', doc: 'guide/sign-in' },
  'page.app': { topic: 'Apps and services', doc: 'guide/concepts' },
  'page.approvals': { topic: 'Deploy approvals', doc: 'guide/approvals' },
  'page.autoscaling': { topic: 'Cluster autoscaling', doc: 'guide/autoscaling' },
  'page.cluster': { topic: 'Cluster', doc: 'guide/cluster' },
  'page.components': { topic: 'Components', doc: 'guide/components' },
  'page.dashboards': { topic: 'Dashboards', doc: 'guide/ui#dashboards' },
  'page.db': { topic: 'Add-ons', doc: 'guide/databases' },
  'page.deployRepo': { topic: 'Deploying a repository', doc: 'guide/builds' },
  'page.storage': { topic: 'Shared storage', doc: 'guide/shared-storage' },
  'page.edge': { topic: 'Edge, TLS and DNS', doc: 'guide/edge#the-edge-page' },
  'page.environment': { topic: 'Projects and environments', doc: 'guide/concepts' },
  'page.events': { topic: 'Events and webhooks', doc: 'guide/events' },
  'import.compose': { topic: 'Importing docker-compose', doc: 'guide/as-code#from-docker-compose' },
  'import.docker-run': { topic: 'Importing a docker run command', doc: 'guide/as-code#from-a-docker-run-command' },
  'import.heroku': { topic: 'Importing from Heroku', doc: 'guide/import#heroku' },
  'import.render': { topic: 'Importing from Render', doc: 'guide/import#render' },
  'import.kubernetes': { topic: 'Importing Kubernetes manifests', doc: 'guide/import#kubernetes' },
  'page.inbox': { topic: 'The inbox', doc: 'guide/notifications#in-app-inbox' },
  'page.incidents': { topic: 'Incidents', doc: 'guide/notifications#incident-timelines-and-postmortems' },
  'page.logs': { topic: 'Central logs', doc: 'guide/logs' },
  'page.notifications': { topic: 'Notifications and alerts', doc: 'guide/notifications' },
  'page.oncall': { topic: 'On-call and escalation', doc: 'guide/notifications#on-call-and-escalation' },
  'page.plan': { topic: 'Projects as code', doc: 'guide/as-code' },
  'page.project': { topic: 'Project settings', doc: 'guide/ui#project-settings' },
  'page.rollouts': { topic: 'Rollouts', doc: 'guide/rollouts' },
  'page.security': { topic: 'Image scanning', doc: 'guide/scanning' },
  'page.setup': { topic: 'First-run setup', doc: 'guide/getting-started#first-run-setup' },
  'page.system': { topic: 'Upgrading and backups', doc: 'guide/upgrading' },
  'page.templates': { topic: 'Templates', doc: 'guide/templates' },
  'page.traces': { topic: 'Tracing', doc: 'guide/tracing' },
  'page.uptime': { topic: 'Uptime checks and status pages', doc: 'guide/uptime' },
  'page.users': { topic: 'Users and sign-in', doc: 'guide/sign-in' },
  'page.watches': { topic: 'Image watches', doc: 'guide/rollouts#image-watches' },

  // App form: sections and the folded groups of a service
  'app.source': { topic: 'Git builds', doc: 'guide/builds' },
  'app.build': { topic: 'Build settings', doc: 'guide/builds#build-arguments-and-secrets' },
  'app.deployKey': { topic: 'Git over SSH', doc: 'guide/builds#git-over-ssh' },
  'app.release': { topic: 'Release command', doc: 'guide/concepts#release-command' },
  'app.env': { topic: 'Variables, groups and references', doc: 'guide/env' },
  'app.databases': { topic: 'Linking add-ons', doc: 'guide/databases#create-a-database-and-link-an-app' },
  'app.cron': { topic: 'Cron jobs', doc: 'guide/cron' },
  'app.services': { topic: 'Services', doc: 'guide/concepts' },
  'app.backup': { topic: 'Volume backups', doc: 'guide/concepts#volume-backups' },
  'edge.geo': { topic: 'Country rules', doc: 'guide/edge#country-rules' },
  'svc.edge': { topic: 'Edge settings of a service', doc: 'guide/edge#routing' },
  'svc.cache': { topic: 'HTTP cache at the edge', doc: 'guide/edge#http-cache' },
  'svc.scaling': { topic: 'App autoscaling', doc: 'guide/app-autoscaling' },
  'svc.schedule': { topic: 'Scheduled scaling', doc: 'guide/scheduled-scaling' },
  'svc.deploy': { topic: 'Canary and blue-green deploys', doc: 'guide/canary' },
  'svc.verify': { topic: 'Deploy verification', doc: 'guide/verification' },
  'svc.verifyAlerts': { topic: 'Roll back when alerts fire', doc: 'guide/verification#roll-back-when-alerts-fire' },
  'svc.startOrder': { topic: 'Start order', doc: 'guide/concepts#start-order' },
  'svc.shutdown': { topic: 'Graceful shutdown', doc: 'guide/concepts#graceful-shutdown' },
  'svc.health': { topic: 'Health checks', doc: 'guide/concepts#health-checks' },
  'svc.metrics': { topic: 'Custom app metrics', doc: 'guide/app-metrics' },
  'svc.slo': { topic: 'Service level objectives', doc: 'guide/slo' },
  'svc.runtime': { topic: 'Container options', doc: 'guide/concepts#container-options' },
  'svc.files': { topic: 'Volumes and config files', doc: 'guide/concepts#volumes' },
  'svc.placement': { topic: 'Placement', doc: 'guide/placement' },

  // Database form and page
  'db.engines': { topic: 'Database engines', doc: 'guide/database-engines' },
  'db.links': { topic: 'Linking apps', doc: 'guide/databases#create-and-link-in-one-go' },
  'db.backups': { topic: 'Backups and restore', doc: 'guide/database-backups' },
  'card.backupAnomalies': { topic: 'Backup anomalies', doc: 'guide/database-backups#backup-anomalies' },
  'db.replicas': { topic: 'Replicas and failover', doc: 'guide/database-replicas' },
  'db.move': { topic: 'Moving a database', doc: 'guide/placement#move-a-database' },
  'db.users': { topic: 'Database users', doc: 'guide/database-users' },
  'db.databases': { topic: 'A database per app', doc: 'guide/database-users#a-database-per-app' },
  'db.params': { topic: 'Configuration parameters', doc: 'guide/database-engines#configuration-parameters' },
  'project.secretRotation': { topic: 'Scheduled secret rotation', doc: 'guide/env#scheduled-rotation' },

  // Cards
  'ui.install': { topic: 'Install as an app', doc: 'guide/ui#install-as-an-app' },
  'tab.errors': { topic: 'Error tracking', doc: 'guide/logs#error-tracking' },
  'card.slackButtons': { topic: 'Slack buttons', doc: 'guide/notifications#slack-buttons' },
  'card.domains': { topic: 'Custom domains', doc: 'guide/domains' },
  'card.sizePresets': { topic: 'Size presets', doc: 'guide/concepts#size-presets' },
  'form.sizePresets': { topic: 'Size presets', doc: 'guide/concepts#size-presets' },
  'card.domainExpiry': { topic: 'Domain registration expiry', doc: 'guide/domains#registration-expiry' },
  'card.indexAdvice': { topic: 'Index advice', doc: 'guide/database-insights#index-advice' },
  'card.savedQueries': { topic: 'Saved queries', doc: 'guide/database-insights#saved-queries' },
  'card.envGroups': { topic: 'Env groups', doc: 'guide/env#env-groups' },
  'card.previews': { topic: 'Pull request previews', doc: 'guide/previews' },
  'card.buildPool': { topic: 'A pool for builds', doc: 'guide/placement#a-pool-for-builds' },
  'card.costs': { topic: 'Cost estimates', doc: 'guide/costs' },
  'card.policies': { topic: 'Policies', doc: 'guide/policies' },
  'card.freezes': { topic: 'Deploy freezes', doc: 'guide/freezes' },
  'card.gitops': { topic: 'GitOps', doc: 'guide/gitops' },
  'card.pipeline': { topic: 'Release pipelines', doc: 'guide/promote#release-pipelines' },
  'card.compare': { topic: 'Compare and promote', doc: 'guide/promote' },
  'card.trash': { topic: 'Trash', doc: 'guide/trash' },
  'card.hardening': { topic: 'Hardening', doc: 'guide/hardening' },
  'card.networkIsolation': { topic: 'Network isolation', doc: 'guide/network-isolation' },
}

// The docs address of a place (or of a docs page path), on flotila.dev.
export function helpUrl(key) {
  const h = help[key]
  return h ? docsUrl(h.doc) : ''
}
export const docsUrl = (doc) => `${SITE}/${doc}`
