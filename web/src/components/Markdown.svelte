<script>
  // Markdown text (postmortems) as Svelte elements: no HTML from the text
  // ever reaches the page (lib/markdown.js).
  import { blocks } from '../lib/markdown.js'
  import { headingSlug } from '../lib/runbooks.js'
  // anchors: a prefix for headings' ids (<prefix><slug>, notes: runbook
  // links); onanchor(slug): a button beside each heading (copy its reference).
  let { text = '', class: cls = '', anchors = '', onanchor = null } = $props()
  const bs = $derived(blocks(text))
  const slugOf = (b) => headingSlug(b.inl.map((x) => x.v).join(''))
</script>

{#snippet inl(parts)}{#each parts as x, i (i)}{#if x.t === 'b'}<strong>{x.v}</strong>{:else if x.t === 'i'}<em>{x.v}</em>{:else if x.t === 'code'}<code class="mono rounded bg-surface-2 px-1 text-[0.92em]">{x.v}</code>{:else if x.t === 'a'}<a class="text-accent hover:underline" href={x.href} target="_blank" rel="noopener noreferrer">{x.v}</a>{:else}{x.v}{/if}{/each}{/snippet}

<div class="space-y-2 text-[13.5px] leading-relaxed {cls}">
  {#each bs as b, i (i)}
    {#if b.type === 'h'}
      {@const slug = anchors ? slugOf(b) : ''}
      <p id={slug ? anchors + slug : undefined} class="scroll-mt-24 font-semibold {b.level <= 2 ? 'text-[15px]' : 'text-[14px]'}">{@render inl(b.inl)}{#if slug && onanchor}<button type="button" class="ml-1.5 rounded px-1 align-baseline text-[12px] font-normal text-faint hover:text-accent" title="Copy the runbook reference notes#{slug}" onclick={() => onanchor(slug)}>#<span class="sr-only"> copy the runbook reference of this heading</span></button>{/if}</p>
    {:else if b.type === 'ul'}
      <ul class="ml-5 list-disc space-y-0.5">{#each b.items as it, j (j)}<li>{@render inl(it)}</li>{/each}</ul>
    {:else if b.type === 'ol'}
      <ol class="ml-5 list-decimal space-y-0.5">{#each b.items as it, j (j)}<li>{@render inl(it)}</li>{/each}</ol>
    {:else if b.type === 'code'}
      <pre class="mono overflow-x-auto rounded-lg bg-surface-2 px-3 py-2 text-[12.5px]">{b.text}</pre>
    {:else}
      <p>{@render inl(b.inl)}</p>
    {/if}
  {/each}
</div>
