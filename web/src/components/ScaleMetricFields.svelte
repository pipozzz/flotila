<script>
  // A service's autoscale.metric in the app form: off, one of the app's
  // own metrics (a service with metrics), or a queue's depth in a linked
  // redis, valkey or rabbitmq database. m is the form state (see
  // metricState / metricBody below in AppForm).
  import Field from './form/Field.svelte'
  let { m = $bindable(), id, metricServices = [], queueDbs = [], error = '' } = $props()
  const funcs = [
    ['avg', 'Average (a gauge, per instance)'],
    ['max', 'Maximum'],
    ['min', 'Minimum'],
    ['sum', 'Sum of the series (a total)'],
    ['rate', 'Rate per second (a counter, a total)'],
    ['histogram_quantile', 'Quantile of a histogram'],
  ]
  $effect(() => {
    if (m.kind === 'queue' && !queueDbs.some((d) => d.name === m.database) && queueDbs.length) m.database = queueDbs[0].name
  })
  const total = $derived(m.kind === 'queue' || m.func === 'rate' || m.func === 'sum')
</script>

<div class="mt-4 border-t border-line pt-4">
  <Field label="Custom metric target" id="{id}-mk" hint="One more target next to CPU, memory and requests: a metric the app exposes, or the messages waiting in a queue.">
    <select id="{id}-mk" class="input" bind:value={m.kind}>
      <option value="off">Off</option>
      <option value="query" disabled={!metricServices.length}>App metric{metricServices.length ? '' : ' (no service has metrics)'}</option>
      <option value="queue" disabled={!queueDbs.length}>Queue depth{queueDbs.length ? '' : ' (link a redis, valkey or rabbitmq database)'}</option>
    </select>
  </Field>
  {#if m.kind !== 'off'}
    {#if error}<p class="mt-3 text-[12px] text-bad" role="alert">{error}</p>{/if}
    <div class="mt-4 grid gap-4 sm:grid-cols-3">
      {#if m.kind === 'query'}
        <Field label="Metric" id="{id}-mm" hint="The Prometheus name, e.g. jobs_pending.">
          <input id="{id}-mm" class="input mono" bind:value={m.metric} placeholder="jobs_pending" autocomplete="off" spellcheck="false" />
        </Field>
        <Field label="Function" id="{id}-mf">
          <select id="{id}-mf" class="input" bind:value={m.func}>
            {#each funcs as [v, t] (v)}<option value={v}>{t}</option>{/each}
          </select>
        </Field>
        {#if m.func === 'histogram_quantile'}
          <Field label="Quantile" id="{id}-mq" hint="Above 0, below 1: 0.95 = p95.">
            <input id="{id}-mq" class="input mono" type="number" step="0.01" min="0.01" max="0.99" bind:value={m.quantile} />
          </Field>
        {/if}
        <Field label="From service" id="{id}-ms" hint="Whose series count.">
          <select id="{id}-ms" class="input" bind:value={m.service}>
            <option value="">Any service of the app</option>
            {#each metricServices as n (n)}<option value={n}>{n}</option>{/each}
          </select>
        </Field>
        <Field label="Window" id="{id}-mw" hint="Seconds; 0 = 120.">
          <input id="{id}-mw" class="input mono" type="number" min="0" max="86400" step="30" bind:value={m.window} />
        </Field>
        <Field label="Labels" id="{id}-ml" optional hint="name=value, comma separated.">
          <input id="{id}-ml" class="input mono" bind:value={m.labels} placeholder="queue=mail" autocomplete="off" spellcheck="false" />
        </Field>
      {:else}
        <Field label="Database" id="{id}-qd" hint="A linked database.">
          <select id="{id}-qd" class="input" bind:value={m.database}>
            {#each queueDbs as d (d.name)}<option value={d.name}>{d.name} · {d.kind}</option>{/each}
          </select>
        </Field>
        <Field label="Queue" id="{id}-qn" hint={queueDbs.find((d) => d.name === m.database)?.kind === 'rabbitmq' ? 'The queue in the vhost named like the database.' : 'The key: a list (sidekiq queue:default, bull:mail:wait), sorted set, set or stream.'}>
          <input id="{id}-qn" class="input mono" bind:value={m.queue} placeholder="queue:default" autocomplete="off" spellcheck="false" />
        </Field>
      {/if}
      <Field label="Target per instance" id="{id}-mt" hint={total ? 'The total is divided by the running instances.' : 'Compared as it is (already per instance).'}>
        <input id="{id}-mt" class="input mono" type="number" min="0" step="any" bind:value={m.target} />
      </Field>
    </div>
  {/if}
</div>
