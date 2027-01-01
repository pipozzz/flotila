<script>
  // Deploy history of an app (GET /api/apps/{id}/deploys): what each
  // deploy changed against the one before, the commits in between (git
  // builds, loaded when a row opens), its release notes, what going back
  // to it would change compared with the current deploy, and a comment
  // thread per deploy.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import DeployDiff from './DeployDiff.svelte'
  import DeployProblem from './DeployProblem.svelte'
  import ShareButton from './ShareButton.svelte'
  import CommentThread from './CommentThread.svelte'
  import ReleaseNotes from './ReleaseNotes.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { ago } from '../lib/format.js'

  let { id } = $props()
  let list = $state(null)
  let error = $state(null)
  let open = $state(null) // seq
  let commits = $state({}) // seq → commit range
  let compare = $state({}) // seq → diff against current

  const load = () => api.appDeploys(id).then((r) => { list = r; error = null }).catch((e) => { error = e })
  $effect(() => { load() })
  const current = $derived(list?.find((d) => d.current) ?? list?.[0])
  const shortImage = (s) => (s ?? '').split('/').pop()

  async function toggle(d) {
    open = open === d.seq ? null : d.seq
    if (open && d.changes && !commits[d.seq]) {
      try { commits[d.seq] = (await api.deployDiff(id, d.seq - 1, d.seq)).commits } catch (e) { commits[d.seq] = { available: false, reason: e.message } }
    }
  }
  async function compareWith(d) {
    try { compare[d.seq] = await api.deployDiff(id, current.seq, d.seq) } catch (e) { compare[d.seq] = { error: e.message } }
  }
</script>

{#if error}<ErrorState {error} retry={load} what="the deploys" compact={!!list} class="mb-4" />{/if}
{#if !list}
  {#if !error}<Skeleton rows={3} />{/if}
{:else if !list.length}
  <p class="card px-5 py-8 text-center text-[13px] text-muted">No deploys recorded yet. Each deploy from now on is listed here with what it changed.</p>
{:else}
  <ol class="card divide-y divide-line overflow-hidden">
    {#each list as d (d.seq)}
      <li>
        <button type="button" class="flex w-full items-center gap-3 px-4 py-3 text-left hover:bg-surface-2/60" aria-expanded={open === d.seq} onclick={() => toggle(d)}>
          <Icon name="chevron" class="size-3 text-faint transition-transform {open === d.seq ? 'rotate-90' : ''}" />
          <span class="w-10 text-[13px] font-medium tabular-nums">#{d.seq}</span>
          <span class="min-w-0 flex-1">
            <span class="mono block truncate text-[12.5px]" title={d.image}>{shortImage(d.image)}</span>
            <span class="block text-[12px] text-muted">
              {ago(d.time)}
              {#if d.by} · by {d.by}{/if}
              {#if d.build} · build #{d.build}{/if}
              {#if d.commit} · <span class="mono">{d.commit.slice(0, 7)}</span>{/if}
            </span>
          </span>
          {#if d.current}<span class="rounded-md bg-accent/15 px-1.5 py-0.5 text-[11px] font-semibold text-accent">current</span>{:else if d.failed}<span class="rounded-md bg-bad/10 px-1.5 py-0.5 text-[11px] font-semibold text-bad">failed</span>{/if}
          <span class="text-[12px] text-faint">{d.changes ? `${d.changes.length} ${d.changes.length === 1 ? 'change' : 'changes'}` : 'first deploy'}</span>
        </button>
        {#if open === d.seq}
          <div class="grid gap-4 border-t border-line bg-surface-2/30 px-4 py-3">
            <DeployProblem {id} version={d.job_version} inline />
            <ReleaseNotes {id} seq={d.seq} />
            {#if d.changes}
              <DeployDiff changes={d.changes} commits={commits[d.seq] ?? null} />
              {#if can.deploy(id)}<div><ShareButton class="btn-outline h-7 px-2 text-[12px]" what="the diff of deploy #{d.seq}" body={() => ({ kind: 'deploy', app: id, from: d.seq - 1, to: d.seq })} /></div>{/if}
            {:else}
              <p class="text-[12.5px] text-muted">The first deploy recorded: nothing to compare with.</p>
            {/if}
            {#if current && !d.current}
              <div>
                {#if compare[d.seq]?.error}
                  <p class="text-[12.5px] text-bad">{compare[d.seq].error}</p>
                {:else if compare[d.seq]}
                  <p class="label mb-1.5">Going back to #{d.seq} from #{current.seq} would change</p>
                  <DeployDiff changes={compare[d.seq].changes} commits={compare[d.seq].commits} />
                {:else}
                  <button type="button" class="btn-outline h-7 px-2 text-[12px]" onclick={() => compareWith(d)}><Icon name="layers" class="size-3" />Compare with current</button>
                {/if}
              </div>
            {/if}
            <CommentThread kind="deploy" tid="{id}:{d.seq}" title="Why this deploy" />
          </div>
        {/if}
      </li>
    {/each}
  </ol>
{/if}
