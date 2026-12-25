<script>
  import { toasts, dismiss } from '../lib/toast.svelte.js'
  import Icon from './Icon.svelte'
</script>

<!-- A live region that is always there (screen readers announce what is
     added to it); a failure is an alert, read out at once. -->
<div class="pointer-events-none fixed inset-x-0 bottom-4 z-[60] flex flex-col items-center gap-2 px-4" role="status" aria-live="polite" aria-label="Notifications">
  {#each toasts.list as t (t.id)}
    <div class="animate-rise pointer-events-auto flex max-w-md items-center gap-2.5 rounded-xl border border-line bg-surface px-3.5 py-2.5 text-[13px] shadow-pop" role={t.tone === 'bad' ? 'alert' : undefined}>
      <span class={t.tone === 'bad' ? 'text-bad' : 'text-ok'}><Icon name={t.tone === 'bad' ? 'alert' : 'check'} /></span>
      {#if t.tone === 'bad'}<span class="sr-only">Error:</span>{/if}
      {t.message}
      {#if t.action}
        <button type="button" class="ml-1 shrink-0 rounded-md px-2 py-0.5 text-[12.5px] font-medium text-accent hover:bg-surface-2 focus-visible:outline-2 focus-visible:outline-accent" onclick={() => { dismiss(t.id); t.action.run() }}>{t.action.label}</button>
      {/if}
    </div>
  {/each}
</div>
