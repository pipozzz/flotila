<script>
  // An app's security checklist (GET /api/apps/{id}/security, #678): a
  // score, then the checks of the image and of each service with what was
  // found and how to fix it. Where a fix is safe as is (no-new-privileges,
  // the security headers preset) Fix sends its patch as an ordinary
  // PATCH, so approvals, freezes and policies apply as to any change.
  // Keys whose values the app printed (masked in its output, #723) are
  // listed under "Output prints no secrets"; a deployer dismisses them
  // once the app no longer prints them.
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { can, refresh } from '../lib/data.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { ago } from '../lib/format.js'
  import { statusIcon, statusTone, gradeTone, mergePatch } from '../lib/security.js'

  let { id, project, onchange } = $props()
  let r = $state(null)
  let error = $state(null)
  let busy = $state('')

  const load = () => api.appSecurity(id).then((x) => { r = x; error = null }).catch((e) => (error = e))
  $effect(() => { id; load() })

  const groups = $derived(r ? [{ name: 'App and image', key: '', checks: r.checks }, ...r.services.map((s) => ({ name: s.service, key: s.service, checks: s.checks }))] : [])
  const fixable = $derived(groups.flatMap((g) => g.checks.filter((c) => c.patch && c.status !== 'pass').map((c) => ({ ...c, svc: g.key }))))

  async function dismiss() {
    busy = 'leaks'
    try {
      await api.dismissSecretLeaks(id)
      toast('Dismissed: a new leak is reported again')
      await load()
    } catch (x) { toast(x.message, 'bad') } finally { busy = '' }
  }

  async function apply(list, key) {
    busy = key
    const patch = {}
    for (const c of list) mergePatch(patch, c.patch)
    try {
      await api.patchApp(id, patch)
      toast(`${list.map((c) => c.title + (c.svc ? ` (${c.svc})` : '')).join(', ')}: fixed, deploying`)
      await Promise.all([load(), refresh()])
      onchange?.()
    } catch (x) { toast(x.message, x.held ? 'ok' : 'bad', 8000) } finally { busy = '' }
  }
</script>

<section class="card mb-4 p-4" aria-labelledby="h-appsec">
  {#if error}<ErrorState {error} retry={load} what="the security checklist" compact={!!r} class="mb-3" />{/if}
  {#if !r}
    {#if !error}<Skeleton rows={3} />{/if}
  {:else}
    <div class="flex flex-wrap items-start gap-3">
      <span class="flex size-12 shrink-0 flex-col items-center justify-center rounded-xl {gradeTone(r.grade)}" title="Security score {r.score} of 100">
        <span class="text-[18px] font-semibold leading-none">{r.grade}</span>
        <span class="mt-0.5 text-[10.5px] tabular-nums">{r.score}</span>
      </span>
      <div class="min-w-0 flex-1">
        <h2 id="h-appsec" class="text-[15px] font-semibold">Security checklist</h2>
        <p class="mt-0.5 text-[12.5px] text-muted">{r.pass} passed, {r.warn} to improve, {r.fail} failed. A pass counts fully, a warning half. Fixes that are safe as is apply in one click as an ordinary change (approvals, freezes and policies apply).</p>
      </div>
      {#if fixable.length > 1 && can.deploy(project)}
        <button type="button" class="btn-outline h-8 shrink-0 px-2.5 text-[12.5px]" disabled={!!busy} onclick={() => apply(fixable, '*')}><Icon name="shieldCheck" class="size-3.5" />{busy === '*' ? 'Fixing…' : `Fix all ${fixable.length}`}</button>
      {/if}
    </div>
    {#each groups as g (g.key)}
      <h3 class="mt-4 text-[12px] font-medium uppercase tracking-wide text-faint">{g.key ? `Service ${g.name}` : g.name}</h3>
      <ul class="mt-1.5 divide-y divide-line rounded-lg border border-line">
        {#each g.checks as c (c.id)}
          <li class="flex flex-wrap items-start gap-2.5 px-3 py-2">
            <Icon name={statusIcon[c.status]} class="mt-0.5 size-4 shrink-0 {statusTone[c.status]}" />
            <div class="min-w-0 flex-1 text-[13px]">
              <p><span class="font-medium">{c.title}</span><span class="sr-only">: {c.status}</span>{#if c.detail}<span class="text-muted"> · {c.detail}</span>{/if}</p>
              {#if c.status !== 'pass' && c.fix}<p class="mt-0.5 text-[12px] text-faint">{c.fix}</p>{/if}
              {#if c.id === 'secret_output' && r.secret_leaks?.length}
                <ul class="mt-1.5 flex flex-wrap gap-1.5" aria-label="Keys the app printed">
                  {#each r.secret_leaks as l (l.key)}
                    <li class="rounded-md border border-line px-2 py-0.5 text-[12px]" title="First seen {new Date(l.first_seen).toLocaleString()}, on {l.days} {l.days === 1 ? 'day' : 'days'}">
                      <span class="mono font-medium">••••{l.key}</span><span class="text-faint"> · {l.source} · {ago(l.last_seen)}</span>
                    </li>
                  {/each}
                </ul>
              {/if}
            </div>
            {#if c.id === 'secret_output' && r.secret_leaks?.length && can.deploy(project)}
              <button type="button" class="btn-outline h-7 shrink-0 px-2 text-[12px]" disabled={!!busy} onclick={dismiss}>{busy === 'leaks' ? 'Dismissing…' : 'Dismiss'}</button>
            {/if}
            {#if c.patch && c.status !== 'pass' && can.deploy(project)}
              <button type="button" class="btn-outline h-7 shrink-0 px-2 text-[12px]" disabled={!!busy} onclick={() => apply([{ ...c, svc: g.key }], g.key + '/' + c.id)}
                aria-label="Fix {c.title}{g.key ? ` for ${g.key}` : ''}">{busy === g.key + '/' + c.id ? 'Fixing…' : 'Fix'}</button>
            {/if}
          </li>
        {/each}
      </ul>
    {/each}
  {/if}
</section>
