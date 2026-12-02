import { createApp } from 'vue'
import ElementPlus from 'element-plus'
import 'element-plus/dist/index.css'
import 'element-plus/theme-chalk/dark/css-vars.css'
import './style.css'
import App from './App.vue'
import { router } from './router'
import { applyTheme, loadSite } from './site'

applyTheme(localStorage.getItem('nekopass-theme-v3') !== 'light')
// A document restored after logout must verify the session again.
window.addEventListener('pageshow', event => { if (event.persisted) location.reload() })
createApp(App).use(ElementPlus).use(router).mount('#app')
void loadSite()
