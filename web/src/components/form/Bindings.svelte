<script>
  // Role bindings editor: rows of project + role ([{project, role}]).
  import Icon from '../Icon.svelte'
  import { fleet } from '../../lib/data.svelte.js'
  import { roles, segRe } from '../../lib/forms.js'

  let { values = $bindable([]), id, error = $bindable('') } = $props()
  const listId = $derived(`${id}-projects`)
  const projectNames = $derived(fleet.projects.map((p) => p.name))

  function add() {
    const next = projectNames.find((p) => !values.some((b) => b.project === p)) ?? ''
    values = [...values, { project: next, role: 'deployer' }]
  }
  const remove = (i) => (values = values.filter((_, j) => j !== i))

  $effect(() => {
    const seen = new Set()
    let e = ''
    for (const b of values) {
      if (!segRe.test(b.project)) e = `“${b.project || '(empty)'}” is not a valid project name.`
      else if (seen.has(b.project)) e = `${b.project} is listed twice.`
      seen.add(b.project)
    }
    error = e
  })
</script>

<datalist id={listId}>
  {#each projectNames as p (p)}<option value={p}></option>{/each}
</datalist>
<div class="grid gap-2" {id}>
  {#each values as b, i (i)}
    <div class="flex items-center gap-2">
      <label class="sr-only" for="{id}-p{i}">Project</label>
      <input id="{id}-p{i}" class="input mono h-9 min-w-0 flex-1" list={listId} bind:value={b.project} placeholder="project" autocomplete="off" spellcheck="false" />
      <label class="sr-only" for="{id}-r{i}">Role in {b.project || 'the project'}</label>
      <select id="{id}-r{i}" class="input h-9 w-36" bind:value={b.role}>
        {#each roles as r (r.value)}<option value={r.value}>{r.title}</option>{/each}
      </select>
      <button type="button" class="btn-ghost size-9 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove {b.project}" onclick={() => remove(i)}><Icon name="x" class="size-4" /></button>
    </div>
  {/each}
  <button type="button" class="btn-ghost h-8 w-fit border border-dashed border-line text-[12.5px]" onclick={add}><Icon name="plus" class="size-3.5" />Add a project role</button>
</div>
