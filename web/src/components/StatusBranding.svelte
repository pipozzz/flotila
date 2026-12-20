<script>
  // A status page's branding: logo and favicon (upload or https URL),
  // accent, theme, header links, footer; with a live preview of the
  // public page's header. Values are checked again by the server.
  import Icon from './Icon.svelte'
  import Field from './form/Field.svelte'
  import { brandImageMax, brandTypes, brandThemes } from '../lib/uptime.js'

  // value: { logo, favicon: { mode: none|upload|url, url, data, hash, type, size }, accent, theme, links: [{label,url}], footer }
  // srcs: hash → data URL of images uploaded in this session (the preview).
  let { value = $bindable(), title, base, srcs = {} } = $props()

  let imgErr = $state({ logo: '', favicon: '' })
  function pick(kind, ev) {
    const file = ev.currentTarget.files?.[0]
    ev.currentTarget.value = ''
    if (!file) return
    if (!brandTypes.includes(file.type)) { imgErr[kind] = 'PNG, JPEG, WebP or SVG.'; return }
    const r = new FileReader()
    r.onload = () => {
      const data = String(r.result)
      if (data.length - data.indexOf(',') - 1 > brandImageMax) { imgErr[kind] = `At most ${Math.round(brandImageMax * 3 / 4 / 1024)} KiB.`; return }
      imgErr[kind] = ''
      value[kind] = { mode: 'upload', url: value[kind].url, data, hash: '', type: file.type, size: file.size }
    }
    r.readAsDataURL(file)
  }
  function srcOf(kind) {
    const im = value[kind]
    if (im.mode === 'url') return /^https:\/\/./.test(im.url) ? im.url : ''
    if (im.mode === 'upload') return im.data || srcs[im.hash] || (im.hash ? `${base}/${kind}?v=${im.hash}` : '')
    return ''
  }
  const accentOK = $derived(!value.accent || /^#[0-9a-fA-F]{6}$/.test(value.accent))
  const accent = $derived(accentOK && value.accent ? value.accent : '#0969da')
  const linkErr = (l) => (!l.label.trim() ? 'A label.' : !/^(https:\/\/.+|mailto:.+@.+)$/.test(l.url.trim()) ? 'An https:// or mailto: URL.' : '')
  const prefersDark = (typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches)
  const dark = $derived(value.theme === 'dark' || (value.theme === 'auto' && prefersDark))
  const logoSrc = $derived(srcOf('logo'))
  const favSrc = $derived(srcOf('favicon'))
  let broken = $state('')
</script>

{#snippet image(kind, label, hint)}
  {@const im = value[kind]}
  <div>
    <p class="mb-1.5 text-[13px] font-medium">{label} <span class="font-normal text-faint">optional</span></p>
    <div class="flex flex-wrap items-center gap-2">
      <select class="input w-36" aria-label="{label} source" bind:value={im.mode}>
        <option value="none">None</option><option value="upload">Upload</option><option value="url">URL</option>
      </select>
      {#if im.mode === 'upload'}
        <label class="btn-outline h-9 cursor-pointer text-[12.5px]"><Icon name="upload" class="size-3.5" />{im.data || im.hash ? 'Replace' : 'Choose file'}
          <input type="file" accept={brandTypes.join(',')} class="sr-only" onchange={(e) => pick(kind, e)} /></label>
        {#if im.data || im.hash}<span class="text-[12px] text-faint">{im.type?.replace('image/', '').replace('+xml', '').toUpperCase()} · {(im.size / 1024).toFixed(1)} KiB{im.data ? ' · not saved yet' : ''}</span>{/if}
      {:else if im.mode === 'url'}
        <input class="input mono min-w-56 flex-1" aria-label="{label} URL" bind:value={im.url} placeholder="https://cdn.example.com/{kind}.png" autocomplete="off" />
      {/if}
    </div>
    {#if imgErr[kind]}<p class="mt-1.5 text-[12px] text-bad">{imgErr[kind]}</p>
    {:else if im.mode === 'url' && im.url && !/^https:\/\/./.test(im.url)}<p class="mt-1.5 text-[12px] text-bad">An https:// URL.</p>
    {:else}<p class="mt-1.5 text-[12px] leading-snug text-faint">{hint}</p>{/if}
  </div>
{/snippet}

<div class="grid gap-5">
  <!-- Live preview of the page's header, as the public page draws it. -->
  <div class="overflow-hidden rounded-xl border border-line" aria-label="Preview of the page header" role="img">
    <div class="px-5 pb-4 pt-4" style="background:{dark ? '#0d1117' : '#f6f7f9'};color:{dark ? '#e6edf3' : '#1f2328'}">
      <div class="mb-2 flex items-center gap-2 text-[11px]" style="color:{dark ? '#9198a1' : '#57606a'}">
        {#if favSrc}<img src={favSrc} alt="" class="size-4 rounded-sm object-contain" />{:else}<span class="size-4 rounded-sm" style="background:{dark ? '#30363d' : '#d8dee4'}"></span>{/if}
        <span class="truncate">{title || 'Status'} status</span>
      </div>
      {#if logoSrc || value.links.length}
        <div class="flex flex-wrap items-center justify-between gap-3 pb-3" style="border-bottom:3px solid {accent}">
          {#if logoSrc && broken !== logoSrc}<img src={logoSrc} alt="Logo" class="block max-h-10 w-auto max-w-56" onerror={() => (broken = logoSrc)} />{:else}<span></span>{/if}
          <span class="flex flex-wrap gap-4 text-[13.5px] font-medium">
            {#each value.links as l, i (i)}<span style="color:{accent}">{l.label || 'Link'}</span>{/each}
          </span>
        </div>
      {/if}
      <p class="mt-3 text-[20px] font-semibold">{title || 'Status'}</p>
      <div class="mt-2 rounded-lg px-4 py-2.5 text-[13px] font-semibold text-white" style="background:{dark ? '#3fb950' : '#1a7f37'}">All systems operational</div>
      {#if value.footer.trim()}<p class="mt-3 whitespace-pre-line text-center text-[11.5px]" style="color:{dark ? '#9198a1' : '#57606a'}">{value.footer}</p>{/if}
    </div>
  </div>

  <div class="grid gap-4 sm:grid-cols-2">
    {@render image('logo', 'Logo', 'Shown above the title, at most 40 px high. PNG, JPEG, WebP or SVG up to 36 KiB, or an https URL.')}
    {@render image('favicon', 'Favicon', 'The browser tab icon. Same formats and size.')}
  </div>
  <div class="grid gap-4 sm:grid-cols-2">
    <Field label="Accent color" id="b-accent" optional error={accentOK ? '' : 'A color as #rrggbb.'} hint="Header line, links and the subscribe button.">
      <div class="flex items-center gap-2">
        <input type="color" class="h-9 w-12 cursor-pointer rounded-lg border border-line bg-surface p-1" aria-label="Pick the accent color" value={accent} oninput={(e) => (value.accent = e.currentTarget.value)} />
        <input id="b-accent" class="input mono w-32" bind:value={value.accent} placeholder="#0969da" maxlength="7" autocomplete="off" aria-invalid={!accentOK} />
        {#if value.accent}<button type="button" class="btn-ghost h-8 px-2 text-[12px]" onclick={() => (value.accent = '')}>Default</button>{/if}
      </div>
    </Field>
    <Field label="Theme" id="b-theme" hint="Auto follows the visitor's system setting.">
      <select id="b-theme" class="input w-40" bind:value={value.theme}>
        {#each brandThemes as t (t)}<option value={t}>{t[0].toUpperCase() + t.slice(1)}</option>{/each}
      </select>
    </Field>
  </div>
  <div>
    <p class="mb-1.5 text-[13px] font-medium">Header links <span class="font-normal text-faint">· up to 5, https or mailto</span></p>
    <ul class="grid gap-2">
      {#each value.links as l, i (i)}
        {@const err = (l.label || l.url) ? linkErr(l) : ''}
        <li class="flex flex-wrap items-center gap-2">
          <input class="input w-40" aria-label="Link {i + 1} label" bind:value={l.label} maxlength="40" placeholder="Support" />
          <input class="input mono min-w-56 flex-1" aria-label="Link {i + 1} URL" bind:value={l.url} placeholder="https://example.com/support or mailto:help@example.com" autocomplete="off" aria-invalid={!!err} />
          <button type="button" class="btn-ghost size-8 px-0" aria-label="Remove link {i + 1}" onclick={() => value.links.splice(i, 1)}><Icon name="x" class="size-3.5" /></button>
          {#if err}<p class="w-full text-[12px] text-bad">{err}</p>{/if}
        </li>
      {/each}
    </ul>
    {#if value.links.length < 5}<button type="button" class="btn-ghost mt-1 h-8 px-2 text-[12.5px]" onclick={() => value.links.push({ label: '', url: '' })}><Icon name="plus" class="size-3.5" />Add link</button>{/if}
  </div>
  <Field label="Footer" id="b-footer" optional hint="Plain text, up to 200 characters.">
    <input id="b-footer" class="input" bind:value={value.footer} maxlength="200" placeholder="© Acme Inc. · Questions: help@example.com" />
  </Field>
</div>
