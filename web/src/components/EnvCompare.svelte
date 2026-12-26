<script>
  import { plural } from '../lib/plural.js'
  // Compare two environments of a project app by app (matched by name)
  // and database by database, and promote apps from one to the other:
  // the source's image, optionally the services' cpu and memory and the
  // env keys the target lacks. A promotion is a PATCH of each target app,
  // so approvals, freezes, policies and signatures apply.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import HelpLink from './HelpLink.svelte'
  import Modal from './Modal.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { project, environments = [] } = $props()
  let from = $state('')
  let to = $state('')
  let c = $state(null)
  let error = $state(null)
  let open = $state({})
  $effect(() => {
    if (from || environments.length < 2) return
    from = environments.includes('staging') ? 'staging' : environments[1]
    to = environments.includes('production') ? 'production' : environments.find((e) => e !== from)
  })
  async function load() {
    if (!from || !to || from === to) { c = null; error = null; return }
    const key = `${project}/${from}/${to}`
    if (key !== loaded) c = null
    try { c = await api.compareEnvs(project, from, to); error = null; loaded = key } catch (x) { error = x }
  }
  let loaded = ''
  $effect(() => { project; from; to; load() })
  function swap() { [from, to] = [to, from] }

  const badge = { same: 'bg-ok/10 text-ok', different: 'bg-warn/10 text-warn', only_from: 'bg-info/10 text-info', only_to: 'bg-surface-2 text-muted' }
  const label = (s) => (s === 'only_from' ? `only in ${from}` : s === 'only_to' ? `only in ${to}` : s)
  const short = (sha) => (sha ? sha.slice(0, 7) : '')
  const change = (ch) => {
    if (ch.kind === 'only_from') return ch.from ? `${ch.from} (only in ${from})` : `only in ${from}`
    if (ch.kind === 'only_to') return ch.to ? `${ch.to} (only in ${to})` : `only in ${to}`
    return ch.from || ch.to ? `${ch.from || '—'} → ${ch.to || '—'}` : 'values differ'
  }
  const promotable = $derived((c?.apps ?? []).filter((a) => a.status === 'different'))

  // ---- promote ----
  let pOpen = $state(false)
  let pApps = $state([])
  let pImage = $state(true)
  let pRes = $state(false)
  let pEnv = $state('')
  let plan = $state(null)
  let result = $state(null)
  let busy = $state(false)
  const body = (dry) => ({ from, to, apps: pApps, image: pImage, resources: pRes, env: pEnv, dry_run: dry })
  function askPromote(names) { pApps = names; pImage = true; pRes = false; pEnv = ''; plan = null; result = null; pOpen = true }
  async function preview() {
    try { plan = await api.promote(project, body(true)) } catch (x) { toast(x.message, 'bad') }
  }
  $effect(() => { pImage; pRes; pEnv; if (pOpen) preview() })
  async function doPromote() {
    busy = true
    try {
      result = await api.promote(project, body(false))
      const r = result.results ?? []
      const failed = r.filter((x) => x.status === 'failed').length, held = r.filter((x) => x.status === 'pending approval').length
      toast(failed ? `${plural(failed, 'app')} failed` : held ? `${plural(held, 'app')} wait for an approval` : `Promoted to ${to}`, failed ? 'bad' : 'ok')
      await load()
    } catch (x) { toast(x.message, 'bad') } finally { busy = false }
  }
  const what = (r) => [
    r.image && `${r.image.from || '(none)'} → ${r.image.to}${r.image.to_commit ? ` (${short(r.image.to_commit)})` : ''}`,
    r.services?.length && `cpu/memory of ${r.services.join(', ')}`,
    r.env_keys?.length && `env ${r.env_keys.join(', ')}`,
  ].filter(Boolean).join(' · ')
  const rbadge = { promoted: 'text-ok', planned: 'text-accent', 'pending approval': 'text-warn', unchanged: 'text-faint', skipped: 'text-faint', failed: 'text-bad' }
</script>

<section class="card mt-6 p-5" aria-labelledby="h-cmp">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-info/10 text-info"><Icon name="layers" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <div class="flex items-center gap-1">
        <h2 id="h-cmp" class="text-[15px] font-semibold">Compare and promote</h2>
        <HelpLink key="card.compare" />
      </div>
      <p class="mt-0.5 text-[13px] text-muted">Two environments side by side, apps and databases matched by name: images, settings and env keys (values only as equal or not, never shown). Promote takes an app's image to its counterpart through a normal change, so approvals and freezes apply.</p>
    </div>
    {#if environments.length >= 2}
      <div class="flex items-center gap-1.5">
        <label class="sr-only" for="cmp-from">From</label>
        <select id="cmp-from" class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]" bind:value={from}>
          {#each environments as e (e)}<option value={e}>{e}</option>{/each}
        </select>
        <button type="button" class="btn-ghost h-8 px-2" onclick={swap} title="Swap" aria-label="Swap the environments"><Icon name="rotate" class="size-3.5" /></button>
        <label class="sr-only" for="cmp-to">To</label>
        <select id="cmp-to" class="h-8 rounded-lg border border-line bg-surface px-2 text-[13px]" bind:value={to}>
          {#each environments as e (e)}<option value={e}>{e}</option>{/each}
        </select>
      </div>
    {/if}
  </div>
  {#if environments.length < 2}
    <p class="mt-4 rounded-lg border border-dashed border-line px-4 py-3 text-[13px] text-muted">Add a second environment to compare.</p>
  {:else if from === to}
    <p class="mt-4 text-[13px] text-muted">Pick two different environments.</p>
  {/if}
  {#if error}<ErrorState {error} retry={load} what="the comparison" compact class="mt-3" />{/if}
  {#if !c && !error && from && to && from !== to}<Skeleton kind="lines" rows={4} class="mt-4" />{/if}
  {#if c}
    <div class="mt-4 flex flex-wrap items-center gap-x-4 gap-y-1 text-[12.5px] text-muted">
      <span>{c.summary.same} same</span><span>{c.summary.different} different</span>
      <span>{c.summary.only_from} only in {from}</span><span>{c.summary.only_to} only in {to}</span>
      {#if promotable.length}<button type="button" class="btn-primary ml-auto h-8 text-[12.5px]" onclick={() => askPromote([])}><Icon name="rocket" class="size-3.5" />Promote all that differ</button>{/if}
    </div>
    <div class="mt-3 overflow-x-auto rounded-lg border border-line">
      <table class="w-full text-left text-[13px]">
        <thead class="bg-surface-2 text-[12px] text-muted">
          <tr><th class="px-3 py-2 font-medium">App</th><th class="px-3 py-2 font-medium">Status</th><th class="px-3 py-2 font-medium mono">{from}</th><th class="px-3 py-2 font-medium mono">{to}</th><th class="px-3 py-2"></th></tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each c.apps as a (a.name)}
            <tr>
              <td class="px-3 py-2">
                {#if a.changes?.length}
                  <button type="button" class="mono flex items-center gap-1 font-medium hover:text-accent" aria-expanded={!!open[a.name]} onclick={() => (open[a.name] = !open[a.name])}>
                    <Icon name="chevron" class="size-3 transition-transform {open[a.name] ? 'rotate-90' : ''}" />{a.name}</button>
                {:else}<span class="mono pl-4 font-medium">{a.name}</span>{/if}
              </td>
              <td class="px-3 py-2"><span class="rounded-md px-1.5 py-0.5 text-[11px] font-semibold {badge[a.status]}">{label(a.status)}</span>
                {#if a.image === 'different'}<span class="ml-1 text-[11.5px] text-warn">image</span>{/if}</td>
              {#each [a.from, a.to] as side, i (i)}
                <td class="px-3 py-2">
                  {#if side}<a href={href.app(side.id)} class="mono block max-w-72 truncate text-[12.5px] hover:text-accent" title={side.image}>{side.image || '(awaiting build)'}</a>
                    {#if side.commit}<span class="mono text-[11.5px] text-faint">{short(side.commit)}{side.ref ? ` · ${side.ref}` : ''}</span>{/if}
                  {:else}<span class="text-faint">—</span>{/if}
                </td>
              {/each}
              <td class="px-3 py-2 text-right">
                {#if a.from && a.to && a.status === 'different'}<button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => askPromote([a.name])}>Promote</button>{/if}
              </td>
            </tr>
            {#if open[a.name]}
              <tr><td colspan="5" class="bg-surface-2/40 px-3 py-2">
                <ul class="grid gap-0.5 pl-4 text-[12.5px]">
                  {#each a.changes as ch (ch.path)}<li><span class="mono text-ink">{ch.path}</span> <span class="text-muted">{change(ch)}</span></li>{/each}
                </ul>
              </td></tr>
            {/if}
          {:else}<tr><td colspan="5" class="px-3 py-3 text-muted">No apps in either environment.</td></tr>{/each}
        </tbody>
      </table>
    </div>
    {#if c.databases.length}
      <div class="mt-3 overflow-x-auto rounded-lg border border-line">
        <table class="w-full text-left text-[13px]">
          <thead class="bg-surface-2 text-[12px] text-muted">
            <tr><th class="px-3 py-2 font-medium">Database</th><th class="px-3 py-2 font-medium">Status</th><th class="px-3 py-2 font-medium mono">{from}</th><th class="px-3 py-2 font-medium mono">{to}</th><th class="px-3 py-2 font-medium">Differences</th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each c.databases as d (d.name)}
              <tr>
                <td class="mono px-3 py-2 font-medium">{d.name}</td>
                <td class="px-3 py-2"><span class="rounded-md px-1.5 py-0.5 text-[11px] font-semibold {badge[d.status]}">{label(d.status)}</span></td>
                {#each [d.from, d.to] as side, i (i)}
                  <td class="px-3 py-2">{#if side}<a href={href.db(side.id)} class="hover:text-accent">{side.kind} {side.version}</a>{:else}<span class="text-faint">—</span>{/if}</td>
                {/each}
                <td class="px-3 py-2 text-[12px] text-muted">{(d.changes ?? []).map((ch) => `${ch.path}: ${change(ch)}`).join(' · ')}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  {/if}
</section>

<Modal bind:open={pOpen} wide title={pApps.length === 1 ? `Promote ${pApps[0]} to ${to}` : `Promote ${from} to ${to}`}>
  {#snippet children()}
    <div class="grid gap-3 text-ink">
      <p class="text-[13px] text-muted">Each app of {to} gets a change as you would make it: in a protected environment it waits for an approval, during a deploy freeze it is refused.</p>
      <label class="flex items-center gap-3 text-[13px]"><Toggle id="pr-img" bind:checked={pImage} label="Image" />The image of {from} (git apps: its build)</label>
      <label class="flex items-center gap-3 text-[13px]"><Toggle id="pr-res" bind:checked={pRes} label="Resources" />CPU and memory of each service both sides have</label>
      <fieldset class="flex flex-wrap items-center gap-3 text-[13px]">
        <legend class="sr-only">Env keys</legend>
        <span>Env keys missing in {to}:</span>
        {#each [['', 'leave out'], ['keys', 'add, empty'], ['values', `add with ${from}'s values`]] as [v, l] (v)}
          <label class="flex items-center gap-1.5"><input type="radio" name="pr-env" value={v} bind:group={pEnv} class="accent-[var(--accent)]" />{l}</label>
        {/each}
      </fieldset>
      {#if result ?? plan}
        {@const r = result ?? plan}
          <ul class="divide-y divide-line rounded-lg border border-line">
            {#each r.results as x (x.app)}
              <li class="px-3 py-2 text-[12.5px]">
                <span class="mono font-medium">{x.app}</span> <span class="font-semibold {rbadge[x.status] ?? ''}">{x.status === 'planned' ? 'will change' : x.status}</span>
                {#if what(x)}<span class="block text-muted mono break-all">{what(x)}</span>{/if}
                {#if x.approval}<span class="block text-muted">Approval {x.approval}: <a class="text-accent hover:underline" href={href.approvals()}>Approvals</a></span>{/if}
                {#if x.error}<span class="block text-bad">{x.error}</span>{/if}
              </li>
            {/each}
          </ul>
      {/if}
    </div>
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (pOpen = false)}>{result ? 'Close' : 'Cancel'}</button>
    {#if !result}<button type="button" class="btn-primary" disabled={busy || !plan?.results?.some((x) => x.status === 'planned')} onclick={doPromote}>{busy ? 'Promoting…' : 'Promote'}</button>{/if}
  {/snippet}
</Modal>
