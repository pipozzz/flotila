import { h } from 'vue'
import DefaultTheme from 'vitepress/theme'
import '@fontsource-variable/geist'
import '@fontsource-variable/geist-mono'
import './style.css'
import HomeDemo from './components/HomeDemo.vue'

export default {
  extends: DefaultTheme,
  // The home page's demo between the hero and the features.
  Layout: () => h(DefaultTheme.Layout, null, { 'home-features-before': () => h(HomeDemo) }),
}
