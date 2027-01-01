import { execFileSync } from 'node:child_process'
import { copyFileSync, cpSync, existsSync, mkdirSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { defineConfig } from 'vitepress'

// GitHub Pages serves the site at https://flotila.dev (custom domain, docs/public/CNAME).
export default defineConfig({
  title: 'flotila',
  description: 'A lightweight PaaS on HashiCorp Nomad',
  base: '/',
  cleanUrls: true,
  srcExclude: ['brand/**'],
  lastUpdated: true,
  // https://flotila.dev/bootstrap.sh is deploy/bootstrap.sh from main and
  // /v<version>/bootstrap.sh the one from each release tag (the join command a
  // node prints pins its own release). pages.yml rebuilds the site when the
  // script changes and release.yml after each tag. The same for
  // storage-server.sh, which installs a database server of shared storage.
  // /demo/ is the UI on its demo data (`npm run demo-site` in web/, run by
  // pages.yml before this build); left out when it was not built.
  buildEnd(site) {
    const demo = resolve(site.root, '../web/dist-site')
    if (existsSync(demo)) cpSync(demo, resolve(site.outDir, 'demo'), { recursive: true })
    const scripts = ['bootstrap.sh', 'storage-server.sh']
    for (const s of scripts) copyFileSync(resolve(site.root, '../deploy', s), resolve(site.outDir, s))
    const git = (...args: string[]) => execFileSync('git', args, { cwd: site.root, encoding: 'utf8' })
    for (const tag of git('tag', '--list', 'v*').split('\n').filter(Boolean)) {
      for (const s of scripts) {
        if (!git('ls-tree', '--name-only', tag, `:/deploy/${s}`)) continue // a release from before it
        mkdirSync(resolve(site.outDir, tag), { recursive: true })
        writeFileSync(resolve(site.outDir, tag, s), git('show', `${tag}:deploy/${s}`))
      }
    }
  },
  head: [
    ['link', { rel: 'icon', type: 'image/svg+xml', href: '/favicon.svg' }],
    ['meta', { name: 'theme-color', content: '#0d9488' }],
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:title', content: 'flotila: a small PaaS on Nomad' }],
    ['meta', { property: 'og:description', content: 'Git push or an image, a domain, a database. One Go binary, no database of its own.' }],
    ['meta', { property: 'og:image', content: 'https://flotila.dev/og.png' }],
    ['meta', { name: 'twitter:card', content: 'summary_large_image' }],
  ],
  themeConfig: {
    logo: '/logo.svg',
    nav: [
      { text: 'Features', link: '/features' },
      { text: 'Demo', link: '/demo/', target: '_self' },
      { text: 'Guide', link: '/guide/getting-started' },
      { text: 'API', link: '/reference/api' },
      { text: 'Design', link: '/reference/design' },
      { text: 'Changelog', link: '/changelog' },
    ],
    sidebar: [
      {
        text: 'Start',
        items: [
          { text: 'Tutorial: your first app', link: '/guide/getting-started' },
          { text: 'A 15-minute tour', link: '/guide/tour' },
          { text: 'Install', link: '/guide/install' },
          { text: 'Running in production', link: '/guide/production' },
          { text: 'Projects, environments, services', link: '/guide/concepts' },
          { text: 'The UI, metrics and terminal', link: '/guide/ui' },
        ],
      },
      {
        text: 'Build and deploy',
        collapsed: false,
        items: [
          { text: 'Git builds', link: '/guide/builds' },
          { text: 'Deploy button', link: '/guide/deploy-button' },
          { text: 'GitHub', link: '/guide/github' },
          { text: 'GitLab and Gitea', link: '/guide/gitlab' },
          { text: 'Private registries', link: '/guide/registries' },
          { text: 'Env groups and references', link: '/guide/env' },
          { text: 'Config files', link: '/guide/config-files' },
          { text: 'Sidecar and init tasks', link: '/guide/sidecars' },
          { text: 'Cron jobs', link: '/guide/cron' },
          { text: 'Templates', link: '/guide/templates' },
          { text: 'Import from Heroku, Render, Kubernetes', link: '/guide/import' },
          { text: 'Pull request previews', link: '/guide/previews' },
          { text: 'Rollouts and image watches', link: '/guide/rollouts' },
          { text: 'Compare, promote and clone', link: '/guide/promote' },
          { text: 'Canary and blue-green', link: '/guide/canary' },
          { text: 'Deploy verification', link: '/guide/verification' },
          { text: 'Scheduled deploys', link: '/guide/scheduled-deploys' },
        ],
      },
      {
        text: 'Data',
        collapsed: false,
        items: [
          { text: 'Add-ons', link: '/guide/databases' },
          { text: 'Engines and configuration', link: '/guide/database-engines' },
          { text: 'Services: S3, search, messaging', link: '/guide/database-services' },
          { text: 'Backups and restore', link: '/guide/database-backups' },
          { text: 'Replicas, recovery and upgrades', link: '/guide/database-replicas' },
          { text: 'Insights and console', link: '/guide/database-insights' },
          { text: 'Users and masking', link: '/guide/database-users' },
          { text: 'Volume usage', link: '/guide/volumes' },
        ],
      },
      {
        text: 'Edge and domains',
        collapsed: false,
        items: [
          { text: 'Edge, TLS & DNS', link: '/guide/edge' },
          { text: 'Custom domains', link: '/guide/domains' },
          { text: 'Sleeping idle apps', link: '/guide/sleeping' },
        ],
      },
      {
        text: 'Observe',
        collapsed: false,
        items: [
          { text: 'Troubleshooting', link: '/guide/troubleshooting' },
          { text: 'Central logs', link: '/guide/logs' },
          { text: 'Log drains', link: '/guide/log-drains' },
          { text: 'Tracing', link: '/guide/tracing' },
          { text: 'Continuous profiling', link: '/guide/profiling' },
          { text: 'Custom app metrics', link: '/guide/app-metrics' },
          { text: 'Traffic analytics', link: '/guide/traffic' },
          { text: 'Service map', link: '/guide/service-map' },
          { text: 'Service level objectives', link: '/guide/slo' },
          { text: 'Uptime and status pages', link: '/guide/uptime' },
          { text: 'Status badges', link: '/guide/badges' },
          { text: 'Notifications and on-call', link: '/guide/notifications' },
          { text: 'Alert runbooks', link: '/guide/runbooks' },
          { text: 'Events and webhooks', link: '/guide/events' },
          { text: 'Delivery metrics (DORA)', link: '/guide/dora' },
        ],
      },
      {
        text: 'Teams and security',
        collapsed: false,
        items: [
          { text: 'Users and sign-in', link: '/guide/sign-in' },
          { text: 'Just-in-time access', link: '/guide/access' },
          { text: 'Deploy approvals', link: '/guide/approvals' },
          { text: 'Deploy freezes', link: '/guide/freezes' },
          { text: 'Policies', link: '/guide/policies' },
          { text: 'Image scanning', link: '/guide/scanning' },
          { text: 'Security checklist', link: '/guide/security-checklist' },
          { text: 'Image signatures', link: '/guide/signatures' },
          { text: 'Terminal recording', link: '/guide/terminal-recording' },
          { text: 'Hardening', link: '/guide/hardening' },
          { text: 'Network isolation', link: '/guide/network-isolation' },
        ],
      },
      {
        text: 'Operate',
        collapsed: false,
        items: [
          { text: 'Cluster', link: '/guide/cluster' },
          { text: 'Shared storage', link: '/guide/shared-storage' },
          { text: 'Components', link: '/guide/components' },
          { text: 'Placement', link: '/guide/placement' },
          { text: 'Cluster autoscaling', link: '/guide/autoscaling' },
          { text: 'App autoscaling', link: '/guide/app-autoscaling' },
          { text: 'Scheduled scaling', link: '/guide/scheduled-scaling' },
          { text: 'Right-sizing', link: '/guide/rightsizing' },
          { text: 'Cost estimates', link: '/guide/costs' },
          { text: 'Pausing apps', link: '/guide/pausing' },
          { text: 'Trash', link: '/guide/trash' },
          { text: 'Bulk actions', link: '/guide/bulk-actions' },
          { text: 'Upgrading', link: '/guide/upgrading' },
          { text: 'Disaster recovery', link: '/guide/disaster-recovery' },
        ],
      },
      {
        text: 'Reference',
        collapsed: false,
        items: [
          { text: 'Command line', link: '/guide/cli' },
          { text: 'Terminal UI', link: '/guide/cli#terminal-ui' },
          { text: 'Projects as code', link: '/guide/as-code' },
          { text: 'GitOps', link: '/guide/gitops' },
          { text: 'Deploys from CI', link: '/guide/ci' },
          { text: 'AI agents (MCP)', link: '/guide/mcp' },
          { text: 'API', link: '/reference/api' },
          { text: 'Design', link: '/reference/design' },
          { text: 'Development', link: '/reference/development' },
          { text: 'Stability', link: '/reference/stability' },
          { text: 'Security model', link: '/reference/security-model' },
        ],
      },
    ],
    socialLinks: [{ icon: 'github', link: 'https://github.com/pipozzz/flotila' }],
    editLink: { pattern: 'https://github.com/pipozzz/flotila/edit/main/docs/:path' },
    search: { provider: 'local' },
    outline: [2, 3],
  },
})
