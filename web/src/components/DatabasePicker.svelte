<script>
  // Which database of a postgres, mysql or mariadb add-on a tab shows: the
  // main one ('') or one inside it that an app has for itself. Nothing while
  // there is only the main one. value is null until it is known; when no app
  // uses the main one, the first that has an app is picked. label: shown above
  // it (in a form) instead of for screen readers only.
  import { api } from '../lib/api.js'

  let { id, kind, value = $bindable(null), field, label = false } = $props()
  let list = $state([])
  $effect(() => {
    const now = id
    if (!['postgres', 'mysql', 'mariadb'].includes(kind)) { if (kind) value = ''; return }
    api.dbDatabases(now).then((r) => {
      if (now !== id) return
      list = r.databases
      value = list.some((x) => x.main && x.apps.length) ? '' : (list.find((x) => !x.main && x.apps.length)?.name ?? '')
    }).catch(() => { if (now === id) value = '' })
  })
</script>

{#if list.length > 1}
  <div class={label ? '' : 'contents'}>
    <label class={label ? 'block text-[12px] text-muted' : 'sr-only'} for={field}>Database</label>
    <select id={field} class="input h-8 w-auto max-w-full {label ? 'mt-1 block' : 'py-0 text-[12.5px]'}" bind:value>
      {#each list as x (x.name)}<option value={x.main ? '' : x.name}>{x.name}{x.main && x.name !== 'main' ? ' (main)' : ''}</option>{/each}
    </select>
  </div>
{/if}
