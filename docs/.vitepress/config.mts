import { defineConfig } from 'vitepress'

// GitHub Pages serves the site under /<repo>/.
export default defineConfig({
  title: 'flotila',
  description: 'A lightweight PaaS on HashiCorp Nomad',
  base: '/flotila/',
  cleanUrls: true,
  lastUpdated: true,
  head: [['meta', { name: 'theme-color', content: '#0f766e' }]],
  themeConfig: {
    nav: [
      { text: 'Guide', link: '/guide/install' },
      { text: 'API', link: '/reference/api' },
      { text: 'Design', link: '/reference/design' },
    ],
    sidebar: [
      {
        text: 'Getting started',
        items: [
          { text: 'Install', link: '/guide/install' },
          { text: 'Projects, environments, services', link: '/guide/concepts' },
          { text: 'Edge, TLS & DNS', link: '/guide/edge' },
          { text: 'UI, metrics and terminal', link: '/guide/ui' },
        ],
      },
      {
        text: 'Deploying',
        items: [
          { text: 'Projects as code', link: '/guide/as-code' },
          { text: 'Templates', link: '/guide/templates' },
          { text: 'Pull request previews', link: '/guide/previews' },
          { text: 'Rollouts and image watches', link: '/guide/rollouts' },
        ],
      },
      {
        text: 'Operating',
        items: [
          { text: 'Users and sign-in', link: '/guide/sign-in' },
          { text: 'Notifications', link: '/guide/notifications' },
          { text: 'Upgrading', link: '/guide/upgrading' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'API', link: '/reference/api' },
          { text: 'Design', link: '/reference/design' },
          { text: 'Development', link: '/reference/development' },
        ],
      },
    ],
    socialLinks: [{ icon: 'github', link: 'https://github.com/pipozzz/flotila' }],
    editLink: { pattern: 'https://github.com/pipozzz/flotila/edit/main/docs/:path' },
    search: { provider: 'local' },
    outline: [2, 3],
  },
})
