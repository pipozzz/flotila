<script module>
  // The steps of an http-steps uptime check: requests in order, values
  // captured from one response usable as {{name}} in later steps. Secret
  // header values and bodies come back empty from the API ("stored"): left
  // empty, the server keeps them.
  export const stepMethods = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']
  const secretNames = ['authorization', 'proxy-authorization', 'cookie', 'x-api-key', 'x-auth-token']
  export const sensitive = (n) => secretNames.includes(n.trim().toLowerCase())
  const showValue = (v) => (v === undefined ? '' : typeof v === 'string' ? v : JSON.stringify(v))
  function parseValue(t) {
    t = t.trim()
    if (/^(true|false|null|-?\d+(\.\d+)?)$/.test(t)) return JSON.parse(t)
    if (/^".*"$/.test(t)) { try { return JSON.parse(t) } catch { /* the text */ } }
    return t
  }
  export function blankStep(url = 'https://') {
    return { name: '', method: 'GET', url, headers: [], body: '', bodySecret: false, bodyStored: false, expect: '200-399', keyword: '', json: [], captures: [] }
  }
  export function fromSteps(steps) {
    return (steps ?? []).map((s) => ({
      name: s.name ?? '', method: s.method || 'GET', url: s.url,
      headers: (s.headers ?? []).map((h) => ({ name: h.name, value: h.value ?? '', secret: !!h.secret, stored: !!h.secret && !h.value })),
      body: s.body ?? '', bodySecret: !!s.body_secret, bodyStored: !!s.body_secret && !s.body,
      expect: s.expect_status ?? '200-399', keyword: s.keyword ?? '',
      json: (s.json ?? []).map((a) => ({ path: a.path, op: a.op || 'equals', value: showValue(a.value) })),
      captures: (s.captures ?? []).map((c) => ({ name: c.name, from: c.from || 'json', path: c.path })),
    }))
  }
  export function toSteps(steps) {
    return steps.map((s) => ({
      name: s.name.trim(), method: s.method, url: s.url.trim(),
      headers: s.headers.map((h) => ({ name: h.name.trim(), value: h.value, secret: h.secret || sensitive(h.name) })),
      body: s.body, body_secret: s.bodySecret && (!!s.body || s.bodyStored),
      expect_status: s.expect.replace(/\s+/g, ''), keyword: s.keyword,
      json: s.json.map((a) => (a.op === 'exists' ? { path: a.path.trim(), op: 'exists' } : { path: a.path.trim(), op: a.op, value: parseValue(a.value) })),
      captures: s.captures.map((c) => ({ name: c.name.trim(), from: c.from, path: c.path.trim() })),
    }))
  }
  // Errors by key: s<i>.<field>.
  export function stepErrors(steps) {
    const e = {}
    if (!steps.length) e.steps = 'Add at least one step.'
    const known = new Set()
    steps.forEach((s, i) => {
      const k = (f) => `s${i}.${f}`
      const refs = (t) => [...t.matchAll(/\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}/g)].map((m) => m[1]).filter((n) => !known.has(n))
      if (!/^https?:\/\/[^/\s]+/.test(s.url.trim())) e[k('url')] = 'An http:// or https:// URL.'
      else if (refs(s.url).length) e[k('url')] = `{{${refs(s.url)[0]}}} is not captured by an earlier step.`
      s.headers.forEach((h, j) => {
        if (!/^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,100}$/.test(h.name.trim())) e[k(`h${j}`)] = 'A header name, e.g. Authorization.'
        else if (!h.value && !h.stored) e[k(`h${j}`)] = 'A value.'
        else if (/[\r\n]/.test(h.value)) e[k(`h${j}`)] = 'One line.'
        else if (refs(h.value).length) e[k(`h${j}`)] = `{{${refs(h.value)[0]}}} is not captured by an earlier step.`
      })
      if (refs(s.body).length) e[k('body')] = `{{${refs(s.body)[0]}}} is not captured by an earlier step.`
      if (!/^\s*\d{3}(\s*-\s*\d{3})?(\s*,\s*\d{3}(\s*-\s*\d{3})?)*\s*$/.test(s.expect)) e[k('expect')] = 'Codes and ranges, e.g. 200-399 or 200,204.'
      s.json.forEach((a, j) => {
        if (!/^[^.\s]+(\.[^.\s]+)*$/.test(a.path.trim())) e[k(`j${j}`)] = 'A path like data.status or items.0.ok'
        else if (a.op !== 'exists' && !a.value.trim()) e[k(`j${j}`)] = 'A value to compare with.'
      })
      const mine = new Set()
      s.captures.forEach((c, j) => {
        const n = c.name.trim()
        if (!/^[A-Za-z_][A-Za-z0-9_]{0,31}$/.test(n)) e[k(`c${j}`)] = 'A name: a letter or _, then letters, digits or _.'
        else if (known.has(n) || mine.has(n)) e[k(`c${j}`)] = `${n} is captured twice.`
        else if (c.from === 'json' ? !/^[^.\s]+(\.[^.\s]+)*$/.test(c.path.trim()) : !/^[A-Za-z0-9-]+$/.test(c.path.trim())) e[k(`c${j}`)] = c.from === 'json' ? 'A path like data.token' : 'A header name, e.g. X-Request-Id'
        mine.add(n)
      })
      mine.forEach((n) => known.add(n))
    })
    return e
  }
</script>

<script>
  let { steps = $bindable([]), errs = {}, tried = false } = $props()
  const err = (i, f) => (tried ? errs[`s${i}.${f}`] : '')
  const captured = (i) => steps.slice(0, i).flatMap((s) => s.captures.map((c) => c.name.trim()).filter(Boolean))
  function move(i, d) { const [s] = steps.splice(i, 1); steps.splice(i + d, 0, s) }
</script>

<div class="grid gap-3">
  <div class="flex items-baseline gap-2">
    <p class="text-[13px] font-medium">Steps</p>
    <p class="text-[12px] text-faint">Run in order with one cookie jar; the first that fails fails the check.</p>
  </div>
  {#each steps as s, i (i)}
    <fieldset class="rounded-xl border border-line p-3.5">
      <legend class="sr-only">Step {i + 1}</legend>
      <div class="flex flex-wrap items-center gap-2">
        <span class="grid size-6 place-items-center rounded-full bg-surface-2 text-[12px] font-semibold text-muted">{i + 1}</span>
        <input class="input max-w-56 flex-1" bind:value={s.name} placeholder="Name (optional), e.g. sign in" aria-label="Step {i + 1} name" maxlength="60" />
        <span class="ml-auto flex gap-1">
          <button type="button" class="btn-ghost px-2 text-muted" aria-label="Move step {i + 1} up" disabled={i === 0} onclick={() => move(i, -1)}>↑</button>
          <button type="button" class="btn-ghost px-2 text-muted" aria-label="Move step {i + 1} down" disabled={i === steps.length - 1} onclick={() => move(i, 1)}>↓</button>
          <button type="button" class="btn-ghost px-2 text-muted hover:text-bad" aria-label="Remove step {i + 1}" disabled={steps.length === 1} onclick={() => steps.splice(i, 1)}>×</button>
        </span>
      </div>
      <div class="mt-3 grid grid-cols-[7rem_1fr] gap-2">
        <select class="input mono" bind:value={s.method} aria-label="Step {i + 1} method">
          {#each stepMethods as m (m)}<option value={m}>{m}</option>{/each}
        </select>
        <input class="input mono" bind:value={s.url} placeholder="https://shop.example.com/api/login" aria-label="Step {i + 1} URL" aria-invalid={!!err(i, 'url')} autocomplete="off" />
        {#if err(i, 'url')}<p class="col-span-2 -mt-1 text-[12px] text-bad">{err(i, 'url')}</p>{/if}
      </div>
      {#if captured(i).length}
        <p class="mt-1.5 text-[12px] text-faint">Usable here: {#each captured(i) as n, j (n)}{j ? ', ' : ''}<code class="mono">{`{{${n}}}`}</code>{/each}</p>
      {/if}

      <p class="mt-3 mb-1.5 text-[12.5px] font-medium">Headers</p>
      {#each s.headers as h, j (j)}
        <div class="mb-2 grid grid-cols-[11rem_1fr_auto_auto] items-center gap-2">
          <input class="input mono" bind:value={h.name} placeholder="Authorization" aria-label="Header name" aria-invalid={!!err(i, `h${j}`)} />
          <input class="input mono" type={h.secret || sensitive(h.name) ? 'password' : 'text'} bind:value={h.value} autocomplete="off"
            placeholder={h.stored ? 'stored · leave empty to keep' : 'Bearer {{token}}'} aria-label="Header value" />
          <label class="flex items-center gap-1 text-[12px] text-muted" title="Write-only: never shown again">
            <input type="checkbox" checked={h.secret || sensitive(h.name)} disabled={sensitive(h.name)} onchange={(e) => (h.secret = e.currentTarget.checked)} />secret
          </label>
          <button type="button" class="btn-ghost px-2 text-muted hover:text-bad" aria-label="Remove header" onclick={() => s.headers.splice(j, 1)}>×</button>
          {#if err(i, `h${j}`)}<p class="col-span-4 -mt-1 text-[12px] text-bad">{err(i, `h${j}`)}</p>{/if}
        </div>
      {/each}
      {#if s.headers.length < 20}<button type="button" class="chip hover:text-ink" onclick={() => s.headers.push({ name: '', value: '', secret: false, stored: false })}>+ Add header</button>{/if}

      {#if !['GET', 'HEAD'].includes(s.method) || s.body || s.bodyStored}
        <div class="mt-3">
          <div class="mb-1.5 flex items-center gap-3">
            <label for="st-body-{i}" class="text-[12.5px] font-medium">Body</label>
            <label class="flex items-center gap-1 text-[12px] text-muted"><input type="checkbox" bind:checked={s.bodySecret} />secret <span class="text-faint">· e.g. it holds a password</span></label>
          </div>
          <textarea id="st-body-{i}" class="input mono" rows="3" bind:value={s.body} maxlength="8192" aria-invalid={!!err(i, 'body')}
            placeholder={s.bodyStored ? 'stored · leave empty to keep' : '{"email": "monitor@example.com", "password": "…"}'}></textarea>
          {#if err(i, 'body')}<p class="mt-1 text-[12px] text-bad">{err(i, 'body')}</p>{:else}<p class="mt-1 text-[12px] text-faint">Sent as written; set <code class="mono">Content-Type</code> above.</p>{/if}
        </div>
      {/if}

      <div class="mt-3 grid gap-2 sm:grid-cols-2">
        <div>
          <label for="st-exp-{i}" class="mb-1 block text-[12.5px] font-medium">Expected status</label>
          <input id="st-exp-{i}" class="input mono" bind:value={s.expect} aria-invalid={!!err(i, 'expect')} />
          {#if err(i, 'expect')}<p class="mt-1 text-[12px] text-bad">{err(i, 'expect')}</p>{/if}
        </div>
        <div>
          <label for="st-kw-{i}" class="mb-1 block text-[12.5px] font-medium">Response contains <span class="font-normal text-faint">· optional</span></label>
          <input id="st-kw-{i}" class="input" bind:value={s.keyword} maxlength="200" />
        </div>
      </div>

      <p class="mt-3 mb-1.5 text-[12.5px] font-medium">JSON assertions</p>
      {#each s.json as a, j (j)}
        <div class="mb-2 grid grid-cols-[1fr_8rem_1fr_auto] items-center gap-2">
          <input class="input mono" bind:value={a.path} placeholder="data.status" aria-label="Path" aria-invalid={!!err(i, `j${j}`)} />
          <select class="input" bind:value={a.op} aria-label="Condition">
            <option value="equals">equals</option>
            <option value="not_equals">not equals</option>
            <option value="exists">exists</option>
          </select>
          <input class="input mono" bind:value={a.value} disabled={a.op === 'exists'} aria-label="Value" />
          <button type="button" class="btn-ghost px-2 text-muted hover:text-bad" aria-label="Remove assertion" onclick={() => s.json.splice(j, 1)}>×</button>
          {#if err(i, `j${j}`)}<p class="col-span-4 -mt-1 text-[12px] text-bad">{err(i, `j${j}`)}</p>{/if}
        </div>
      {/each}
      {#if s.json.length < 5}<button type="button" class="chip hover:text-ink" onclick={() => s.json.push({ path: '', op: 'equals', value: '' })}>+ Add assertion</button>{/if}

      <p class="mt-3 mb-1.5 text-[12.5px] font-medium">Captures <span class="font-normal text-faint">· values later steps use as <code class="mono">{'{{name}}'}</code></span></p>
      {#each s.captures as c, j (j)}
        <div class="mb-2 grid grid-cols-[1fr_8rem_1fr_auto] items-center gap-2">
          <input class="input mono" bind:value={c.name} placeholder="token" aria-label="Variable name" aria-invalid={!!err(i, `c${j}`)} />
          <select class="input" bind:value={c.from} aria-label="From">
            <option value="json">JSON path</option>
            <option value="header">Header</option>
          </select>
          <input class="input mono" bind:value={c.path} placeholder={c.from === 'json' ? 'data.token' : 'X-Request-Id'} aria-label="Path or header" />
          <button type="button" class="btn-ghost px-2 text-muted hover:text-bad" aria-label="Remove capture" onclick={() => s.captures.splice(j, 1)}>×</button>
          {#if err(i, `c${j}`)}<p class="col-span-4 -mt-1 text-[12px] text-bad">{err(i, `c${j}`)}</p>{/if}
        </div>
      {/each}
      {#if s.captures.length < 10}<button type="button" class="chip hover:text-ink" onclick={() => s.captures.push({ name: '', from: 'json', path: '' })}>+ Add capture</button>{/if}
    </fieldset>
  {/each}
  {#if tried && errs.steps}<p class="text-[12px] text-bad">{errs.steps}</p>{/if}
  {#if steps.length < 10}
    <button type="button" class="chip justify-self-start hover:text-ink" onclick={() => steps.push(blankStep(steps.at(-1)?.url.match(/^https?:\/\/[^/]+/)?.[0] ?? 'https://'))}>+ Add step</button>
  {/if}
  <p class="text-[12px] text-faint">Cookies a response sets go with the next requests. Header values marked secret (Authorization and Cookie always are) and secret bodies are never shown again.</p>
</div>
