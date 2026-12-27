<script>
  // Point-in-time recovery of a postgres database with backup.pitr: the
  // window the archive covers, and a restore into a new database of the
  // same environment (the running one is never touched).
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { can, refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { splitId, since } from '../lib/format.js'
  import { nameError } from '../lib/forms.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, name } = $props()

  let win = $state(null)
  let winErr = $state(null)
  let loading = $state(false)
  async function load() {
    loading = true; winErr = null
    try { win = await api.pitrWindow(id) } catch (e) { winErr = e } finally { loading = false }
  }
  $effect(() => { if (can.deploy(id)) load() })

  // datetime-local works in the browser's time zone, without seconds by
  // default; the API takes RFC 3339.
  const local = (t) => { const d = new Date(t); d.setMinutes(d.getMinutes() - d.getTimezoneOffset()); return d.toISOString().slice(0, 19) }
  const stamp = () => new Date().toISOString().slice(0, 16).replace(/[-:]/g, '').replace('T', '-')
  let mode = $state('time')
  let at = $state('')
  let newName = $state(`${name}-${stamp()}`.slice(0, 30))
  let tried = $state(false)
  let busy = $state(false)
  let err = $state('')
  $effect(() => { if (win?.to && !at) at = local(win.to) })

  const errors = $derived.by(() => {
    const e = {}
    const n = nameError(newName); if (n) e.name = n
    if (mode === 'time') {
      const t = at ? new Date(at) : null
      if (!t || isNaN(t)) e.at = 'Pick a time.'
      else if (win?.from && (t < new Date(win.from) || t > new Date(win.to))) e.at = `Between ${when(win.from)} and ${when(win.to)}.`
    }
    return e
  })
  const fieldErr = (k) => (tried ? errors[k] ?? '' : '')

  async function restore(ev) {
    ev.preventDefault()
    tried = true; err = ''
    if (Object.keys(errors).length) return
    busy = true
    try {
      const r = await api.pitr(id, newName, mode === 'time' ? new Date(at).toISOString() : null)
      toast(`Restoring into ${newName}…`)
      await refresh()
      go(href.db(r.addon))
    } catch (e) { err = e.message } finally { busy = false }
  }
  const when = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'medium' })
  const env = $derived(splitId(id))
</script>

<section class="card overflow-hidden" aria-labelledby="h-pitr">
  <div class="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
    <h2 id="h-pitr" class="mr-auto text-[14px] font-semibold">Point-in-time recovery</h2>
    {#if can.deploy(id)}
      <button type="button" class="btn-ghost h-8 text-[12.5px]" onclick={load} disabled={loading}><Icon name="rotate" class="size-3.5 {loading ? 'animate-spin' : ''}" />Refresh</button>
    {/if}
  </div>
  <div class="p-5">
    <p class="text-[13px] text-muted">The WAL streams to the backup repository continuously. A restore creates a <b class="text-ink">new database</b> in {env.project} / {env.environment} as {name} was at the chosen moment; {name} keeps running. Point the apps at the new one from its page when it is ready.</p>
    {#if !can.deploy(id)}
      <p class="mt-4 text-[13px] text-faint">Only deployers and admins can see the recovery window.</p>
    {:else if winErr}
      <ErrorState error={winErr} retry={load} what="the recovery window" compact class="mt-4" />
    {:else if !win}
      <p class="mt-4 flex items-center gap-2 text-[13px] text-faint"><Icon name="rotate" class="size-3.5 animate-spin" />Asking the backup repository…</p>
    {:else if !win.from}
      <p class="mt-4 flex items-center gap-2 text-[13px] text-warn"><Icon name="alert" class="size-3.5" />No base backup yet: the window opens with the first one (the next scheduled backup, or Back up now on the Overview).</p>
    {:else}
      <dl class="mt-4 grid gap-3 text-[13px] sm:grid-cols-3">
        <div class="rounded-xl border border-line bg-surface-2 px-3 py-2"><dt class="label">Earliest</dt><dd class="mt-0.5 font-medium">{when(win.from)}</dd></div>
        <div class="rounded-xl border border-line bg-surface-2 px-3 py-2"><dt class="label">Latest</dt><dd class="mt-0.5 font-medium">{when(win.to)}</dd></div>
        <div class="rounded-xl border border-line bg-surface-2 px-3 py-2"><dt class="label">Archive</dt><dd class="mt-0.5 text-muted">{win.base_backups} base backup{win.base_backups === 1 ? '' : 's'}{#if win.wal_at}{' '}· WAL {since(win.wal_at)}{:else}{' '}· <span class="text-warn">no WAL yet</span>{/if}</dd></div>
      </dl>
      {#if can.admin(id)}
        <form class="mt-5 grid gap-4 border-t border-line pt-5" onsubmit={restore} novalidate>
          {#if err}<p role="alert" class="flex items-start gap-2 rounded-xl border border-bad/30 bg-bad/10 px-3 py-2 text-[13px] text-bad"><Icon name="alert" class="mt-0.5 size-3.5 shrink-0" />{err}</p>{/if}
          <fieldset class="flex flex-wrap gap-4 text-[13px]">
            <legend class="sr-only">Restore to</legend>
            <label class="flex items-center gap-2"><input type="radio" bind:group={mode} value="time" />A moment</label>
            <label class="flex items-center gap-2"><input type="radio" bind:group={mode} value="latest" />As late as the archive goes</label>
          </fieldset>
          <div class="grid gap-4 sm:grid-cols-2">
            {#if mode === 'time'}
              <Field label="Moment (your time zone)" id="pitr-at" error={fieldErr('at')}>
                <input id="pitr-at" type="datetime-local" step="1" class="input mono" bind:value={at} min={local(win.from)} max={local(win.to)} aria-invalid={!!fieldErr('at')} />
              </Field>
            {/if}
            <Field label="New database" id="pitr-name" error={fieldErr('name')} hint="Also its name inside Postgres.">
              <input id="pitr-name" class="input mono" bind:value={newName} maxlength="30" autocomplete="off" aria-invalid={!!fieldErr('name')} />
            </Field>
          </div>
          <div class="flex justify-end"><button type="submit" class="btn-primary h-9 px-4" disabled={busy}><Icon name="rotate" class="size-3.5" />{busy ? 'Starting…' : 'Restore into a new database'}</button></div>
        </form>
      {:else}
        <p class="mt-4 text-[12px] text-faint">Only admins can restore.</p>
      {/if}
    {/if}
  </div>
</section>
