<script>
  // Account → Desktop notifications (#800): the opt-in (the user's
  // preferences, GET/PUT /api/me/prefs "desktop") and this browser's
  // permission, asked only from the switch's click. lib/desktopnotify*.js
  // shows them while a flotila tab is open.
  import Icon from './Icon.svelte'
  import { desktop, requestPermission, savePrefs, testNotification } from '../lib/desktopnotify.svelte.js'
  import { KINDS } from '../lib/desktopnotify.js'
  import { pins } from '../lib/pins.svelte.js'
  import { toast } from '../lib/toast.svelte.js'

  let saving = $state(false)
  const enabled = $derived(!!desktop.prefs?.enabled)
  const off = $derived(desktop.prefs?.off ?? [])

  // save stores the opt-in; el: the checkbox clicked, put back to the
  // stored state when the save fails (its checked is not bound).
  async function save(next, msg, el) {
    saving = true
    try {
      const r = await savePrefs(next)
      if (r?.version !== undefined) pins.version = r.version // the record moved: pins and views save against it
      if (msg) toast(msg)
    } catch (e) {
      if (el) el.checked = !el.checked
      toast(e.message, 'bad')
    } finally { saving = false }
  }

  async function toggle(ev) {
    const el = ev.currentTarget // gone from the event after the first await
    if (!el.checked) return save({ enabled: false, off }, 'Desktop notifications off', el)
    // The click is the gesture the browser wants before it asks.
    const perm = desktop.permission === 'granted' ? 'granted' : await requestPermission()
    if (perm !== 'granted') {
      el.checked = false
      toast(perm === 'denied' ? 'The browser blocks notifications for this site: allow them in its site settings'
        : perm === 'unsupported' ? 'This browser cannot show notifications' : 'Notifications were not allowed: turn the switch on again to be asked', 'bad')
      return
    }
    await save({ enabled: true, off }, 'Desktop notifications on', el)
  }

  const setKind = (ev, key) => { const el = ev.currentTarget; save({ enabled, off: el.checked ? off.filter((k) => k !== key) : [...off, key] }, '', el) }

  async function allowHere() {
    const perm = await requestPermission()
    if (perm === 'granted') toast('Notifications allowed in this browser')
    else if (perm === 'denied') toast('The browser blocks notifications for this site', 'bad')
  }

  function test() {
    if (!testNotification()) toast('The browser did not show it: check its notification settings', 'bad')
  }
</script>

<section class="card mt-6 p-6" aria-labelledby="h-desktop">
  <h2 id="h-desktop" class="text-[15px] font-semibold">Desktop notifications</h2>
  <p class="mt-1 text-[13px] text-muted">A notification on this computer when something you started ends, so you can switch tabs while it runs. Shown only while a flotila tab is open (no push service); clicking one opens the app.</p>

  {#if !pins.available}
    <p class="mt-3 text-[13px] text-muted">Desktop notifications need a user account.</p>
  {:else}
    <label class="mt-4 flex items-center gap-3 text-[13px] font-medium">
      <input type="checkbox" class="size-4 accent-[var(--accent)]" checked={enabled}
        disabled={saving || desktop.permission === 'unsupported' || !desktop.prefs} onchange={toggle} aria-describedby="desktop-state" />
      Show desktop notifications
    </label>
    <p id="desktop-state" class="mt-1.5 flex items-start gap-1.5 text-[12.5px] {desktop.permission === 'denied' || desktop.permission === 'unsupported' ? 'text-warn' : 'text-muted'}">
      {#if desktop.permission === 'unsupported'}
        <Icon name="alert" class="mt-px size-3.5 shrink-0" />This browser cannot show notifications.
      {:else if desktop.permission === 'denied'}
        <Icon name="alert" class="mt-px size-3.5 shrink-0" />Blocked for this site in this browser: allow notifications in the browser's site settings, then reload.
      {:else if enabled && desktop.permission === 'default'}
        On for your account, not yet allowed in this browser.
        <button type="button" class="ml-1 underline" onclick={allowHere}>Allow here</button>
      {:else if enabled}
        On for your account and allowed in this browser.
      {:else}
        Off. Turning it on asks the browser for permission.
      {/if}
    </p>

    <fieldset class="mt-4" disabled={!enabled || saving}>
      <legend class="text-[13px] font-medium">Tell me when</legend>
      <div class="mt-2 grid gap-2 sm:grid-cols-2">
        {#each KINDS as k (k.key)}
          <label class="flex items-start gap-2 text-[13px] {enabled ? '' : 'text-muted'}">
            <input type="checkbox" class="mt-0.5 size-4 accent-[var(--accent)]" checked={!off.includes(k.key)} onchange={(e) => setKind(e, k.key)} />
            <span><span class="font-medium">{k.label}</span><span class="block text-[12.5px] text-muted">{k.hint}</span></span>
          </label>
        {/each}
      </div>
    </fieldset>
    <p class="mt-3 text-[12.5px] text-muted">For one deploy only, use <span class="font-medium">Notify me when done</span> on the app's deploy progress.</p>
    {#if enabled && desktop.permission === 'granted'}
      <div class="mt-4"><button type="button" class="btn-outline" onclick={test}>Send a test notification</button></div>
    {/if}
  {/if}
</section>
