<script setup lang="ts">
// flotila ui as text: a still of the list screen with demo data, drawn like
// internal/tui does (state dots in the terminal's own colours). Text stays
// sharp at any size and needs no screenshot run.
type Row = { sel?: boolean; name: string; kind?: string; dot: string; tone: string; state: string; inst: string; cpu: string; mem: string }

const side = [
  ['All projects', '7'], ['blog', '2'], ['  production', '2'], ['shop', '5', 'on'], ['  production', '4'], ['  staging', '1'],
]
const rows: Row[] = [
  { name: 'production/api', dot: '●', tone: 'ok', state: 'running', inst: '2/2', cpu: '120/400', mem: '260/512' },
  { sel: true, name: 'production/web', dot: '◌', tone: 'info', state: 'deploying', inst: '3/4', cpu: '135/800', mem: '390/1024' },
  { name: 'production/main', kind: 'postgres', dot: '●', tone: 'ok', state: 'running', inst: '1/1', cpu: '40/500', mem: '380/1024' },
  { name: 'production/files', kind: 's3', dot: '●', tone: 'ok', state: 'running', inst: '1/1', cpu: '15/200', mem: '90/256' },
  { name: 'staging/web', dot: '○', tone: 'dim', state: 'paused', inst: '0/0', cpu: '0/0', mem: '0/0' },
]
const keys = [['↵', 'show'], ['l', 'logs'], ['s', 'shell'], ['d', 'deploy'], ['r', 'rollback'], ['o', 'open'], ['/', 'find'], ['?', 'help'], ['q', 'quit']]
</script>

<template>
  <div class="tui" role="img" aria-label="The terminal UI: projects on the left, the apps and add-ons of the project shop on the right with state, instances, CPU and memory; the app production/web is deploying">
    <div class="tui-bar" aria-hidden="true"><i></i><i></i><i></i><span>flotila ui -p shop</span></div>
    <div class="tui-body" aria-hidden="true">
      <div class="tui-top"><span><b>flotila</b> admin.example.com <span class="dim">ana (admin)</span></span><span class="ok">✓ no alerts firing</span></div>
      <div class="tui-main">
        <ul class="tui-side">
          <li class="dim">PROJECTS</li>
          <li v-for="(s, i) in side" :key="i" :class="{ on: s[2] }"><span>{{ s[2] ? '▸ ' : '  ' }}{{ s[0] }}</span><span class="dim">{{ s[1] }}</span></li>
        </ul>
        <table>
          <thead><tr class="dim"><th>NAME</th><th>STATE</th><th>INST</th><th>CPU MHz</th><th>MEM MB</th></tr></thead>
          <tbody>
            <tr v-for="r in rows" :key="r.name" :class="{ sel: r.sel }">
              <td>{{ r.sel ? '▸ ' : '  ' }}{{ r.name }} <span class="dim">{{ r.kind }}</span></td>
              <td><span :class="r.tone">{{ r.dot }}</span> {{ r.state }}</td>
              <td>{{ r.inst }}</td><td>{{ r.cpu }}</td><td>{{ r.mem }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="tui-note"><span class="info">·</span> shop/production/web: rolling out</div>
      <div class="tui-keys"><span v-for="k in keys" :key="k[0]"><b>{{ k[0] }}</b> {{ k[1] }}</span></div>
    </div>
  </div>
</template>

<style scoped>
.tui { background: #0b1220; color: #d7dee8; border: 1px solid #1b2330; border-radius: 14px; overflow: hidden; box-shadow: 0 24px 60px -24px rgb(11 18 32 / 0.55); }
.tui-bar { display: flex; align-items: center; gap: 6px; padding: 10px 12px; background: #121a28; }
.tui-bar i { width: 10px; height: 10px; border-radius: 50%; background: #334155; }
.tui-bar span { margin-left: 8px; font: 12px var(--vp-font-family-mono); color: #8b97a8; }
.tui-body { font: 12.5px/1.75 var(--vp-font-family-mono); padding: 12px 16px 14px; overflow-x: auto; }
.tui-top { display: flex; justify-content: space-between; gap: 16px; padding-bottom: 8px; border-bottom: 1px solid #263244; white-space: nowrap; }
.tui-main { display: grid; grid-template-columns: 170px 1fr; min-width: 620px; border-bottom: 1px solid #263244; }
.tui .tui-side { list-style: none; margin: 0; padding: 8px 14px 14px 0; border-right: 1px solid #263244; }
.tui .tui-side li { display: flex; justify-content: space-between; margin: 0; white-space: pre; }
.tui .tui-side li.on { color: #5eead4; }
.tui table { display: table; width: 100%; margin: 0; padding: 0; border-collapse: collapse; }
.tui.tui table, .tui.tui table tr, .tui.tui table th, .tui.tui table td { font: inherit; white-space: pre; }
.tui table tr, .tui table th, .tui table td { border: 0; background: none; font: inherit; color: inherit; text-align: left; padding: 0 0 0 12px; white-space: pre; }
.tui table tr:first-child th { padding-top: 8px; }
.tui table tr.dim th { color: #8b97a8; }
.tui table th:nth-child(n+3), .tui table td:nth-child(n+3) { text-align: right; }
.tui table tr.sel td { background: #17324a; }
.tui-note { padding-top: 8px; }
.tui-keys { display: flex; flex-wrap: wrap; gap: 0 14px; color: #8b97a8; }
.tui-keys b { color: #d7dee8; font-weight: 600; }
.dim { color: #8b97a8; } .ok { color: #4ade80; } .info { color: #67e8f9; }
</style>
