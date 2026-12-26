import { mount } from 'svelte'
import './app.css'
import App from './App.svelte'
import { initPWA } from './lib/pwa.svelte.js'

initPWA()
mount(App, { target: document.getElementById('app') })
