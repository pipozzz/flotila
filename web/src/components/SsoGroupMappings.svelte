<script>
  // An SSO provider's group mappings ([{group, team, project, role}]) and a
  // preview: the groups a user sent at their last sign-in through the
  // provider, which mappings match and what they give.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { fleet } from '../lib/data.svelte.js'
  import { roles, segRe } from '../lib/forms.js'
  import { since } from '../lib/format.js'

  let { values = $bindable([]), kind = 'oidc', provider = '', id = 'sso-map', tried = false, error = $bindable('') } = $props()

  let teams = $state(null) // null = loading
  let teamsErr = $state('')
  const projectNames = $derived(fleet.projects.map((p) => p.name))
  const groupWord = $derived(kind === 'github' ? 'organisation' : 'group')

  $effect(() => {
    api.teams().then((ts) => { teams = ts }).catch((e) => { teams = []; teamsErr = e.message })
  })

  const add = () => (values = [...values, { group: '', team: '', project: '', role: '' }])
  const remove = (i) => (values = values.filter((_, j) => j !== i))

  // Errors per row (shown next to the row).
  const rowErrs = $derived(values.map((m) => {
    if (!m.group.trim()) return `The ${groupWord} is required.`
    if (m.group.length > 256) return 'At most 256 characters.'
    if (!m.team && !m.project.trim()) return 'Pick a team, a project role or both.'
    if (m.project.trim() && !segRe.test(m.project.trim())) return `“${m.project}” is not a valid project name.`
    if (m.project.trim() && !m.role) return 'Pick the role in the project.'
    if (!m.project.trim() && m.role) return 'Name the project for the role.'
    if (m.team && teams?.find((t) => t.name === m.team)?.scim) return `Team ${m.team} is managed by SCIM; pick another.`
    return ''
  }))
  $effect(() => { error = rowErrs.find(Boolean) ?? '' })

  const same = (a, b) => kind === 'github' ? a.toLowerCase() === b.toLowerCase() : a === b

  // Preview of a user's last sign-in.
  let people = $state(null)
  let peopleErr = $state(null)
  let who = $state('')
  const loadPeople = () => api.ssoProviderGroups(provider)
    .then((ps) => { people = ps; peopleErr = null; if (!who && ps.length) who = ps[0].user })
    .catch((e) => { peopleErr = e })
  $effect(() => { if (provider) loadPeople() })
  const person = $derived(people?.find((p) => p.user === who))
  const preview = $derived.by(() => {
    if (!person) return null
    const ok = values.filter((m) => m.group.trim() && person.groups.some((g) => same(m.group.trim(), g)))
    const matched = new Set(person.groups.filter((g) => ok.some((m) => same(m.group.trim(), g))))
    const tms = [...new Set(ok.filter((m) => m.team).map((m) => m.team))].sort()
    const rank = { viewer: 1, deployer: 2, admin: 3 }
    const best = {}
    for (const m of ok) if (m.project.trim() && m.role && (rank[m.role] > (rank[best[m.project.trim()]] ?? 0))) best[m.project.trim()] = m.role
    return { matched, teams: tms, bindings: Object.entries(best).sort().map(([project, role]) => ({ project, role })) }
  })
  const grants = (ts, bs) => [...ts.map((t) => `team ${t}`), ...bs.map((b) => `${b.role} in ${b.project}`)]
</script>

<datalist id="{id}-projects">
  {#each projectNames as p (p)}<option value={p}></option>{/each}
</datalist>
<div class="grid gap-2" {id}>
  {#if teamsErr}<p class="text-[12px] text-bad">Teams could not be read: {teamsErr}</p>{/if}
  {#each values as m, i (i)}
    <div class="grid gap-2 rounded-lg border border-line p-2.5 sm:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)_minmax(0,1fr)_8.5rem_auto] sm:items-center sm:border-0 sm:p-0">
      <label class="sr-only" for="{id}-g{i}">{groupWord}</label>
      <input id="{id}-g{i}" class="input mono h-9 min-w-0" bind:value={m.group} placeholder={kind === 'github' ? 'acme' : kind === 'saml' ? 'cn=ops,ou=groups' : 'platform-ops'}
        maxlength="256" autocomplete="off" spellcheck="false" aria-invalid={!!rowErrs[i]} title={m.group} />
      <label class="sr-only" for="{id}-t{i}">Team for {m.group || `this ${groupWord}`}</label>
      <select id="{id}-t{i}" class="input h-9 min-w-0" bind:value={m.team} disabled={teams === null}>
        <option value="">No team</option>
        {#if m.team && teams && !teams.some((t) => t.name === m.team)}<option value={m.team}>{m.team} (missing)</option>{/if}
        {#each teams ?? [] as t (t.name)}
          <option value={t.name} disabled={!!t.scim}>{t.name}{t.scim ? ' (SCIM)' : ''}</option>
        {/each}
      </select>
      <label class="sr-only" for="{id}-p{i}">Project for {m.group || `this ${groupWord}`}</label>
      <input id="{id}-p{i}" class="input mono h-9 min-w-0" list="{id}-projects" bind:value={m.project} placeholder="project (optional)" autocomplete="off" spellcheck="false" />
      <label class="sr-only" for="{id}-r{i}">Role in {m.project || 'the project'}</label>
      <select id="{id}-r{i}" class="input h-9" bind:value={m.role}>
        <option value="">No role</option>
        {#each roles as r (r.value)}<option value={r.value}>{r.title}</option>{/each}
      </select>
      <button type="button" class="btn-ghost size-9 px-0 text-faint hover:bg-bad/10 hover:text-bad" aria-label="Remove the mapping of {m.group || `this ${groupWord}`}" title="Remove" onclick={() => remove(i)}><Icon name="x" class="size-4" /></button>
      {#if rowErrs[i] && (tried || m.group || m.team || m.project || m.role)}
        <p class="text-[12px] text-bad sm:col-span-5">{rowErrs[i]}</p>
      {/if}
    </div>
  {:else}
    <p class="text-[12.5px] text-faint">No mappings. Map a {groupWord} to a team or a role in a project, and people in it get that at each sign-in.</p>
  {/each}
  <button type="button" class="btn-ghost h-8 w-fit border border-dashed border-line text-[12.5px]" onclick={add}><Icon name="plus" class="size-3.5" />Add a mapping</button>

  {#if provider}
    <div class="mt-2 rounded-lg bg-surface-2 px-3 py-2.5 text-[12.5px]">
      <div class="flex flex-wrap items-center gap-2">
        <p class="font-medium">Preview</p>
        {#if people?.length}
          <label class="sr-only" for="{id}-who">User</label>
          <select id="{id}-who" class="input h-8 w-auto min-w-0 text-[12.5px]" bind:value={who}>
            {#each people as p (p.user)}<option value={p.user}>{p.user}{p.key ? ` (${p.key})` : ''}</option>{/each}
          </select>
          {#if person?.at}<span class="text-faint" title={new Date(person.at).toLocaleString()}>last sign-in {since(person.at)}</span>{/if}
        {/if}
      </div>
      {#if peopleErr}
        <ErrorState error={peopleErr} retry={loadPeople} what="the last sign-ins" compact class="mt-1.5" />
      {:else if people === null}
        <Skeleton kind="lines" rows={2} class="mt-1.5" />
      {:else if !people.length}
        <p class="mt-1.5 text-faint">Nobody has signed in through this provider yet. Their {groupWord}s show here after their first sign-in.</p>
      {:else if person}
        {#if !person.at}
          <p class="mt-1.5 text-faint">{person.user} is linked but has not signed in since group mappings exist.</p>
        {:else}
          <div class="mt-2 flex flex-wrap gap-1">
            {#each person.groups as g (g)}
              {@const hit = preview?.matched.has(g)}
              <span class="chip mono max-w-full !text-[11.5px] {hit ? 'border-accent text-accent' : ''}" title={hit ? `${g}: matches a mapping` : g}>
                {#if hit}<Icon name="check" class="size-3" />{/if}<span class="truncate">{g}</span>
              </span>
            {:else}
              <span class="text-faint">The provider sent no {groupWord}s{kind === 'saml' ? ' (check the groups attribute)' : ''}.</span>
            {/each}
          </div>
          <p class="mt-2 text-muted"><span class="text-faint">With these mappings:</span> {grants(preview.teams, preview.bindings).join(', ') || 'nothing'}</p>
          <p class="mt-0.5 text-muted"><span class="text-faint">Now from this provider:</span> {grants(person.teams, person.bindings).join(', ') || 'nothing'}</p>
        {/if}
      {/if}
      <p class="mt-2 text-[12px] text-faint">Saving applies changed mappings to everyone at once, from their last sign-in. Memberships and roles an admin gave by hand are never taken away.</p>
    </div>
  {/if}
</div>
