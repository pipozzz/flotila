<script>
  // The images a git app's newest build starts from (source.base_updates):
  // each FROM of the Dockerfile (or a Railpack plan's images), the stages
  // that use it, the digest the build used and whether the tag now points
  // to a newer one. A deployer checks now; the policy is set in the form.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, class: cls = '' } = $props()
  let v = $state(null)
  let error = $state('')
  let busy = $state(false)

  const load = () => api.baseImages(id).then((r) => { v = r; error = null }).catch((e) => (error = e))
  $effect(() => { id; load() })

  // A time ahead as "in 3 h" (or "due" once passed).
  const inHours = (t) => {
    const h = (new Date(t) - Date.now()) / 3600e3
    return h <= 0 ? 'due' : h < 1 ? `in ${Math.max(1, Math.round(h * 60))} min` : `in ${Math.round(h)} h`
  }
  const short = (d) => (d ? d.replace('sha256:', '').slice(0, 12) : '')
  const policyText = { off: 'Off: not checked', notify: 'Notify on updates', rebuild: 'Rebuild on updates (at most once a day)' }

  async function check() {
    busy = true
    try {
      v = await api.checkBaseImages(id)
      toast(v.updates ? `${v.updates} base ${v.updates === 1 ? 'image has' : 'images have'} an update` : 'Base images are up to date')
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<section class="card overflow-hidden {cls}" aria-labelledby="h-bases-{id}">
  <div class="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-line px-5 py-3">
    <h2 id="h-bases-{id}" class="flex items-center gap-2 text-[14px] font-semibold"><Icon name="layers" class="size-4 text-muted" />Base images</h2>
    {#if v}
      <span class="text-[12px] text-faint">
        {policyText[v.policy] ?? v.policy}{#if v.policy !== 'off' && !v.from && can.deploy(id)} · <a class="text-accent hover:underline" href={href.editApp(id, 'source')}>change</a>{/if}{#if v.next_check} · next check {inHours(v.next_check)}{/if}
      </span>
      {#if v.updates}<span class="rounded-md bg-warn/15 px-1.5 py-0.5 text-[11px] font-semibold text-warn">{v.updates} update{v.updates === 1 ? '' : 's'} available</span>{/if}
      {#if !v.from && can.deploy(id)}
        <button type="button" class="btn-outline ml-auto h-7 px-2 text-[12px]" disabled={busy} onclick={check}><Icon name="rotate" class="size-3 {busy ? 'animate-spin' : ''}" />Check now</button>
      {/if}
    {/if}
  </div>
  {#if error}<ErrorState {error} retry={load} what="the base images" compact class="m-3" />{/if}
  {#if v === null}
    {#if !error}<Skeleton rows={2} h="h-8" class="m-4" />{/if}
  {:else if !v.recorded}
    <p class="px-5 py-3 text-[13px] text-faint">Not recorded yet: the next successful build records the images it starts from{v.policy === 'off' ? '. Turn on Base image updates under Build settings to be told when they change.' : '.'}</p>
  {:else}
    {#if v.from}<p class="px-5 pt-3 text-[12.5px] text-muted">The base images of <span class="mono">{v.from.replaceAll('--', '/')}</span>, whose builds this app deploys.</p>{/if}
    {#if v.bases.length}
      <ul class="divide-y divide-line text-[12.5px]">
        {#each v.bases as b (b.image)}
          <li class="flex flex-wrap items-center gap-x-4 gap-y-1 px-5 py-2.5">
            <span class="mono min-w-0 flex-1 basis-64 break-all font-medium" title={b.image}>{b.pinned ? b.image.split('@')[0] + '@' + short(b.digest) + '…' : b.image}</span>
            <span class="text-muted">{b.stages?.join(', ')}</span>
            <span class="mono text-faint" title="The digest build #{v.build} used: {b.digest || 'unknown'}">{b.pinned ? 'pinned' : short(b.digest) || '—'}</span>
            <span class="min-w-40 text-right">
              {#if b.pinned}<span class="text-faint">pinned by digest: not checked</span>
              {:else if b.update}<span class="rounded-md bg-warn/15 px-1.5 py-0.5 text-[11px] font-semibold text-warn">update available</span> <span class="mono text-[11.5px] text-faint" title={b.latest}>{short(b.latest)}</span>
              {:else if b.error}<span class="text-bad" title={b.error}>check failed</span>
              {:else if b.checked}<span class="text-ok">current</span> <span class="text-[11.5px] text-faint">checked {ago(b.checked)}</span>
              {:else}<span class="text-faint">not checked yet</span>{/if}
            </span>
          </li>
        {/each}
      </ul>
    {/if}
    {#if v.notes?.length}
      <ul class="space-y-1 px-5 py-3 text-[12px] text-faint">
        {#each v.notes as n, i (i)}<li class="flex gap-1.5"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />{n}</li>{/each}
      </ul>
    {/if}
    {#if v.rebuild_build || v.rebuild_error}
      <p class="border-t border-line px-5 py-2.5 text-[12px] text-muted">
        {#if v.rebuild_build}Last rebuild for an update: build #{v.rebuild_build}{v.rebuilt_at ? `, ${ago(v.rebuilt_at)}` : ''}.{/if}
        {#if v.rebuild_error}<span class="text-warn"> Not rebuilt: {v.rebuild_error}.</span>{/if}
      </p>
    {/if}
  {/if}
</section>
