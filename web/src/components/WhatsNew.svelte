<script>
  // What's new (#795): the changelog's releases since the user last looked,
  // opened once after an upgrade (lib/whatsnew.svelte.js) or from the
  // command palette and the System page. Breaking / action needed first and
  // marked; the rest of each release as Markdown (never HTML).
  import Modal from './Modal.svelte'
  import Markdown from './Markdown.svelte'
  import Skeleton from './Skeleton.svelte'
  import ErrorState from './ErrorState.svelte'
  import { whatsNew, closeWhatsNew, showWhatsNew } from '../lib/whatsnew.svelte.js'

  const d = $derived(whatsNew.data)
  const rels = $derived(d?.releases ?? [])
  const title = $derived(rels.length > 1 ? `What's new since ${d?.since}` : rels.length ? `What's new in ${rels[0].version}` : "What's new")
  const isBreaking = (s) => /^breaking/i.test(s.title)
  const nothing = (s) => /^-?\s*none\b/i.test(s.body.trim())

  let was = false
  $effect(() => {
    if (whatsNew.open) was = true
    else if (was) { was = false; closeWhatsNew() }
  })
</script>

<Modal bind:open={whatsNew.open} {title} xl>
  {#if whatsNew.loading}
    <Skeleton rows={4} />
  {:else if whatsNew.error}
    <ErrorState error={whatsNew.error} retry={() => showWhatsNew(d?.since)} what="the release notes" />
  {:else if !rels.length}
    <p class="text-[13.5px]">No release notes for {d?.version ?? 'this release'} (a development build).</p>
  {:else}
    <div class="max-h-[60vh] space-y-6 overflow-y-auto pr-1 text-ink max-sm:max-h-none">
      {#each rels as r (r.version)}
        <article aria-labelledby="wn-{r.version}">
          <h3 id="wn-{r.version}" class="flex items-baseline gap-2 text-[15px] font-semibold">
            <span class="mono">{r.version}</span>{#if r.date}<span class="text-[12px] font-normal text-faint">{r.date}</span>{/if}
            {#if r.version === d.version}<span class="rounded-md bg-accent/10 px-1.5 py-0.5 text-[11px] font-medium text-accent">running</span>{/if}
          </h3>
          {#if r.intro}<Markdown text={r.intro} class="mt-1 text-muted" />{/if}
          {#each r.sections as s, i (i)}
            {#if isBreaking(s)}
              {#if !nothing(s)}
                <section class="mt-3 rounded-lg border border-warn/40 bg-warn/10 px-3 py-2">
                  <h4 class="text-[12.5px] font-semibold text-warn">{s.title}</h4>
                  <Markdown text={s.body} class="mt-1" />
                </section>
              {/if}
            {:else}
              <section class="mt-3">
                <h4 class="label">{s.title}</h4>
                <Markdown text={s.body} class="mt-1" />
              </section>
            {/if}
          {/each}
        </article>
      {/each}
      {#if d.older}
        <article aria-labelledby="wn-older">
          <h3 id="wn-older" class="text-[15px] font-semibold">{d.older} older {d.older === 1 ? 'release' : 'releases'}</h3>
          <p class="mt-1 text-[13px] text-muted">Only what they need on upgrade; the rest is in <a class="text-accent hover:underline" href="https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md" target="_blank" rel="noopener noreferrer">CHANGELOG.md</a>.</p>
          {#each (d.older_breaking ?? []).filter((r) => !nothing(r.sections[0])) as r (r.version)}
            <section class="mt-3 rounded-lg border border-warn/40 bg-warn/10 px-3 py-2">
              <h4 class="text-[12.5px] font-semibold text-warn"><span class="mono">{r.version}</span>: Breaking / action needed</h4>
              <Markdown text={r.sections[0].body} class="mt-1" />
            </section>
          {/each}
        </article>
      {/if}
    </div>
  {/if}
  {#snippet footer()}
    <a class="btn-ghost mr-auto" href="https://flotila.dev/guide/upgrading" target="_blank" rel="noopener noreferrer">Upgrading guide</a>
    <button type="button" class="btn-primary" onclick={() => (whatsNew.open = false)}>Got it</button>
  {/snippet}
</Modal>
