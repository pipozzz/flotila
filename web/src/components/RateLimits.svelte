<script>
  // API rate limits (admin): requests a minute per class, a token bucket
  // per credential (and per address for routes without sign-in), counted
  // per replica. Empty = the default, 0 = no limit.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'

  const classes = [
    { key: 'read', label: 'Reads', hint: 'GET requests per credential.' },
    { key: 'write', label: 'Writes', hint: 'Changes per credential.' },
    { key: 'exec', label: 'Exec', hint: 'Terminals, file copy, proxies, SQL console.' },
    { key: 'auth', label: 'Without sign-in', hint: 'Login, hooks, badges, status pages, per address.' },
  ]

  let view = $state(null)
  let form = $state({ read: '', write: '', exec: '', auth: '' })
  let saving = $state(false)
  let error = $state(null)

  function show(v) {
    view = v
    for (const c of classes) form[c.key] = v.custom.includes(c.key) ? String(v.limits[c.key]) : ''
  }
  const load = () => api.rateLimits().then((v) => { show(v); error = null }).catch((e) => { error = e })
  load()

  const errs = $derived(Object.fromEntries(classes.map((c) => {
    const v = form[c.key]
    return [c.key, v !== '' && !(/^\d+$/.test(v) && (+v === 0 || (+v >= 10 && +v <= 100000))) ? '0 (none) or 10-100000, empty for the default.' : '']
  })))
  const invalid = $derived(Object.values(errs).some(Boolean))
  const body = $derived(Object.fromEntries(classes.filter((c) => form[c.key] !== '').map((c) => [c.key, +form[c.key]])))
  const stored = $derived(view ? Object.fromEntries(classes.filter((c) => view.custom.includes(c.key)).map((c) => [c.key, view.limits[c.key]])) : {})
  const changed = $derived(view && JSON.stringify(body) !== JSON.stringify(stored))

  async function save(e) {
    e.preventDefault()
    if (invalid) return
    saving = true
    try {
      show(await api.putRateLimits(body))
      toast('Rate limits saved')
    } catch (e) { toast(e.message, 'bad') } finally { saving = false }
  }
</script>

<section class="mt-10" aria-labelledby="h-rate-limits">
  <h2 id="h-rate-limits" class="text-[18px] font-semibold tracking-tight">Rate limits</h2>
  <p class="mt-1 text-[13px] text-muted">Requests a minute per session, API token, CI rule or deploy hook; routes without sign-in count per client address. The root token and flotila's own calls are never limited. Each replica counts on its own.</p>
  {#if error}<ErrorState {error} retry={load} what="the rate limits" compact class="mt-4" />
  {:else if !view}<Skeleton rows={1} h="h-20" class="mt-4" />{/if}
  {#if view}
    <form class="card mt-4 px-5 py-4" onsubmit={save} novalidate>
      <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        {#each classes as c (c.key)}
          <div>
            <label class="block text-[13px] font-medium" for="rl-{c.key}">{c.label}</label>
            <div class="mt-1.5 flex items-center gap-2">
              <input id="rl-{c.key}" class="input h-9 w-28" inputmode="numeric" placeholder={String(view.defaults[c.key])} bind:value={form[c.key]} aria-invalid={!!errs[c.key]} aria-describedby="rl-{c.key}-hint" />
              <span class="text-[12.5px] text-muted">/ min</span>
            </div>
            <p id="rl-{c.key}-hint" class="mt-1 text-[12px] {errs[c.key] ? 'text-bad' : 'text-faint'}">{errs[c.key] || c.hint}</p>
          </div>
        {/each}
      </div>
      <div class="mt-4 flex items-center gap-3">
        <button class="btn-primary h-9" disabled={saving || !changed || invalid}>{saving ? 'Saving…' : 'Save'}</button>
        <span class="text-[12px] text-faint">Empty takes the default, 0 turns the class off. Over the limit: 429 with Retry-After.</span>
      </div>
    </form>
    <h3 class="mt-5 text-[13px] font-medium">Recently limited on this replica</h3>
    {#if view.recent.length === 0}
      <p class="mt-1 text-[12.5px] text-faint">Nobody hit a limit here since this replica started.</p>
    {:else}
      <ul class="card mt-2 divide-y divide-line">
        {#each view.recent as r (r.credential + r.class)}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-5 py-2.5 text-[13px]">
            <span class="font-mono text-[12.5px]">{r.credential}</span>
            <span class="text-muted">{r.class}</span>
            <span class="ml-auto text-[12px] text-faint">{r.count} refused · last {ago(r.at)}</span>
          </li>
        {/each}
      </ul>
    {/if}
  {/if}
</section>
