<script>
  // The app's latest deploy verification (GET /api/apps/{id}/verification):
  // while it runs, each verifying service's rounds; afterwards the result,
  // and for a rollback the version it went back to.
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'

  let { id } = $props()
  let v = $state(null)
  const load = () => api.verification(id).then((x) => (v = x)).catch(() => (v = null))
  $effect(() => {
    load()
    const t = setInterval(() => !document.hidden && load(), 4000)
    return () => clearInterval(t)
  })

  const look = {
    waiting: { tone: 'text-muted', bg: 'bg-surface-2', icon: 'clock', title: 'Waiting for the deployment' },
    verifying: { tone: 'text-accent', bg: 'bg-accent/10', icon: 'rotate', title: 'Verifying' },
    passed: { tone: 'text-ok', bg: 'bg-ok/10', icon: 'check', title: 'Verified' },
    failed: { tone: 'text-bad', bg: 'bg-bad/10', icon: 'alert', title: 'Verification failed' },
    rolled_back: { tone: 'text-bad', bg: 'bg-bad/10', icon: 'rotate', title: 'Failed and rolled back' },
    superseded: { tone: 'text-muted', bg: 'bg-surface-2', icon: 'layers', title: 'Superseded' },
    skipped: { tone: 'text-muted', bg: 'bg-surface-2', icon: 'x', title: 'Not verified' },
  }
  // A service of an older record (no alerts field) makes requests.
  const requests = (s) => s.requests || !s.alerts
  const until = (t) => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  const active = $derived(v && (v.status === 'waiting' || v.status === 'verifying'))
  // Recent results stay visible; old successes fold away.
  const show = $derived(v && (active || v.status === 'failed' || v.status === 'rolled_back' || Date.now() - new Date(v.finished) < 3600e3))
</script>

{#if show}
  {@const l = look[v.status] ?? look.skipped}
  <section class="card mt-6 p-5" aria-labelledby="h-verify" aria-live="polite">
    <div class="flex flex-wrap items-start gap-4">
      <span class="flex size-10 shrink-0 items-center justify-center rounded-xl {l.bg} {l.tone}"><Icon name={l.icon} class="size-5 {v.status === 'verifying' ? 'animate-spin [animation-duration:3s]' : ''}" /></span>
      <div class="min-w-0 flex-1">
        <h2 id="h-verify" class="text-[15px] font-semibold">{l.title} <span class="font-normal text-muted">· version {v.version}</span></h2>
        <p class="mt-0.5 text-[13px] text-muted">
          {#if v.status === 'waiting'}The checks start once the new version is healthy (deployed {ago(v.started)}).
          {:else if v.status === 'verifying'}{#if v.services?.some(requests)}Checking every new instance since {ago(v.since)}.{:else}Watching the app's alerts since {ago(v.since)}.{/if}
          {:else if v.status === 'rolled_back'}{#if v.alert}<span class="chip mr-1 text-bad"><Icon name="bell" class="size-3" />{v.alert}</span>{/if}{v.reason}. The previous config is back as version {v.rolled_back_to}.
          {:else}{v.reason}{#if v.finished}{' '}· {ago(v.finished)}{/if}{/if}
        </p>
      </div>
    </div>
    {#if v.services?.length && v.status !== 'waiting'}
      <ul class="mt-4 grid gap-2 sm:grid-cols-2">
        {#each v.services as s (s.name)}
          <li class="rounded-lg border border-line px-3 py-2 text-[12.5px]">
            <p class="flex flex-wrap items-center gap-2"><span class="font-medium">{s.name}</span>
              {#if requests(s)}
                <span class="chip {s.rounds === 0 ? '' : s.last_ok ? 'text-ok' : 'text-bad'}">{s.rounds === 0 ? 'not checked yet' : s.last_ok ? 'passing' : `failing ${s.failed}×`}</span>
              {/if}
              {#if s.alerts}<span class="chip" title="Alerts about the app that start firing in this window fail the deploy"><Icon name="bell" class="size-3" />alerts {s.alerts}{#if s.alerts_until && v.status === 'verifying'}{' '}· until {until(s.alerts_until)}{/if}</span>{/if}
              {#if requests(s)}<span class="ml-auto text-faint tabular-nums">{s.rounds} rounds{#if s.failed_total}{' '}· {s.failed_total} failed{/if}</span>{/if}</p>
            {#if s.last}<p class="mono mt-1 break-words text-muted">{s.last}</p>{/if}
          </li>
        {/each}
      </ul>
    {/if}
  </section>
{/if}
