<script setup lang="ts">
import type { StatusServer } from './api'
import { stateClass, stateText } from './node-status'

// swatch drops the label and leaves only the coloured block. The status
// column uses it under a 「状态」 header, so the word would be redundant; the
// cards keep it because nothing there names the state.
defineProps<{ server: StatusServer; swatch?: boolean }>()
</script>

<template>
  <span class="status-badge" :class="[stateClass(server), { swatch }]" :title="stateText(server)">
    <span class="status-badge-label">{{ stateText(server) }}</span>
  </span>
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
/* The block alone carries the state: no text, no inner dot. The label stays in
   the accessibility tree so the column still reads as "在线" / "离线". */
.status-badge.swatch.online,
.status-badge.swatch.offline { width: 12px; height: 12px; padding: 0; gap: 0; border-radius: 3px; }
.status-badge.swatch.online::before,
.status-badge.swatch.offline::before { display: none; }
.status-badge.swatch.online .status-badge-label,
.status-badge.swatch.offline .status-badge-label {
  position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px;
  overflow: hidden; clip-path: inset(50%); white-space: nowrap;
}
</style>
