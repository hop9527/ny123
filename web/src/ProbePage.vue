<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { ProbeNode } from './api'
import Icon from './Icon.vue'
import ProbeGroupTable from './ProbeGroupTable.vue'
import ProbeNodeCard from './ProbeNodeCard.vue'
import { useProbeHistory } from './use-probe-history'

const props = defineProps<{ nodes: ProbeNode[] }>()
const { histories, errors } = useProbeHistory(() => props.nodes)
const viewKey = 'nekopass.probe.view'
const view = ref<'cards' | 'table'>('cards')
try {
  if (localStorage.getItem(viewKey) === 'table') view.value = 'table'
} catch { /* Keep the default when storage is unavailable. */ }
watch(view, value => {
  try { localStorage.setItem(viewKey, value) } catch { /* The selection still applies to this visit. */ }
})

const now = ref(Date.now())
const clock = setInterval(() => { now.value = Date.now() }, 1000)
const viewport = window.matchMedia('(max-width: 800px)')
const compact = ref(viewport.matches)
function resize(event: MediaQueryListEvent) { compact.value = event.matches }
viewport.addEventListener('change', resize)
onBeforeUnmount(() => {
  clearInterval(clock)
  viewport.removeEventListener('change', resize)
})

const grouped = computed(() => {
  const groups = new Map<number, { id: number; name: string; nodes: ProbeNode[] }>()
  for (const node of props.nodes) {
    if (!groups.has(node.group_id)) groups.set(node.group_id, { id: node.group_id, name: node.group_name, nodes: [] })
    groups.get(node.group_id)!.nodes.push(node)
  }
  return [...groups.values()]
})

const detailsOpen = ref(false)
const selected = ref<{ groupId: number; nodeId: number }>()
const details = computed(() => props.nodes.find(node => node.group_id === selected.value?.groupId && node.id === selected.value?.nodeId))
function openDetails(node: ProbeNode) {
  selected.value = { groupId: node.group_id, nodeId: node.id }
  detailsOpen.value = true
}
watch(details, node => { if (!node) detailsOpen.value = false })
</script>

<template>
  <div class="probe-page">
    <div class="probe-page-heading">
      <div><h2>节点状态</h2><p class="subtle">查看节点运行状态与实时趋势</p></div>
      <div class="probe-view-controls">
        <span class="probe-live"><span></span>自动更新</span>
        <el-radio-group v-model="view" aria-label="显示方式">
          <el-radio-button value="cards">卡片</el-radio-button>
          <el-radio-button value="table">表格</el-radio-button>
        </el-radio-group>
      </div>
    </div>
    <el-empty v-if="!grouped.length" description="当前套餐暂无可查看的节点组" />
    <section v-for="group in grouped" :key="group.id" class="probe-group" :aria-label="group.name">
      <div class="probe-group-heading">
        <Icon name="folder" /><h3>{{ group.name }}</h3>
        <span class="subtle">{{ group.nodes.filter(node => node.online && node.enabled).length }} / {{ group.nodes.length }} 在线</span>
      </div>
      <ProbeGroupTable v-if="view === 'table'" :nodes="group.nodes" :group-name="group.name" :now="now" :compact="compact" @details="openDetails" />
      <div v-else class="probe-grid">
        <ProbeNodeCard v-for="node in group.nodes" :key="node.id" :node="node" :now="now"
          :points="histories.get(node.probe_server_id ?? node.id) || []" :error="errors.get(node.probe_server_id ?? node.id)" />
      </div>
    </section>
    <el-dialog v-model="detailsOpen" title="节点详情" width="min(480px, calc(100% - 24px))" top="5vh" destroy-on-close>
      <ProbeNodeCard v-if="details" class="probe-dialog-card" :node="details" :now="now"
        :points="histories.get(details.probe_server_id ?? details.id) || []" :error="errors.get(details.probe_server_id ?? details.id)" />
    </el-dialog>
  </div>
</template>

<style scoped>
.probe-page, .probe-group { min-width: 0; }
.probe-page-heading { flex-wrap: wrap; }
.probe-view-controls { display: flex; align-items: center; flex-wrap: wrap; gap: 10px 18px; }
.probe-dialog-card { padding: 0; border: none; background: transparent; box-shadow: none; }
@media (max-width: 600px) {
  .probe-view-controls { width: 100%; justify-content: space-between; }
}
</style>
