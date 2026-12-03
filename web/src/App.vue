<script setup lang="ts">
import { watchEffect, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import PageShell from './PageShell.vue'
import { failedPage } from './router'
import { loginBrand, site } from './site'
import loginMark from './assets/brand/fast-n3-mark.svg?no-inline'

const route = useRoute()
const favicon = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
const siteIcon = favicon?.href
watchEffect(() => {
  const login = route.path === '/login'
  document.title = [route.meta.title, login ? loginBrand : site.name].filter(Boolean).join(' · ')
  if (favicon && siteIcon) favicon.href = login ? loginMark : siteIcon
})
watch(() => route.meta.viewKey, () => ElMessageBox.close())
function retry() { location.reload() }
</script>

<template>
  <main v-if="failedPage" class="page-load-error surface" role="alert">
    <h2>页面资源加载失败</h2><p>请重新加载此页以获取最新版本。</p>
    <a :href="failedPage">重新加载此页</a>
  </main>
  <main v-else-if="route.meta.error || (!route.matched.length && route.meta.viewKey)" class="page-load-error surface">
    <h2>暂时无法加载页面</h2><p>{{ route.meta.error || '页面不存在，请检查地址。' }}</p>
    <RouterLink to="/">返回主页</RouterLink> <el-button @click="retry">重试</el-button>
  </main>
  <PageShell v-else-if="route.meta.me && !route.meta.bare" :me="route.meta.me" :admin="route.meta.admin" :active="route.meta.menu!">
    <RouterView :key="route.meta.viewKey" />
  </PageShell>
  <RouterView v-else-if="route.matched.length" :key="route.meta.viewKey" />
  <main v-else class="page-content-loading surface" role="status"><p>正在加载…</p></main>
</template>
