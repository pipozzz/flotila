<script>
  // The app form's capacity check (POST /api/apps/{id}/fit): whether the
  // instances the form asks for fit the free resources of their pools,
  // checked a moment after each change (not as the form opens). Advice only: the save is
  // refused only by a guardrail policy's capacity rule.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'

  // id: () => the app's ID; spec: () => the PUT body; off: skip (errors, no name).
  let { id, spec, off = false } = $props()
  let res = $state(null)
  let open = $state(false)
  let last = ''
  $effect(() => {
    if (off) { res = null; return }
    const target = id(), body = spec(), key = target + JSON.stringify(body)
    if (!target || key === last) return
    if (last === '') { last = key; return } // the form as opened: checked by its save
    const t = setTimeout(() => {
      last = key
      api.fitApp(target, body).then((r) => (res = r)).catch(() => (res = null))
    }, 800)
    return () => clearTimeout(t)
  })
  const bad = $derived(res ? [...(res.deny ?? []), ...(res.warnings ?? [])].map((w) => w.replace(/^(.*?: )?capacity: /, '')) : [])
  const grows = $derived((res?.groups ?? []).filter((g) => g.grows && g.placed < g.count))
</script>

{#if res}
  {#if bad.length}
    <button type="button" class="flex items-center gap-1.5 text-[13px] {res.deny?.length ? 'text-bad' : 'text-warn'}" aria-expanded={open} aria-controls="fit-details" onclick={() => (open = !open)}>
      <Icon name="alert" class="size-3.5" />{res.deny?.length ? 'Refused: does not fit the cluster' : 'May not fit the cluster'}
    </button>
    {#if open}
      <ul id="fit-details" class="basis-full space-y-1 text-[12.5px] text-muted">
        {#each bad as m}<li>{m}</li>{/each}
      </ul>
    {/if}
  {:else if grows.length}
    <span class="flex items-center gap-1.5 text-[13px] text-muted" title={grows.map((g) => g.message).join('\n')}><Icon name="check" class="size-3.5" />Fits once autoscaling adds nodes</span>
  {:else}
    <span class="hidden items-center gap-1.5 text-[13px] text-faint sm:flex"><Icon name="check" class="size-3.5" />Fits the cluster</span>
  {/if}
{/if}
