import {reactive, ref} from 'vue'
export const loginBrand = 'fast_n3'
export const site=reactive({name:'Nekopass',copyrightNumber:''})
export const darkTheme = ref(false)
export async function loadSite(){
 try {
  const response=await fetch('/api/v1/site')
  if(response.ok) {
   const data=await response.json()
   site.name=data.site_name || 'Nekopass'
   site.copyrightNumber=data.copyright_number || ''
   // The document ships a static title; replace it with the configured name so
   // the browser tab matches the panel instead of the build-time default.
   document.title=site.name
  }
 } catch { /* keep local fallback */ }
}

export function applyTheme(dark: boolean) {
 darkTheme.value = dark
 document.documentElement.classList.toggle('dark', dark)
 localStorage.setItem('nekopass-theme-v3', dark ? 'dark' : 'light')
 document.querySelector('meta[name="theme-color"]')?.setAttribute('content', dark ? getComputedStyle(document.documentElement).getPropertyValue('--page-bg').trim() : '#ffffff')
}
