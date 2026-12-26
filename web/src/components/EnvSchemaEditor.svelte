<script>
  // The app form's env schema (#872): which env keys the app needs and
  // their formats, one row per key. rows: see lib/envschema.js.
  import Icon from './Icon.svelte'
  import { schemaTypes } from '../lib/envschema.js'

  let { rows = $bindable([]) } = $props()
  const add = () => rows.push({ key: '', type: 'string', required: true, enum: '', pattern: '', description: '' })
</script>

<div class="space-y-3">
  {#each rows as r, i}
    <div class="rounded-lg border border-line p-3">
      <div class="grid grid-cols-[minmax(0,1fr)_auto_auto_auto] items-center gap-2">
        <input class="input mono" bind:value={r.key} placeholder="KEY" aria-label="Schema key" />
        <select class="input w-auto" bind:value={r.type} aria-label="Type of {r.key || 'the key'}">
          {#each schemaTypes as t}<option value={t}>{t}</option>{/each}
        </select>
        <label class="flex items-center gap-1.5 text-[13px]"><input type="checkbox" bind:checked={r.required} />Required</label>
        <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove {r.key || 'schema key'}" onclick={() => rows.splice(i, 1)}><Icon name="x" /></button>
      </div>
      {#if r.type === 'enum'}
        <input class="input mono mt-2" bind:value={r.enum} placeholder="debug, info, warn" aria-label="Allowed values of {r.key || 'the key'}, comma separated" />
      {:else if r.type === 'regexp'}
        <input class="input mono mt-2" bind:value={r.pattern} placeholder={'[a-z]{2}-\\d'} aria-label="Pattern of {r.key || 'the key'} (the whole value)" />
      {/if}
      <input class="input mt-2" bind:value={r.description} placeholder="What it is and where to get it" aria-label="Description of {r.key || 'the key'}" maxlength="500" />
    </div>
  {/each}
  <button type="button" class="btn-ghost" onclick={add}><Icon name="plus" class="size-3.5" />Schema key</button>
</div>
