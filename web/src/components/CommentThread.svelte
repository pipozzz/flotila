<script>
  // A comment thread on a deploy, build, approval or incident
  // (GET/POST/PATCH/DELETE /api/comments/{kind}/{id}): Markdown shown
  // without HTML (Markdown.svelte), @user and @team mentions notify the
  // named users who see the project. Authors edit and delete their own,
  // the project's admins delete any. An incident's thread also lists its
  // timeline notes (read-only).
  import ErrorState from './ErrorState.svelte'
  import Icon from './Icon.svelte'
  import Markdown from './Markdown.svelte'
  import { api } from '../lib/api.js'
  import { ago } from '../lib/format.js'
  import { toast } from '../lib/toast.svelte.js'

  // kind: deploy | build | approval | incident; tid: deploy <app>:<seq>,
  // build <app>:<build>, else the record's ID.
  let { kind, tid, title = 'Comments', class: cls = '' } = $props()
  const MAX = 2 << 10
  let thread = $state(null)
  let error = $state('')
  let draft = $state('')
  let busy = $state(false)
  let editing = $state(0) // the comment being edited
  let editText = $state('')

  const load = () => api.comments(kind, tid).then((t) => { thread = t; error = '' }).catch((e) => (error = e))
  $effect(() => { thread = null; load() })

  const size = (s) => new TextEncoder().encode(s).length
  const full = (t) => new Date(t).toLocaleString('en', { dateStyle: 'medium', timeStyle: 'short' })
  const uid = $derived(`cm-${kind}-${tid}`.replace(/[^A-Za-z0-9_-]/g, '-'))
  const written = $derived(thread?.comments?.filter((c) => c.source !== 'timeline').length ?? 0)

  async function post() {
    if (!draft.trim()) return
    busy = true
    try {
      const c = await api.addComment(kind, tid, draft)
      draft = ''
      if (c.mentions?.length) toast(`Comment posted; mentioned ${c.mentions.map((m) => '@' + m).join(', ')} are told if they see this project`)
      await load()
    } catch (e) { toast(e.message, 'bad', 8000) } finally { busy = false }
  }
  async function saveEdit(c) {
    busy = true
    try { await api.editComment(kind, tid, c.id, editText); editing = 0; await load() }
    catch (e) { toast(e.message, 'bad', 8000) } finally { busy = false }
  }
  async function remove(c) {
    if (!confirm(`Delete comment #${c.id}?`)) return
    try { await api.deleteComment(kind, tid, c.id); await load() } catch (e) { toast(e.message, 'bad', 8000) }
  }
</script>

<section class={cls} aria-labelledby="{uid}-h">
  <h3 id="{uid}-h" class="flex items-center gap-2 text-[13px] font-semibold"><Icon name="message" class="size-3.5 text-faint" />{title}{#if written}<span class="chip !text-[10.5px]">{written}</span>{/if}</h3>
  {#if error}<ErrorState {error} retry={load} what="the comments" compact class="mt-2" />{/if}
  {#if thread === null}
    {#if !error}<div class="mt-2 h-10 animate-pulse rounded-lg bg-surface-2"></div>{/if}
  {:else}
    {#if thread.comments.length}
      <ol class="mt-2 grid gap-2">
        {#each thread.comments as c (c.source + c.id)}
          <li class="rounded-lg border border-line bg-surface px-3 py-2">
            <div class="flex flex-wrap items-center gap-x-2 text-[12px] text-muted">
              <span class="font-medium text-ink">{c.by || 'someone'}</span>
              <time datetime={c.time} title={full(c.time)}>{ago(c.time)}</time>
              {#if c.source === 'timeline'}<span class="chip !text-[10.5px]" title="A note on the incident's timeline">timeline note</span>{/if}
              {#if c.edited}<span title="Edited {full(c.edited)}">· edited</span>{/if}
              <span class="ml-auto flex gap-1">
                {#if c.can_edit && editing !== c.id}<button type="button" class="btn-ghost h-6 px-1.5 text-[11.5px]" onclick={() => { editing = c.id; editText = c.text }}>Edit<span class="sr-only"> comment {c.id}</span></button>{/if}
                {#if c.can_delete}<button type="button" class="btn-ghost h-6 px-1.5 text-[11.5px] text-bad" onclick={() => remove(c)}>Delete<span class="sr-only"> comment {c.id}</span></button>{/if}
              </span>
            </div>
            {#if c.deleted}
              <p class="mt-1 text-[12.5px] italic text-faint">Deleted{c.deleted_by && c.deleted_by !== c.by ? ` by ${c.deleted_by}` : ''}.</p>
            {:else if editing === c.id}
              <textarea class="input mt-1.5 min-h-20 w-full text-[13px]" bind:value={editText} aria-label="Edit comment {c.id}"></textarea>
              <div class="mt-1.5 flex items-center gap-2">
                <span class="mr-auto text-[11.5px] {size(editText) > MAX ? 'text-bad' : 'text-faint'}">{size(editText)} of {MAX} bytes</span>
                <button type="button" class="btn-ghost h-7 text-[12px]" onclick={() => (editing = 0)}>Cancel</button>
                <button type="button" class="btn-primary h-7 text-[12px]" disabled={busy || !editText.trim() || size(editText) > MAX} onclick={() => saveEdit(c)}>Save</button>
              </div>
            {:else}
              <Markdown text={c.text} class="mt-1 !text-[13px]" />
            {/if}
          </li>
        {/each}
      </ol>
    {:else}
      <p class="mt-1.5 text-[12.5px] text-faint">No comments yet: say why, so it is not lost in chat.</p>
    {/if}
    {#if thread.count < thread.max}
      <form class="mt-2" onsubmit={(e) => { e.preventDefault(); post() }}>
        <textarea id="{uid}-new" class="input min-h-16 w-full text-[13px]" bind:value={draft} aria-label="New comment (Markdown)" placeholder="Add a comment… (Markdown; @user or @team notifies them)"
          onkeydown={(e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); post() } }}></textarea>
        <div class="mt-1.5 flex items-center gap-2">
          <span class="mr-auto text-[11.5px] {size(draft) > MAX ? 'text-bad' : 'text-faint'}">{size(draft)} of {MAX} bytes · Ctrl+Enter posts</span>
          <button type="submit" class="btn-primary h-7 text-[12px]" disabled={busy || !draft.trim() || size(draft) > MAX}>Comment</button>
        </div>
      </form>
    {:else}
      <p class="mt-2 text-[12px] text-faint">This thread is full ({thread.max} comments).</p>
    {/if}
  {/if}
</section>
