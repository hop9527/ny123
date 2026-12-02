import { onMounted, onUnmounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { useRoute } from 'vue-router'
import type { Me } from './api'
import { replacePageURL, router } from './router'
export { replacePageURL } from './router'

export function usePage(load: (me: Me) => Promise<void>, options: { interval?: number } = {}) {
 const me = ref(useRoute().meta.me!), loading = ref(true), error = ref(''), busy = ref(false)
 let timer: ReturnType<typeof setInterval> | undefined
 let refreshing:Promise<void>|undefined, refreshAgain=false, disposed=false
 function refresh():Promise<void> {
  if(!me.value||disposed)return Promise.resolve()
  if(refreshing){refreshAgain=true;return refreshing}
  refreshing=(async()=>{
   do{refreshAgain=false;try{await load(me.value!);error.value=''}catch(e){error.value=(e as Error).message}}while(refreshAgain&&!disposed)
  })().finally(()=>{refreshing=undefined})
  return refreshing
 }
 async function run(task: () => Promise<void>) { busy.value = true; try { await task() } catch (e) { ElMessage.error((e as Error).message) } finally { busy.value = false } }
 onMounted(async () => {
  await refresh()
  loading.value = false
  if (options.interval && !disposed) timer = setInterval(() => {
   if (!document.hidden && !refreshing) void refresh()
  }, options.interval)
 })
 onUnmounted(() => { disposed=true; if (timer) clearInterval(timer) })
 return { me, loading, error, busy, refresh, run }
}

export function safeReturnPath(raw: string | null, isAdmin: boolean) {
 if (!raw || !raw.startsWith('/') || raw.startsWith('//') || /[\\\r\n]/.test(raw)) return '/'
 try {
  const u = new URL(raw, location.origin)
  if (u.origin !== location.origin || u.hash || u.username || u.password) return '/'
  const { meta } = router.resolve(u.pathname)
  return meta.menu && (!meta.admin || isAdmin) ? u.pathname + u.search : '/'
 } catch { return '/' }
}

export function consumeCreateIntent(){
 const url=new URL(location.href)
 if(url.searchParams.get('create')!=='1')return false
 url.searchParams.delete('create');void replacePageURL(url.pathname+url.search+url.hash)
 return true
}
