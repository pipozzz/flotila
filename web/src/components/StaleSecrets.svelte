<script>
  import { plural } from '../lib/plural.js'
  import { rotationNote, rotationOn } from '../lib/format.js'
  // Project settings: stale secret reminders. Env keys of the project's
  // apps and env groups that match the patterns and have not changed for
  // max_age_days are listed here, marked on the app's env card, alerted
  // (secret_stale) and in the digest. Key names and ages only, never values.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import TagInput from './form/TagInput.svelte'
  import RotateSecret from './RotateSecret.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { follow } from '../lib/follow.svelte.js'

  let { p, save } = $props() // save(secrets, message); {} removes it
  const defaults = ['*_KEY', '*_SECRET', '*_TOKEN', '*PASSWORD*']
  let on = $state(false)
  let days = $state(90)
  let patterns = $state([])
  let busy = $state(false)
  let rep = $state(null)
  let err = $state(null)
  follow(() => p.secrets, () => {
    on = !!p.secrets?.max_age_days
    days = p.secrets?.max_age_days ?? 90
    patterns = [...(p.secrets?.patterns ?? [])]
  })
  const load = () => api.staleSecrets(p.name).then((r) => { rep = r; err = null }).catch((x) => { err = x })
  follow(() => [p.name, p.secrets], load)
  const editable = $derived(can.admin(p.name))
  const patErr = (v) => (/^[A-Za-z0-9_*?]{1,64}$/.test(v) ? '' : 'letters, digits, _, * and ?')

  async function submit(e) {
    e.preventDefault()
    const n = Number(days)
    if (on && !(Number.isInteger(n) && n >= 1 && n <= 3650)) { toast('Maximum age: 1-3650 days', 'bad'); return }
    busy = true
    try {
      // Scheduled rotation's rules (SecretRotation.svelte) stay as they are.
      const auto = p.secrets?.auto_rotate?.length ? { auto_rotate: p.secrets.auto_rotate } : {}
      await save(on ? { max_age_days: n, ...(patterns.length ? { patterns } : {}), ...auto } : { ...(auto.auto_rotate && patterns.length ? { patterns } : {}), ...auto }, on ? `Secrets older than ${n} days are reported` : 'Stale secret reminders off')
    } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
  const owners = $derived(rep ? [
    ...rep.apps.map((a) => ({ label: a.id.replaceAll('--', '/'), link: href.app(a.id), keys: a.keys, app: a.id })),
    ...rep.groups.map((g) => ({ label: `env group ${g.environment ? g.environment + '/' : ''}${g.name}`, link: '', keys: g.keys, group: g.name, environment: g.environment })),
  ] : [])
  // Rotate (#792): a stale key gets a new generated value; deployers.
  const rotatable = $derived(can.deploy(p.name))
  let rotOpen = $state(false)
  let rotTarget = $state(null)
  let rotKey = $state('')
  function rotate(o, key) {
    const i = key.indexOf(':') // a service's own key: "<service>:<KEY>"
    rotTarget = o.group ? { project: p.name, group: o.group, environment: o.environment } : { app: o.app, service: i > 0 ? key.slice(0, i) : '' }
    rotKey = i > 0 ? key.slice(i + 1) : key
    rotOpen = true
  }
</script>

<form class="card mt-6 p-5" onsubmit={submit} novalidate aria-labelledby="h-stale">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-warn/10 text-warn"><Icon name="key" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-stale" class="text-[15px] font-semibold">Stale secrets</h2>
      <p class="mt-0.5 text-[13px] text-muted">Env keys of this project's apps and env groups that look like secrets and have not changed for too long: listed here, marked on the app's env card, the <code class="mono">secret_stale</code> alert (once when a key goes stale and again each further period) and in the digest. Ages come from the env history; values are never shown.</p>
    </div>
    <button type="button" role="switch" aria-checked={on} aria-label="Stale secret reminders" disabled={!editable} onclick={() => (on = !on)}
      class="relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors disabled:opacity-50 {on ? 'bg-accent' : 'bg-line-strong'}">
      <span class="inline-block size-5 rounded-full bg-white shadow transition-transform {on ? 'translate-x-[22px]' : 'translate-x-0.5'}"></span>
    </button>
  </div>
  {#if on}
    <div class="mt-4 grid gap-4 sm:grid-cols-[10rem_1fr]">
      <label class="grid gap-1 text-[12px] text-muted" for="stale-days">Maximum age (days)
        <input id="stale-days" type="number" min="1" max="3650" class="input h-9" bind:value={days} disabled={!editable} />
      </label>
      <div class="grid gap-1 text-[12px] text-muted">
        <label for="stale-pat">Key patterns <span class="text-faint">(empty: {defaults.join(' ')})</span></label>
        <TagInput id="stale-pat" bind:values={patterns} mono lower={false} max={20} placeholder={defaults.join(' ')} validate={patErr} />
      </div>
    </div>
  {/if}
  {#if editable}
    <div class="mt-4 flex justify-end"><button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button></div>
  {/if}

  {#if err}<ErrorState error={err} retry={load} what="the secret ages" compact class="mt-3" />{/if}
  {#if rep?.configured}
    <div class="mt-4 border-t border-line pt-3">
      <p class="text-[12.5px] {rep.stale ? 'text-warn' : 'text-muted'}">{rep.stale ? `${plural(rep.stale, 'key')} older than ${rep.max_age_days} days` : `No secret is older than ${rep.max_age_days} days.`}</p>
      {#if owners.length}
        <ul class="mt-2 grid gap-2">
          {#each owners as o (o.label)}
            <li class="rounded-lg border border-line px-3 py-2 text-[12.5px]">
              {#if o.link}<a class="mono text-accent hover:underline" href={o.link}>{o.label}</a>{:else}<span class="mono">{o.label}</span>{/if}
              <span class="mt-1 flex flex-wrap gap-1">
                {#each o.keys as k (k.key)}
                  <span class="chip mono !text-[11px] text-warn" title={(k.estimated ? 'No record of a change: at least this old' : 'Last changed ' + new Date(k.changed).toLocaleDateString('en', { dateStyle: 'medium' })) + (rotationNote(k) ? ' · ' + rotationNote(k) : '')}>{k.key} <span class="font-sans">{k.estimated ? '≥' : ''}{k.age_days}d</span>{#if rotationOn(k)}<Icon name="clock" class="size-3 text-accent" />{/if}{#if rotatable}<button type="button" class="ml-0.5 rounded text-faint hover:text-accent" title="Rotate: a new generated value" aria-label="Rotate {k.key} of {o.label}" onclick={() => rotate(o, k.key)}><Icon name="rotate" class="size-3" /></button>{/if}</span>
                {/each}
              </span>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  {/if}
</form>
{#if rotatable}<RotateSecret bind:open={rotOpen} target={rotTarget} key={rotKey} ondone={load} />{/if}
