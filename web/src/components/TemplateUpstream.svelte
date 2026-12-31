<script>
  // The project behind a template, as its registry describes it: links,
  // stars, license, latest release, and a warning when it is archived.
  import Icon from './Icon.svelte'
  import { stars, repoHost } from '../lib/templates.svelte.js'
  let { u, class: cls = '' } = $props()
</script>

<div class={cls}>
  <div class="flex flex-wrap items-center gap-1.5">
    {#if u.repo}
      <a class="chip hover:border-accent/50" href={u.repo} target="_blank" rel="noreferrer">
        <Icon name="code" class="size-3" />{repoHost(u.repo)}{#if u.stars}<span class="inline-flex items-center gap-0.5 text-muted"><Icon name="star" class="size-3" /><span class="sr-only">stars: </span>{stars(u.stars)}</span>{/if}
      </a>
    {/if}
    {#if u.site}<a class="chip hover:border-accent/50" href={u.site} target="_blank" rel="noreferrer"><Icon name="external" class="size-3" />Website</a>{/if}
    {#if u.license}<span class="chip" title="License">{u.license}</span>{/if}
    {#if u.release}<span class="chip max-w-64" title="Latest release{u.released ? `, ${u.released}` : ''}"><span class="truncate">Latest {u.release}{u.released ? ` · ${u.released}` : ''}</span></span>{/if}
  </div>
  {#if u.archived}
    <p class="mt-2 max-w-2xl rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-[13px]">Its authors archived this project{u.active ? ` (last activity ${u.active})` : ''}: it gets no more fixes, security ones included.</p>
  {/if}
</div>
