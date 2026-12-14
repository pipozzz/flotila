<script>
  // Daily uptime as a strip of bars (oldest left), with a tooltip per day.
  import { dayTone, fmtUptime } from '../lib/uptime.js'
  let { days = [], label = 'Daily uptime' } = $props()
</script>

<div class="flex h-8 gap-[2px]" role="img" aria-label="{label} over {days.length} days">
  {#each days as d (d.date)}
    <span class="flex-1 rounded-[2px] {dayTone(d.uptime)} transition-opacity hover:opacity-70"
      title="{d.date}: {d.uptime === null ? 'no data' : `${fmtUptime(d.uptime)} of ${d.total} checks`}"></span>
  {/each}
</div>
<div class="mt-1 flex justify-between text-[11px] text-faint"><span>{days.length} days ago</span><span>Today</span></div>
