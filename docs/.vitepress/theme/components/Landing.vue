<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { withBase } from 'vitepress'

const install =
  'curl -fsSL https://raw.githubusercontent.com/pipozzz/flotila/main/deploy/bootstrap.sh \\\n  | sudo sh -s -- --domain admin.example.com --email ops@example.com'

const copied = ref('')
async function copy(id: string, text: string) {
  try {
    await navigator.clipboard.writeText(text)
    copied.value = id
    setTimeout(() => (copied.value = ''), 1600)
  } catch {}
}

/* Hero: what happens after a push, revealed line by line. */
const pushLines = [
  { t: '00:00', k: 'push', m: 'git push origin main', d: 'shop · production · web' },
  { t: '00:01', k: 'build', m: 'webhook received, BuildKit job started', d: 'rootless, as a Nomad batch job' },
  { t: '00:38', k: 'image', m: 'pushed registry/shop-web:3f2c1a9', d: '' },
  { t: '00:41', k: 'canary', m: 'canary healthy, promoting 3/3', d: 'auto-revert if it is not' },
  { t: '00:52', k: 'live', m: 'https://shop.example.com', d: 'TLS from Consul, routes from the catalog' },
]
const shown = ref(1)
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  if (reduce) { shown.value = pushLines.length; return }
  timer = setInterval(() => {
    shown.value = shown.value >= pushLines.length + 3 ? 1 : shown.value + 1
  }, 900)
})
onBeforeUnmount(() => timer && clearInterval(timer))

/* Architecture demo */
const cpDown = ref(false)
const edgeDown = ref(false)
const version = ref(7)
const deploying = ref(false)
const deployNote = ref('')
function deploy() {
  if (deploying.value) return
  if (cpDown.value) {
    deployNote.value = 'No control plane replica is up: the change waits. Traffic does not.'
    return
  }
  deploying.value = true
  deployNote.value = 'Rolling out: canary first, then the rest.'
  setTimeout(() => {
    version.value++
    deploying.value = false
    deployNote.value = `v${version.value} is live. No request was dropped.`
  }, 1800)
}
const status = computed(() => {
  if (cpDown.value && edgeDown.value) return 'Control plane and one edge node down. The other edges serve every request.'
  if (cpDown.value) return 'Control plane down. Apps, routing, TLS and backups keep working; only changes stop.'
  if (edgeDown.value) return 'Edge node 2 down. DNS points at three edges; the other two keep serving.'
  return 'All healthy. Requests go edge → app; the control plane is not on that path.'
})
const edges = [
  { x: 110, label: 'edge 1' },
  { x: 320, label: 'edge 2' },
  { x: 530, label: 'edge 3' },
]
const apps = [
  { x: 60, n: 'shop' }, { x: 160, n: 'shop' }, { x: 270, n: 'blog' },
  { x: 370, n: 'api' }, { x: 480, n: 'api' }, { x: 580, n: 'n8n' },
]
const flows = computed(() => {
  const out: { id: string; d: string; delay: number }[] = []
  edges.forEach((e, i) => {
    if (edgeDown.value && i === 1) return
    const targets = edgeDown.value
      ? (i === 0 ? [0, 1, 2] : [3, 4, 5])
      : (i === 0 ? [0, 2] : i === 1 ? [1, 3] : [4, 5])
    targets.forEach((a, j) => {
      const ax = apps[a].x
      out.push({
        id: `${i}-${j}`,
        d: `M320 46 C ${320} 70, ${e.x} 70, ${e.x} 112 L ${e.x} 150 C ${e.x} 175, ${ax} 175, ${ax} 214`,
        delay: i * 0.45 + j * 1.1,
      })
    })
  })
  return out
})

const features = [
  { icon: 'db', title: 'No database', text: 'State lives in Nomad Variables, replicated by Raft. The control plane is stateless: run two or more replicas behind the edge.' },
  { icon: 'shield', title: 'HA edge and TLS', text: 'Caddy on every edge node. Routes come from the Consul catalog, healthy instances only. Certificates shared in Consul; HTTP-01 or DNS-01, wildcards.' },
  { icon: 'git', title: 'Images or git', text: 'Deploy an image, or push and let rootless BuildKit build it. Canaries, auto-promote, auto-revert, one-click rollback.' },
  { icon: 'cyl', title: 'Databases', text: 'Postgres, MySQL and Redis in one click, linked into apps as DATABASE_URL. restic backups, restore, and prod → staging clones.' },
  { icon: 'code', title: 'Projects as code', text: 'Export, plan and apply a flotila.yaml. A Terraform provider. Import an existing docker-compose file.' },
  { icon: 'fleet', title: 'Fleet operations', text: 'Labels and batched rollouts with pre-change backups, image watches, templates (Ghost, WordPress, n8n …), pull request previews.' },
  { icon: 'user', title: 'Users and sign-in', text: 'Admin, deployer and viewer roles, project limits, API tokens for CI, audit log, 2FA and SSO (OpenID Connect, GitHub).' },
  { icon: 'server', title: 'From a bare server', text: 'One command turns a fresh Debian or Ubuntu box into a Nomad + Consul + flotila node and prints the command for the next one.' },
]

const yaml = `project: sites
environments:
  production:
    databases:
      blog: {kind: postgres, backup: {schedule: "0 3 * * *"}}
    apps:
      blog:
        image: ghost:5.120
        env:
          url: https://blog.example.com
        databases: [{db: blog}]
        services:
          - name: web
            port: 2368
            domains: [blog.example.com]`
const cli = `export FLOTILA_URL=https://admin.example.com
export FLOTILA_TOKEN=<api token>

flotila export sites -o flotila.yaml
flotila plan     # what would change
flotila apply    # -yes in CI, -prune deletes the rest

# coming from docker-compose?
flotila import compose -f docker-compose.yml \\
  -project shop -env production -o flotila.yaml`
const tab = ref<'yaml' | 'cli'>('yaml')
</script>

<template>
  <div class="fl">
    <!-- Hero -->
    <section class="hero">
      <div class="wrap hero-grid">
        <div class="hero-copy">
          <p class="eyebrow"><span class="dot" />Open source · Apache-2.0 · on HashiCorp Nomad</p>
          <h1>Git push, a domain,<br /><span class="grad">a database.</span></h1>
          <p class="lede">
            flotila is a small PaaS you run on your own servers. One Go binary, no database of its own,
            and your apps keep serving when the control plane is down.
          </p>
          <div class="cmd">
            <div class="cmd-head">
              <span>First node, fresh Debian or Ubuntu</span>
              <button class="copy" @click="copy('install', install.replace('\\\n  ', ''))">{{ copied === 'install' ? 'Copied' : 'Copy' }}</button>
            </div>
            <pre><code><span class="pr">$</span> {{ install }}</code></pre>
          </div>
          <div class="actions">
            <a class="btn brand" :href="withBase('/guide/install')">Install guide</a>
            <a class="btn alt" :href="withBase('/guide/concepts')">How it works</a>
            <a class="btn ghost" href="https://github.com/pipozzz/flotila" target="_blank" rel="noopener">GitHub ↗</a>
          </div>
        </div>

        <div class="push-card" aria-label="What happens after a git push">
          <div class="push-top">
            <span class="lights"><i /><i /><i /></span>
            <span class="push-title">after <code>git push</code></span>
          </div>
          <ol class="push">
            <li v-for="(l, i) in pushLines" :key="i" :class="['k-' + l.k, { on: i < shown }]">
              <span class="t">{{ l.t }}</span>
              <span class="k">{{ l.k }}</span>
              <span class="m">{{ l.m }}<small v-if="l.d">{{ l.d }}</small></span>
            </li>
          </ol>
        </div>
      </div>
    </section>

    <!-- Three promises -->
    <section class="strip">
      <div class="wrap strip-grid">
        <div><b>No database</b><span>State in Nomad Variables (Raft). Nothing extra to back up or fail over.</span></div>
        <div><b>Off the data path</b><span>Stop every control plane replica: routing, TLS and backups carry on.</span></div>
        <div><b>Grows with you</b><span>One node, then three servers, then as many clients as you need.</span></div>
      </div>
    </section>

    <!-- Architecture demo -->
    <section class="sec">
      <div class="wrap">
        <p class="kicker">Architecture</p>
        <h2>Break it and watch the traffic</h2>
        <p class="sub">
          Requests go from DNS to Caddy on the edge nodes and straight to your apps. The control plane only
          talks to Nomad. Try taking parts of it down.
        </p>

        <div class="demo">
          <div class="demo-controls">
            <button :class="['tog', { off: cpDown }]" @click="cpDown = !cpDown; deployNote = ''">
              <span class="sw" />{{ cpDown ? 'Start control plane' : 'Stop control plane' }}
            </button>
            <button :class="['tog', { off: edgeDown }]" @click="edgeDown = !edgeDown">
              <span class="sw" />{{ edgeDown ? 'Bring edge 2 back' : 'Take edge 2 down' }}
            </button>
            <button class="tog deploy" :disabled="deploying" @click="deploy">
              {{ deploying ? 'Deploying…' : `Deploy v${version + 1}` }}
            </button>
          </div>

          <div class="arch-scroll"><svg class="arch" viewBox="0 0 640 400" role="img" aria-label="flotila architecture: DNS, three edge nodes, apps, Nomad and the control plane">
            <!-- dns -->
            <rect x="250" y="12" width="140" height="34" rx="17" class="n dns" />
            <text x="320" y="34" class="lbl c">DNS · your domains</text>

            <!-- flows -->
            <path v-for="f in flows" :key="'p' + f.id" :d="f.d" class="wire" />
            <circle v-for="f in flows" :key="'c' + f.id" r="3.6" class="pkt">
              <animateMotion :path="f.d" dur="2.4s" :begin="f.delay + 's'" repeatCount="indefinite" />
            </circle>

            <!-- edges -->
            <g v-for="(e, i) in edges" :key="e.label" :class="['edge', { down: edgeDown && i === 1 }]">
              <rect :x="e.x - 62" y="112" width="124" height="38" rx="9" class="n" />
              <text :x="e.x" y="129" class="lbl c b">Caddy</text>
              <text :x="e.x" y="143" class="lbl c s">{{ edgeDown && i === 1 ? 'down' : e.label + ' · :443' }}</text>
            </g>

            <!-- apps -->
            <g v-for="(a, i) in apps" :key="i" :class="['app', { roll: deploying }]">
              <rect :x="a.x - 42" y="214" width="84" height="40" rx="8" class="n appbox" />
              <text :x="a.x" y="231" class="lbl c b">{{ a.n }}</text>
              <text :x="a.x" y="246" class="lbl c s mono">v{{ a.n === 'shop' ? version : 3 }}</text>
            </g>
            <text x="20" y="274" class="lbl s">apps: Nomad service jobs on any client</text>

            <!-- nomad -->
            <rect x="20" y="300" width="330" height="80" rx="12" class="n nomad" />
            <text x="40" y="326" class="lbl b">Nomad + Consul</text>
            <text x="40" y="344" class="lbl s">3 servers, Raft · schedules jobs, stores state</text>
            <g class="raft">
              <circle cx="62" cy="363" r="6" /><circle cx="82" cy="363" r="6" /><circle cx="102" cy="363" r="6" />
            </g>
            <text x="116" y="367" class="lbl s mono">flotila/* variables</text>

            <!-- control plane -->
            <path d="M350 340 L 418 340" :class="['ctl', { cut: cpDown, busy: deploying }]" />
            <g :class="['cp', { down: cpDown }]">
              <rect x="418" y="300" width="202" height="80" rx="12" class="n cpbox" />
              <text x="436" y="326" class="lbl b">flotila control plane</text>
              <text x="436" y="344" class="lbl s">{{ cpDown ? 'stopped' : 'API + UI · 2 replicas, stateless' }}</text>
              <rect x="436" y="354" width="70" height="16" rx="4" class="rep" />
              <rect x="512" y="354" width="70" height="16" rx="4" class="rep" />
              <text x="471" y="366" class="lbl c s mono">replica</text>
              <text x="547" y="366" class="lbl c s mono">replica</text>
            </g>
            <path d="M 216 254 L 216 300" class="sched" />
          </svg></div>

          <p class="demo-status" aria-live="polite">
            <span :class="['led', { warn: cpDown || edgeDown }]" />{{ deployNote || status }}
          </p>
        </div>
      </div>
    </section>

    <!-- Features -->
    <section class="sec alt">
      <div class="wrap">
        <p class="kicker">What's in the box</p>
        <h2>Everything a small team deploys, nothing it has to babysit</h2>
        <div class="feat-grid">
          <article v-for="f in features" :key="f.title" class="feat">
            <span class="ico" aria-hidden="true">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
                <template v-if="f.icon === 'db'"><path d="M4 7h16M4 12h16M4 17h16" /><path d="M4 4h16v16H4z" opacity=".5" /><path d="M3 3l18 18" /></template>
                <template v-else-if="f.icon === 'shield'"><path d="M12 3l8 3v6c0 5-3.5 8-8 9-4.5-1-8-4-8-9V6z" /><path d="M9 12l2 2 4-4" /></template>
                <template v-else-if="f.icon === 'git'"><circle cx="6" cy="6" r="2.2" /><circle cx="6" cy="18" r="2.2" /><circle cx="18" cy="9" r="2.2" /><path d="M6 8.2v7.6M18 11.2c0 4-6 3-10.5 5.4" /></template>
                <template v-else-if="f.icon === 'cyl'"><ellipse cx="12" cy="5.5" rx="7" ry="2.5" /><path d="M5 5.5v13c0 1.4 3.1 2.5 7 2.5s7-1.1 7-2.5v-13M5 12c0 1.4 3.1 2.5 7 2.5s7-1.1 7-2.5" /></template>
                <template v-else-if="f.icon === 'code'"><path d="M8 7l-5 5 5 5M16 7l5 5-5 5M13.5 4l-3 16" /></template>
                <template v-else-if="f.icon === 'fleet'"><rect x="3" y="9" width="5" height="6" rx="1" /><rect x="9.5" y="6" width="5" height="9" rx="1" /><rect x="16" y="9" width="5" height="6" rx="1" /><path d="M2 18h20l-2 3H4z" /></template>
                <template v-else-if="f.icon === 'user'"><circle cx="12" cy="8" r="3.5" /><path d="M5 20c.8-3.6 3.6-5.5 7-5.5s6.2 1.9 7 5.5" /></template>
                <template v-else><rect x="3" y="4" width="18" height="6" rx="1.5" /><rect x="3" y="14" width="18" height="6" rx="1.5" /><path d="M7 7h.01M7 17h.01" /></template>
              </svg>
            </span>
            <h3>{{ f.title }}</h3>
            <p>{{ f.text }}</p>
          </article>
        </div>
      </div>
    </section>

    <!-- Install steps -->
    <section class="sec">
      <div class="wrap">
        <p class="kicker">Install</p>
        <h2>From bare servers to a cluster</h2>
        <p class="sub">Debian 12/13 or Ubuntu 22.04/24.04, amd64 or arm64, 2 GB RAM, and a private network (or WireGuard, or Tailscale).</p>
        <ol class="steps">
          <li>
            <span class="num">1</span>
            <h3>First node</h3>
            <p>Installs Docker, Nomad and Consul, configures ACLs and gossip encryption, starts flotila and makes the node an edge.</p>
            <pre><code>… bootstrap.sh | sudo sh -s -- \
  --domain admin.example.com \
  --email ops@example.com</code></pre>
          </li>
          <li>
            <span class="num">2</span>
            <h3>Two more servers</h3>
            <p>Run the join command the first node printed. Nodes 2 and 3 become servers, so losing one stops nothing.</p>
            <pre><code>… bootstrap.sh | sudo sh -s -- \
  --join 10.0.0.2 --keys '…' \
  --intro-token '…'</code></pre>
          </li>
          <li>
            <span class="num">3</span>
            <h3>Point DNS, sign in</h3>
            <p>Point your domains at the edge nodes, open the admin domain, and deploy an image, a repository or a template.</p>
            <pre><code>admin.example.com  A  &lt;edge&gt;
*.apps.example.com A  &lt;edge&gt;</code></pre>
          </li>
        </ol>
        <p class="more"><a :href="withBase('/guide/install')">Full install guide</a> · <a :href="withBase('/guide/install#on-an-existing-cluster')">already running Nomad?</a></p>
      </div>
    </section>

    <!-- As code -->
    <section class="sec alt">
      <div class="wrap code-grid">
        <div>
          <p class="kicker">Projects as code</p>
          <h2>Click it, or commit it</h2>
          <p class="sub">
            Everything in the UI is in the API, and a whole project fits in one file. Export it, keep it in git,
            plan and apply from CI. Secrets stay on the server: exported values are <code>null</code>, and
            <code>${NAME}</code> reads from the CI environment.
          </p>
          <ul class="ticks">
            <li>Same validation, roles and audit log as the UI</li>
            <li>Apply stops if the state changed since the plan</li>
            <li>Terraform provider if you already live there</li>
          </ul>
          <a class="btn alt" :href="withBase('/guide/as-code')">Projects as code</a>
        </div>
        <div class="code">
          <div class="tabs" role="tablist">
            <button role="tab" :aria-selected="tab === 'yaml'" :class="{ on: tab === 'yaml' }" @click="tab = 'yaml'">flotila.yaml</button>
            <button role="tab" :aria-selected="tab === 'cli'" :class="{ on: tab === 'cli' }" @click="tab = 'cli'">CLI</button>
            <button class="copy" @click="copy('code', tab === 'yaml' ? yaml : cli)">{{ copied === 'code' ? 'Copied' : 'Copy' }}</button>
          </div>
          <pre><code>{{ tab === 'yaml' ? yaml : cli }}</code></pre>
        </div>
      </div>
    </section>

    <!-- CTA -->
    <section class="cta">
      <div class="wrap cta-inner">
        <img :src="withBase('/logo.svg')" alt="" width="56" height="56" />
        <h2>Run your own fleet</h2>
        <p>Free and open source under Apache-2.0. One binary, the servers you already have.</p>
        <div class="actions center">
          <a class="btn brand" :href="withBase('/guide/install')">Get started</a>
          <a class="btn ghost" href="https://github.com/pipozzz/flotila/releases" target="_blank" rel="noopener">Releases ↗</a>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.fl {
  --ink: var(--vp-c-text-1);
  --muted: var(--vp-c-text-2);
  --line: var(--vp-c-divider);
  --accent: var(--vp-c-brand-2);
  --accent-strong: var(--vp-c-brand-1);
  --card: var(--vp-c-bg);
  --soft: var(--vp-c-bg-soft);
  --code-bg: #0b1220;
  --code-ink: #dbe4ef;
  --warn: #e11d48;
  color: var(--ink);
}
:global(.dark) .fl { --code-bg: #070a0f; --warn: #fb7185; }

.wrap { max-width: 1152px; margin: 0 auto; padding: 0 24px; }
@media (max-width: 640px) { .wrap { padding: 0 16px; } }

/* Hero */
.hero {
  position: relative;
  padding: 72px 0 64px;
  overflow: hidden;
  background:
    radial-gradient(60rem 28rem at 85% -10%, var(--vp-c-brand-soft), transparent 70%),
    radial-gradient(40rem 20rem at -10% 110%, var(--vp-c-brand-soft), transparent 70%);
}
.hero-grid { display: grid; grid-template-columns: minmax(0, 1.1fr) minmax(0, 0.9fr); gap: 56px; align-items: center; }
@media (max-width: 960px) { .hero-grid { grid-template-columns: minmax(0, 1fr); gap: 40px; } .hero { padding-top: 40px; } }
.eyebrow { display: inline-flex; align-items: center; gap: 8px; font-size: 13px; color: var(--muted); border: 1px solid var(--line); background: var(--card); padding: 4px 12px; border-radius: 999px; margin: 0 0 22px; }
.dot { width: 7px; height: 7px; border-radius: 50%; background: var(--accent); box-shadow: 0 0 0 4px var(--vp-c-brand-soft); }
h1 { font-size: clamp(40px, 6vw, 64px); line-height: 1.02; letter-spacing: -0.045em; font-weight: 700; margin: 0; }
.grad { background: var(--vp-home-hero-name-background); -webkit-background-clip: text; background-clip: text; color: transparent; }
.lede { font-size: 19px; line-height: 1.55; color: var(--muted); margin: 22px 0 28px; max-width: 34em; }

.cmd { border-radius: 12px; background: var(--code-bg); color: var(--code-ink); border: 1px solid rgb(255 255 255 / 0.06); overflow: hidden; box-shadow: 0 18px 40px -24px rgb(13 148 136 / 0.6); }
.cmd-head { display: flex; justify-content: space-between; align-items: center; padding: 8px 12px 0 16px; font-size: 12px; color: #8b97a8; }
.cmd pre { margin: 0; padding: 8px 16px 14px; overflow-x: auto; font-family: var(--vp-font-family-mono); font-size: 13px; line-height: 1.6; }
.pr { color: #5eead4; user-select: none; }
.copy { font-size: 12px; font-weight: 500; color: #cbd5e1; border: 1px solid rgb(255 255 255 / 0.14); border-radius: 6px; padding: 2px 10px; transition: background .15s; }
.copy:hover { background: rgb(255 255 255 / 0.08); }

.actions { display: flex; flex-wrap: wrap; gap: 10px; margin-top: 22px; }
.actions.center { justify-content: center; }
.btn { display: inline-flex; align-items: center; height: 42px; padding: 0 20px; border-radius: 21px; font-weight: 600; font-size: 15px; text-decoration: none !important; transition: background .15s, border-color .15s, color .15s; border: 1px solid transparent; }
.btn.brand { background: var(--vp-button-brand-bg); color: var(--vp-button-brand-text); }
.btn.brand:hover { background: var(--vp-button-brand-hover-bg); color: var(--vp-button-brand-hover-text); }
.btn.alt { background: var(--soft); color: var(--ink); border-color: var(--line); }
.btn.alt:hover { border-color: var(--accent); }
.btn.ghost { color: var(--ink); border-color: var(--line); }
.btn.ghost:hover { border-color: var(--accent); color: var(--accent-strong); }

/* push card */
.push-card { background: var(--code-bg); color: var(--code-ink); border-radius: 16px; border: 1px solid rgb(255 255 255 / 0.06); box-shadow: 0 40px 80px -40px rgb(13 148 136 / 0.7), 0 2px 0 rgb(255 255 255 / 0.03) inset; overflow: hidden; }
.push-top { display: flex; align-items: center; gap: 14px; padding: 12px 16px; border-bottom: 1px solid rgb(255 255 255 / 0.06); font-size: 12px; color: #8b97a8; }
.push-top code { color: #cbd5e1; background: none; padding: 0; font-size: 12px; }
.lights { display: flex; gap: 6px; }
.lights i { width: 10px; height: 10px; border-radius: 50%; background: #1f2937; }
.push { list-style: none; margin: 0; padding: 18px 16px 22px; font-family: var(--vp-font-family-mono); font-size: 13px; }
.push li { display: grid; grid-template-columns: 44px 58px 1fr; gap: 10px; padding: 7px 0; opacity: 0; transform: translateY(4px); transition: opacity .35s, transform .35s; }
.push li.on { opacity: 1; transform: none; }
.push .t { color: #5a6577; }
.push .k { color: #5eead4; }
.push .m { color: #e9eef5; overflow-wrap: anywhere; }
.push small { display: block; color: #8b97a8; font-size: 12px; margin-top: 2px; }
.push .k-live .k { color: #86efac; }
.push .k-live .m { color: #86efac; }
@media (max-width: 480px) { .push li { grid-template-columns: 52px 1fr; } .push .t { display: none; } }

/* strip */
.strip { border-block: 1px solid var(--line); background: var(--vp-c-bg-alt); }
.strip-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); }
.strip-grid > div { padding: 26px 24px; display: flex; flex-direction: column; gap: 6px; }
.strip-grid > div + div { border-left: 1px solid var(--line); }
.strip b { font-size: 15px; }
.strip span { color: var(--muted); font-size: 14px; line-height: 1.5; }
@media (max-width: 760px) { .strip-grid { grid-template-columns: minmax(0, 1fr); } .strip-grid > div + div { border-left: 0; border-top: 1px solid var(--line); } .strip-grid > div { padding: 18px 0; } }

/* sections */
.sec { padding: 88px 0; }
.sec.alt { background: var(--vp-c-bg-alt); border-block: 1px solid var(--line); }
@media (max-width: 640px) { .sec { padding: 60px 0; } }
.kicker { font-family: var(--vp-font-family-mono); font-size: 12px; letter-spacing: .08em; text-transform: uppercase; color: var(--accent-strong); margin: 0 0 10px; }
h2 { font-size: clamp(28px, 3.6vw, 40px); line-height: 1.1; letter-spacing: -0.035em; font-weight: 700; margin: 0; border: 0; padding: 0; }
.sub { color: var(--muted); font-size: 17px; line-height: 1.6; max-width: 42em; margin: 14px 0 0; }
.sub code, .ticks code { font-size: .9em; }

/* demo */
.demo { margin-top: 36px; border: 1px solid var(--line); border-radius: 18px; background: var(--card); padding: 20px; box-shadow: 0 30px 60px -48px rgb(11 18 32 / .4); }
.demo-controls { display: flex; flex-wrap: wrap; gap: 8px; }
.tog { display: inline-flex; align-items: center; gap: 10px; font-size: 14px; font-weight: 500; padding: 8px 14px; border-radius: 10px; border: 1px solid var(--line); background: var(--soft); color: var(--ink); transition: border-color .15s, background .15s; }
.tog:hover { border-color: var(--accent); }
.tog .sw { width: 28px; height: 16px; border-radius: 8px; background: var(--accent); position: relative; transition: background .2s; }
.tog .sw::after { content: ''; position: absolute; top: 2px; left: 14px; width: 12px; height: 12px; border-radius: 50%; background: #fff; transition: left .2s; }
.tog.off .sw { background: var(--warn); }
.tog.off .sw::after { left: 2px; }
.tog.deploy { margin-left: auto; background: var(--vp-button-brand-bg); color: var(--vp-button-brand-text); border-color: transparent; }
.tog.deploy:disabled { opacity: .7; cursor: progress; }
@media (max-width: 640px) { .tog.deploy { margin-left: 0; } }

.arch-scroll { margin-top: 18px; overflow-x: auto; }
.arch { width: 100%; height: auto; display: block; }
@media (max-width: 640px) { .arch { min-width: 560px; } }
.arch .n { fill: var(--soft); stroke: var(--line); stroke-width: 1.2; }
.arch .dns { fill: var(--vp-c-brand-soft); stroke: var(--accent); }
.arch .lbl { font-family: var(--vp-font-family-base); font-size: 12px; fill: var(--ink); }
.arch .lbl.c { text-anchor: middle; }
.arch .lbl.b { font-weight: 600; font-size: 13px; }
.arch .lbl.s { font-size: 11px; fill: var(--muted); }
.arch .mono { font-family: var(--vp-font-family-mono); }
.arch .wire { fill: none; stroke: var(--accent); stroke-opacity: .28; stroke-width: 1.4; }
.arch .pkt { fill: var(--accent); }
.arch .edge .n { fill: var(--card); stroke: var(--accent); stroke-width: 1.4; transition: all .3s; }
.arch .edge.down .n { stroke: var(--warn); stroke-dasharray: 4 3; fill: var(--soft); }
.arch .edge.down .lbl { fill: var(--warn); }
.arch .appbox { fill: var(--card); transition: stroke .3s; }
.arch .app.roll .appbox { stroke: var(--accent); animation: blink 0.6s ease-in-out infinite alternate; }
@keyframes blink { to { stroke-opacity: .2; } }
.arch .nomad { fill: var(--vp-c-bg-alt); }
.arch .raft circle { fill: var(--accent); opacity: .85; }
.arch .sched { stroke: var(--line); stroke-width: 1.4; stroke-dasharray: 3 4; }
.arch .ctl { stroke: var(--accent); stroke-width: 2; stroke-dasharray: 5 5; transition: stroke .3s; }
.arch .ctl.busy { animation: dash .6s linear infinite; }
.arch .ctl.cut { stroke: var(--warn); stroke-dasharray: 2 8; }
@keyframes dash { to { stroke-dashoffset: -20; } }
.arch .cpbox { fill: var(--card); stroke: var(--accent); stroke-width: 1.4; transition: all .3s; }
.arch .rep { fill: var(--vp-c-brand-soft); stroke: var(--accent); stroke-width: 1; transition: all .3s; }
.arch .cp.down .cpbox { stroke: var(--warn); stroke-dasharray: 4 3; fill: var(--soft); }
.arch .cp.down .rep { fill: none; stroke: var(--warn); stroke-opacity: .5; }
.arch .cp.down .lbl { fill: var(--muted); }
@media (prefers-reduced-motion: reduce) { .arch .pkt { display: none; } .arch .wire { stroke-opacity: .7; } }

.demo-status { display: flex; align-items: center; gap: 10px; margin: 14px 0 0; padding: 12px 14px; border-radius: 10px; background: var(--soft); font-size: 14px; line-height: 1.45; }
.led { flex: none; width: 9px; height: 9px; border-radius: 50%; background: #22c55e; box-shadow: 0 0 0 4px rgb(34 197 94 / .18); }
.led.warn { background: #f59e0b; box-shadow: 0 0 0 4px rgb(245 158 11 / .2); }

/* features */
.feat-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 16px; margin-top: 36px; }
@media (max-width: 1024px) { .feat-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@media (max-width: 560px) { .feat-grid { grid-template-columns: minmax(0, 1fr); } }
.feat { background: var(--card); border: 1px solid var(--line); border-radius: 14px; padding: 22px; transition: border-color .2s, transform .2s; }
.feat:hover { border-color: var(--accent); transform: translateY(-2px); }
.ico { display: inline-grid; place-items: center; width: 40px; height: 40px; border-radius: 10px; background: var(--vp-c-brand-soft); color: var(--accent-strong); }
.ico svg { width: 22px; height: 22px; }
.feat h3 { font-size: 16px; margin: 14px 0 6px; letter-spacing: -0.01em; }
.feat p { margin: 0; color: var(--muted); font-size: 14px; line-height: 1.55; }

/* steps */
.steps { list-style: none; padding: 0; margin: 36px 0 0; display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 16px; counter-reset: s; }
@media (max-width: 900px) { .steps { grid-template-columns: minmax(0, 1fr); } }
.steps li { position: relative; border: 1px solid var(--line); border-radius: 14px; padding: 22px; background: var(--card); display: flex; flex-direction: column; }
.num { display: inline-grid; place-items: center; width: 30px; height: 30px; border-radius: 50%; background: var(--vp-button-brand-bg); color: var(--vp-button-brand-text); font-weight: 700; font-size: 14px; }
.steps h3 { margin: 14px 0 6px; font-size: 17px; }
.steps p { margin: 0 0 16px; color: var(--muted); font-size: 14px; line-height: 1.55; flex: 1; }
.steps pre { margin: 0; background: var(--code-bg); color: var(--code-ink); border-radius: 10px; padding: 12px 14px; font-family: var(--vp-font-family-mono); font-size: 12.5px; line-height: 1.6; overflow-x: auto; }
.more { margin: 22px 0 0; font-size: 15px; }
.more a { color: var(--accent-strong); font-weight: 500; }

/* as code */
.code-grid { display: grid; grid-template-columns: minmax(0, 0.9fr) minmax(0, 1.1fr); gap: 48px; align-items: center; }
@media (max-width: 900px) { .code-grid { grid-template-columns: minmax(0, 1fr); } }
.ticks { list-style: none; padding: 0; margin: 20px 0 26px; display: grid; gap: 8px; }
.ticks li { position: relative; padding-left: 26px; font-size: 15px; }
.ticks li::before { content: ''; position: absolute; left: 0; top: 4px; width: 16px; height: 16px; border-radius: 50%; background: var(--vp-c-brand-soft) url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 16 16'%3E%3Cpath d='M4.5 8.2l2.2 2.2 4.8-4.8' fill='none' stroke='%230d9488' stroke-width='1.8' stroke-linecap='round' stroke-linejoin='round'/%3E%3C/svg%3E") center/16px no-repeat; }
.code { background: var(--code-bg); color: var(--code-ink); border-radius: 16px; overflow: hidden; border: 1px solid rgb(255 255 255 / 0.06); box-shadow: 0 40px 80px -50px rgb(13 148 136 / .7); min-width: 0; }
.tabs { display: flex; align-items: center; gap: 4px; padding: 8px 10px; border-bottom: 1px solid rgb(255 255 255 / 0.06); }
.tabs button[role=tab] { font-family: var(--vp-font-family-mono); font-size: 12.5px; color: #8b97a8; padding: 5px 10px; border-radius: 6px; }
.tabs button.on { color: #e9eef5; background: rgb(255 255 255 / 0.07); }
.tabs .copy { margin-left: auto; }
.code pre { margin: 0; padding: 18px 20px 22px; font-family: var(--vp-font-family-mono); font-size: 13px; line-height: 1.65; overflow-x: auto; min-height: 340px; }

/* cta */
.cta { padding: 96px 0 72px; text-align: center; background: radial-gradient(40rem 18rem at 50% 0%, var(--vp-c-brand-soft), transparent 70%); }
.cta-inner img { margin: 0 auto 18px; border-radius: 14px; box-shadow: 0 18px 40px -16px rgb(13 148 136 / .6); }
.cta p { color: var(--muted); font-size: 17px; margin: 12px 0 0; }
</style>
