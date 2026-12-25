<script>
  import { plural } from '../lib/plural.js'
  // Files of one running instance (the terminal's toolbar): download a
  // path as a .tar, upload files into a directory. The same API as
  // `flotila cp` (GET/PUT …/files); each copy is recorded like a terminal
  // session (paths and sizes, never the content).
  import Modal from './Modal.svelte'
  import Icon from './Icon.svelte'
  import { api } from '../lib/api.js'
  import { tarFiles } from '../lib/tar.js'
  import SessionGate from './SessionGate.svelte'

  let { kind, id, alloc, task = 'app', open = $bindable(false) } = $props()
  let path = $state('/tmp')
  let dir = $state('/tmp')
  let files = $state(null)
  let busy = $state('')
  let note = $state('')
  let error = $state('')
  // A reason or an approval the project may ask for (SessionGate).
  let ready = $state(false)
  let reason = $state('')

  const size = (n) => (n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : n >= 1024 ? `${(n / 1024).toFixed(1)} KB` : `${n} B`)

  async function download() {
    error = note = ''
    if (!path.startsWith('/')) { error = 'The path must be absolute.'; return }
    busy = 'download'
    try {
      const st = await api.fileStat(kind, id, alloc, path, task, reason.trim())
      if (!st.exists) { error = `${path} does not exist in ${alloc}.`; return }
      await api.downloadFiles(kind, id, alloc, path, task, reason.trim())
      note = `Downloading ${path} (${st.type === 'dir' ? 'a directory' : 'a file'}, about ${size(st.size)}) as a .tar.`
    } catch (e) { error = e.message } finally { busy = '' }
  }

  async function upload() {
    error = note = ''
    if (!dir.startsWith('/')) { error = 'The directory must be absolute.'; return }
    if (!files?.length) { error = 'Choose one or more files.'; return }
    busy = 'upload'
    try {
      const list = await Promise.all([...files].map(async (f) => ({ name: f.name, data: new Uint8Array(await f.arrayBuffer()), mtime: Math.floor(f.lastModified / 1000) })))
      const r = await api.uploadFiles(kind, id, alloc, dir, tarFiles(list), task, reason.trim())
      note = `Copied ${plural(r.entries, 'file')} (${size(r.bytes)}) into ${dir}.`
    } catch (e) { error = e.message } finally { busy = '' }
  }
</script>

<Modal bind:open title="Files in {alloc}{task !== 'app' ? ` · ${task}` : ''}" wide>
  <div class="space-y-5">
    {#if open}<SessionGate {kind} {id} what="a file copy" bind:ready bind:reason compact />{/if}
    <section class="space-y-2">
      <h3 class="text-[13px] font-semibold text-ink">Download</h3>
      <p class="text-[12.5px]">A file or a directory, as a .tar archive.</p>
      <div class="flex gap-2">
        <label class="sr-only" for="fc-path">Path in the container</label>
        <input id="fc-path" class="input mono flex-1" bind:value={path} placeholder="/app/logs" />
        <button type="button" class="btn-primary" onclick={download} disabled={!!busy || !ready}><Icon name="download" class="size-3.5" />{busy === 'download' ? 'Downloading…' : 'Download'}</button>
      </div>
    </section>
    <section class="space-y-2 border-t border-line pt-4">
      <h3 class="text-[13px] font-semibold text-ink">Upload</h3>
      <p class="text-[12.5px]">Files into a directory (created when missing); files of the same name are replaced.</p>
      <label class="sr-only" for="fc-files">Files</label>
      <input id="fc-files" type="file" multiple class="block w-full text-[13px]" onchange={(e) => (files = e.currentTarget.files)} />
      <div class="flex gap-2">
        <label class="sr-only" for="fc-dir">Directory in the container</label>
        <input id="fc-dir" class="input mono flex-1" bind:value={dir} placeholder="/tmp" />
        <button type="button" class="btn-primary" onclick={upload} disabled={!!busy || !ready}><Icon name="upload" class="size-3.5" />{busy === 'upload' ? 'Uploading…' : 'Upload'}</button>
      </div>
    </section>
    {#if note}<p class="text-[12.5px] text-ok">{note}</p>{/if}
    {#if error}<p class="text-[12.5px] text-bad">{error}</p>{/if}
    <p class="text-[12px] text-faint">Copies are recorded with the paths and sizes. From a terminal: <span class="mono">flotila cp</span>.</p>
    <div class="flex justify-end border-t border-line pt-4">
      <button type="button" class="btn-ghost" onclick={() => (open = false)}>Close</button>
    </div>
  </div>
</Modal>
