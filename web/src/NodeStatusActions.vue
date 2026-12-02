<script setup lang="ts">
import { computed } from 'vue'
import { ElMessage } from 'element-plus'
import type { StatusNode, StatusServer } from './api'
import { terminalHint, terminalURL, updating } from './node-status'
import { upgradeBlocker } from './node-status-actions'

// info: also offer the details dialog (the table has a column for it).
const props = withDefaults(defineProps<{ node: StatusNode; server: StatusServer; title: string; busy: boolean; info?: boolean }>(), { info: true })
const emit = defineEmits<{ weight: []; info: []; upgrade: []; remove: [] }>()
const hint = computed(() => terminalHint(props.server))
const upgradeHint = computed(() => upgradeBlocker(props.server))
</script>

<template>
  <div class="status-actions">
    <a v-if="server.terminal" class="status-action" :href="terminalURL(node.id, server.id)" target="_blank" rel="noopener noreferrer" :aria-label="`打开 ${title} 的终端`">打开终端</a>
    <button v-else type="button" class="status-action is-disabled" aria-disabled="true" :title="hint" :aria-label="`打开 ${title} 的终端：${hint}`" @click="ElMessage.warning(hint)">打开终端</button>
    <button v-if="node.tunnel_exit_enabled" type="button" class="status-action" title="调整权重" :aria-label="`调整 ${title} 的权重，当前 ${server.weight}`" @click="emit('weight')">权重 {{ server.weight }}</button>
    <button type="button" class="status-action" :class="{ 'is-disabled': !!upgradeHint }" :aria-disabled="!!upgradeHint || busy" :title="upgradeHint || '升级此服务器的节点端'"
      :aria-label="`升级 ${title} 的节点端`" @click="!busy && emit('upgrade')">{{ updating(server) ? '升级中' : '升级' }}</button>
    <button v-if="server.deletable" type="button" class="status-action danger" title="删除已停用或离线的服务器" :aria-disabled="busy" :aria-label="`删除已停用或离线的服务器 ${title}`" @click="!busy && emit('remove')">删除</button>
    <button v-if="info" type="button" class="status-action" title="信息 / 本地备注" :aria-label="`${title} 的信息与本地备注`" @click="emit('info')">信息</button>
  </div>
</template>

<style scoped>
.status-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 12px; }
.status-action { padding: 2px 0; border: 0; background: none; font: inherit; font-size: 12px; color: var(--el-color-primary); cursor: pointer; white-space: nowrap; }
.status-action:hover { text-decoration: underline; }
.status-action.is-disabled { color: var(--el-text-color-disabled); cursor: help; }
.status-action.is-disabled:hover { text-decoration: none; }
.status-action.danger { color: var(--el-color-danger); }
</style>
