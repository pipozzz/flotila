<script>
  // Project settings: the policy for sessions inside the project's apps
  // and databases (terminals, file copies, proxies, console writes):
  // require a recording, a reason, and in protected environments an
  // approved grant (server/sessiongate.go).
  import Icon from './Icon.svelte'
  import { can } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let { p, save } = $props() // save(terminal, message); {} removes it
  let busy = $state(false)
  const t = $derived(p.terminal ?? {})
  const prot = $derived((p.protected ?? []).map((x) => x.environment))
  const admin = $derived(can.admin(p.name))

  const rows = [
    { key: 'require_recording', label: 'Require terminal recording', on: 'Terminals in this project must be recorded', off: 'Terminals no longer need a recording',
      help: 'Terminals (also flotila exec and interactive runs) and file copies are recorded whenever the central logs run; admins play them on the Security page. With this on, a session that cannot be recorded is refused, and one whose recording fails ends.' },
    { key: 'require_reason', label: 'Require a reason', on: 'Sessions in this project must say why', off: 'Sessions no longer need a reason',
      help: 'Terminals, file copies, proxy tunnels and writes from the SQL console ask why (flotila exec -reason). The reason is kept in the recording, the session event and the audit log.' },
    { key: 'require_approval', label: 'Require approval in protected environments', on: 'Sessions in protected environments need an approval', off: 'Sessions in protected environments no longer need an approval',
      help: 'In a protected environment a session needs a grant first: the user asks with a reason, an admin of the project or the environment’s approvers approve it on the Access page, and the grant lasts 15 minutes to 4 hours for that user and that app or database.' },
  ]

  async function put(next, msg) {
    busy = true
    const out = Object.fromEntries(Object.entries(next).filter(([, v]) => v))
    try { await save(Object.keys(out).some((k) => k !== 'max_minutes') ? out : {}, msg) }
    catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }
  const toggle = (r) => put({ ...t, [r.key]: !t[r.key] }, t[r.key] ? r.off : r.on)
  const setMax = (v) => put({ ...t, max_minutes: +v || undefined }, 'Longest session grant saved')
</script>

<section class="card mt-6 p-5" aria-labelledby="h-term">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="terminal" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-term" class="text-[15px] font-semibold">Terminal sessions</h2>
      <p class="mt-0.5 text-[13px] text-muted">What terminals, file copies, proxies and console writes into this project's apps and databases need.</p>
    </div>
  </div>
  <ul class="mt-4 divide-y divide-line">
    {#each rows as r (r.key)}
      <li class="flex items-start gap-4 py-3">
        <div class="min-w-0 flex-1">
          <p id="term-{r.key}-l" class="text-[13.5px] font-medium text-ink">{r.label}</p>
          <p class="mt-0.5 text-[12.5px] text-muted">{r.help}</p>
          {#if r.key === 'require_approval' && t.require_approval && !prot.length}
            <p class="mt-1 text-[12.5px] text-warn">No environment of this project is protected yet (Safety → Protected environments), so nothing needs an approval.</p>
          {/if}
          {#if r.key === 'require_approval' && t.require_approval}
            <label class="mt-2 flex items-center gap-2 whitespace-nowrap text-[12.5px] text-muted">Longest grant
              <select class="input h-8 w-auto text-[12.5px]" value={t.max_minutes || 240} disabled={busy || !admin} onchange={(e) => setMax(e.currentTarget.value)}>
                {#each [15, 30, 60, 120, 240] as m (m)}<option value={m}>{m < 60 ? `${m} min` : `${m / 60} h`}</option>{/each}
              </select>
            </label>
          {/if}
        </div>
        <button type="button" role="switch" id="term-{r.key}" aria-checked={!!t[r.key]} aria-labelledby="term-{r.key}-l" disabled={busy || !admin} onclick={() => toggle(r)}
          class="relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition-colors disabled:opacity-50 {t[r.key] ? 'bg-accent' : 'bg-line-strong'}">
          <span class="inline-block size-5 rounded-full bg-white shadow transition-transform {t[r.key] ? 'translate-x-[22px]' : 'translate-x-0.5'}"></span>
        </button>
      </li>
    {/each}
  </ul>
</section>
