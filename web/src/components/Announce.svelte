<script>
  // A polite live region (#758) that reads out a status line when it
  // changes, never the first value (a page opening says nothing): build
  // and rollout progress for screen readers. Always in the DOM, so the
  // change is announced.
  let { text = '' } = $props()
  let said = $state('')
  let seen = null
  $effect(() => {
    const t = text ?? ''
    if (seen !== null && t && t !== seen) said = t
    seen = t
  })
</script>

<p class="sr-only" aria-live="polite" aria-atomic="true">{said}</p>
