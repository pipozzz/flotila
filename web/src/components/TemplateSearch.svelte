<script>
  // The search of a template gallery, with how many match, and its order
  // when some templates have stars to sort by.
  import Icon from './Icon.svelte'
  let { value = $bindable(''), found = 0, sort = $bindable('stars'), sortable = false, class: cls = '' } = $props()
</script>

<div class="flex flex-wrap items-center gap-x-3 gap-y-1 {cls}">
  <div class="relative w-full sm:w-96">
    <Icon name="search" class="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-faint" />
    <input class="input pl-9" type="search" placeholder="Search templates: name, purpose, database…" bind:value aria-label="Search templates"
      autocomplete="off" spellcheck="false" onkeydown={(e) => { if (e.key === 'Escape' && value) { e.preventDefault(); value = '' } }} />
  </div>
  {#if sortable}
    <select class="input w-auto" bind:value={sort} aria-label="Order of the templates">
      <option value="stars">Most stars</option>
      <option value="name">A–Z</option>
    </select>
  {/if}
  <p class="text-[12.5px] text-muted" role="status">{value.trim() ? (found ? `${found} found` : `No template matches “${value.trim()}”.`) : ''}</p>
</div>
