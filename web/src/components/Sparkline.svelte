<script>
  // Area sparkline drawn at real pixel width (ResizeObserver), values 0..max.
  let { values = [], max = 100, height = 48, tone = 'accent' } = $props()
  let w = $state(200)
  const stroke = { accent: 'var(--accent)', warn: 'var(--warn)', info: 'var(--info)' }
  const pts = $derived.by(() => {
    const n = Math.max(values.length, 2)
    return values.map((v, i) => [(i / (n - 1)) * w, height - 2 - (Math.min(v, max) / (max || 1)) * (height - 6)])
  })
  const line = $derived(pts.map((p, i) => (i ? 'L' : 'M') + p[0].toFixed(1) + ' ' + p[1].toFixed(1)).join(' '))
  const area = $derived(pts.length ? `${line} L${pts.at(-1)[0]} ${height} L0 ${height} Z` : '')
  const gid = `g${Math.random().toString(36).slice(2, 8)}`
</script>

<div bind:clientWidth={w} class="w-full" style="height:{height}px">
  <svg width={w} {height} class="block overflow-visible" aria-hidden="true">
    <defs>
      <linearGradient id={gid} x1="0" x2="0" y1="0" y2="1">
        <stop offset="0" stop-color={stroke[tone]} stop-opacity=".28" />
        <stop offset="1" stop-color={stroke[tone]} stop-opacity="0" />
      </linearGradient>
    </defs>
    {#if pts.length > 1}
      <path d={area} fill="url(#{gid})" />
      <path d={line} fill="none" stroke={stroke[tone]} stroke-width="1.75" stroke-linejoin="round" />
      <circle cx={pts.at(-1)[0]} cy={pts.at(-1)[1]} r="3" fill={stroke[tone]} />
    {/if}
  </svg>
</div>
