<script>
  // A command as shell words (parseCommand in lib/forms.js). One line until
  // the command has more: an <input> would drop its line breaks.
  let { value = $bindable(''), id = undefined, class: cls = '', ...rest } = $props()
  let multi = $state(false)
  $effect(() => { if (value.includes('\n')) multi = true })
  function paste(e) {
    const t = e.clipboardData?.getData('text') ?? ''
    if (!t.trim().includes('\n')) return
    e.preventDefault()
    const { selectionStart: a, selectionEnd: b } = e.target
    value = value.slice(0, a) + t + value.slice(b)
  }
</script>

{#if multi || value.includes('\n')}
  <textarea {id} class="input mono !h-auto min-h-14 py-2 text-[12.5px] leading-relaxed {cls}" rows={Math.min(14, value.split('\n').length + 1)} bind:value spellcheck="false" {...rest}></textarea>
{:else}
  <input {id} class="input mono {cls}" bind:value onpaste={paste} autocomplete="off" {...rest} />
{/if}
