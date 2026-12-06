<script setup lang="ts">
import type { StatusServer } from './api'
import { stateClass, stateText } from './node-status'

defineProps<{ server: StatusServer; plain?: boolean }>()
</script>

<template>
  <span class="status-badge" :class="[stateClass(server), { plain }]">{{ stateText(server) }}</span>
</template>

<style scoped>
.status-badge {
  display: inline-flex; align-items: center; gap: 5px;
  vertical-align: middle; flex: none;
  font-size: 12px; line-height: 20px; font-weight: 500;
  color: var(--muted-foreground); white-space: nowrap;
}
.status-badge:not(.plain) { padding: 0 7px; border-radius: 4px; background: var(--badge-bg, var(--el-fill-color-light)); }
.status-badge::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: var(--badge-dot, currentColor); }
.status-badge.online { color: var(--el-color-success-dark-2); --badge-dot: var(--el-color-success); --badge-bg: var(--el-color-success-light-9); }
.status-badge.offline { color: var(--el-color-danger-dark-2); --badge-dot: var(--el-color-danger); --badge-bg: var(--el-color-danger-light-9); }
</style>
