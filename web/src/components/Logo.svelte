<script>
  // flotila: a hull carrying three containers (your apps) on the water.
  // Same mark as docs/public/logo.svg.
  let { class: cls = 'size-7' } = $props()
  const id = 'lg-f' + Math.random().toString(36).slice(2, 8)
</script>
<svg class={cls} viewBox="0 0 64 64" aria-hidden="true">
  <defs>
    <linearGradient {id} x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#5eead4" /><stop offset="1" stop-color="#0d9488" /></linearGradient>
  </defs>
  <rect width="64" height="64" rx="15" fill="url(#{id})" />
  <g fill="#04201d">
    <rect x="15" y="22" width="10" height="13" rx="2.5" opacity=".75" />
    <rect x="27" y="16" width="10" height="19" rx="2.5" />
    <rect x="39" y="22" width="10" height="13" rx="2.5" opacity=".75" />
    <path d="M9 38h46l-6 10H15z" />
  </g>
  <path d="M10 54c3.5 0 3.5-2 7-2s3.5 2 7 2 3.5-2 7-2 3.5 2 7 2 3.5-2 7-2 3.5 2 7 2" stroke="#04201d" stroke-width="2.4" fill="none" stroke-linecap="round" opacity=".45" />
</svg>
