<script>
  // Pick apps of the database's environment to link it to (#603): a
  // checkbox per app and the variable it gets. Used by the database form
  // (on create) and the "Link an app" dialog on the database page.
  import { untrack } from 'svelte'
  import { inEnv, can } from '../lib/data.svelte.js'
  import { dbKind } from '../lib/format.js'
  import { validEnv } from '../lib/dblinks.js'

  // db: {name, kind, project, environment}; linked: app IDs that have the
  // link already; picks: {[appId]: {on, env}} (bound).
  let { db, linked = [], picks = $bindable({}), idp = 'la' } = $props()
  const apps = $derived(inEnv(db.project, db.environment).apps.filter((a) => !linked.includes(a.id)))
  const defEnv = $derived(dbKind[db.kind]?.env ?? 'DATABASE_URL')
  let prevEnv = ''
  $effect(() => {
    // A new kind (the form's engine changed) moves the untouched names along.
    if (prevEnv && prevEnv !== defEnv) for (const p of Object.values(untrack(() => picks))) if (p.env === prevEnv) p.env = defEnv
    prevEnv = defEnv
    for (const a of apps) if (!(a.id in picks)) picks[a.id] = { on: false, env: defEnv }
  })
</script>

{#if apps.length}
  <ul class="space-y-1.5" aria-label="Apps of {db.project} / {db.environment}">
    {#each apps as a (a.id)}
      {@const p = picks[a.id]}
      {#if p}
        {@const bad = p.on && !validEnv(p.env.trim())}
        <li class="flex flex-wrap items-center gap-3 rounded-lg border px-3 py-2 {p.on ? 'border-accent/50 bg-accent/[.04]' : 'border-line'}">
          <label class="flex min-w-0 flex-1 items-center gap-2.5 text-[13.5px]">
            <input type="checkbox" class="accent-accent" bind:checked={p.on} disabled={!can.deploy(a.id)} />
            <span class="truncate font-medium text-ink">{a.name}</span>
            {#if !can.deploy(a.id)}<span class="text-[12px] text-faint">needs deployer</span>{/if}
          </label>
          {#if p.on}
            <label class="sr-only" for="{idp}-env-{a.id}">Variable in {a.name}</label>
            <input id="{idp}-env-{a.id}" class="input mono h-8 w-48 text-[12.5px]" bind:value={p.env} autocomplete="off" spellcheck="false"
              aria-invalid={bad} aria-describedby={bad ? `${idp}-env-${a.id}-err` : undefined} />
            {#if bad}<p id="{idp}-env-{a.id}-err" class="basis-full text-[11.5px] text-bad">Letters, digits and _, not starting with a digit.</p>{/if}
          {/if}
        </li>
      {/if}
    {/each}
  </ul>
  <p class="mt-2 text-[12px] text-faint">Each app gets the URL (with the password) in this variable and is deployed again. When the app uses the variable for another database already, the database's name goes in front of it.</p>
{:else}
  <p class="text-[13px] text-faint">{linked.length ? 'Every app of this environment is linked already.' : 'There is no app in this environment yet.'}</p>
{/if}
