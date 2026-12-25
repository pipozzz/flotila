<script>
  // Account → Appearance (#758): theme, contrast and motion. Applied at
  // once; kept in this browser and, for a user account, in the user's
  // preferences on the server (GET/PUT /api/me/prefs "appearance"), so the
  // choice follows them to other browsers. "System" follows the OS.
  import { theme, setAppearance } from '../lib/theme.svelte.js'
  import { pins } from '../lib/pins.svelte.js'

  const groups = [
    { key: 'mode', legend: 'Theme', options: [['system', 'System'], ['light', 'Light'], ['dark', 'Dark']] },
    { key: 'contrast', legend: 'Contrast', options: [['system', 'System'], ['normal', 'Normal'], ['high', 'High']],
      hint: 'High contrast: black or white surfaces, strong borders and text at 7:1 (WCAG AAA), in the light and the dark theme. System follows the browser\'s "more contrast" setting.' },
    { key: 'motion', legend: 'Motion', options: [['system', 'System'], ['reduce', 'Reduce']],
      hint: 'Reduce turns off transitions, animations and smooth scrolling here even when the system allows them.' },
  ]
</script>

<section class="card mt-6 p-6" aria-labelledby="h-appearance">
  <h2 id="h-appearance" class="text-[15px] font-semibold">Appearance</h2>
  <p class="mt-1 text-[13px] text-muted">{pins.available ? 'Saved with your account, so it follows you to other browsers.' : 'Kept in this browser.'}</p>
  <div class="mt-4 grid gap-5">
    {#each groups as g (g.key)}
      <fieldset>
        <legend class="text-[13px] font-medium">{g.legend}</legend>
        <div class="mt-2 flex flex-wrap gap-x-5 gap-y-2">
          {#each g.options as [value, label] (value)}
            <label class="flex items-center gap-2 text-[13px]">
              <input type="radio" name="appearance-{g.key}" class="size-4 accent-[var(--accent)]" {value}
                checked={theme[g.key] === value} onchange={() => setAppearance({ [g.key]: value })} />
              {label}
            </label>
          {/each}
        </div>
        {#if g.hint}<p class="mt-1.5 text-[12.5px] text-muted">{g.hint}</p>{/if}
      </fieldset>
    {/each}
  </div>
</section>
