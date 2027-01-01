<script>
  // The line on top of every page of the public demo (lib/demo.js): what
  // it is, an empty cluster to walk the first run on, and the way to a
  // real one. Links that lead nowhere from the demo say so instead.
  import Icon from './Icon.svelte'
  import { sampleLink } from '../lib/demo.js'
  import { session } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  const fresh = new URLSearchParams(location.search).has('fresh')
  function click(e) {
    const a = e.target.closest?.('a[href]')
    const why = a && !e.defaultPrevented ? sampleLink(a.getAttribute('href'), location.href) : ''
    if (!why) return
    e.preventDefault()
    toast(why, 'info')
  }
</script>

<svelte:window onclick={click} />

<div role="note" aria-label="About this demo" class="border-b border-info/30 bg-info/10 px-4 py-2 text-[13px] sm:px-6 lg:px-10">
  <div class="mx-auto flex max-w-[1400px] flex-wrap items-center gap-x-4 gap-y-1">
    <p class="flex min-w-0 flex-1 basis-72 items-start gap-2">
      <span class="mt-0.5 text-info"><Icon name="info" class="size-4" /></span>
      <span>
        <b class="font-semibold">{fresh ? 'Demo of an empty cluster.' : 'Live demo with sample data.'}</b>
        {' '}<span class="text-muted">{fresh && !session.me ? 'Sign in with any token of 8 or more characters. ' : 'Change anything you like. '}It all happens in your browser, and a reload starts over.</span>
      </span>
    </p>
    <p class="flex flex-wrap items-center gap-x-4">
      <a href={fresh ? './' : './?fresh'} class="text-accent hover:underline">{fresh ? 'Back to the sample cluster' : 'Start from an empty cluster'}</a>
      <a href="https://flotila.dev/guide/install" class="font-medium text-accent hover:underline">Install flotila</a>
    </p>
  </div>
</div>
