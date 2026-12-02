<script setup lang="ts">
defineProps<{ loading: boolean; error: string; pendingTickets?: number }>()
</script>
<template>
  <Teleport v-if="pendingTickets" to="#sidebar-ticket-count">
    <span class="sidebar-pending-count">{{ pendingTickets > 99 ? '99+' : pendingTickets }}</span>
  </Teleport>
  <el-alert v-if="error" class="page-load-alert" :title="error" type="error" :closable="false" />
  <div v-if="loading" class="page-content-loading surface" role="status" aria-live="polite">
    <el-skeleton :rows="5" animated /><p>正在加载…</p>
  </div>
  <slot v-else />
</template>
