<script>
  // Cluster → Network isolation (admin): off/audit/enforce, the dry run
  // per project (ports, nodes, links that would be cut, what audit
  // counted), jobs outside the projects, trusted jobs and each node's
  // agent. DESIGN.md "Network isolation between projects".
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Modal from './Modal.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let v = $state(null)
  let error = $state('')
  let busy = $state(false)
  const load = () => api.networkIsolation().then((r) => { v = r; error = '' }).catch((e) => (error = e))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 20000)
    return () => clearInterval(t)
  })

  const modes = [
    { id: 'off', label: 'Off', help: 'No rules on the nodes. The dry run below still shows what the rules would do.' },
    { id: 'audit', label: 'Audit', help: 'Rules loaded, nothing blocked: the nodes count what enforce would drop.' },
    { id: 'enforce', label: 'Enforce', help: "A container reaches a project's ports only from that project, the platform or a trusted job." },
  ]
  const on = $derived(v && v.mode !== 'off')
  const blockedWord = $derived(v?.mode === 'enforce' ? 'Blocked' : 'Would block')
  const total = $derived((v?.projects ?? []).reduce((n, p) => n + p.blocked, 0))
  const nodeIssues = $derived((v?.nodes ?? []).filter((n) => n.status === 'ready' && n.problem))
  const projName = (p) => p || '(no project)'

  let confirmMode = $state(null)
  let confirmOpen = $state(false)
  function pick(m) {
    if (!v || m === v.mode || busy) return
    if (m === 'enforce') { confirmMode = m; confirmOpen = true; return }
    save({ mode: m }, m === 'off' ? 'Network isolation off: the nodes remove their rules' : 'Audit on: the nodes count what enforce would block')
  }
  async function save(body, msg) {
    busy = true
    try { v = await api.putNetworkIsolation(body); toast(msg); confirmOpen = false } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }

  // Trusted jobs.
  let adding = $state('')
  const trustedRe = /^[A-Za-z0-9_.-]{1,64}\/[A-Za-z0-9_.@-]{1,128}\*?$/
  const addErr = $derived(adding.trim() && !trustedRe.test(adding.trim()) ? 'namespace/job, a * at the end for a prefix (e.g. monitoring/prom*)' : '')
  function trust(j) {
    const list = [...new Set([...(v?.trusted_jobs ?? []), j.trim()])]
    save({ trusted_jobs: list }, `${j.trim()} trusted`).then(() => (adding = ''))
  }
  const untrust = (j) => save({ trusted_jobs: v.trusted_jobs.filter((x) => x !== j) }, `${j} no longer trusted`)

  const stateTone = { applied: 'text-ok', off: 'text-muted', error: 'text-bad' }
</script>

<section class="card mt-4 overflow-x-auto" aria-labelledby="h-netiso">
  <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
    <div class="flex items-center gap-1">
      <h2 id="h-netiso" class="flex items-center gap-2 text-[14px] font-semibold"><Icon name="shield" class="size-4 text-muted" />Network isolation</h2>
      <HelpLink key="card.networkIsolation" />
    </div>
    <span class="mr-auto text-[12px] text-faint">
      {#if v?.changed_at}<span title={new Date(v.changed_at).toLocaleString()}>Changed {ago(v.changed_at)}{v.changed_by ? ` by ${v.changed_by}` : ''}</span>{/if}
      {#if on && v?.rules?.generated} · rules of {ago(v.rules.generated)}{/if}
    </span>
    {#if v}
      <div class="flex gap-1.5" role="radiogroup" aria-label="Network isolation mode">
        {#each modes as m (m.id)}
          <button type="button" role="radio" aria-checked={v.mode === m.id} disabled={busy} title={m.help} onclick={() => pick(m.id)}
            class="h-8 rounded-lg border px-3 text-[12.5px] font-medium {v.mode === m.id ? (m.id === 'enforce' ? 'border-ok bg-ok/10 text-ok' : 'border-accent bg-accent/10 text-accent') : 'border-line text-muted hover:text-ink'}">{m.label}</button>
        {/each}
      </div>
    {/if}
  </div>

  {#if error && !v}
    <ErrorState {error} retry={load} what="network isolation" compact class="m-3" />
  {:else if !v}
    <Skeleton rows={3} class="m-4" />
  {:else}
    {#if error}<ErrorState {error} retry={load} what="network isolation" compact class="m-3" />{/if}
    <p class="px-5 pt-3 text-[12.5px] text-muted">
      {modes.find((m) => m.id === v.mode)?.help}
      {#if v.mode === 'off'}Turn on Audit first: nothing breaks, and the Would block column shows what Enforce would stop.{/if}
      <a class="text-accent hover:underline" href="https://flotila.dev/guide/network-isolation" target="_blank" rel="noreferrer">How it works</a>
    </p>
    {#if v.warnings.length}
      <ul class="mx-5 mt-3 space-y-1 rounded-md bg-warn/10 px-3 py-2 text-[12.5px] text-warn" role="note">
        {#each v.warnings as w (w)}<li class="flex items-start gap-1.5"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>{w}</span></li>{/each}
      </ul>
    {/if}

    <h3 class="px-5 pb-1 pt-4 text-[12px] font-semibold uppercase tracking-wide text-faint">Projects</h3>
    {#if v.projects.length}
      <table class="w-full text-left text-[13px]">
        <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
          <tr><th class="px-5 py-2 font-medium">Project</th><th class="px-5 py-2 font-medium" title="Running instances (Nomad allocations)">Instances</th><th class="px-5 py-2 font-medium">Ports</th><th class="px-5 py-2 font-medium">Nodes</th><th class="px-5 py-2 font-medium" title="Connection attempts (packets) from other projects or unknown containers, counted by the nodes since the rules were loaded">{blockedWord}</th></tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each v.projects as p (p.project)}
            <tr class="align-top">
              <td class="px-5 py-2.5 font-medium {p.project ? '' : 'text-muted'}">{projName(p.project)}
                {#each p.cross_links as l (l)}<p class="mono mt-0.5 flex items-start gap-1 text-[11.5px] font-normal text-warn" title="An app of another project links this project's database: the link would be cut"><Icon name="alert" class="mt-px size-3 shrink-0" /><span class="truncate">{l}</span></p>{/each}
              </td>
              <td class="px-5 py-2.5 tabular-nums">{p.allocations}</td>
              <td class="px-5 py-2.5 tabular-nums">{p.endpoints}</td>
              <td class="mono max-w-64 truncate px-5 py-2.5 text-[12px] text-muted" title={p.nodes.join(', ')}>{p.nodes.join(', ') || '—'}</td>
              <td class="px-5 py-2.5 tabular-nums">{#if !on}<span class="text-faint">—</span>{:else if p.blocked}<span class={v.mode === 'enforce' ? 'text-ok' : 'text-warn'}>{p.blocked.toLocaleString()}</span>{:else}<span class="text-muted">0</span>{/if}</td>
            </tr>
          {/each}
        </tbody>
      </table>
      {#if on}<p class="px-5 py-2 text-[12px] text-faint">{total ? `${total.toLocaleString()} packets ${v.mode === 'enforce' ? 'dropped' : 'enforce would have dropped'} in all.` : `Nothing ${v.mode === 'enforce' ? 'blocked' : 'would have been blocked'} so far.`} The platform (edge, control plane, backups, collectors) always gets through.</p>{/if}
    {:else}
      <p class="px-5 py-2 text-[13px] text-muted">No project has anything running yet: the rules protect each project's apps and databases once they run.</p>
    {/if}

    <div class="grid gap-px border-t border-line bg-line sm:grid-cols-2">
      <div class="bg-surface p-5">
        <p class="text-[13.5px] font-medium">Unknown jobs</p>
        <p class="mt-0.5 text-[12.5px] text-muted">Running jobs outside flotila's projects and platform. They keep the internet and platform ports, not the projects' ports.</p>
        {#if v.unknown_jobs.length}
          <ul class="mt-2 space-y-1">
            {#each v.unknown_jobs as j (j)}
              <li class="flex items-center gap-2 text-[13px]"><span class="mono min-w-0 flex-1 truncate" title={j}>{j}</span>
                <button type="button" class="btn-ghost h-7 border border-line text-[12px]" disabled={busy} onclick={() => trust(j)}>Trust</button></li>
            {/each}
          </ul>
        {:else}<p class="mt-2 text-[12.5px] text-faint">None: every running job is a project's or the platform's.</p>{/if}
      </div>
      <form class="bg-surface p-5" onsubmit={(e) => { e.preventDefault(); if (adding.trim() && !addErr) trust(adding) }}>
        <p class="text-[13.5px] font-medium">Trusted jobs</p>
        <p class="mt-0.5 text-[12.5px] text-muted">Reach every project like the platform (your own monitoring, say). Never a project's job.</p>
        {#if v.trusted_jobs.length}
          <ul class="mt-2 flex flex-wrap gap-1.5">
            {#each v.trusted_jobs as j (j)}
              <li class="mono inline-flex items-center gap-1 rounded bg-surface-2 py-0.5 pl-2 pr-1 text-[12px]">{j}
                <button type="button" class="rounded p-0.5 text-faint hover:text-ink" aria-label="Stop trusting {j}" title="Stop trusting {j}" disabled={busy} onclick={() => untrust(j)}><Icon name="x" class="size-3" /></button></li>
            {/each}
          </ul>
        {/if}
        <div class="mt-2 flex items-start gap-2">
          <label class="sr-only" for="ni-trust">Trust a job</label>
          <div class="flex-1">
            <input id="ni-trust" class="input mono w-full" bind:value={adding} placeholder="monitoring/prometheus" spellcheck="false" autocomplete="off" aria-invalid={!!addErr} aria-describedby={addErr ? "ni-trust-err" : undefined} />
            {#if addErr}<p id="ni-trust-err" class="mt-1 text-[12px] text-bad">{addErr}</p>{/if}
          </div>
          <button type="submit" class="btn-outline h-10" disabled={busy || !adding.trim() || !!addErr}>Add</button>
        </div>
      </form>
    </div>

    <h3 class="border-t border-line px-5 pb-1 pt-4 text-[12px] font-semibold uppercase tracking-wide text-faint">Nodes</h3>
    <table class="w-full text-left text-[13px]">
      <thead class="whitespace-nowrap border-b border-line text-[11.5px] uppercase tracking-wide text-faint">
        <tr><th class="px-5 py-2 font-medium">Node</th><th class="px-5 py-2 font-medium">Agent</th><th class="px-5 py-2 font-medium">Rules</th><th class="px-5 py-2 font-medium" title="Containers on the node, and those in no project or the platform">Containers</th><th class="px-5 py-2 font-medium">Report</th></tr>
      </thead>
      <tbody class="divide-y divide-line">
        {#each v.nodes as n (n.id)}
          <tr class="align-top {n.status !== 'ready' ? 'text-muted' : ''}">
            <td class="mono px-5 py-2.5 font-medium">{n.name}<p class="font-sans text-[11.5px] font-normal text-faint">{n.address}{n.status !== 'ready' ? ` · ${n.status}` : ''}</p></td>
            <td class="px-5 py-2.5">{n.agent ? `v${n.agent}` : '—'}</td>
            <td class="px-5 py-2.5">
              {#if n.state}
                <span class="inline-flex items-center gap-1.5 {stateTone[n.state] ?? ''}"><Icon name={n.state === 'error' ? 'alert' : n.state === 'applied' ? 'check' : 'pause'} class="size-3.5" />{n.state === 'applied' ? (n.in_sync ? 'Applied' : 'Updating') : n.state === 'off' ? 'Off' : 'Error'}</span>
              {:else}<span class="text-faint">—</span>{/if}
              {#if n.problem}<p class="mt-0.5 max-w-80 max-sm:min-w-52 text-[11.5px] {n.state === 'error' ? 'text-bad' : 'text-warn'}">{n.problem}</p>{/if}
            </td>
            <td class="px-5 py-2.5 tabular-nums">{n.state === 'applied' ? n.containers : '—'}{#if n.unknown}<span class="text-[12px] text-muted"> · {n.unknown} unknown</span>{/if}</td>
            <td class="px-5 py-2.5 text-[12px] text-faint">{#if n.time}<span title={new Date(n.time).toLocaleString()}>{ago(n.time)}</span>{:else}never{/if}</td>
          </tr>
        {/each}
      </tbody>
    </table>
    {#if on && nodeIssues.length}<p class="border-t border-line px-5 py-2 text-[12px] text-warn">{nodeIssues.length} ready node{nodeIssues.length === 1 ? '' : 's'} not enforcing: connections their containers start are not checked.</p>{/if}
  {/if}
</section>

<Modal bind:open={confirmOpen} title="Enforce network isolation?">
  <p>Every node drops connections to a project's ports from containers of other projects, other namespaces and unknown containers. The edge, the control plane, backups, collectors and trusted jobs keep their access.</p>
  {#if v?.warnings.length}
    <ul class="mt-3 space-y-1 text-[13px] text-warn">{#each v.warnings as w (w)}<li class="flex items-start gap-1.5"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" /><span>{w}</span></li>{/each}</ul>
  {/if}
  <p class="mt-3 text-[13px] text-muted">{v?.mode === 'audit' ? `In audit the nodes counted ${total.toLocaleString()} packets that would be dropped.` : 'Audit first shows what would be blocked without breaking anything.'} Connections open now stay up.</p>
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (confirmOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" disabled={busy} onclick={() => save({ mode: 'enforce' }, 'Enforcing: the nodes apply the rules within seconds')}>{busy ? 'Saving…' : 'Enforce'}</button>
  {/snippet}
</Modal>
