<script setup lang="ts">
import { ref, watchPostEffect } from 'vue'
import { useRoute } from 'vue-router'
import ServerTerminalPanel from '../ServerTerminalPanel.vue'
import { site } from '../site'

const route = useRoute()
const name = ref('')
// Run after App sets the title for the current page or site name.
watchPostEffect(() => {
  void site.name
  document.title = name.value ? `终端 · ${name.value}` : '终端'
})
</script>
<template>
  <main v-if="'settings' in route.query" class="page-load-error surface">
    <h2>页面不存在</h2><RouterLink to="/admin/node_status">返回节点状态</RouterLink>
  </main>
  <ServerTerminalPanel v-else :node-id="Number(route.params.id)" :server-id="Number(route.params.serverID)"
    @server-name="name = $event" />
</template>
