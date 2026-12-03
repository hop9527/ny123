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
  display: inline-flex; align-items: center; gap: 5px; vertical-align: middle; flex: none;
  font-size: 12px; line-height: 20px; font-weight: 600; color: var(--muted); white-space: nowrap;
}
.status-badge:not(.plain) { padding: 0 7px; border-radius: 4px; background: var(--badge-bg, var(--el-fill-color-light)); }
.status-badge::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.status-badge.online { color: #06703d; --badge-bg: #e2f4e8; }
.status-badge.offline { color: #b32532; --badge-bg: #fce8e8; }
.dark .status-badge.online { color: #69de92; --badge-bg: #163427; }
.dark .status-badge.offline { color: #ff9399; --badge-bg: #42252d; }
</style>
