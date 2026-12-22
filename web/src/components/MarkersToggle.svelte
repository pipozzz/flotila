<script>
  // The switch for deploy markers on the time charts (one for every
  // chart, remembered in the browser). error: why the markers did not load.
  import Icon from './Icon.svelte'
  import { markerPrefs, setMarkersOn } from '../lib/markers.svelte.js'

  let { error = '', count = null } = $props()
  const title = $derived(error
    ? `Markers did not load: ${error}`
    : markerPrefs.on
      ? `Hide the lines for deploys, rollbacks, restarts, pauses and scaling${count === 0 ? ' (none in this range)' : ''}`
      : 'Show deploys, rollbacks, restarts, pauses and scaling as lines on the charts')
</script>

<button type="button" aria-pressed={markerPrefs.on} onclick={() => setMarkersOn(!markerPrefs.on)} {title}
  class="inline-flex h-7 items-center gap-1.5 rounded-lg border px-2 text-[12px] font-medium {markerPrefs.on ? 'border-line bg-surface text-ink' : 'border-line bg-surface-2 text-muted hover:text-ink'}">
  <svg width="10" height="12" viewBox="0 0 10 12" aria-hidden="true" class="shrink-0">
    <path d="M2 1h6L5 4z" fill={markerPrefs.on ? 'var(--accent)' : 'currentColor'} />
    <line x1="5" y1="4" x2="5" y2="12" stroke={markerPrefs.on ? 'var(--accent)' : 'currentColor'} stroke-width="1.2" stroke-dasharray="2 1.5" />
  </svg>
  Markers
  {#if error && markerPrefs.on}<Icon name="alert" class="size-3 text-warn" />{/if}
</button>
