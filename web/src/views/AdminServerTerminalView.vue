<script setup lang="ts">
import { useRoute } from 'vue-router'
import PageContent from '../PageContent.vue'
import { api } from '../api'
import { usePage } from '../page'

const route = useRoute()
const { loading, error } = usePage(async () => {
  if ('settings' in route.query) throw new Error('页面不存在')
  const terminal = await api<{url: string}>(`admin/nodes/${route.params.id}/servers/${route.params.serverID}/terminal`)
  if (!terminal.url) throw new Error('服务器终端不可用')
  window.location.replace(terminal.url)
})
</script>
<template>
  <PageContent :loading="loading" :error="error">
    <RouterLink v-if="error" to="/admin/node_status">返回节点状态</RouterLink>
  </PageContent>
</template>
