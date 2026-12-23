<script>
  // The apps domain (admin; Edge page and the Setup step): one domain of
  // the cluster under which every web app without a domain gets
  // <name>-<env>-<project>.<apps domain>. One wildcard DNS record points at
  // the edge; the check below looks it up and compares with the edge
  // nodes' public addresses. With edge DNS set up, it can keep the record.
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import Field from './form/Field.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'
  import { loadSystem } from '../lib/system.svelte.js'

  // embedded: inside the Setup page's step (no section heading).
  let { embedded = false, onsaved = undefined } = $props()

  let cur = $state(null)
  let loadError = $state(null)
  let domain = $state('')
  let saving = $state(false)
  let checking = $state(false)
  function fill(v) { cur = v; domain = v.domain ?? '' }
  const load = () => api.appsDomain().then((v) => { fill(v); loadError = null }).catch((e) => (loadError = e))
  load()

  const norm = $derived(domain.trim().toLowerCase().replace(/^\*\./, '').replace(/\.$/, ''))
  const re = /^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/
  const err = $derived(norm && !re.test(norm) ? 'A domain such as apps.example.com.' : '')
  const dirty = $derived(cur && norm !== (cur.domain ?? ''))
  const dns = $derived(cur?.dns)
  const tone = { ok: 'text-ok', unknown: 'text-warn', missing: 'text-bad', elsewhere: 'text-bad' }

  async function save(e, edgeDNS = false) {
    e?.preventDefault()
    if (err) return
    if (!norm && cur.domain && !confirm(`Turn the apps domain off? Apps keep the names they have under ${cur.domain}; new apps need a domain of their own.`)) return
    saving = true
    try {
      await api.putAppsDomain({ domain: norm, ...(edgeDNS ? { edge_dns: true } : {}) })
      toast(edgeDNS ? `Edge DNS keeps *.${norm}` : norm ? `Apps domain: ${norm}` : 'Apps domain off')
      await recheck()
      loadSystem()
      onsaved?.()
    } catch (x) { toast(x.message, 'bad', 6000) } finally { saving = false }
  }
  async function recheck() {
    checking = true
    try { fill(await api.appsDomain()) } catch (x) { loadError = x } finally { checking = false }
  }
</script>

<section class={embedded ? 'mt-3' : 'mt-10'} aria-labelledby={embedded ? undefined : 'h-appsd'} aria-label={embedded ? 'Apps domain' : undefined}>
  {#if !embedded}
    <h2 id="h-appsd" class="text-[18px] font-semibold tracking-tight">Apps domain</h2>
    <p class="mt-1 max-w-2xl text-[13px] text-muted">Every web app without a domain of its own gets <span class="mono">&lt;name&gt;-&lt;env&gt;-&lt;project&gt;.&lt;apps domain&gt;</span>, with a certificate, as soon as it runs. You create one DNS record once; the names belong to the cluster, so no project has to prove them.</p>
  {/if}
  {#if loadError}<ErrorState error={loadError} retry={load} what="the apps domain" compact class="mt-4" />
  {:else if !cur}<Skeleton rows={2} h="h-12" class="mt-4" />{/if}
  {#if cur}
    <form class={embedded ? 'grid max-w-xl gap-4' : 'card mt-4 grid gap-4 p-5'} onsubmit={save} novalidate>
      <Field label="Apps domain" id="appsd-domain" optional error={err} hint={cur.domain && cur.since ? `Set ${ago(cur.since)}${cur.by ? ` by ${cur.by}` : ''}. Empty turns it off; apps keep their names.` : 'A domain you control, e.g. apps.example.com.'}>
        <input id="appsd-domain" class="input mono" bind:value={domain} placeholder="apps.example.com" autocomplete="off" aria-invalid={!!err} />
      </Field>
      {#if cur.domain}
        <div class="rounded-lg border border-line px-3 py-2.5 text-[12.5px]">
          <p class="font-medium">DNS record</p>
          <p class="mt-1 flex flex-wrap items-center gap-x-2 text-muted">
            <span class="mono text-ink">{cur.wildcard}</span><Copy text={cur.wildcard} label="Copy the record name" />
            <span>A → the edge nodes' public addresses{#if dns?.edge_ips?.length} (<span class="mono">{dns.edge_ips.join(', ')}</span>){/if}</span>
          </p>
          {#if dns}
            <p class="mt-1.5 flex items-start gap-1.5 {tone[dns.status] ?? 'text-muted'}" role="status">
              <Icon name={dns.status === 'ok' ? 'check' : 'alert'} class="mt-0.5 size-3.5 shrink-0" />
              <span>{dns.finding}</span>
            </p>
          {/if}
          <p class="mt-1.5 text-faint">An app gets, for example, <span class="mono">{cur.example}</span>.</p>
          <div class="mt-2 flex flex-wrap gap-2">
            <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" disabled={checking} onclick={recheck}><Icon name="rotate" class="size-3.5" />{checking ? 'Checking…' : 'Check DNS'}</button>
            {#if cur.edge_dns?.configured && !cur.edge_dns.wildcard}
              <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" disabled={saving || dirty} onclick={(e) => save(e, true)}><Icon name="globe" class="size-3.5" />Let edge DNS keep {cur.wildcard}</button>
            {:else if cur.edge_dns?.wildcard}
              <span class="inline-flex items-center gap-1 text-ok"><Icon name="check" class="size-3" />Edge DNS keeps the record</span>
            {/if}
          </div>
        </div>
      {/if}
      <div class="flex justify-end"><button class="btn-primary" disabled={saving || !dirty || !!err}>{saving ? 'Saving…' : 'Save'}</button></div>
    </form>
  {/if}
</section>
