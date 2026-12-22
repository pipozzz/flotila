<script>
  // How an autoscaling group's DigitalOcean droplets are made: region,
  // sizes (tried in order), image, VPC, extra tags and SSH keys, picked from
  // what the account's team offers (opts: GET /api/clouds/{name}/options).
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import { doTagError } from '../lib/autoscaling.js'

  let {
    opts, err = () => '',
    region = $bindable(''), sizes = $bindable([]), image = $bindable(''), vpc = $bindable(''),
    tags = $bindable([]), sshKeys = $bindable([]),
  } = $props()

  const sizeOf = (s) => opts.sizes.find((x) => x.slug === s)
  // Sizes offered in the region (and unavailable ones only if already chosen).
  const sizesHere = $derived(opts.sizes.filter((s) => (s.available && s.regions.includes(region)) || sizes.includes(s.slug)))
  const imagesHere = $derived(opts.images.filter((i) => !i.regions.length || i.regions.includes(region)))
  const vpcOK = (v) => v.region === region
  const isID = (v) => /^[0-9]+$/.test(v)
  function toggleSize(s) { sizes = sizes.includes(s) ? sizes.filter((x) => x !== s) : [...sizes, s] }
  function toggleIn(list, v) { return list.includes(v) ? list.filter((x) => x !== v) : [...list, v] }
  const usd = (v) => (v ? `$${v.toFixed(2)}` : '—')

  // A new region keeps only the sizes offered there, and a VPC there.
  $effect(() => {
    const here = sizes.filter((s) => sizeOf(s)?.regions.includes(region))
    if (here.length !== sizes.length) sizes = here
    if (vpc && !opts.vpcs.some((v) => v.id === vpc && vpcOK(v))) vpc = ''
    if (!vpc) { const v = opts.vpcs.filter(vpcOK); if (v.length === 1) vpc = v[0].id }
  })

  // A tag that is not in the team yet (DigitalOcean creates it).
  let newTag = $state('')
  let tagErr = $state('')
  function addTag() {
    const t = newTag.trim()
    if (!t) return
    tagErr = doTagError(t)
    if (tagErr) return
    if (tags.length >= 10) { tagErr = 'At most 10 tags.'; return }
    if (!tags.includes(t)) tags = [...tags, t]
    newTag = ''
  }
  const tagChoices = $derived([...new Set([...opts.tags, ...tags])].sort())
</script>

<div class="mt-5 grid gap-5 sm:grid-cols-2">
  <Field label="Region" id="do-region" error={err('region')}>
    <select id="do-region" class="input" bind:value={region} aria-invalid={!!err('region')}>
      {#if !opts.regions.some((r) => r.slug === region)}<option value={region} disabled>{region || 'Pick a region'}</option>{/if}
      {#each opts.regions as r (r.slug)}<option value={r.slug} disabled={!r.available}>{r.slug} · {r.name}{r.available ? '' : ' (no new droplets)'}</option>{/each}
    </select>
  </Field>
</div>

<fieldset class="mt-6">
  <legend class="text-[13.5px] font-medium">Sizes</legend>
  <p class="mt-0.5 text-[12.5px] text-muted">Tried in the order you pick them, when one is out of capacity. Prices per month.</p>
  {#if err('sizes')}<p role="alert" class="mt-1.5 text-[12.5px] text-bad">{err('sizes')}</p>{/if}
  <div class="mt-3 max-h-80 overflow-auto rounded-lg border border-line">
    <table class="w-full text-[13px]">
      <thead class="sticky top-0 bg-surface text-left text-[11px] uppercase tracking-wide text-faint">
        <tr class="border-b border-line"><th class="w-12 px-3 py-2"><span class="sr-only">Order</span></th><th class="px-3 py-2">Size</th><th class="px-3 py-2 text-right">vCPU</th><th class="px-3 py-2 text-right">Memory</th><th class="hidden px-3 py-2 text-right sm:table-cell">Disk</th><th class="hidden px-3 py-2 sm:table-cell">Kind</th><th class="px-3 py-2 text-right">Month</th></tr>
      </thead>
      <tbody class="divide-y divide-line">
        {#each sizesHere as s (s.slug)}
          {@const i = sizes.indexOf(s.slug)}
          <tr class={i >= 0 ? 'bg-accent/[.05]' : 'hover:bg-surface-2/60'}>
            <td class="px-3 py-2">
              <input type="checkbox" class="peer sr-only" id="ds-{s.slug}" checked={i >= 0} onchange={() => toggleSize(s.slug)} />
              <label for="ds-{s.slug}" class="flex size-5 cursor-pointer items-center justify-center rounded-full border text-[11px] font-semibold peer-focus-visible:ring-2 peer-focus-visible:ring-accent {i >= 0 ? 'border-accent bg-accent text-accent-ink' : 'border-line-strong'}"><span class="sr-only">{s.slug}</span>{i >= 0 ? i + 1 : ''}</label>
            </td>
            <td class="mono max-w-[14rem] truncate px-3 py-2 font-medium" title={s.slug}><label for="ds-{s.slug}" class="cursor-pointer">{s.slug}</label>{#if !s.available}<span class="ml-1.5 text-[11px] font-normal text-warn">unavailable</span>{/if}</td>
            <td class="px-3 py-2 text-right tabular-nums">{s.vcpus}</td>
            <td class="px-3 py-2 text-right tabular-nums">{s.memory} GB</td>
            <td class="hidden px-3 py-2 text-right tabular-nums sm:table-cell">{s.disk} GB</td>
            <td class="hidden px-3 py-2 text-muted sm:table-cell">{s.description}</td>
            <td class="px-3 py-2 text-right tabular-nums text-muted">{usd(s.price_monthly)}</td>
          </tr>
        {:else}
          <tr><td colspan="7" class="px-3 py-4 text-center text-[12.5px] text-faint">{region ? `No sizes offered in ${region}.` : 'Pick a region first.'}</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
</fieldset>

<div class="mt-6 grid gap-5 sm:grid-cols-2">
  <Field label="Image" id="do-image" error={err('image')} hint="A distribution, or a snapshot ID kept from an earlier setup.">
    <select id="do-image" class="input" bind:value={image} aria-invalid={!!err('image')}>
      {#if isID(image)}<option value={image}>snapshot {image}</option>{/if}
      {#if image && !isID(image) && !imagesHere.some((i) => i.slug === image)}<option value={image} disabled>{image} (not in {region})</option>{/if}
      {#each imagesHere as im (im.slug)}<option value={im.slug}>{im.distribution} {im.name}</option>{/each}
    </select>
  </Field>
  <Field label="VPC" id="do-vpc" error={err('vpc')} hint="The private network the cluster is on; it must be in {region || 'the region'}.">
    <select id="do-vpc" class="input" bind:value={vpc} aria-invalid={!!err('vpc')}>
      <option value="" disabled>{opts.vpcs.length ? 'Pick a VPC' : 'No VPCs in this team'}</option>
      {#each opts.vpcs as v (v.id)}<option value={v.id} disabled={!vpcOK(v)}>{v.name} · {v.ip_range}{vpcOK(v) ? '' : ` (in ${v.region})`}</option>{/each}
    </select>
  </Field>
</div>

<div class="mt-6 grid gap-5 sm:grid-cols-2">
  <fieldset>
    <legend class="text-[13.5px] font-medium">More tags <span class="font-normal text-faint">optional</span></legend>
    <p class="mt-0.5 text-[12.5px] text-muted">E.g. the tag a cloud firewall applies to. flotila always adds <span class="mono">flotila-autoscaling</span> and <span class="mono">flotila-group:&lt;name&gt;</span>, and only ever deletes droplets with both.</p>
    <div class="mt-2.5 flex flex-wrap gap-2">
      {#each tagChoices as t (t)}
        {@const on = tags.includes(t)}
        <label class="inline-flex max-w-full cursor-pointer items-center gap-1.5 rounded-full border px-3 py-1 text-[12.5px] has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-accent {on ? 'border-accent bg-accent/10 text-ink' : 'border-line text-muted hover:border-line-strong'}" title={t}>
          <input type="checkbox" class="sr-only" checked={on} onchange={() => (tags = toggleIn(tags, t))} />
          {#if on}<Icon name="check" class="size-3 shrink-0 text-accent" />{/if}<span class="mono truncate">{t}</span>
        </label>
      {/each}
    </div>
    <div class="mt-2.5 flex gap-2">
      <input class="input mono h-8 min-w-0 flex-1 text-[12.5px]" placeholder="new-tag" aria-label="New tag" aria-invalid={!!tagErr} bind:value={newTag}
        onkeydown={(e) => { if (e.key === 'Enter') { e.preventDefault(); addTag() } }} oninput={() => (tagErr = '')} spellcheck="false" autocomplete="off" />
      <button type="button" class="btn-ghost h-8 px-3 text-[12.5px]" onclick={addTag} disabled={!newTag.trim()}><Icon name="plus" class="size-3.5" />Add tag</button>
    </div>
    {#if tagErr}<p role="alert" class="mt-1.5 text-[12px] text-bad">{tagErr}</p>{/if}
  </fieldset>
  <fieldset>
    <legend class="text-[13.5px] font-medium">SSH keys <span class="font-normal text-faint">optional</span></legend>
    <p class="mt-0.5 text-[12.5px] text-muted">For logging in to debug; without one DigitalOcean mails a root password.</p>
    <div class="mt-2.5 flex flex-wrap gap-2">
      {#each opts.ssh_keys as k (k.id)}
        {@const on = sshKeys.includes(k.id) || sshKeys.includes(k.fingerprint)}
        <label class="inline-flex cursor-pointer items-center gap-1.5 rounded-full border px-3 py-1 text-[12.5px] has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-accent {on ? 'border-accent bg-accent/10 text-ink' : 'border-line text-muted hover:border-line-strong'}" title={k.fingerprint}>
          <input type="checkbox" class="sr-only" checked={on} onchange={() => (sshKeys = on ? sshKeys.filter((x) => x !== k.id && x !== k.fingerprint) : [...sshKeys, k.id])} />
          {#if on}<Icon name="check" class="size-3 text-accent" />{/if}{k.name}
        </label>
      {:else}
        <span class="text-[12.5px] text-faint">None in this team.</span>
      {/each}
    </div>
  </fieldset>
</div>
