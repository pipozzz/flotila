<script>
  import { plural } from '../lib/plural.js'
  // The edge in one place (admin): its nodes, the certificates it serves,
  // what it routes, its settings, and Edge DNS, the unknown-app page and
  // CrowdSec.
  import Icon from '../components/Icon.svelte'
  import HelpLink from '../components/HelpLink.svelte'
  import EdgeGeo from '../components/EdgeGeo.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import ErrorState from '../components/ErrorState.svelte'
  import Field from '../components/form/Field.svelte'
  import Toggle from '../components/form/Toggle.svelte'
  import EdgeDNS from '../components/EdgeDNS.svelte'
  import EdgePages from '../components/EdgePages.svelte'
  import EdgeWAF from '../components/EdgeWAF.svelte'
  import CrowdSec from '../components/CrowdSec.svelte'
  import DomainVerification from '../components/DomainVerification.svelte'
  import AppsDomain from '../components/AppsDomain.svelte'
  import DomainExpiry from '../components/DomainExpiry.svelte'
  import { api } from '../lib/api.js'
  import { href } from '../lib/router.svelte.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  let edge = $state(null)
  let error = $state(null)
  let routes = $state(null)
  let certs = $state(null)
  let certsLoading = $state(false)
  let form = $state({ acme_email: '', trusted_proxies: '', client_ip_headers: '', access_log: false })
  async function load() {
    try {
      edge = await api.edge(); error = null
      form = { acme_email: edge.settings.acme_email, trusted_proxies: edge.settings.trusted_proxies, client_ip_headers: edge.settings.client_ip_headers, access_log: !!edge.settings.access_log }
    } catch (e) { error = e }
    try { routes = await api.edgeRoutes() } catch (e) { error ||= e }
  }
  async function loadCerts(refresh) {
    certsLoading = true
    try { certs = await api.edgeCertificates(refresh) } catch (e) { certs = { certificates: [], error: e.message } } finally { certsLoading = false }
  }
  load()
  loadCerts(false)

  let saving = $state(false)
  const dirty = $derived(edge && (form.acme_email !== edge.settings.acme_email || form.trusted_proxies !== edge.settings.trusted_proxies || form.client_ip_headers !== edge.settings.client_ip_headers || form.access_log !== !!edge.settings.access_log))
  async function save(e) {
    e.preventDefault()
    saving = true
    try {
      edge.settings = await api.putEdgeSettings(form)
      form = { acme_email: edge.settings.acme_email, trusted_proxies: edge.settings.trusted_proxies, client_ip_headers: edge.settings.client_ip_headers, access_log: !!edge.settings.access_log }
      toast('Saved: the edge reloads its configuration')
    } catch (err) { toast(err.message, 'bad') } finally { saving = false }
  }

  let filter = $state('')
  const shownRoutes = $derived((routes?.routes ?? []).filter((r) => !filter || [r.domain + (r.path ?? ''), r.app, r.target, r.project].some((x) => x?.toLowerCase().includes(filter.toLowerCase()))))
  const wafRoutes = $derived((routes?.routes ?? []).filter((r) => r.waf))
  const short = (id) => id?.split('--').slice(1).join('/') || id
  const certTone = { ok: 'bg-ok/10 text-ok', expiring: 'bg-warn/10 text-warn', expired: 'bg-bad/10 text-bad', untrusted: 'bg-warn/10 text-warn', mismatch: 'bg-bad/10 text-bad', missing: 'bg-bad/10 text-bad', pending: 'bg-info/10 text-info' }
  const certLabel = { ok: 'Valid', expiring: 'Expires soon', expired: 'Expired', untrusted: 'Not trusted', mismatch: 'Wrong name', missing: 'No certificate', pending: 'Pending' }
  const certCounts = $derived(Object.entries((certs?.certificates ?? []).reduce((m, c) => ({ ...m, [c.status]: (m[c.status] ?? 0) + 1 }), {})))
  const date = (t) => new Date(t).toLocaleDateString('en', { year: 'numeric', month: 'short', day: 'numeric' })
</script>

<div class="mx-auto max-w-6xl">
  <nav aria-label="Breadcrumb" class="flex items-center gap-1.5 text-[13px] text-muted">
    <a href={href.overview()} class="hover:text-ink">Overview</a><Icon name="chevron" class="size-3 text-faint" /><span class="text-ink">Edge</span>
  </nav>
  <div class="mt-3">
    <div>
      <h1 class="inline text-[26px] font-semibold tracking-tight">Edge</h1>
      <HelpLink class="ml-1" key="page.edge" />
    </div>
    <p class="mt-1 text-[13.5px] text-muted">Caddy on the edge nodes takes the traffic for every domain, gets the TLS certificates and routes to the apps. It keeps working when the control plane is down.</p>
  </div>
  {#if error && edge}<ErrorState {error} retry={load} what="the edge" compact class="mt-4" />{/if}

  {#if edge}
    <dl class="mt-5 grid gap-3 sm:grid-cols-4">
      <div class="card p-4"><dt class="text-[12px] text-muted">Edge nodes</dt><dd class="mt-1 text-[20px] font-semibold">{edge.nodes.filter((n) => n.healthy).length}<span class="text-[14px] font-normal text-faint"> / {edge.nodes.length} healthy</span></dd></div>
      <div class="card p-4"><dt class="text-[12px] text-muted">Image</dt><dd class="mono mt-1 truncate text-[13.5px] font-medium" title={edge.image}>{edge.installed ? (edge.image_version ?? edge.image ?? '—') : 'not installed'}</dd>{#if edge.installed}<dd class="mt-0.5 text-[11.5px] text-faint">job v{edge.job_version} · {edge.status} · https :{edge.https_port}</dd>{/if}</div>
      <div class="card p-4"><dt class="text-[12px] text-muted">Domains</dt><dd class="mt-1 text-[20px] font-semibold">{routes?.routes.length ?? '…'}</dd>{#if routes?.tcp.length}<dd class="mt-0.5 text-[11.5px] text-faint">+ {routes.tcp.length} TCP/UDP ports</dd>{/if}</div>
      <div class="card p-4"><dt class="text-[12px] text-muted">Certificates</dt>
        <dd class="mt-1 flex flex-wrap gap-1">{#if certs === null || certsLoading}<span class="text-[13px] text-faint">checking…</span>{:else if !certCounts.length}<span class="text-[13px] text-faint">—</span>{:else}{#each certCounts as [st, n] (st)}<span class="rounded-md px-1.5 py-0.5 text-[12px] font-semibold {certTone[st]}">{n} {certLabel[st].toLowerCase()}</span>{/each}{/if}</dd></div>
    </dl>
    {#if !edge.installed}
      <p class="card mt-4 border-warn/40 p-4 text-[13px]"><Icon name="alert" class="mr-1 inline size-4 text-warn" />The edge job <code class="mono">flotila-edge</code> is not running in this cluster: domains are not served. <a class="text-accent hover:underline" href="https://flotila.dev/guide/edge" target="_blank" rel="noopener">Edge guide</a></p>
    {/if}

    <!-- Nodes -->
    <section class="card mt-6 overflow-hidden" aria-labelledby="h-en">
      <div class="border-b border-line px-5 py-3.5">
        <h2 id="h-en" class="text-[15px] font-semibold">Nodes</h2>
        <p class="text-[12.5px] text-muted">Nodes with meta <code class="mono">flotila_edge=true</code> run Caddy. Healthy: the node is ready and its https port answers. Add or drain nodes on the <a class="text-accent hover:underline" href={href.cluster()}>Cluster</a> page.</p>
      </div>
      <div class="overflow-x-auto">
        <table class="w-full text-left text-[13px]">
          <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
            <tr><th class="px-5 py-2 font-medium">Node</th><th class="px-3 py-2 font-medium">Address</th><th class="px-3 py-2 font-medium">State</th><th class="px-3 py-2 font-medium">Caddy</th><th class="px-3 py-2 font-medium">Last event</th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each edge.nodes as n (n.id)}
              <tr>
                <td class="px-5 py-2.5 font-medium">{n.name}</td>
                <td class="mono px-3 py-2.5 text-[12.5px] text-muted">{n.address || '—'}{#if n.public_ip}<span class="block text-faint">public {n.public_ip}</span>{/if}</td>
                <td class="px-3 py-2.5">{#if n.healthy}<span class="rounded-md bg-ok/10 px-1.5 py-0.5 text-[12px] font-semibold text-ok">Healthy</span>{:else}<span class="rounded-md bg-bad/10 px-1.5 py-0.5 text-[12px] font-semibold text-bad">{n.reason || 'Unhealthy'}</span>{/if}</td>
                <td class="px-3 py-2.5 text-[12.5px] text-muted">{#if n.alloc}<span class="mono">{n.alloc.slice(0, 8)}</span> · {n.alloc_status}{#if n.started}{' '}· up {ago(n.started).replace(' ago', '')}{/if}{#if n.restarts}{' '}· <span class="text-warn">{n.restarts} restarts</span>{/if}{:else}—{/if}</td>
                <td class="px-3 py-2.5 text-[12.5px] text-muted">{#if n.last_event}{n.last_event} <span class="text-faint">{ago(n.last_event_at)}</span>{:else}—{/if}</td>
              </tr>
            {:else}
              <tr><td colspan="5" class="px-5 py-6 text-center text-muted">No edge nodes. Set node meta <code class="mono">flotila_edge=true</code> (bootstrap.sh does it for the first nodes).</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>

    <!-- Certificates -->
    <section class="card mt-6 overflow-hidden" aria-labelledby="h-ec">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
        <div class="mr-auto min-w-0 flex-1 basis-72">
          <h2 id="h-ec" class="text-[15px] font-semibold">Certificates</h2>
          <p class="text-[12.5px] text-muted">What a browser gets for each domain{certs?.node ? ` from ${certs.node}` : ''}{certs?.checked ? `, checked ${ago(certs.checked)}` : ''}. Caddy gets and renews them by itself; they live in Consul, shared by all edge nodes. Uploaded ones come from a project's Certificates card and do not renew.</p>
        </div>
        <button type="button" class="btn-outline" onclick={() => loadCerts(true)} disabled={certsLoading}><Icon name="rotate" class="size-3.5 {certsLoading ? 'animate-spin' : ''}" />{certsLoading ? 'Checking…' : 'Check again'}</button>
      </div>
      {#if certs?.error}<p class="px-5 py-3 text-[13px] text-warn">{certs.error}</p>{/if}
      <div class="overflow-x-auto">
        <table class="w-full text-left text-[13px]">
          <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
            <tr><th class="px-5 py-2 font-medium">Domain</th><th class="px-3 py-2 font-medium">State</th><th class="px-3 py-2 font-medium">Issuer</th><th class="px-3 py-2 font-medium">Expires</th><th class="px-3 py-2 font-medium">Problem</th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#if certs === null}
              <tr><td colspan="5" class="h-12 animate-pulse"></td></tr>
            {:else}
              {#each certs.certificates as c (c.domain)}
                <tr>
                  <td class="mono px-5 py-2.5 text-[12.5px]">{c.domain}{#if c.source === 'uploaded'}{' '}<span class="rounded bg-accent/10 px-1.5 py-0.5 font-sans text-[11px] text-accent" title="Uploaded certificate {c.certificate_id}: not renewed by the edge">uploaded</span>{:else if c.source}{' '}<span class="rounded bg-surface-2 px-1.5 py-0.5 font-sans text-[11px] text-faint">ACME</span>{/if}</td>
                  <td class="px-3 py-2.5"><span class="whitespace-nowrap rounded-md px-1.5 py-0.5 text-[12px] font-semibold {certTone[c.status]}">{certLabel[c.status] ?? c.status}</span></td>
                  <td class="px-3 py-2.5 text-[12.5px] text-muted">{c.issuer || '—'}</td>
                  <td class="whitespace-nowrap px-3 py-2.5 text-[12.5px] {c.days_left < 14 && c.not_after ? 'text-warn' : 'text-muted'}">{#if c.not_after}{date(c.not_after)} <span class="text-faint">({c.days_left} d)</span>{:else}—{/if}</td>
                  <td class="max-w-md px-3 py-2.5 text-[12px] text-muted">
                    {#if c.acme_error}<span class="text-bad">{c.acme_error}</span> <span class="text-faint">{ago(c.acme_error_at)}</span>{:else if c.error}{c.error}{/if}
                  </td>
                </tr>
              {:else}
                <tr><td colspan="5" class="px-5 py-6 text-center text-muted">{certs.error ? 'Nothing checked.' : 'No domains yet.'}</td></tr>
              {/each}
            {/if}
          </tbody>
        </table>
      </div>
    </section>

    <!-- Routes -->
    <section class="card mt-6 overflow-hidden" aria-labelledby="h-er">
      <div class="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3.5">
        <div class="mr-auto min-w-0 flex-1 basis-72">
          <h2 id="h-er" class="text-[15px] font-semibold">Routes</h2>
          <p class="text-[12.5px] text-muted">Every domain the edge serves and where it goes. Set them on the services of an app.</p>
        </div>
        <input class="input h-9 w-56" type="search" placeholder="Filter domains, apps…" bind:value={filter} aria-label="Filter routes" />
      </div>
      <div class="overflow-x-auto">
        <table class="w-full text-left text-[13px]">
          <thead class="bg-surface-2 text-[11.5px] uppercase tracking-wide text-faint">
            <tr><th class="px-5 py-2 font-medium">Domain</th><th class="px-3 py-2 font-medium">Goes to</th><th class="px-3 py-2 font-medium">Rules</th><th class="px-3 py-2 text-right font-medium">Instances</th></tr>
          </thead>
          <tbody class="divide-y divide-line">
            {#each shownRoutes as r, i (r.domain + r.kind + i)}
              <tr>
                <td class="mono px-5 py-2.5 text-[12.5px]"><a class="hover:text-accent" href="https://{r.domain}{r.path ?? ''}" target="_blank" rel="noopener">{r.domain}{#if r.path}<span class="text-accent">{r.path}</span>{/if}</a>
                  {#if r.strip_prefix}<span class="ml-1 rounded bg-surface-2 px-1 font-sans text-[11px] text-muted" title="The prefix is removed before the request reaches the service">strip</span>{/if}
                  {#if r.conflict}<span class="ml-1 rounded bg-bad/10 px-1 font-sans text-[11px] font-semibold text-bad" title="Another app or redirect claims this domain{r.path ? ' and path' : ''}">conflict</span>{/if}</td>
                <td class="px-3 py-2.5 text-[12.5px]">
                  {#if r.kind === 'app'}<a class="mono hover:text-accent" href={href.app(r.app)}>{short(r.app)}</a> <span class="text-faint">· {r.service}:{r.port}</span>
                  {:else if r.kind === 'redirect'}<span class="text-muted">redirect →</span> <span class="mono">{r.target}</span> <span class="text-faint">({short(r.app)})</span>
                  {:else}<span class="text-muted">status page</span> <a class="mono hover:text-accent" href={href.statusPage(r.target)}>{r.target}</a>{/if}
                </td>
                <td class="px-3 py-2.5">
                  <div class="flex flex-wrap gap-1 text-[11.5px]">
                    {#if r.maintenance}<span class="rounded bg-warn/10 px-1.5 py-0.5 font-medium text-warn">maintenance</span>{/if}
                    {#if r.allow_ips}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted" title="IP allowlist">{r.allow_ips} IP rule{r.allow_ips === 1 ? '' : 's'}</span>{/if}
                    {#if r.sign_in}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted">sign-in</span>{/if}
                    {#if r.basic_auth_users}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted">basic auth</span>{/if}
                    {#if r.error_pages}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted">{r.error_pages} error page{r.error_pages === 1 ? '' : 's'}</span>{/if}
                    {#if r.rate_limit}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted" title="Requests per client IP{r.rate_limited_1h > 0 ? `; ${r.rate_limited_1h} answered 429 in the last hour (the app's own 429s included)` : r.rate_limited_1h === -1 ? '; the edge metrics are not available' : '; none limited in the last hour'}">{r.rate_limit}{#if r.rate_limited_1h > 0}<span class="ml-1 text-warn">· {r.rate_limited_1h} limited</span>{/if}</span>{/if}
                    {#if r.waf}<span class="rounded px-1.5 py-0.5 {r.waf.startsWith('block') ? 'bg-ok/10 text-ok' : 'bg-surface-2 text-muted'}" title="Web application firewall: {r.waf.startsWith('block') ? 'blocks' : 'only logs'} what the OWASP Core Rule Set matches (paranoia level {r.waf.split('/')[1]})">WAF {r.waf.split('/')[0]}</span>{/if}
                    {#if r.headers}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted" title="Response headers the edge sets or removes{r.security_headers ? ', the security preset included' : ''}">{plural(r.headers, 'header')}{#if r.security_headers}<span class="ml-1 text-ok">· security</span>{/if}</span>{/if}
                    {#if r.limits}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted" title="Limits at the edge: {[r.limits.max_body && `body up to ${r.limits.max_body}`, r.limits.dial_timeout && `connect ${r.limits.dial_timeout}`, r.limits.read_timeout && `read ${r.limits.read_timeout}`, r.limits.write_timeout && `write ${r.limits.write_timeout}`].filter(Boolean).join(', ')}">{r.limits.max_body ? `body ≤ ${r.limits.max_body}` : 'timeouts'}{r.limits.max_body && (r.limits.dial_timeout || r.limits.read_timeout || r.limits.write_timeout) ? ' + timeouts' : ''}</span>{/if}
                    {#if r.cache}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted" title="HTTP cache at the edge: default TTL {r.cache.ttl || '5m'}{r.cache.exclude?.length ? `, never ${r.cache.exclude.join(', ')}` : ''}">cache {r.cache.ttl || '5m'}</span>{/if}
                    {#if r.geo}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted" title="Countries at the edge: {r.geo.startsWith('allow') ? 'only' : 'all but'} {r.geo.split(' ').slice(1).join(', ')}; others get 403">{r.geo.startsWith('allow') ? 'only' : 'not'} {r.geo.split(' ').slice(1).join(' ')}</span>{/if}
                    {#if r.client_auth}<span class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 {r.client_auth === 'require' ? 'bg-ok/10 text-ok' : 'bg-warn/10 text-warn'}" title="Client certificates (mutual TLS): {r.client_auth === 'require' ? 'required' : 'verified when sent; the app checks X-Client-Cert-Subject'}, from {r.client_cas} CA{r.client_cas === 1 ? '' : 's'}"><Icon name="lock" class="size-3" />mTLS {r.client_auth === 'require' ? 'required' : 'optional'}</span>{/if}
                    {#if r.cors?.length}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted" title="CORS at the edge for: {r.cors.join(', ')}">CORS {r.cors.length === 1 ? r.cors[0] : `${r.cors.length} origins`}</span>{/if}
                    {#if r.redirects?.length || r.rewrites?.length}<span class="rounded bg-surface-2 px-1.5 py-0.5 text-muted" title={[...(r.redirects ?? []).map((x) => `${x.from} → ${x.to} (${x.code || 301})`), ...(r.rewrites ?? []).map((x) => `${x.from} ⇢ ${x.to} (rewrite)`)].join('\n')}>{[r.redirects?.length ? `${plural(r.redirects.length, 'redirect')}` : '', r.rewrites?.length ? `${plural(r.rewrites.length, 'rewrite')}` : ''].filter(Boolean).join(' · ')}</span>{/if}
                    {#if r.wildcard}<span class="mono rounded bg-info/10 px-1.5 py-0.5 text-info" title="Served with the wildcard certificate">{r.wildcard}</span>{/if}
                  </div>
                </td>
                <td class="px-3 py-2.5 text-right text-[12.5px]">{#if r.kind === 'status'}<span class="text-faint">control plane</span>{:else}<span class={r.running < r.count ? 'text-warn' : 'text-muted'}>{r.running}/{r.count}</span>{/if}</td>
              </tr>
            {:else}
              <tr><td colspan="4" class="px-5 py-6 text-center text-muted">{routes === null ? (error ? 'Routes not loaded.' : 'Loading…') : filter ? 'Nothing matches.' : 'No domains yet: add one to a web service of an app.'}</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
      {#if routes?.tcp.length}
        <div class="border-t border-line px-5 py-3">
          <p class="text-[12.5px] font-medium">TCP and UDP ports <span class="font-normal text-muted">(on every edge node)</span></p>
          <ul class="mt-1.5 grid gap-1 text-[12.5px]">
            {#each routes.tcp as t (`${t.protocol}:${t.port}:${t.app}`)}
              <li><span class="mr-1 rounded bg-surface-3 px-1 text-[10.5px] font-semibold uppercase text-muted">{t.protocol ?? 'tcp'}</span><span class="mono font-medium">:{t.port}</span> → <a class="mono hover:text-accent" href={href.app(t.app)}>{short(t.app)}</a> <span class="text-faint">· {t.service}{t.extra_port ? `--${t.extra_port}` : ''}:{t.target_port}{t.allow_ips ? ` · ${t.allow_ips} IP rules` : ''}</span> <span class={t.running < t.count ? 'text-warn' : 'text-muted'}>{t.running}/{t.count}</span></li>
            {/each}
          </ul>
        </div>
      {/if}
    </section>

    <!-- Settings -->
    <form class="card mt-6 p-5" onsubmit={save} aria-labelledby="h-es" novalidate>
      <h2 id="h-es" class="text-[15px] font-semibold">Settings</h2>
      <p class="mt-0.5 text-[12.5px] text-muted">Stored in the edge's variable <code class="mono">nomad/jobs/flotila-edge</code>; a change makes the edge reload. DNS providers and their credentials are set there by hand (<a class="text-accent hover:underline" href="https://flotila.dev/guide/edge" target="_blank" rel="noopener">guide</a>).</p>
      <dl class="mt-4 grid gap-x-6 gap-y-2 text-[12.5px] sm:grid-cols-2">
        <div><dt class="text-muted">Certificate authority</dt><dd>{edge.settings.acme_ca ? edge.settings.acme_ca : "Let's Encrypt (default)"}{#if edge.settings.acme_staging}<span class="ml-1 rounded bg-warn/10 px-1 text-[11px] font-semibold text-warn">staging: browsers do not trust it</span>{/if}</dd></div>
        <div><dt class="text-muted">DNS challenge</dt><dd>{edge.settings.dns_provider || 'none (HTTP challenge)'}{#if edge.settings.dns_zones.length}<span class="mono text-faint"> · {edge.settings.dns_zones.join(', ')}</span>{/if}</dd></div>
        <div><dt class="text-muted">Wildcard certificates</dt><dd class="mono">{edge.settings.wildcards.join(', ') || '—'}</dd></div>
        <div><dt class="text-muted">Credentials</dt><dd class="mono">{edge.settings.secrets.join(', ') || '—'}{#if edge.settings.custom_storage}<span class="font-sans text-faint"> · custom certificate storage</span>{/if}</dd></div>
      </dl>
      <div class="mt-5 grid gap-4 sm:grid-cols-3">
        <Field label="ACME email" id="es-email" optional hint="Let's Encrypt writes here about expiring certificates.">
          <input id="es-email" class="input" type="email" bind:value={form.acme_email} placeholder="ops@example.com" autocomplete="off" />
        </Field>
        <Field label="Trusted proxies" id="es-tp" optional hint="CIDR ranges of a CDN or load balancer in front, or private_ranges: their X-Forwarded-For gives the client IP.">
          <input id="es-tp" class="input mono" bind:value={form.trusted_proxies} placeholder="173.245.48.0/20 private_ranges" autocomplete="off" />
        </Field>
        <Field label="Client IP headers" id="es-hd" optional hint="Read in this order (default X-Forwarded-For).">
          <input id="es-hd" class="input mono" bind:value={form.client_ip_headers} placeholder="CF-Connecting-IP X-Forwarded-For" autocomplete="off" />
        </Field>
      </div>
      <div class="mt-4 flex items-start gap-3 rounded-lg border border-line px-3 py-2.5">
        <Toggle id="es-al" bind:checked={form.access_log} label="Access log" />
        <p class="text-[12.5px] text-muted"><span class="font-medium text-ink">Access log</span> — every site writes a line per request into central logs, which the apps' Traffic tab counts.{#if edge.settings.crowdsec}{' '}CrowdSec already writes it.{/if}</p>
      </div>
      <div class="mt-3 flex justify-end"><button class="btn-primary" disabled={saving || !dirty}>{saving ? 'Saving…' : 'Save'}</button></div>
    </form>
  {:else if error}
    <ErrorState {error} retry={load} what="the edge" class="mt-6" />
  {:else}
    <Skeleton kind="cards" rows={4} h="h-24" cols="sm:grid-cols-2 lg:grid-cols-4" class="mt-6" /><Skeleton rows={3} class="mt-4" />
  {/if}

  <AppsDomain />
  <DomainExpiry />
  <DomainVerification />
  <EdgeDNS />
  {#if wafRoutes.length}<EdgeWAF domains={wafRoutes} />{/if}
  <EdgePages />
  {#if edge}<EdgeGeo geo={edge.geo} onsaved={load} />{/if}
  <CrowdSec />
</div>
