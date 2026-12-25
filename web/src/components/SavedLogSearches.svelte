<script>
  // Log search page: saved searches. The caller's own and the shared
  // ones of their projects, opened into the filters in one click; the
  // current filters saved under a name (shared with the project for its
  // deployers); an admin turns one into a log_match alert rule.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import PinButton from './PinButton.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  // filters: the page's current filters; onopen(search): apply and run one.
  let { filters, onopen } = $props()
  let list = $state(null)
  let error = $state('')
  async function load() {
    try { list = await api.logSearches(); error = '' } catch (e) { error = e }
  }
  load()

  const filterKeys = ['scope', 'project', 'environment', 'app', 'service', 'level', 'q', 'trace', 'range']
  const summary = (s) => [s.scope && s.scope !== 'apps' ? s.scope : '', [s.project, s.environment, s.app].filter(Boolean).join('/'),
    s.service ? `service ${s.service}` : '', s.level ? `${s.level}+` : '', s.q ? `"${s.q}"` : '', s.trace ? `trace ${s.trace.slice(0, 8)}…` : '', s.range ?? '']
    .filter(Boolean).join(' · ') || 'all apps'

  // Save the current filters.
  let saveOpen = $state(false)
  let name = $state('')
  let shared = $state(false)
  let busy = $state(false)
  const canShare = $derived(!!filters.project && (filters.scope ?? 'apps') === 'apps' && can.deploy(filters.project))
  function openSave() {
    const same = list?.find((s) => filterKeys.every((k) => (s[k] ?? '') === ((k === 'scope' && filters[k] === 'apps') ? '' : (filters[k] ?? ''))))
    name = same?.name ?? ''; shared = same?.shared ?? false; saveOpen = true
  }
  async function save() {
    busy = true
    try {
      const body = { name, shared: shared && canShare }
      for (const k of filterKeys) if (filters[k] && !(k === 'scope' && filters[k] === 'apps')) body[k] = filters[k]
      const r = await api.saveLogSearch(body)
      toast(`Saved "${r.name}"`); saveOpen = false; load()
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }

  let del = $state(null)
  let delOpen = $state(false)
  async function remove() {
    try { await api.deleteLogSearch(del.id); toast(`Removed "${del.name}"`); delOpen = false; load() } catch (e) { toast(e.message, 'bad') }
  }

  // A log_match alert rule from a search.
  let alertOf = $state(null)
  let alertOpen = $state(false)
  let rule = $state({ name: '', threshold: 1, window_seconds: 300 })
  const windows = { '15m': 900, '1h': 3600, '6h': 21600, '24h': 86400 }
  const alertable = (s) => (!s.scope || s.scope === 'apps') && !s.trace && (s.q || s.level)
  function openAlert(s) {
    alertOf = s
    const slug = s.name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 30)
    rule = { name: /^[a-z]/.test(slug) ? slug : `logs-${slug}`.replace(/-$/, ''), threshold: 1, window_seconds: windows[s.range] ?? 300 }
    alertOpen = true
  }
  async function makeAlert() {
    busy = true
    try {
      const r = await api.logSearchAlert(alertOf.id, { ...rule, threshold: +rule.threshold, window_seconds: +rule.window_seconds })
      toast(`Alert rule ${r.name} created`); alertOpen = false
    } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<details class="card mt-4 overflow-hidden" open={!!list?.length}>
  <summary class="flex cursor-pointer items-center gap-2 px-4 py-2.5 text-[13px] font-medium">
    <Icon name="pin" class="size-3.5 text-faint" />Saved searches
    <span class="text-[12px] font-normal text-faint">{list ? list.length : '…'}</span>
    <button type="button" class="btn-ghost ml-auto h-7 px-2 text-[12px]" title="Save the filters above under a name"
      onclick={(e) => { e.preventDefault(); openSave() }}><Icon name="plus" class="size-3.5" />Save current filters</button>
  </summary>
  {#if error}<ErrorState error={error} retry={() => load()} compact class="m-3" />{/if}
  {#if list?.length}
    <ul class="divide-y divide-line border-t border-line">
      {#each list as s (s.id)}
        <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2 text-[13px]">
          <button type="button" class="font-medium text-info hover:underline disabled:text-faint disabled:no-underline" disabled={!!s.error}
            title={s.error || s.query} onclick={() => onopen(s)}>{s.name}</button>
          {#if s.shared}<span class="rounded-full border border-line px-2 py-0.5 text-[11px] text-muted" title="Shared by {s.owner}">shared · {s.project}</span>
          {:else}<span class="rounded-full border border-line px-2 py-0.5 text-[11px] text-faint">yours</span>{/if}
          <span class="min-w-0 truncate text-[12px] text-faint">{s.error || summary(s)}</span>
          <span class="ml-auto flex items-center gap-1">
            <PinButton type="log_search" id={s.id} title={s.name} label="saved search {s.name}" small />
            {#if can.admin() && alertable(s)}
              <button type="button" class="btn-ghost h-7 px-2 text-[12px]" title="A log_match alert rule counting these lines" onclick={() => openAlert(s)}><Icon name="bell" class="size-3.5" />Alert</button>
            {/if}
            {#if !s.shared || can.deploy(s.project)}
              <button type="button" class="btn-ghost h-7 px-2 text-[12px] text-muted" aria-label="Remove {s.name}" onclick={() => { del = s; delOpen = true }}><Icon name="x" class="size-3.5" /></button>
            {/if}
          </span>
        </li>
      {/each}
    </ul>
  {:else if list}
    <p class="border-t border-line px-4 py-3 text-[12.5px] text-faint">None yet. Set filters and press Save to keep them; searches shared with a project show for everyone in it.</p>
  {/if}
</details>

<Modal bind:open={saveOpen} title="Save this search">
  <div class="grid gap-4">
    <Field label="Name" id="ls-name" hint="The same name replaces your search (or the project's shared one).">
      <input id="ls-name" class="input" bind:value={name} maxlength="60" placeholder="Checkout errors" />
    </Field>
    <label class="flex items-start gap-2 text-[13px] {canShare ? 'text-ink' : 'text-faint'}">
      <input type="checkbox" bind:checked={shared} disabled={!canShare} class="mt-0.5" />
      <span>Share with project {filters.project || '…'}<br /><span class="text-[12px] text-faint">{canShare ? 'Everyone who sees the project lists it; its deployers change it.' : 'Pick a project you deploy to (apps and databases) to share.'}</span></span>
    </label>
  </div>
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (saveOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={save} disabled={busy || !name.trim()}>Save</button>
  {/snippet}
</Modal>

<Modal bind:open={delOpen} title="Remove the saved search {del?.name ?? ''}?">
  <p>{del?.shared ? `It is shared: it goes away for everyone in ${del.project}.` : 'Only the saved filters go; no logs change.'}</p>
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (delOpen = false)}>Cancel</button>
    <button type="button" class="btn-danger" onclick={remove}>Remove</button>
  {/snippet}
</Modal>

<Modal bind:open={alertOpen} title="Alert on {alertOf?.name ?? ''}">
  <div class="grid gap-4">
    <p class="text-[13px]">A <span class="mono">log_match</span> rule fires when this many matching lines arrive within the window. Channels and escalation are set on the <a class="text-info hover:underline" href={href.notifications()}>Notifications</a> page.</p>
    <Field label="Rule name" id="ls-rule" hint="Lowercase letters, digits, dashes and underscores.">
      <input id="ls-rule" class="input mono" bind:value={rule.name} maxlength="40" />
    </Field>
    <div class="grid grid-cols-2 gap-3">
      <Field label="Lines" id="ls-th"><input id="ls-th" class="input" type="number" min="1" bind:value={rule.threshold} /></Field>
      <Field label="Window" id="ls-win">
        <select id="ls-win" class="input" bind:value={rule.window_seconds}>
          {#each [[60, '1 minute'], [300, '5 minutes'], [900, '15 minutes'], [3600, '1 hour'], [21600, '6 hours'], [86400, '1 day']] as [v, l] (v)}<option value={v}>{l}</option>{/each}
        </select>
      </Field>
    </div>
  </div>
  {#snippet footer()}
    <button type="button" class="btn-outline" onclick={() => (alertOpen = false)}>Cancel</button>
    <button type="button" class="btn-primary" onclick={makeAlert} disabled={busy || !rule.name}>Create rule</button>
  {/snippet}
</Modal>
