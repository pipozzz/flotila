<script>
  import { plural } from '../lib/plural.js'
  // Project settings: the project's apps by security score (GET
  // /api/projects/{p}/security, #678), lowest first, with what fails;
  // each app links to its checklist on the Security tab.
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { gradeTone } from '../lib/security.js'

  let { project, environments = [] } = $props()
  let env = $state('')
  let r = $state(null)
  let error = $state('')
  const load = () => api.projectSecurity(project, env).then((x) => { r = x; error = '' }).catch((e) => { error = e; r = null })
  $effect(() => { project; env; load() })
</script>

<section class="card mt-6 p-5" aria-labelledby="h-psec">
  <div class="flex flex-wrap items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="shieldCheck" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-psec" class="text-[15px] font-semibold">Security score</h2>
      <p class="mt-0.5 text-[13px] text-muted">How hardened each app is: non-root, a read-only root filesystem, no-new-privileges, dropped capabilities, no secrets in plain config files, HTTPS with security headers, a pinned or signed and scanned image. The lowest scores come first; an app's Security tab lists its checks with one-click fixes where they are safe.</p>
    </div>
    {#if environments.length > 1}
      <label class="grid gap-1 text-[12px] text-muted" for="psec-env">Environment
        <select id="psec-env" class="input h-9 w-40" bind:value={env}>
          <option value="">All</option>
          {#each environments as e (e)}<option value={e}>{e}</option>{/each}
        </select>
      </label>
    {/if}
  </div>
  {#if error}
    <ErrorState {error} retry={() => load()} compact class="mt-3" />
  {:else if r === null}
    <div class="mt-4 h-16 animate-pulse rounded-lg bg-surface-2"></div>
  {:else if !r.apps.length}
    <p class="mt-4 text-[13px] text-muted">No apps here yet.</p>
  {:else}
    <p class="mt-4 text-[13px]">Average <strong class="tabular-nums">{r.score}</strong> of 100 (<span class="rounded px-1.5 py-0.5 text-[12px] font-semibold {gradeTone(r.grade)}">{r.grade}</span>) over {plural(r.apps.length, 'app')}.</p>
    <div class="mt-3 overflow-x-auto rounded-lg border border-line">
      <table class="w-full text-[13px]">
        <thead class="bg-surface-2 text-left text-[12px] text-muted">
          <tr>
            <th scope="col" class="px-3 py-2 font-medium">App</th>
            <th scope="col" class="px-3 py-2 font-medium">Score</th>
            <th scope="col" class="px-3 py-2 font-medium">Checks</th>
            <th scope="col" class="px-3 py-2 font-medium">Failing</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-line">
          {#each r.apps as a (a.app)}
            <tr class="align-top">
              <td class="px-3 py-2"><a class="mono text-accent hover:underline" href={href.app(a.app, 'security')}>{a.environment}/{a.name}</a></td>
              <td class="px-3 py-2 whitespace-nowrap"><span class="rounded px-1.5 py-0.5 text-[12px] font-semibold {gradeTone(a.grade)}">{a.grade}</span> <span class="tabular-nums">{a.score}</span></td>
              <td class="px-3 py-2 whitespace-nowrap text-[12.5px] text-muted"><span class="text-ok">{a.pass} pass</span> · <span class="text-warn">{a.warn} warn</span> · <span class={a.fail ? 'text-bad' : ''}>{a.fail} fail</span>{#if a.fixes}<span class="text-faint"> · {a.fixes} one-click</span>{/if}</td>
              <td class="px-3 py-2 text-[12.5px]">{#if a.failing.length}{a.failing.join('; ')}{:else}<span class="text-faint">none</span>{/if}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>
