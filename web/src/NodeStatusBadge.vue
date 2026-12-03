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
  display: inline-flex; align-items: center; gap: 5px; vertical-align: middle; flex: none;
  padding: 0 7px; border-radius: 4px; font-size: 12px; line-height: 20px; font-weight: 600;
  color: var(--muted); background: var(--el-fill-color-light); white-space: nowrap;
}
.status-badge::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.status-badge.online { color: #06703d; background: #e2f4e8; }
.status-badge.offline { color: #b32532; background: #fce8e8; }
.dark .status-badge.online { color: #69de92; background: #163427; }
.dark .status-badge.offline { color: #ff9399; background: #42252d; }
</style>
