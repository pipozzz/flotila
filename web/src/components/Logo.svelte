<script>
  // A fleet in formation: three hulls on a waterline.
  let { class: cls = 'size-7' } = $props()
</script>
<svg class={cls} viewBox="0 0 32 32" aria-hidden="true">
  <defs>
    <linearGradient id="lg-f" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#5eead4" /><stop offset="1" stop-color="#0d9488" /></linearGradient>
  </defs>
  <rect width="32" height="32" rx="8" fill="url(#lg-f)" />
  <path d="M7 19h7l-1.5 3H8.5zM12.5 14h7L18 17h-4zM18 19h7l-1.5 3h-4z" fill="#04201d" />
  <path d="M6 25c2 0 2-1 4-1s2 1 4 1 2-1 4-1 2 1 4 1 2-1 4-1" stroke="#04201d" stroke-width="1.5" fill="none" stroke-linecap="round" opacity=".55" />
</svg>
