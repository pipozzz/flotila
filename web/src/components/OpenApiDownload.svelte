<script>
  // The API's OpenAPI description (GET /api/openapi.json): a download for
  // client generators, Postman or an AI agent.
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'
  import { toast } from '../lib/toast.svelte.js'

  const url = `${location.origin}/api/openapi.json`
  let busy = $state(false)
  async function download() {
    busy = true
    try { await api.downloadOpenAPI() } catch (e) { toast(e.message, 'bad') } finally { busy = false }
  }
</script>

<div class="mt-4 rounded-lg border border-line bg-surface-2 px-3.5 py-3 text-[12.5px]">
  <p class="flex items-center gap-1.5 font-medium"><Icon name="code" class="size-3.5 text-accent" />API description (OpenAPI)</p>
  <p class="mt-0.5 text-muted">Every route of this version with its role, token scope and the main records' schemas, as OpenAPI 3.1 for client generators and API tools (<a class="text-accent hover:underline" href="https://flotila.dev/reference/api#openapi" target="_blank" rel="noopener">API reference</a>). With a token:</p>
  <p class="mono mt-1.5 flex items-center gap-1 break-all">{url}<Copy text={url} label="Copy URL" /></p>
  <button type="button" class="btn-outline mt-2" disabled={busy} onclick={download}><Icon name="download" class="size-3.5" />{busy ? 'Downloading…' : 'Download openapi.json'}</button>
</div>
