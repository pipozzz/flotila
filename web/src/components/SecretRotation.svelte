<script>
  // Project settings → Env: scheduled rotation of generated secrets (#863).
  // A project's secrets.auto_rotate rules give env keys of its apps a new
  // generated value every few days through the same gated rotation a
  // person sends (approvals, freezes, policies). Below the rules: each key
  // a rule covers with its next rotation, what holds it or why it is
  // skipped. Key names and times only, never values.
  import ErrorState from './ErrorState.svelte'
  import HelpLink from './HelpLink.svelte'
  import Icon from './Icon.svelte'
  import TagInput from './form/TagInput.svelte'
  import { api } from '../lib/api.js'
  import { can } from '../lib/data.svelte.js'
  import { href } from '../lib/router.svelte.js'
  import { toast } from '../lib/toast.svelte.js'
  import { plural } from '../lib/plural.js'
  import { follow } from '../lib/follow.svelte.js'

  let { p, save } = $props() // save(secrets, message): the whole secrets policy
  const formats = ['', 'hex', 'HEX', 'alnum', 'digits', 'base64', 'base64url', 'uuid']
  let rules = $state([])
  let busy = $state(false)
  let prev = $state(null)
  let err = $state(null)
  const editable = $derived(can.admin(p.name))
  const envs = $derived(p.environments.filter((e) => !e.startsWith('pr-') && !e.startsWith('br-')))
  follow(() => p.secrets?.auto_rotate ?? [], (list) => {
    rules = list.map((r) => ({ patterns: [...(r.patterns ?? [])], every_days: r.every_days, environments: [...(r.environments ?? [])], format: r.format ?? '' }))
  })
  const load = () => api.secretRotations(p.name).then((r) => { prev = r; err = null }).catch((x) => { err = x })
  follow(() => [p.name, p.secrets], load)
  const patErr = (v) => (/^[A-Za-z0-9_*?]{1,64}$/.test(v) ? '' : 'letters, digits, _, * and ?')
  const fmtErr = (f) => !f || /^(hex|HEX|alnum|digits|base64|base64url|uuid)(:\d{1,4})?$/.test(f)
  const add = () => { rules = [...rules, { patterns: [], every_days: 30, environments: [], format: '' }] }
  const remove = (i) => { rules = rules.filter((_, j) => j !== i) }
  const toggleEnv = (r, e) => { r.environments = r.environments.includes(e) ? r.environments.filter((x) => x !== e) : [...r.environments, e] }

  async function submit(e) {
    e.preventDefault()
    for (const [i, r] of rules.entries()) {
      const n = Number(r.every_days)
      if (!(Number.isInteger(n) && n >= 1 && n <= 365)) { toast(`Rule ${i + 1}: every 1-365 days`, 'bad'); return }
      if (!fmtErr(r.format)) { toast(`Rule ${i + 1}: format is an alphabet, optionally :length`, 'bad'); return }
    }
    const auto = rules.map((r) => ({ every_days: Number(r.every_days), ...(r.patterns.length ? { patterns: r.patterns } : {}),
      ...(r.environments.length ? { environments: r.environments } : {}), ...(r.format ? { format: r.format } : {}) }))
    const base = p.secrets ?? {}
    const keep = { ...(base.max_age_days ? { max_age_days: base.max_age_days } : {}), ...(base.patterns?.length ? { patterns: base.patterns } : {}) }
    busy = true
    try {
      await save({ ...keep, ...(auto.length ? { auto_rotate: auto } : {}) }, auto.length ? `${plural(auto.length, 'rotation rule')} saved` : 'Scheduled rotation off')
    } catch (x) { toast(x.message, 'bad', 6000) } finally { busy = false }
  }

  const when = (t) => {
    const d = Math.ceil((Date.parse(t) - Date.now()) / 864e5)
    return d <= 0 ? 'due now' : d === 1 ? 'tomorrow' : `in ${d} days`
  }
  const items = $derived(prev?.items ?? [])
  const stateOf = (it) => it.skip ? { text: 'skipped', tone: 'text-faint', title: it.skip }
    : it.status === 'pending_approval' ? { text: 'waits for approval', tone: 'text-warn', title: it.reason }
      : it.status === 'held' ? { text: 'held', tone: 'text-warn', title: it.reason }
        : it.status === 'failed' ? { text: 'failing', tone: 'text-bad', title: it.reason }
          : { text: when(it.next), tone: it.due ? 'text-accent' : 'text-muted', title: 'Next rotation ' + new Date(it.next).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' }) }
</script>

<form class="card mt-6 p-5" onsubmit={submit} novalidate aria-labelledby="h-autorot">
  <div class="flex items-start gap-4">
    <span class="flex size-10 shrink-0 items-center justify-center rounded-xl bg-accent/10 text-accent"><Icon name="rotate" class="size-5" /></span>
    <div class="min-w-0 flex-1">
      <h2 id="h-autorot" class="text-[15px] font-semibold">Scheduled rotation<HelpLink class="ml-1" key="project.secretRotation" /></h2>
      <p class="mt-0.5 text-[13px] text-muted">Env keys of this project's apps get a new generated value of the same shape once they have not changed for a rule's days: the same rotation as the ⟲ button, so protected environments ask for an approval and freezes hold it. References, sealed and external secrets and a provider's credentials are skipped. Values are never shown.</p>
    </div>
  </div>

  {#if rules.length}
    <ul class="mt-4 grid gap-3">
      {#each rules as r, i (i)}
        <li class="rounded-lg border border-line p-3">
          <div class="grid gap-3 sm:grid-cols-[1fr_7rem_9rem]">
            <div class="grid gap-1 text-[12px] text-muted">
              <label for="rot-pat-{i}">Key patterns <span class="text-faint">(empty: the secret patterns)</span></label>
              <TagInput id="rot-pat-{i}" bind:values={r.patterns} mono lower={false} max={20} placeholder="SESSION_* *_SIGNING_KEY" validate={patErr} />
            </div>
            <label class="grid gap-1 text-[12px] text-muted" for="rot-days-{i}">Every (days)
              <input id="rot-days-{i}" type="number" min="1" max="365" class="input h-9" bind:value={r.every_days} disabled={!editable} />
            </label>
            <label class="grid gap-1 text-[12px] text-muted" for="rot-fmt-{i}">Format
              <select id="rot-fmt-{i}" class="input h-9" bind:value={r.format} disabled={!editable}>
                {#each formats as f (f)}<option value={f}>{f || 'same shape'}</option>{/each}
                {#if r.format && !formats.includes(r.format)}<option value={r.format}>{r.format}</option>{/if}
              </select>
            </label>
          </div>
          <div class="mt-2 flex flex-wrap items-center gap-1.5 text-[12px] text-muted">
            <span>Environments:</span>
            {#each envs as e (e)}
              <button type="button" class="chip !text-[11.5px] {r.environments.includes(e) ? 'border-accent/50 bg-accent/10 text-accent' : ''}" aria-pressed={r.environments.includes(e)} disabled={!editable} onclick={() => toggleEnv(r, e)}>{e}</button>
            {/each}
            <span class="text-faint">{r.environments.length ? '' : '(none picked: all)'}</span>
            {#if editable}<button type="button" class="ml-auto text-faint hover:text-bad" aria-label="Remove rule {i + 1}" onclick={() => remove(i)}><Icon name="x" class="size-3.5" /></button>{/if}
          </div>
        </li>
      {/each}
    </ul>
  {:else}
    <p class="mt-4 text-[12.5px] text-faint">No rule: secrets rotate only by hand.</p>
  {/if}
  {#if editable}
    <div class="mt-4 flex items-center justify-between gap-2">
      <button type="button" class="btn-outline h-8 px-3 text-[12.5px]" disabled={rules.length >= 10} onclick={add}><Icon name="plus" class="size-3.5" />Add rule</button>
      <button class="btn-primary" disabled={busy}>{busy ? 'Saving…' : 'Save'}</button>
    </div>
  {/if}

  {#if err}<ErrorState error={err} retry={load} what="the rotation schedule" compact class="mt-3" />{/if}
  {#if prev?.rules?.length}
    <div class="mt-4 border-t border-line pt-3">
      <p class="text-[12.5px] text-muted">{plural(items.length, 'key')} covered{prev.counts?.due ? ` · ${prev.counts.due} due` : ''}{prev.counts?.skipped ? ` · ${prev.counts.skipped} skipped` : ''}{prev.counts?.failed ? ` · ${prev.counts.failed} failing` : ''}</p>
      {#if items.length}
        <div class="mt-2 overflow-x-auto">
          <table class="w-full text-left text-[12.5px]">
            <thead class="text-[11.5px] text-faint"><tr><th class="py-1 pr-3 font-medium">App</th><th class="py-1 pr-3 font-medium">Key</th><th class="py-1 pr-3 font-medium">Every</th><th class="py-1 font-medium">Next</th></tr></thead>
            <tbody>
              {#each items as it (it.app + '/' + it.key)}
                {@const s = stateOf(it)}
                <tr class="border-t border-line">
                  <td class="py-1.5 pr-3"><a class="mono text-accent hover:underline" href={href.app(it.app)}>{it.environment}/{it.name}</a></td>
                  <td class="mono py-1.5 pr-3">{it.key}</td>
                  <td class="py-1.5 pr-3 text-muted">{it.every_days}d</td>
                  <td class="py-1.5 {s.tone}" title={s.title}>{s.text}{#if it.skip}<span class="block text-[11.5px] text-faint">{it.skip}</span>{/if}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </div>
  {/if}
</form>
