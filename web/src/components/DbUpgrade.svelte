<script>
  // Major version upgrade (postgres, mysql, mariadb): a new database with
  // the target version, filled from this one (backup first, dump and
  // restore, row counts checked); the apps move over when it is ready.
  // This database is only read and stays until it is deleted.
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { refresh } from '../lib/data.svelte.js'
  import { href, go } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { id, db } = $props()

  // The newest major each kind's images offer (a suggestion; any newer tag works).
  const next = { postgres: '18-alpine', mysql: '9.4', mariadb: '12.1' }
  const segRe = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/
  const major = (k, v) => {
    const p = (v.match(/^[0-9]+(\.[0-9]+)*/)?.[0] ?? '').split('.').map(Number)
    return k === 'postgres' ? p.slice(0, 1) : p.slice(0, 2)
  }
  const newer = (k, a, b) => {
    const x = major(k, a), y = major(k, b)
    if (!x.length || !y.length || isNaN(x[0]) || isNaN(y[0])) return false
    for (let i = 0; i < Math.min(x.length, y.length); i++) if (x[i] !== y[i]) return y[i] > x[i]
    return false
  }
  const defName = (v) => `${db.name}-${(v.match(/^[0-9]+(\.[0-9]+)?/)?.[0] ?? 'new').replaceAll('.', '-')}`

  let open = $state(false)
  let f = $state(null)
  let tried = $state(false)
  let busy = $state(false)
  const errs = $derived.by(() => {
    if (!f) return {}
    const e = {}
    if (!newer(db.kind, db.version, f.version.trim())) e.version = `A newer major version than ${db.version}, e.g. ${next[db.kind]}.`
    if (!segRe.test(f.name) || f.name.length > 30) e.name = 'Lowercase letters, digits and single dashes, at most 30 characters.'
    return e
  })
  function openForm() {
    f = { version: next[db.kind], name: defName(next[db.kind]), named: false, switch: false }
    tried = false; open = true
  }
  async function start(e) {
    e?.preventDefault()
    tried = true
    if (Object.keys(errs).length) return
    busy = true
    try {
      const r = await api.upgradeDB(id, { name: f.name, version: f.version.trim(), switch: f.switch })
      toast(`Upgrading into ${f.name}`)
      open = false
      await refresh()
      go(href.db(r.addon))
    } catch (err) { toast(err.message, 'bad') } finally { busy = false }
  }
</script>

<section class="card p-5" aria-labelledby="h-upg">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-info/10 text-info"><Icon name="rotate" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-upg" class="text-[14px] font-semibold">Upgrade to a new major version</h2>
      <p class="mt-1 text-[13px] text-muted">A new database runs the new version next to {db.name} ({db.version}). flotila backs {db.name} up, copies it over with the newer dump tools and compares the row counts of every table; then the apps switch over. {db.name} is only read and stays until you delete it.</p>
    </div>
    <button type="button" class="btn-outline" onclick={openForm}>Upgrade…</button>
  </div>
</section>

<Modal bind:open title="Upgrade {db.name}">
  {#snippet children()}
    {#if f}
      <form id="upg-form" class="grid gap-4 text-ink" onsubmit={start} novalidate>
        <div class="grid gap-4 sm:grid-cols-2">
          <Field label="New version" id="upg-ver" error={tried ? errs.version : ''} hint="The image tag, e.g. {next[db.kind]}.">
            <input id="upg-ver" class="input mono" bind:value={f.version} oninput={() => { if (!f.named) f.name = defName(f.version) }} autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.version} />
          </Field>
          <Field label="New database" id="upg-name" error={tried ? errs.name : ''}>
            <input id="upg-name" class="input mono" bind:value={f.name} oninput={() => (f.named = true)} autocomplete="off" spellcheck="false" aria-invalid={tried && !!errs.name} />
          </Field>
        </div>
        <label class="flex items-start gap-2 text-[13px]"><input type="checkbox" class="mt-0.5" bind:checked={f.switch} />
          <span>Switch the apps once the check passed<span class="block text-[12px] text-muted">Otherwise you switch them from the new database's page when you are ready.</span></span></label>
        <p class="rounded-lg bg-warn/10 px-3 py-2 text-[12.5px] text-warn">Writes to {db.name} after the copy starts are not in the new database, and a table that changed fails the check. Stop writes first (maintenance mode) for a clean cut-over.</p>
      </form>
    {/if}
  {/snippet}
  {#snippet footer()}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Cancel</button>
    <button type="submit" form="upg-form" class="btn-primary" disabled={busy}>{busy ? 'Starting…' : 'Start upgrade'}</button>
  {/snippet}
</Modal>
