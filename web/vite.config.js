import { defineConfig } from 'vite'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import tailwindcss from '@tailwindcss/vite'

// Production build lands in internal/server/ui/dist, which go:embed picks up.
// Dev: `FLOTILA_URL=https://flotila.example.com npm run dev` proxies /api to a
// real control plane (FLOTILA_INSECURE=1 for a self-signed certificate);
// without it the UI runs on mock data (?mock).
export default defineConfig({
  plugins: [svelte(), tailwindcss()],
  base: './',
  build: {
    outDir: '../internal/server/ui/dist',
    emptyOutDir: true,
    assetsDir: 'assets',
    target: 'es2022',
  },
  server: {
    proxy: process.env.FLOTILA_URL
      ? { '/api': { target: process.env.FLOTILA_URL, changeOrigin: true, ws: true, secure: !process.env.FLOTILA_INSECURE } }
      : undefined,
  },
})
