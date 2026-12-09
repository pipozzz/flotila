<script>
  import { toasts } from '../lib/toast.svelte.js'
  import Icon from './Icon.svelte'
</script>

<div class="pointer-events-none fixed inset-x-0 bottom-4 z-[60] flex flex-col items-center gap-2 px-4" aria-live="polite">
  {#each toasts.list as t (t.id)}
    <div class="animate-rise pointer-events-auto flex max-w-md items-center gap-2.5 rounded-xl border border-line bg-surface px-3.5 py-2.5 text-[13px] shadow-pop">
      <span class={t.tone === 'bad' ? 'text-bad' : 'text-ok'}><Icon name={t.tone === 'bad' ? 'alert' : 'check'} /></span>
      {t.message}
    </div>
  {/each}
</div>
