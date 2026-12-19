<script>
  // Project settings: require terminal recording. Terminals (exec,
  // interactive runs) are recorded whenever the central logs run; with
  // this on, a terminal that cannot be recorded is refused.
  import Icon from './Icon.svelte'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { p, save } = $props() // save(terminal, message); {} removes it
  let busy = $state(false)
  const on = $derived(!!p.terminal?.require_recording)
  async function toggle() {
    busy = true
    try { await save(on ? {} : { require_recording: true }, on ? 'Terminals no longer need a recording' : 'Terminals in this project must be recorded') }
    catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
</script>

<section class="card mt-6 p-5" aria-labelledby="h-term">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="terminal" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-term" class="text-[15px] font-semibold">Require terminal recording</h2>
      <p class="mt-0.5 text-[13px] text-muted">Terminals into this project's apps and databases (also <code class="mono">flotila exec</code> and interactive runs) are recorded whenever the central logs run; admins play them on the Security page. With this on, a terminal that cannot be recorded is refused, and one whose recording fails ends.</p>
    </div>
    <button type="button" role="switch" id="term-req" aria-checked={on} aria-label="Require terminal recording" disabled={busy || !can.admin(p.name)} onclick={toggle}
      class="relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors disabled:opacity-50 {on ? 'bg-accent' : 'bg-line-strong'}">
      <span class="inline-block size-5 rounded-full bg-white shadow transition-transform {on ? 'translate-x-[22px]' : 'translate-x-0.5'}"></span>
    </button>
  </div>
</section>
