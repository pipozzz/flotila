<script>
  // The apps that link to this database with a user of their own (a
  // link's role); the rest use the shared user.
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'

  let { db } = $props()
  let v = $state(null)
  $effect(() => {
    let alive = true
    api.dbUsers(db).then((r) => alive && (v = r)).catch(() => {})
    return () => { alive = false }
  })
  const roles = { owner: 'owner', readwrite: 'read and write', readonly: 'read only' }
</script>

{#if v?.supported}
  <section class="card p-5" aria-labelledby="h-dbu">
    <h2 id="h-dbu" class="text-[14px] font-semibold">Users per app</h2>
    {#if v.users.length}
      <ul class="mt-3 divide-y divide-line text-[13px]">
        {#each v.users as u (u.user)}
          <li class="flex flex-wrap items-center gap-x-3 gap-y-1 py-2">
            <a class="font-medium hover:underline" href={href.app(u.app)}>{u.app.split('--').pop()}</a>
            <span class="mono text-[12px] text-faint">{u.user}</span>
            <span class="ml-auto rounded bg-surface-2 px-1.5 py-0.5 text-[12px] {u.role === 'owner' ? 'text-accent' : 'text-muted'}">{roles[u.role] ?? u.role}</span>
          </li>
        {/each}
      </ul>
      <p class="mt-2 text-[12px] text-faint">Other linked apps use the shared user <span class="mono">{v.shared_user}</span>.</p>
    {:else}
      <p class="mt-2 text-[13px] text-muted">Every linked app uses the shared user <span class="mono">{v.shared_user}</span>. Give a link a role (app → Edit → Databases → User) for a user of its own with only the rights it needs.</p>
    {/if}
  </section>
{/if}
