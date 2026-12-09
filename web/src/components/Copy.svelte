<script>
  import Icon from './Icon.svelte'
  let { text, label = 'Copy' } = $props()
  let done = $state(false)
  async function copy() {
    try { await navigator.clipboard.writeText(text); done = true; setTimeout(() => (done = false), 1500) } catch {}
  }
</script>
<button type="button" onclick={copy} class="btn-ghost h-7 px-2" aria-label={label} title={label}>
  <Icon name={done ? 'check' : 'copy'} class="size-3.5 {done ? 'text-ok' : ''}" />
</button>
