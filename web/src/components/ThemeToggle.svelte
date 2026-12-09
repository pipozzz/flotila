<script>
  import Icon from './Icon.svelte'
  import { theme, cycleTheme } from '../lib/theme.svelte.js'
  const labels = { system: 'System theme', light: 'Light theme', dark: 'Dark theme' }
  const icon = { system: 'monitor', light: 'sun', dark: 'moon' }
</script>

<button type="button" onclick={cycleTheme} title={labels[theme.mode]} aria-label="{labels[theme.mode]}, switch" class="btn-ghost size-8 px-0">
  <Icon name={icon[theme.mode]} />
</button>
