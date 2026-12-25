<script>
  // A build's SLSA v1 provenance (an in-toto attestation attached to its
  // image): what it says, whether a trusted key signed it, and the
  // statement to download (GET /api/apps/{id}/builds/{build}/provenance).
  import Icon from './Icon.svelte'
  import Modal from './Modal.svelte'
  import ErrorState from './ErrorState.svelte'
  import Skeleton from './Skeleton.svelte'
  import { api } from '../lib/api.js'

  let { id, build = $bindable(null) } = $props() // build: the build's ID; null closes
  let open = $state(false)
  let data = $state(null)
  let error = $state(null)
  $effect(() => {
    if (!build) return
    open = true
    data = null; error = null
    const b = build
    api.buildProvenance(id, b).then((d) => { if (build === b) data = d }).catch((e) => { if (build === b) error = e })
  })
  $effect(() => { if (!open) build = null })
  const s = $derived(data?.summary)
  const fmt = (t) => (t ? new Date(t).toLocaleString() : '')
  const download = $derived(data?.statement ? URL.createObjectURL(new Blob([JSON.stringify(data.statement, null, 2)], { type: 'application/json' })) : '')
</script>

<Modal bind:open title="Provenance of build #{build ?? ''}" wide>
  {#if error}
    <ErrorState {error} />
  {:else if !data}
    <Skeleton rows={4} h="h-6" label="Loading the provenance" />
  {:else if !data.attested}
    <p class="text-[13px] text-muted">No SLSA provenance is attached to this build's image{#if data.recorded?.error}: making it failed ({data.recorded.error}){:else if data.error} ({data.error}){:else}. Builds from before provenance get one when they are deployed again{/if}.</p>
  {:else}
    <p class="flex flex-wrap items-center gap-2 text-[13px]">
      {#if data.verified}
        <span class="text-ok"><Icon name="shield" class="mr-1 inline size-3.5" />Signed by <span class="mono">{data.key}</span></span><span class="text-faint">(a key the project trusts)</span>
      {:else if data.signed}
        <span class="text-warn"><Icon name="alert" class="mr-1 inline size-3.5" />Signed, but by no key the project trusts</span>
      {:else}
        <span class="text-warn"><Icon name="alert" class="mr-1 inline size-3.5" />Not signed</span><span class="text-faint">turn on signing of builds in the project's Image signatures</span>
      {/if}
    </p>
    {#if s}
      <dl class="mt-3 grid grid-cols-[8rem_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-[13px]">
        <dt class="text-muted">Image</dt><dd class="mono break-all text-[12px]">{s.subject}@{s.digest}</dd>
        {#if s.upload}<dt class="text-muted">Source</dt><dd>a local upload ({s.ref})</dd>
        {:else}
          <dt class="text-muted">Repository</dt><dd class="mono break-all text-[12.5px]">{s.repository || '—'}</dd>
          <dt class="text-muted">Ref</dt><dd class="mono text-[12.5px]">{s.ref || '—'}</dd>
          <dt class="text-muted">Commit</dt><dd class="mono break-all text-[12.5px]">{s.commit || '—'}</dd>
        {/if}
        <dt class="text-muted">Builder</dt><dd>{s.builder || '—'}{#if s.dockerfile} <span class="mono text-[12.5px]">({s.dockerfile})</span>{/if}</dd>
        {#if s.input_digest}<dt class="text-muted">{s.input_name}</dt><dd class="mono break-all text-[12px]">{s.input_digest}</dd>{/if}
        {#if s.build_args?.length}<dt class="text-muted">Build arguments</dt><dd class="mono text-[12.5px]">{s.build_args.join(', ')} <span class="font-sans text-faint">(names only)</span></dd>{/if}
        {#if s.build_secrets?.length}<dt class="text-muted">Build secrets</dt><dd class="mono text-[12.5px]">{s.build_secrets.join(', ')} <span class="font-sans text-faint">(names only)</span></dd>{/if}
        {#if s.platforms?.length}<dt class="text-muted">Platforms</dt><dd class="mono text-[12.5px]">{s.platforms.join(', ')}</dd>{/if}
        {#if s.started}<dt class="text-muted">Built</dt><dd>{fmt(s.started)}{#if s.finished} – {fmt(s.finished)}{/if}</dd>{/if}
        <dt class="text-muted">Builder ID</dt><dd class="mono break-all text-[12px]">{s.builder_id}{#if s.flotila_version} <span class="font-sans text-faint">flotila {s.flotila_version}</span>{/if}</dd>
        {#if s.buildkit_attestations?.length}<dt class="text-muted">BuildKit</dt><dd class="text-[12.5px]">{s.buildkit_attestations.length} attestation manifest{s.buildkit_attestations.length > 1 ? 's' : ''} in the image index</dd>{/if}
      </dl>
    {/if}
    <p class="mt-3 text-[12px] text-faint">Check it outside flotila: <span class="mono">cosign verify-attestation --key flotila.pub --insecure-ignore-tlog --type slsaprovenance1 {data.image}</span></p>
  {/if}
  {#snippet footer()}
    {#if download}<a class="btn-outline" href={download} download="provenance-{build}.json"><Icon name="download" class="size-3.5" />Statement (JSON)</a>{/if}
    <button type="button" class="btn-ghost" onclick={() => (open = false)}>Close</button>
  {/snippet}
</Modal>
