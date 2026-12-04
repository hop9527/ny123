<script setup lang="ts">
import { ref, shallowRef } from 'vue'
import Icon from './Icon.vue'
import { terminalURL } from './node-status'

defineProps<{ nodeId: number; serverId: number; title: string }>()
const open = defineModel<boolean>({ required: true })
const ready = ref(false)
const panel = shallowRef<typeof import('./ServerTerminalPanel.vue')['default']>()
const loadFailed = ref(false)
async function opened() {
  ready.value = open.value
  if (!ready.value || panel.value) return
  loadFailed.value = false
  try {
    panel.value = (await import('./ServerTerminalPanel.vue')).default
  } catch {
    loadFailed.value = true
  }
}
</script>

<template>
  <!-- overflow lets the window be dragged past the viewport edge, so the page
       behind it stays readable while the terminal is in use. -->
  <el-dialog v-model="open" :title="`终端 · ${title}`" class="node-terminal-dialog" align-center draggable overflow
    width="min(1040px, calc(100% - 24px))" append-to-body destroy-on-close :close-on-click-modal="false"
    modal-class="node-terminal-modal" @opened="opened" @close="ready = false">
    <template #header="{ titleId, titleClass }">
      <div class="node-terminal-heading">
        <h2 :id="titleId" :class="titleClass">终端 · {{ title }}</h2>
        <a class="node-terminal-popout" :href="terminalURL(nodeId, serverId)" target="_blank" rel="noopener noreferrer"
          aria-label="在新标签页打开独立终端" title="在新标签页打开独立终端" @mousedown.stop>
          <Icon name="external-link" />
        </a>
      </div>
    </template>
    <component :is="panel" v-if="open && ready && panel" :key="`${nodeId}/${serverId}`"
      :node-id="nodeId" :server-id="serverId" embedded />
    <p v-else-if="open && loadFailed" class="node-terminal-placeholder" role="alert">终端界面加载失败，请在新标签页打开或刷新页面重试。</p>
    <p v-else-if="open" class="node-terminal-placeholder" role="status">正在加载终端…</p>
  </el-dialog>
</template>

<style>
.el-dialog.node-terminal-dialog { padding: 0; overflow: hidden; }
/* A lighter backdrop: the terminal is a tool used next to the page, not a page
   of its own, so what is behind it stays readable. */
.el-overlay.node-terminal-modal { background-color: rgba(0, 0, 0, 0.18); }
.node-terminal-dialog .el-dialog__header { padding: 5px 50px 5px 16px; }
.node-terminal-dialog.is-draggable .el-dialog__header { touch-action: none; }
.node-terminal-popout { cursor: pointer; }
.node-terminal-heading { display: flex; align-items: center; justify-content: space-between; gap: 12px; min-height: 38px; }
.node-terminal-heading h2 { margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.node-terminal-popout {
  display: inline-flex; align-items: center; justify-content: center; flex: none;
  width: 36px; height: 36px; border-radius: 4px; color: var(--el-text-color-secondary);
}
.node-terminal-popout:hover, .node-terminal-popout:focus-visible { color: var(--el-color-primary); background: var(--el-fill-color-light); }
.node-terminal-dialog .el-dialog__body { height: min(68vh, 640px); height: min(68dvh, 640px); background: #0b1322; }
.node-terminal-placeholder { display: grid; place-content: center; height: 100%; padding: 16px; margin: 0; text-align: center; color: #a7b6ca; }
</style>
