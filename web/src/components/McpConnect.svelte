<script>
  // How to connect an AI agent to the MCP endpoint, and the tools this
  // user's role gets (asked from the endpoint itself).
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Copy from './Copy.svelte'
  import { api } from '../lib/api.js'

  const endpoint = `${location.origin}/api/mcp`
  const cmd = `claude mcp add --transport http flotila ${endpoint} --header "Authorization: Bearer <token>"`
  const json = JSON.stringify({ mcpServers: { flotila: { type: 'http', url: endpoint, headers: { Authorization: 'Bearer <token>' } } } }, null, 2)

  let tools = $state(null)
  let error = $state(null)
  const load = () => api.mcpTools().then((t) => { tools = t; error = null }).catch((e) => { error = e })
  load()
  let showJson = $state(false)
</script>

<div class="mt-4 rounded-lg border border-line bg-surface-2 px-3.5 py-3 text-[12.5px]">
  <p class="flex items-center gap-1.5 font-medium"><Icon name="terminal" class="size-3.5 text-accent" />AI agents (MCP)</p>
  <p class="mt-0.5 text-muted">Let an AI agent look at apps, logs and events, and deploy, with a token's role and projects. Every change it makes is in the audit log (<a class="text-accent hover:underline" href="https://flotila.dev/guide/mcp" target="_blank" rel="noopener">MCP guide</a>). Endpoint (streamable HTTP):</p>
  <p class="mono mt-1.5 flex items-center gap-1 break-all">{endpoint}<Copy text={endpoint} label="Copy endpoint" /></p>
  <p class="mt-2 text-muted">Claude Code, with a token from above (a viewer token keeps the agent read-only):</p>
  <p class="mono mt-1 flex items-start gap-1 break-all">{cmd}<Copy text={cmd} label="Copy command" /></p>
  <button type="button" class="mt-2 text-accent hover:underline" aria-expanded={showJson} onclick={() => (showJson = !showJson)}>{showJson ? 'Hide' : 'Show'} the JSON config for other clients</button>
  {#if showJson}
    <div class="mt-1.5 flex items-start gap-1"><pre class="mono min-w-0 flex-1 overflow-x-auto rounded-md border border-line bg-surface p-2 text-[11.5px]">{json}</pre><Copy text={json} label="Copy config" /></div>
  {/if}
  {#if error}<ErrorState {error} retry={load} what="the tools for your role" compact class="mt-2" />
  {:else if tools?.length}
    <p class="mt-2 text-muted">Tools for your role:</p>
    <ul class="mt-1 flex flex-wrap gap-1">
      {#each tools as t (t.name)}
        <li class="mono rounded-md border px-1.5 py-0.5 text-[11.5px] {t.annotations?.readOnlyHint ? 'border-line text-muted' : 'border-warn/40 bg-warn/10 text-warn'}" title={t.description}>{t.name}</li>
      {/each}
    </ul>
  {/if}
</div>
