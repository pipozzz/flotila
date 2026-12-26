<script>
  import { plural } from '../lib/plural.js'
  // An app's env keys with when each last changed (from the env history;
  // never values). Keys the project's secrets policy counts as stale are
  // marked: rotate them and set the new value.
  import Icon from './Icon.svelte'
  import { rotationNote, rotationOn } from '../lib/format.js'
  import { api } from '../lib/api.js'

  // prefix: a service's own keys are aged as "<service>:<KEY>".
  // onreplace/onremove (EnvEdit.svelte): each key gets a button to set a
  // new value and one to remove it.
  // onrotate: secret keys get a button for a new generated value (#792).
  let { id, keys = [], prefix = '', onreplace = null, onremove = null, onrotate = null } = $props()
  let ages = $state(null) // key -> {age_days, estimated, secret, stale, changed}
  let max = $state(0)
  $effect(() => {
    void keys.join(',') // reload when the keys change
    api.envAges(id).then((r) => {
      ages = Object.fromEntries((r.keys ?? []).map((x) => [x.key, x]))
      max = r.max_age_days ?? 0
    }).catch(() => { ages = {} })
  })
  const age = (a) => (a.estimated ? '≥' : '') + (a.age_days < 1 ? 'today' : `${a.age_days}d`)
  const title = (a) => `${a.estimated ? 'At least this old: no record of a change (the env is older than its history). ' : 'Last changed '}${new Date(a.changed).toLocaleDateString('en', { dateStyle: 'medium' })}` +
    (a.stale ? ` · older than the project's ${max}-day limit for secrets` : a.credential && a.secret ? ` · looks like ${a.credential}: treated as a secret` : a.secret ? ' · a secret' : '') +
    (rotationNote(a) ? ` · ${rotationNote(a)}` : '')
  const stale = $derived(ages ? keys.filter((k) => ages[prefix + k]?.stale).length : 0)
  // Credentials no pattern or secret_keys names (#753): kinds, never values.
  const creds = $derived(ages ? keys.filter((k) => ages[prefix + k]?.credential && ages[prefix + k]?.secret) : [])
</script>

<div class="mt-3 flex flex-wrap gap-1.5">
  {#each keys as k (k)}
    {@const a = ages?.[prefix + k]}
    <span class="chip mono {a?.stale ? 'border-warn/50 bg-warn/10 text-warn' : ''}" title={a ? title(a) : ''}>
      <Icon name="key" class="size-3" />{#if onreplace}<button type="button" class="hover:text-accent hover:underline" title="Set a new value" aria-label="Replace the value of {k}" onclick={() => onreplace(k)}>{k}</button>{:else}{k}{/if}{#if a}<span class="ml-1 font-sans text-[10.5px] {a.stale ? '' : 'text-faint'}">{age(a)}</span>{/if}{#if rotationOn(a)}<Icon name="clock" class="ml-0.5 size-3 text-accent" />{/if}
      {#if onrotate && a?.secret}<button type="button" class="ml-0.5 rounded text-faint hover:text-accent" title="Rotate: a new generated value" aria-label="Rotate {k}" onclick={() => onrotate(k)}><Icon name="rotate" class="size-3" /></button>{/if}
      {#if onremove}<button type="button" class="-mr-1 ml-0.5 rounded text-faint hover:text-bad" title="Remove" aria-label="Remove {k}" onclick={() => onremove(k)}><Icon name="x" class="size-3" /></button>{/if}
    </span>
  {:else}<span class="text-[13px] text-faint">None</span>{/each}
</div>
{#if creds.length}
  <p class="mt-2 text-[12.5px] text-muted"><Icon name="key" class="mr-1 inline size-3.5" />Treated as secrets because the values look like credentials: {#each creds as k, i (k)}<span class="mono">{k}</span> ({ages[prefix + k].credential}){i < creds.length - 1 ? ', ' : ''}{/each}. Confirm them in the app's secret keys, or list them as not secret (Edit → Environment variables).</p>
{/if}
{#if stale}
  <p class="mt-2 text-[12.5px] text-warn"><Icon name="clock" class="mr-1 inline size-3.5" />{plural(stale, 'secret')} unchanged for more than {max} days: rotate {stale === 1 ? 'it' : 'them'}{onrotate ? ' (the ⟲ button makes a new value)' : ' and set the new value'}.</p>
{/if}
