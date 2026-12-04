<script setup lang="ts">
import { computed } from 'vue'
import { ElMessage } from 'element-plus'
import type { StatusNode, StatusServer } from './api'
import { terminalHint, updating } from './node-status'
import { upgradeBlocker } from './node-status-actions'
import NodeStatusActionButton from './NodeStatusActionButton.vue'

const props = defineProps<{ node: StatusNode; server: StatusServer; title: string; busy: boolean; table?: boolean }>()
const emit = defineEmits<{ terminal: [server: StatusServer]; weight: []; info: []; upgrade: []; remove: [] }>()
const hint = computed(() => terminalHint(props.server))
const upgradeHint = computed(() => upgradeBlocker(props.server))
// The node's first server is the node itself, so only the node can be
// removed; every other server may go once it is switched off or gone.
const deleteBlocked = computed(() => props.server.primary
  ? '首台服务器是节点本身：需要另一台服务器在线接管，或删除整个节点'
  : '服务器仍在线，离线 1 分钟后可删除')

function openTerminal() {
  if (props.server.terminal) emit('terminal', props.server)
  else ElMessage.warning(hint.value)
}
</script>

<template>
  <div class="status-actions" :class="{ 'table-actions': table }">
    <NodeStatusActionButton :icon="table ? 'terminal' : undefined" :hint="hint || '打开终端'"
      :aria-disabled="!server.terminal" :aria-haspopup="server.terminal ? 'dialog' : undefined"
      :aria-label="`打开 ${title} 的终端${server.terminal ? '' : '：' + hint}`"
      @click="openTerminal">打开终端</NodeStatusActionButton>
    <NodeStatusActionButton v-if="!table && node.tunnel_exit_enabled"
      :hint="`调整权重（当前 ${server.weight}）`" :aria-label="`调整 ${title} 的权重，当前 ${server.weight}`"
      @click="emit('weight')">权重 {{ server.weight }}</NodeStatusActionButton>
    <NodeStatusActionButton :icon="table ? 'upgrade' : undefined" :hint="upgradeHint || '升级此服务器的节点端'"
      :aria-disabled="!!upgradeHint || busy" :aria-label="`升级 ${title} 的节点端`"
      @click="!busy && emit('upgrade')">{{ updating(server) ? '升级中' : '升级' }}</NodeStatusActionButton>
    <NodeStatusActionButton v-if="server.deletable" class="danger" :icon="table ? 'delete' : undefined"
      hint="删除已停用或离线的服务器" :aria-disabled="busy" :aria-label="`删除已停用或离线的服务器 ${title}`"
      @click="!busy && emit('remove')">删除</NodeStatusActionButton>
    <NodeStatusActionButton v-if="table" icon="more" hint="更多" :aria-label="`${title} 的更多`">
      <template #menu>
        <el-dropdown-item v-if="node.tunnel_exit_enabled" @click="emit('weight')">调整权重</el-dropdown-item>
        <el-dropdown-item @click="emit('info')">信息</el-dropdown-item>
        <el-dropdown-item v-if="server.deletable" class="danger" :disabled="busy" @click="!busy && emit('remove')">
          删除服务器
        </el-dropdown-item>
        <el-dropdown-item v-else-if="!server.enabled || !server.online" disabled>{{ deleteBlocked }}</el-dropdown-item>
      </template>
    </NodeStatusActionButton>
    <NodeStatusActionButton v-else hint="信息 / 本地备注" :aria-label="`${title} 的信息与本地备注`"
      @click="emit('info')">信息</NodeStatusActionButton>
  </div>
</template>

<style scoped>
.status-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 12px; }
.table-actions { justify-content: flex-end; gap: 2px; }
</style>
