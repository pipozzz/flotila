<script>
  import { plural } from '../lib/plural.js'
  // The action bar of the apps selected in a list: one action on all of
  // them (POST /api/apps/bulk). Each app goes through its own route as the
  // signed-in user, so a protected environment holds it as an approval and
  // a freeze refuses it; the dialog lists the result per app.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Toggle from './form/Toggle.svelte'
  import { api } from '../lib/api.js'
  import { refresh } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { apps = [], onclear } = $props()

  const actions = [
    { key: 'redeploy', label: 'Redeploy', icon: 'rollout', help: 'A new deployment of each app, rolled out instance by instance (picks up changed links, env groups and files).' },
    { key: 'restart', label: 'Restart', icon: 'rotate', help: 'Restarts the tasks of every running instance in place, all at once: no new deployment, same image and env. Expect a short interruption.' },
    { key: 'pause', label: 'Pause', icon: 'pause', help: 'Scales every service to 0 until resumed; the domains show the maintenance page. Apps paused already are skipped.' },
    { key: 'resume', label: 'Resume', icon: 'play', help: 'Starts paused apps with the counts they had. Apps that are not paused are skipped.' },
    { key: 'scale', label: 'Scale', icon: 'layers', help: 'Sets the instance count of the services named below; apps without a service of that name are skipped.' },
    { key: 'env_set', label: 'Set env', icon: 'key', help: 'Sets an env key on each app (a deploy of each app that changes).' },
    { key: 'env_unset', label: 'Unset env', icon: 'key', help: 'Removes an env key from each app that has it.' },
  ]

  let open = $state(false)
  let action = $state(null)
  let suspendCron = $state(false)
  let counts = $state({})
  let envKey = $state('')
  let envValue = $state('')
  let result = $state(null)
  let busy = $state(false)

  // Service names of the selected apps, for the scale form.
  const services = $derived([...new Set(apps.flatMap((a) => a.services.map((s) => s.name)))].sort())

  function ask(a) {
    action = a; suspendCron = false; envKey = ''; envValue = ''; result = null
    counts = Object.fromEntries(services.map((s) => [s, '']))
    open = true
  }
  const body = () => {
    const b = { ids: apps.map((a) => a.id), action: action.key }
    if (action.key === 'pause' && suspendCron) b.suspend_cron = true
    if (action.key === 'scale') b.counts = Object.fromEntries(Object.entries(counts).filter(([, v]) => v !== '' && v !== null).map(([k, v]) => [k, Number(v)]))
    if (action.key === 'env_set') b.env = { [envKey.trim()]: envValue }
    if (action.key === 'env_unset') b.keys = [envKey.trim()]
    return b
  }
  const ready = $derived(action && (action.key === 'scale' ? Object.values(counts).some((v) => v !== '' && v !== null)
    : action.key.startsWith('env_') ? /^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(envKey.trim()) : true))
  async function run() {
    busy = true
    try {
      result = await api.bulkApps(body())
      const s = result.summary ?? {}
      toast(s.failed ? `${s.failed} of ${plural(result.results.length, 'app')} failed` : s['pending approval'] ? `${plural(s['pending approval'], 'app')} wait for an approval` : `${action.label}: ${plural(s.done, 'app')} done`, s.failed ? 'bad' : 'ok')
      refresh()
    } catch (x) { toast(x.message, 'bad') } finally { busy = false }
  }
  const tone = { done: 'text-ok', 'pending approval': 'text-warn', skipped: 'text-faint', failed: 'text-bad' }
  const nameOf = (id) => apps.find((a) => a.id === id)?.name ?? id.split('--').pop()
  function close() { open = false; if (result?.results?.some((r) => r.status === 'done')) onclear?.() }
</script>

{#if apps.length}
  <div role="toolbar" aria-label="Bulk actions" class="sticky bottom-4 z-10 mt-3 flex flex-wrap items-center gap-2 rounded-xl border border-line bg-surface px-3 py-2 shadow-pop">
    <span class="mr-1 text-[13px] font-medium">{apps.length} selected</span>
    {#each actions as a (a.key)}
      <button type="button" class="btn-ghost h-8 px-2.5 text-[12.5px]" title={a.help} onclick={() => ask(a)}><Icon name={a.icon} class="size-3.5" />{a.label}</button>
    {/each}
    <button type="button" class="btn-ghost ml-auto h-8 px-2.5 text-[12.5px]" onclick={() => onclear?.()}>Clear</button>
  </div>
{/if}

<Modal bind:open wide title={action ? `${action.label} ${apps.length} ${apps.length === 1 ? 'app' : 'apps'}` : ''}>
  {#snippet children()}
    {#if action}
      <div class="grid gap-3 text-ink">
        <p class="text-[13px] text-muted">{action.help} Each app is a change as you would make it alone: in a protected environment it waits for an approval, during a deploy freeze it is refused.</p>
        <p class="mono text-[12.5px] text-muted break-words">{apps.map((a) => a.name).join(', ')}</p>
        {#if action.key === 'pause'}
          <label class="flex items-center gap-3 text-[13px]"><Toggle id="bulk-cron" bind:checked={suspendCron} label="Suspend cron" />Also suspend their cron entries until the resume</label>
        {:else if action.key === 'scale'}
          <div class="grid gap-2">
            {#each services as s (s)}
              <label class="flex items-center gap-3 text-[13px]"><span class="mono w-40 truncate">{s}</span>
                <input class="input w-24" type="number" min="0" max="100" placeholder="keep" bind:value={counts[s]} aria-label="Instances of {s}" /></label>
            {/each}
          </div>
        {:else if action.key === 'env_set' || action.key === 'env_unset'}
          <div class="flex flex-wrap gap-2">
            <input class="input mono w-48" placeholder="KEY" bind:value={envKey} aria-label="Env key" />
            {#if action.key === 'env_set'}<input class="input mono min-w-0 flex-1" placeholder="value" bind:value={envValue} aria-label="Value" />{/if}
          </div>
        {/if}
        {#if result}
          <ul class="divide-y divide-line rounded-lg border border-line">
            {#each result.results as r (r.id)}
              <li class="px-3 py-2 text-[12.5px]">
                <a class="mono font-medium hover:text-accent" href={href.app(r.id)}>{nameOf(r.id)}</a> <span class="font-semibold {tone[r.status] ?? ''}">{r.status}</span>
                {#if r.approval}<span class="block text-muted">Approval {r.approval}: <a class="text-accent hover:underline" href={href.approvals()}>Approvals</a></span>{/if}
                {#if r.error}<span class="block {r.status === 'failed' ? 'text-bad' : 'text-muted'}">{r.error}</span>{/if}
              </li>
            {/each}
          </ul>
        {/if}
      </div>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={close}>{result ? 'Close' : 'Cancel'}</button>
    {#if !result}<button type="button" class="btn-primary" disabled={busy || !ready} onclick={run}>{busy ? 'Working…' : action?.label}</button>{/if}
  {/snippet}
</Modal>
