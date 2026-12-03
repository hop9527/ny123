<script setup lang="ts">
import Icon from './Icon.vue'

defineOptions({ inheritAttrs: false })
defineProps<{ icon?: string; hint: string }>()
</script>

<template>
  <el-dropdown v-if="icon && $slots.menu" class="action-menu" trigger="click" placement="bottom-end" :persistent="false">
    <button v-bind="$attrs" type="button" class="status-action icon-action" :title="hint"><Icon :name="icon" /></button>
    <template #dropdown><el-dropdown-menu><slot name="menu" /></el-dropdown-menu></template>
  </el-dropdown>
  <el-tooltip v-else-if="icon" :content="hint" :trigger="['hover', 'focus']" :trigger-keys="[]" :show-after="200" :persistent="false" placement="top">
    <button v-bind="$attrs" type="button" class="status-action icon-action"><Icon :name="icon" /></button>
  </el-tooltip>
  <button v-else v-bind="$attrs" type="button" class="status-action text-action" :title="hint"><slot /></button>
</template>

<style scoped>
.status-action { padding: 2px 0; border: 0; background: none; font: inherit; font-size: 12px; cursor: pointer; white-space: nowrap; }
.text-action { color: var(--el-color-primary); }
.text-action:hover { text-decoration: underline; }
.text-action.danger { color: var(--el-color-danger); }
.action-menu { color: inherit; }
.status-action.icon-action { display: inline-grid; place-items: center; width: 28px; height: 28px; padding: 0; color: inherit; }
.icon-action .ui-icon { width: 17px; height: 17px; }
.icon-action:focus-visible { outline-offset: -2px; }
.status-action[aria-disabled="true"] { color: var(--el-text-color-disabled); cursor: help; text-decoration: none; }
@media (max-width: 800px) {
  .status-action.icon-action { width: 44px; height: 44px; }
}
</style>
