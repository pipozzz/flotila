<script setup lang="ts">
// The home page's demo: three commands typed into a terminal take a
// directory to an app running on its own https URL, then the three ideas
// behind it light up. Plays once it scrolls into view, loops, can be
// paused; with prefers-reduced-motion it shows the end state, still.
import { onBeforeUnmount, onMounted, ref, computed } from 'vue'

type Line = { kind: 'cmd' | 'out' | 'ok' | 'url'; text: string; at?: number }

const url = 'web-production-shop.apps.example.com'
const script: Line[] = [
  { kind: 'cmd', text: 'flotila login https://admin.example.com' },
  { kind: 'out', text: 'Approve KQ7M-2XHD in the browser that just opened…' },
  { kind: 'ok', text: 'Signed in as ana (an API token sealed to this machine)' },
  { kind: 'cmd', text: 'flotila init' },
  { kind: 'out', text: 'Node.js (package.json), port 3000 · DATABASE_URL in .env.example' },
  { kind: 'ok', text: 'Wrote flotila.yaml · created database db (postgres) and app web' },
  { kind: 'cmd', text: 'flotila deploy -dir . -wait' },
  { kind: 'out', text: 'Building with Railpack… image pushed' },
  { kind: 'out', text: 'Deploying… health checks passing' },
  { kind: 'url', text: `https://${url}` },
]

const pillars = [
  {
    key: 'easy', title: 'Easy',
    points: ['Three commands, or the same in the UI', 'Stack and database detected for you', 'A domain and TLS certificate included'],
  },
  {
    key: 'powerful', title: 'Powerful',
    points: ['Previews, canary deploys, rollbacks', 'Databases with backups you can restore', 'One server today, an HA cluster tomorrow'],
  },
  {
    key: 'secure', title: 'Secure by design',
    points: ['Secrets write-only, read only by their app', 'Roles per project; apps never touch the host', '2FA, passkeys, SSO and an audit log'],
  },
]

const shown = ref<{ kind: Line['kind']; text: string }[]>([])
const typing = ref('')
const phase = ref(0) // 0 terminal, 1 app up, 2.. pillars lit one by one (2, 3, 4)
const paused = ref(false)
const reduced = ref(false)
const root = ref<HTMLElement | null>(null)
let timer: ReturnType<typeof setTimeout> | null = null
let step = 0
let started = false
let io: IntersectionObserver | null = null

const done = computed(() => phase.value >= 1)

function finalState() {
  shown.value = script.map((l) => ({ kind: l.kind, text: l.text }))
  typing.value = ''
  phase.value = 4
}

function later(ms: number, fn: () => void) {
  timer = setTimeout(() => { timer = null; if (!paused.value) fn() }, ms)
}

// One tick of the script: type a command a few characters at a time, show
// output lines whole, then the app and the pillars, then start over.
function tick() {
  if (step < script.length) {
    const l = script[step]
    if (l.kind === 'cmd') {
      if (typing.value.length < l.text.length) {
        typing.value = l.text.slice(0, typing.value.length + 2)
        return later(28, tick)
      }
      shown.value.push({ kind: 'cmd', text: l.text })
      typing.value = ''
      step++
      return later(380, tick)
    }
    shown.value.push({ kind: l.kind, text: l.text })
    step++
    return later(l.kind === 'out' ? 520 : 700, tick)
  }
  if (phase.value < 4) {
    phase.value++
    return later(phase.value === 1 ? 900 : 650, tick)
  }
  later(5200, restart)
}

function restart() {
  shown.value = []
  typing.value = ''
  phase.value = 0
  step = 0
  later(500, tick)
}

function toggle() {
  if (reduced.value) return
  paused.value = !paused.value
  if (!paused.value && !timer) tick()
}

onMounted(() => {
  reduced.value = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  if (reduced.value) { finalState(); return }
  io = new IntersectionObserver((entries) => {
    if (entries.some((e) => e.isIntersecting) && !started) {
      started = true
      later(300, tick)
    }
  }, { threshold: 0.35 })
  if (root.value) io.observe(root.value)
})

onBeforeUnmount(() => {
  if (timer) clearTimeout(timer)
  io?.disconnect()
})
</script>

<template>
  <section ref="root" class="home-demo" aria-labelledby="home-demo-title">
    <div class="hd-head">
      <h2 id="home-demo-title">From a folder to https in three commands</h2>
      <p>Easy to start, powerful when you grow, secure by design all along.</p>
    </div>

    <div class="hd-stage">
      <div class="hd-term" role="img" :aria-label="`A terminal: ${script.filter((l) => l.kind === 'cmd').map((l) => l.text).join(', then ')}; the app answers at https://${url}`">
        <div class="hd-bar" aria-hidden="true"><i></i><i></i><i></i><span>~/shop</span></div>
        <div class="hd-body" aria-hidden="true">
          <div v-for="(l, i) in shown" :key="i" :class="['hd-line', `hd-${l.kind}`]">
            <template v-if="l.kind === 'cmd'"><span class="hd-ps">$</span> {{ l.text }}</template>
            <template v-else-if="l.kind === 'ok'"><span class="hd-tick">✓</span> {{ l.text }}</template>
            <template v-else-if="l.kind === 'url'"><span class="hd-tick">✓</span> Live at <b>{{ l.text }}</b></template>
            <template v-else>{{ l.text }}</template>
          </div>
          <div v-if="typing || (!done && step < script.length && script[step].kind === 'cmd')" class="hd-line hd-cmd">
            <span class="hd-ps">$</span> {{ typing }}<span class="hd-caret"></span>
          </div>
        </div>
      </div>

      <div :class="['hd-app', { on: done }]" aria-hidden="true">
        <div class="hd-addr"><svg viewBox="0 0 16 16" width="12" height="12"><path d="M4 7V5a4 4 0 0 1 8 0v2h1v8H3V7zm2 0h4V5a2 2 0 0 0-4 0z" fill="currentColor"/></svg>{{ url }}</div>
        <div class="hd-page">
          <div class="hd-logo"></div>
          <div class="hd-skel w70"></div>
          <div class="hd-skel w50"></div>
          <div class="hd-row"><span>healthy</span><span>postgres linked</span><span>TLS</span></div>
        </div>
      </div>
    </div>

    <div class="hd-pillars">
      <div v-for="(p, i) in pillars" :key="p.key" :class="['hd-pillar', `hd-${p.key}`, { on: phase >= i + 2 }]">
        <h3>{{ p.title }}</h3>
        <ul><li v-for="x in p.points" :key="x">{{ x }}</li></ul>
      </div>
    </div>

    <button v-if="!reduced" type="button" class="hd-pause" @click="toggle" :aria-pressed="paused">
      {{ paused ? 'Play the demo' : 'Pause the demo' }}
    </button>
  </section>
</template>

<style scoped>
.home-demo { max-width: 1152px; margin: 0 auto; padding: 8px 24px 56px; position: relative; }
@media (min-width: 640px) { .home-demo { padding: 8px 48px 64px; } }
@media (min-width: 960px) { .home-demo { padding: 8px 64px 72px; } }
.hd-head { text-align: center; margin-bottom: 28px; }
.hd-head h2 { font-size: 28px; line-height: 1.2; font-weight: 650; letter-spacing: -0.03em; margin: 0; border: 0; padding: 0; }
.hd-head p { margin: 8px 0 0; color: var(--vp-c-text-2); font-size: 16px; }

.hd-stage { display: grid; gap: 20px; align-items: center; }
@media (min-width: 900px) { .hd-stage { grid-template-columns: 1.45fr 1fr; } }

.hd-term { background: #0b1220; color: #d7dee8; border-radius: 14px; overflow: hidden; box-shadow: 0 24px 60px -24px rgb(11 18 32 / 0.55); border: 1px solid #1b2330; }
.hd-bar { display: flex; align-items: center; gap: 6px; padding: 10px 12px; background: #121a28; }
.hd-bar i { width: 10px; height: 10px; border-radius: 50%; background: #334155; display: block; }
.hd-bar span { margin-left: 8px; font: 12px var(--vp-font-family-mono); color: #8b97a8; }
.hd-body { font: 13px/1.65 var(--vp-font-family-mono); padding: 14px 16px 16px; height: 300px; overflow: hidden; }
@media (max-width: 640px) { .hd-body { font-size: 12px; height: auto; min-height: 340px; } }
.hd-line { white-space: pre-wrap; word-break: break-word; animation: hd-in .25s ease-out; }
.hd-cmd { color: #f1f5f9; margin-top: 6px; }
.hd-cmd:first-child { margin-top: 0; }
.hd-ps { color: #5eead4; user-select: none; }
.hd-out { color: #8b97a8; padding-left: 14px; }
.hd-ok, .hd-url { color: #d7dee8; padding-left: 14px; }
.hd-tick { color: #5eead4; }
.hd-url b { color: #5eead4; font-weight: 500; }
.hd-caret { display: inline-block; width: 7px; height: 15px; margin-left: 1px; vertical-align: -2px; background: #5eead4; animation: hd-blink 1s steps(1) infinite; }

.hd-app { border-radius: 14px; border: 1px solid var(--vp-c-divider); background: var(--vp-c-bg); box-shadow: 0 24px 60px -28px rgb(13 148 136 / 0.45);
  opacity: .25; transform: translateY(10px) scale(.98); filter: saturate(0); transition: opacity .6s ease, transform .6s ease, filter .6s ease; }
.hd-app.on { opacity: 1; transform: none; filter: none; }
.hd-addr { display: flex; align-items: center; gap: 6px; margin: 10px; padding: 6px 10px; border-radius: 8px; background: var(--vp-c-bg-soft);
  font: 12px var(--vp-font-family-mono); color: var(--vp-c-text-2); overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.hd-addr svg { color: var(--vp-c-brand-1); flex: none; }
.hd-page { padding: 18px 20px 22px; display: grid; gap: 10px; }
.hd-logo { width: 40px; height: 40px; border-radius: 12px; background: linear-gradient(135deg, var(--vp-c-brand-2), #2dd4bf); }
.hd-skel { height: 10px; border-radius: 5px; background: var(--vp-c-bg-soft); }
.w70 { width: 70%; } .w50 { width: 50%; }
.hd-row { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 6px; }
.hd-row span { font-size: 12px; padding: 2px 8px; border-radius: 999px; background: var(--vp-c-brand-soft); color: var(--vp-c-brand-1); }

.hd-pillars { display: grid; gap: 16px; margin-top: 28px; }
@media (min-width: 760px) { .hd-pillars { grid-template-columns: repeat(3, 1fr); } }
.hd-pillar { border: 1px solid var(--vp-c-divider); border-radius: 14px; padding: 18px 20px; background: var(--vp-c-bg-soft);
  opacity: .45; transform: translateY(6px); transition: opacity .5s ease, transform .5s ease, border-color .5s ease, box-shadow .5s ease; }
.hd-pillar.on { opacity: 1; transform: none; border-color: var(--vp-c-brand-2); box-shadow: 0 12px 32px -20px rgb(13 148 136 / 0.6); }
.hd-pillar h3 { margin: 0 0 8px; font-size: 16px; font-weight: 650; letter-spacing: -0.01em; }
.hd-pillar h3::before { content: ''; display: inline-block; width: 8px; height: 8px; border-radius: 50%; margin-right: 8px; vertical-align: 2px; background: var(--vp-c-text-3, #94a3b8); transition: background .5s; }
.hd-pillar.on h3::before { background: var(--vp-c-brand-2); }
.hd-pillar ul { margin: 0; padding: 0; list-style: none; display: grid; gap: 4px; }
.hd-pillar li { font-size: 14px; line-height: 1.5; color: var(--vp-c-text-2); padding-left: 16px; position: relative; }
.hd-pillar li::before { content: '✓'; position: absolute; left: 0; color: var(--vp-c-brand-1); font-size: 12px; }

.hd-pause { display: block; margin: 18px auto 0; font-size: 13px; color: var(--vp-c-text-2); border: 1px solid var(--vp-c-divider); border-radius: 999px; padding: 4px 14px; background: var(--vp-c-bg); cursor: pointer; }
.hd-pause:hover { color: var(--vp-c-text-1); border-color: var(--vp-c-brand-2); }
.hd-pause:focus-visible { outline: 2px solid var(--vp-c-brand-1); outline-offset: 2px; }

@keyframes hd-in { from { opacity: 0; transform: translateY(3px); } to { opacity: 1; transform: none; } }
@keyframes hd-blink { 50% { opacity: 0; } }
@media (prefers-reduced-motion: reduce) {
  .hd-line, .hd-caret { animation: none; }
  .hd-app, .hd-pillar { transition: none; }
}
</style>
