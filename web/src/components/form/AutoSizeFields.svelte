<script>
  // Bounds of a self-adjusting size (auto_size). v: { mem, memMin, memMax, cpu, cpuMin, cpuMax }
  // (lib/autosize.js).
  import Field from './Field.svelte'
  import Stepper from './Stepper.svelte'
  let { v = $bindable(), id, error = '' } = $props()
</script>

<div class="grid gap-4 sm:grid-cols-2">
  <label class="flex items-center gap-2 text-[13px] sm:col-span-2"><input type="checkbox" id="{id}-mem" bind:checked={v.mem} /> Memory</label>
  {#if v.mem}
    <Field label="Memory at least" id="{id}-mmin"><Stepper id="{id}-mmin" bind:value={v.memMin} min={16} max={65536} step={64} suffix="MB" /></Field>
    <Field label="Memory at most" id="{id}-mmax"><Stepper id="{id}-mmax" bind:value={v.memMax} min={16} max={65536} step={128} suffix="MB" /></Field>
  {/if}
  <label class="flex items-center gap-2 text-[13px] sm:col-span-2"><input type="checkbox" id="{id}-cpu" bind:checked={v.cpu} /> CPU</label>
  {#if v.cpu}
    <Field label="CPU at least" id="{id}-cmin"><Stepper id="{id}-cmin" bind:value={v.cpuMin} min={10} max={256000} step={50} suffix="MHz" /></Field>
    <Field label="CPU at most" id="{id}-cmax"><Stepper id="{id}-cmax" bind:value={v.cpuMax} min={10} max={256000} step={100} suffix="MHz" /></Field>
  {/if}
</div>
{#if error}<p role="alert" class="mt-1 text-[12.5px] text-bad">{error}</p>{/if}
