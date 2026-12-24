<script>
  // A service's or sidecar's container block (app/container.go) in the app
  // form. st is the form state from lib/container.js (containerState).
  import Field from './form/Field.svelte'
  import Toggle from './form/Toggle.svelte'
  import Icon from './Icon.svelte'
  import { ulimitNames, capNames } from '../lib/container.js'
  let { st = $bindable(), id, error = '', compact = false } = $props()
</script>

<div class={compact ? 'mt-2' : 'sm:col-span-2'}>
  <div class="flex items-start gap-3">
    <Toggle {id} bind:checked={st.on} label="Container options" />
    <div class="min-w-0">
      <label for={id} class="text-[13px] font-medium">Container options</label>
      {#if !compact}<p class="mt-0.5 text-[12px] text-muted">What the image expects of Docker: the user and working directory, an init process, /dev/shm, in-memory directories, resource limits, /etc/hosts entries and hardening. Privileged mode, added capabilities and devices are not available.</p>{/if}
    </div>
  </div>
  {#if st.on}
    {#if error}<p class="mt-2 text-[12px] text-bad" role="alert">{error}</p>{/if}
    <div class="mt-3 grid gap-4 sm:grid-cols-3">
      <Field label="User" id="{id}-user" optional hint="uid[:gid] or a user of the image, e.g. 1000:1000; never root.">
        <input id="{id}-user" class="input mono" bind:value={st.user} placeholder="the image's" autocomplete="off" spellcheck="false" />
      </Field>
      <Field label="Working directory" id="{id}-wd" optional hint="Replaces the image's WORKDIR.">
        <input id="{id}-wd" class="input mono" bind:value={st.working_dir} placeholder="/app" autocomplete="off" spellcheck="false" />
      </Field>
      <Field label="Hostname" id="{id}-hn" optional hint="Default: the container's ID.">
        <input id="{id}-hn" class="input mono" bind:value={st.hostname} placeholder="web" autocomplete="off" spellcheck="false" />
      </Field>
      <Field label="/dev/shm (MB)" id="{id}-shm" optional hint="1-4096; Docker's default is 64. Browsers and Postgres-like tools want more.">
        <input id="{id}-shm" class="input mono" type="number" min="1" max="4096" bind:value={st.shm} placeholder="64" />
      </Field>
      <div class="flex items-end pb-7 sm:col-span-2">
        <label class="flex items-center gap-1.5 text-[12.5px] text-muted"><input id="{id}-init" type="checkbox" bind:checked={st.init} class="accent-accent" />Run an init process (tini) as PID 1: reaps zombies and forwards signals</label>
      </div>
    </div>
    <div class="mt-3">
      <div class="mb-1.5 flex items-center justify-between">
        <p class="text-[13px] font-medium">In-memory directories (tmpfs) <span class="text-[11.5px] font-normal text-faint">optional</span></p>
        <button type="button" class="btn-ghost h-7 text-[12px]" id="{id}-tmpadd" disabled={st.tmpfs.length >= 4} onclick={() => st.tmpfs.push({ path: '', size_mb: 64 })}><Icon name="plus" class="size-3" />tmpfs</button>
      </div>
      {#each st.tmpfs as t, j}
        <div class="mb-2 grid grid-cols-[minmax(0,1fr)_100px_auto] items-center gap-2">
          <input class="input mono" bind:value={t.path} placeholder="/tmp/cache" aria-label="tmpfs path" autocomplete="off" spellcheck="false" />
          <input class="input mono" type="number" min="1" max="4096" bind:value={t.size_mb} aria-label="tmpfs size (MB)" title="Size in MB; what it holds counts against the memory limit" />
          <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove tmpfs" onclick={() => st.tmpfs.splice(j, 1)}><Icon name="x" /></button>
        </div>
      {/each}
    </div>
    <div class="mt-3">
      <div class="mb-1.5 flex items-center justify-between">
        <p class="text-[13px] font-medium">Ulimits <span class="text-[11.5px] font-normal text-faint">optional</span></p>
        <button type="button" class="btn-ghost h-7 text-[12px]" id="{id}-uladd" disabled={st.ulimits.length >= ulimitNames.length}
          onclick={() => st.ulimits.push({ name: ulimitNames.find((n) => !st.ulimits.some((u) => u.name === n)), value: '' })}><Icon name="plus" class="size-3" />Limit</button>
      </div>
      {#each st.ulimits as u, j}
        <div class="mb-2 grid grid-cols-[120px_minmax(0,1fr)_auto] items-center gap-2">
          <select class="input mono" bind:value={u.name} aria-label="Ulimit">
            {#each ulimitNames as n (n)}<option value={n}>{n}</option>{/each}
          </select>
          <input class="input mono" bind:value={u.value} placeholder={u.name === 'memlock' || u.name === 'core' ? '-1 (unlimited)' : '65536:65536'} aria-label="Value of {u.name}" autocomplete="off" />
          <button type="button" class="btn-ghost size-10 px-0 hover:!text-bad" aria-label="Remove ulimit" onclick={() => st.ulimits.splice(j, 1)}><Icon name="x" /></button>
        </div>
      {/each}
    </div>
    <fieldset class="mt-3 rounded-md border border-line p-3">
      <legend class="px-1 text-[13px] font-medium"><Icon name="shield" class="mr-1 inline size-3.5" />Hardening</legend>
      <p class="text-[12px] text-muted">Take away what the process does not need, so a hole in the app gets less. Test after turning these on: an image that writes outside its volumes, or runs sudo or ping, may stop working.</p>
      <div class="mt-2 grid gap-2">
        <label class="flex items-start gap-1.5 text-[12.5px]"><input id="{id}-ro" type="checkbox" bind:checked={st.read_only} class="mt-0.5 accent-accent" /><span><span class="font-medium">Read-only root filesystem.</span> <span class="text-muted">Volumes, config files, tmpfs mounts and /alloc, /local, /secrets stay writable; /tmp gets a 64 MB tmpfs unless a tmpfs, volume or config file is there.</span></span></label>
        <label class="flex items-start gap-1.5 text-[12.5px]"><input id="{id}-nnp" type="checkbox" bind:checked={st.nnp} onchange={() => (st.nnpSet = true)} class="mt-0.5 accent-accent" /><span><span class="font-medium">No new privileges.</span> <span class="text-muted">Setuid binaries (sudo, su) cannot raise privileges. On by default for new services.</span></span></label>
        <label class="flex items-start gap-1.5 text-[12.5px]"><input id="{id}-capall" type="checkbox" checked={st.caps.trim().toUpperCase() === 'ALL'} onchange={(e) => (st.caps = e.currentTarget.checked ? 'ALL' : '')} class="mt-0.5 accent-accent" /><span><span class="font-medium">Drop all Linux capabilities.</span> <span class="text-muted">An app that runs as root then cannot change file owners, bind ports below 1024 or send raw packets.</span></span></label>
      </div>
      {#if st.caps.trim().toUpperCase() !== 'ALL'}
        <div class="mt-2">
          <Field label="Drop capabilities" id="{id}-caps" optional hint="Names separated by spaces, of {capNames.join(', ')}.">
            <input id="{id}-caps" class="input mono" bind:value={st.caps} placeholder="NET_RAW MKNOD" autocomplete="off" spellcheck="false" />
          </Field>
        </div>
      {/if}
    </fieldset>
    <div class="mt-3">
      <Field label="Extra hosts" id="{id}-hosts" optional hint="/etc/hosts entries, one name:ip per line (IP addresses only, at most 20).">
        <textarea id="{id}-hosts" class="input mono min-h-14 py-2 text-[12px]" rows="2" bind:value={st.hosts} spellcheck="false" placeholder="db.internal:10.0.0.5"></textarea>
      </Field>
    </div>
  {/if}
</div>
