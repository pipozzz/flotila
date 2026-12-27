import { h } from 'vue'
import DefaultTheme from 'vitepress/theme'
import '@fontsource-variable/geist'
import '@fontsource-variable/geist-mono'
import './style.css'
import HomeDemo from './components/HomeDemo.vue'
import TerminalUi from './components/TerminalUi.vue'

export default {
  extends: DefaultTheme,
  enhanceApp({ app }) {
    app.component('TerminalUi', TerminalUi)
  },
  // The home page's demo between the hero and the features.
  Layout: () => h(DefaultTheme.Layout, null, { 'home-features-before': () => h(HomeDemo) }),
}
