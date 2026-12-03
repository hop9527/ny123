<script setup lang="ts">
import Icon from './Icon.vue'

defineOptions({ inheritAttrs: false })
defineProps<{ icon?: string; hint: string }>()
</script>

<template>
  <el-tooltip v-if="icon" :content="hint" :trigger="['hover', 'focus']" :trigger-keys="[]" :show-after="200" :persistent="false" placement="top">
    <button v-bind="$attrs" type="button" class="status-action icon-action"><Icon :name="icon" /></button>
  </el-tooltip>
  <button v-else v-bind="$attrs" type="button" class="status-action" :title="hint"><slot /></button>
</template>

<style scoped>
.status-action { padding: 2px 0; border: 0; background: none; font: inherit; font-size: 12px; color: var(--el-color-primary); cursor: pointer; white-space: nowrap; }
.status-action:hover { text-decoration: underline; }
.status-action.danger { color: var(--el-color-danger); }
.status-action.icon-action { display: inline-grid; place-items: center; width: 28px; height: 28px; padding: 0; border-radius: 4px; }
.icon-action .ui-icon { width: 17px; height: 17px; }
.icon-action:not([aria-disabled="true"]):is(:hover, :focus-visible) { background: var(--el-color-primary-light-9); }
.icon-action.danger:not([aria-disabled="true"]):is(:hover, :focus-visible) { background: var(--el-color-danger-light-9); }
.icon-action:focus-visible { outline-offset: -2px; }
.status-action[aria-disabled="true"] { color: var(--el-text-color-disabled); cursor: help; text-decoration: none; }
@media (max-width: 800px) {
  .status-action.icon-action { width: 44px; height: 44px; }
}
</style>
