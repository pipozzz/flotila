<script>
  // References in a value that would not resolve (#648), with the message
  // the save would give. lines: the value is KEY=value lines (a service's
  // env), each value checked on its own.
  import { refProblems } from '../lib/refs.js'
  let { value = '', refs = null, self = '', where = 'env', lines = false, id = undefined } = $props()
  const problems = $derived.by(() => {
    if (!lines) return refProblems(value, refs, { self, where })
    return (value ?? '').split('\n').flatMap((l) => {
      const i = l.indexOf('=')
      return i > 0 ? refProblems(l.slice(i + 1), refs, { self, where }) : []
    })
  })
</script>

{#if problems.length}
  <ul {id} class="mt-1 grid gap-0.5 text-[12px] text-warn" aria-live="polite">
    {#each problems as p, i (i)}<li class="flex gap-1.5"><span aria-hidden="true">⚠</span><span class="mono break-all">{p}</span></li>{/each}
  </ul>
{/if}
