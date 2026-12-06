<script setup lang="ts">
import type { StatusServer } from './api'
import { stateClass, stateText } from './node-status'

defineProps<{ server: StatusServer }>()
</script>

<template>
  <span class="status-badge" :class="stateClass(server)">{{ stateText(server) }}</span>
</template>

<style scoped>
.status-badge {
  display: inline-flex; align-items: center; gap: 5px;
  vertical-align: middle; flex: none;
  padding: 0 8px; border-radius: 4px;
  background: var(--badge-bg, var(--el-fill-color-light));
  font-size: 12px; line-height: 20px; font-weight: 500;
  color: var(--muted-foreground); white-space: nowrap;
}
.status-badge::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: var(--badge-dot, currentColor); }
/* Online and offline are solid blocks so the state column reads at a glance:
   white text on the light theme's green/red. The dark theme uses brighter
   fills, where white would fall below readable contrast, so the text turns
   near-black there instead. */
.status-badge.online { --badge-bg: var(--el-color-success); color: #fff; --badge-dot: #fff; }
.status-badge.offline { --badge-bg: var(--el-color-danger); color: #fff; --badge-dot: #fff; }
html.dark .status-badge.online,
html.dark .status-badge.offline { color: #09090b; --badge-dot: #09090b; }
</style>
