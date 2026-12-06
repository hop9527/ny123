<script setup lang="ts">
import type { StatusServer } from './api'
import { stateClass, stateText } from './node-status'

// swatch drops the label and leaves only the coloured tile. The status
// column uses it under a 「状态」 header, so the word would be redundant; the
// cards keep it because nothing there names the state. The tile carries a
// ring icon so a solid block alone does not read as a placeholder.
const props = defineProps<{ server: StatusServer; swatch?: boolean }>()
const kind = () => stateClass(props.server)
</script>

<template>
  <!-- Without the label the tile still has to say what it means, so the swatch
       exposes the state as its accessible name. -->
  <span class="status-badge" :class="[kind(), { swatch }]" :title="stateText(server)"
    :role="swatch ? 'img' : undefined" :aria-label="swatch ? stateText(server) : undefined">
    <svg v-if="swatch" class="status-badge-icon" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
      <circle cx="8" cy="8" r="5.2" fill="none" stroke="currentColor" stroke-width="1.8" />
      <circle v-if="kind() === 'online'" cx="8" cy="8" r="2" fill="currentColor" />
      <line v-if="kind() === 'offline'" x1="4.7" y1="11.3" x2="11.3" y2="4.7"
        stroke="currentColor" stroke-width="1.8" stroke-linecap="round" />
    </svg>
    <span v-if="!swatch" class="status-badge-label">{{ stateText(server) }}</span>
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
/* The tile alone carries the state: no label, no inner dot, just a ring icon
   (with a centre dot when online and a slash when offline). The title names
   the state, and the table prints it as the cell's primary text, so no
   hidden label is needed here. */
.status-badge.swatch { width: 22px; height: 22px; padding: 0; gap: 0; border-radius: 7px; }
.status-badge.swatch.muted { background: var(--el-fill-color); color: var(--el-text-color-secondary); }
.status-badge.swatch::before { display: none; }
.status-badge-icon { display: block; flex: none; width: 16px; height: 16px; }
/* A soft ring pulse makes a live server noticeable without drawing the eye
   away from the readings. */
.status-badge.swatch.online { animation: status-pulse 2.6s ease-out infinite; }
@keyframes status-pulse {
  0% { box-shadow: 0 0 0 0 color-mix(in srgb, var(--el-color-success) 45%, transparent); }
  70%, 100% { box-shadow: 0 0 0 5px transparent; }
}
@media (prefers-reduced-motion: reduce) {
  .status-badge.swatch.online { animation: none; }
}
</style>
