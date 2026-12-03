<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import type { StatusNode, StatusServer } from '../api'
import Icon from '../Icon.vue'
import PageContent from '../PageContent.vue'
import NodeStatusCard from '../NodeStatusCard.vue'
import NodeStatusTable from '../NodeStatusTable.vue'
import NodeStatusWeightDialog from '../NodeStatusWeightDialog.vue'
import NodeStatusInfoDialog from '../NodeStatusInfoDialog.vue'
import NodeStatusSettingsDialog from '../NodeStatusSettingsDialog.vue'
import { useStatusFeed } from '../node-status-feed'
import { useServerActions } from '../node-status-actions'
import { clearPrefs, inSavedOrder, loadPrefs, moveItem, num, prefPrefix, savePrefs, serverSubtitle, serverTitle, snapshotPrefs, sortLabels, sortServers, useReorder, type StatusRow, type TitleMode } from '../node-status'

// Servers of every node, like nyanpass' probe page: cards or a table, a node
// filter, sorting, local notes and per-server actions. Preferences stay in
// this browser (localStorage, "nekopass.status." keys).
const prefs = reactive(loadPrefs())
let storedPrefs = snapshotPrefs(prefs)
watch(prefs, () => { storedPrefs = savePrefs(prefs, storedPrefs) }, { deep: true })
// Another tab changed the preferences: take them over, so saving here does
// not undo notes or orders saved there.
function prefsChanged(e: StorageEvent) {
  if (e.key !== null && !e.key.startsWith(prefPrefix)) return
  const fresh = loadPrefs()
  storedPrefs = snapshotPrefs(fresh)
  Object.assign(prefs, fresh)
}
onMounted(() => window.addEventListener('storage', prefsChanged))
onBeforeUnmount(() => window.removeEventListener('storage', prefsChanged))
const feed = useStatusFeed(() => ({ foreground: prefs.foreground, background: prefs.background }))
const { nodes, loaded, error, mode, updated, paused } = feed
const now = ref(Date.now())
// Uptimes show minutes; data refreshes re-render more often anyway.
const clock = setInterval(() => { now.value = Date.now() }, 30000)
onBeforeUnmount(() => clearInterval(clock))

const note = (s: StatusServer) => prefs.notes[s.id] ?? ''
const title = (s: StatusServer) => serverTitle(s, prefs.title, note(s))
function row(s: StatusServer): StatusRow {
  const t = title(s)
  return { server: s, title: t, subtitle: serverSubtitle(s, t), note: note(s) }
}

function summarizeServers(servers: StatusServer[]) {
  let online = 0, measured = 0, tx = 0, rx = 0
  for (const server of servers) {
    if (!server.enabled || !server.online) continue
    online++
    if (!server.metrics?.network_ready) continue
    // The agent omits a zero rate from an otherwise valid sample.
    const upload = server.metrics.tx_mbps ?? 0
    const download = server.metrics.rx_mbps ?? 0
    if (!Number.isFinite(upload) || !Number.isFinite(download) || upload < 0 || download < 0) continue
    measured++
    tx += upload
    rx += download
  }
  return { online, measured, tx, rx }
}

// A saved filter for a node that no longer exists shows all nodes.
watch(nodes, list => { if (prefs.node && !list.some(n => n.id === prefs.node)) prefs.node = 0 })
const orderedNodes = computed(() => inSavedOrder(nodes.value, prefs.nodeOrder))
const groups = computed(() => orderedNodes.value.filter(node => !prefs.node || node.id === prefs.node).map(node => ({
  node, summary: summarizeServers(node.servers), rows: sortServers(node.servers, prefs.sort, prefs.desc, prefs.order[node.id]).map(row),
})))
const totals = computed(() => {
  return groups.value.reduce((total, group) => ({
    all: total.all + group.node.servers.length,
    online: total.online + group.summary.online,
  }), { all: 0, online: 0 })
})
const liveText = computed(() => paused.value ? '页面在后台，已暂停刷新' : mode.value === 'socket' ? '实时连接' : mode.value === 'polling' ? '轮询刷新' : '正在连接')
const updatedText = computed(() => updated.value ? new Date(updated.value).toLocaleTimeString('zh-CN', { hour12: false }) : '')

const collapsed = ref(new Set<number>())
const narrowViewport = window.matchMedia('(max-width: 800px)')
const compactTable = ref(narrowViewport.matches)
function resizeTable(event: MediaQueryListEvent) {
  compactTable.value = event.matches
}
onMounted(() => narrowViewport.addEventListener('change', resizeTable))
onBeforeUnmount(() => narrowViewport.removeEventListener('change', resizeTable))

function toggle(id: number) {
  const next = new Set(collapsed.value)
  if (!next.delete(id)) next.add(id)
  collapsed.value = next
}

// Moving a server switches to the manual order, starting from the order shown.
function move(nodeID: number, from: number, to: number) {
  const group = groups.value.find(g => g.node.id === nodeID)
  if (!group || to < 0 || to >= group.rows.length) return
  prefs.order = { ...prefs.order, [nodeID]: moveItem(group.rows.map(r => r.server), from, to) }
  prefs.sort = 'manual'
}
const drag = useReorder(move)

function moveNode(fromID: number, toID: number) {
  if (prefs.node) return
  const current = orderedNodes.value
  const from = current.findIndex(n => n.id === fromID), to = current.findIndex(n => n.id === toID)
  if (from >= 0 && to >= 0 && from !== to) prefs.nodeOrder = moveItem(current, from, to)
}
// Group drags use their own scope and stable node IDs, even across a live refresh.
const nodeDrag = useReorder((_, fromID, toID) => moveNode(fromID, toID))

const actions = useServerActions(() => feed.refresh(), title)
const busy = actions.busy
const deletable = (node: StatusNode) => node.servers.filter(s => s.deletable).length

type Target = { node: StatusNode; server: StatusServer }
const weightFor = ref<Target>(), infoFor = ref<Target>()
const weightOpen = ref(false), infoOpen = ref(false), settingsOpen = ref(false)
function editWeight(node: StatusNode, server: StatusServer) {
  weightFor.value = { node, server }
  weightOpen.value = true
}
function weightSaved(weight: number) {
  ElMessage.success(weight === 0 ? '权重已设为 0：此服务器不再用于隧道转发' : '服务器权重已保存')
  feed.refresh()
}
function showInfo(node: StatusNode, server: StatusServer) {
  infoFor.value = { node, server }
  infoOpen.value = true
}
// The dialog follows live data while the server is listed.
const info = computed(() => {
  const target = infoFor.value
  if (!target) return undefined
  const node = nodes.value.find(n => n.id === target.node.id) ?? target.node
  return { node, server: node.servers.find(s => s.id === target.server.id) ?? target.server }
})
function saveNote(value: string) {
  const id = infoFor.value?.server.id
  if (!id) return
  const notes = { ...prefs.notes }
  if (value) notes[id] = value
  else delete notes[id]
  prefs.notes = notes
}
const settings = computed(() => ({ foreground: prefs.foreground, background: prefs.background, title: prefs.title }))
function saveSettings(value: { foreground: number; background: number; title: TitleMode }) {
  Object.assign(prefs, value)
  ElMessage.success('设置已保存在此浏览器')
}
function clearAll() {
  clearPrefs()
  const fresh = loadPrefs()
  storedPrefs = snapshotPrefs(fresh)
  Object.assign(prefs, fresh)
  collapsed.value = new Set()
  ElMessage.success('本地偏好已清除')
}
</script>

<template>
  <PageContent :loading="!loaded && !error" :error="loaded ? '' : error">
    <div class="status-page">
      <header class="status-toolbar">
        <div class="status-heading">
          <h1>节点状态</h1>
          <span class="status-live" :class="paused ? 'paused' : mode" role="status">{{ liveText }}<template v-if="updatedText"> · {{ updatedText }}</template></span>
        </div>
        <div class="status-controls">
          <el-select v-model="prefs.node" class="status-filter" aria-label="按节点筛选">
            <el-option :value="0" label="所有分组" />
            <el-option v-for="n in orderedNodes" :key="n.id" :value="n.id" :label="n.name" />
          </el-select>
          <el-radio-group v-model="prefs.view" aria-label="显示方式">
            <el-radio-button value="cards">卡片</el-radio-button>
            <el-radio-button value="table">表格</el-radio-button>
          </el-radio-group>
          <el-select v-model="prefs.sort" class="status-sort" aria-label="排序方式">
            <el-option v-for="(label, value) in sortLabels" :key="value" :value="value" :label="`排序：${label}`" />
          </el-select>
          <el-button :disabled="prefs.sort === 'manual'" :aria-label="prefs.desc ? '降序，点击改为升序' : '升序，点击改为降序'" @click="prefs.desc = !prefs.desc">{{ prefs.desc ? '降序' : '升序' }}</el-button>
          <el-button aria-label="设置" @click="settingsOpen = true"><Icon name="settings" />设置</el-button>
          <el-button aria-label="刷新" @click="feed.refresh()"><Icon name="refresh" />刷新</el-button>
        </div>
      </header>
      <p class="status-summary">共 {{ totals.all }} 个服务器，{{ totals.online }} 个在线<span v-if="error" class="danger" role="alert"> · {{ error }}</span></p>
      <el-empty v-if="loaded && !nodes.length" description="尚未添加节点" />
      <section v-for="(group, index) in groups" :key="group.node.id" class="surface status-node" :aria-label="group.node.name"
        @dragover="nodeDrag.over(0, $event)" @drop="nodeDrag.drop(0, group.node.id, $event)">
        <div class="status-node-head">
          <div class="status-node-title">
            <div class="status-node-identity">
              <h2><button type="button" class="status-toggle" :aria-expanded="!collapsed.has(group.node.id)" :aria-controls="`status-node-${group.node.id}`" @click="toggle(group.node.id)"><span class="chevron" :class="{ expanded: !collapsed.has(group.node.id) }" aria-hidden="true"></span>{{ group.node.name }}</button></h2>
              <el-tag v-if="!group.node.enabled" size="small" type="info">已停用</el-tag>
              <el-tag v-if="group.node.ingress_enabled" size="small">入口</el-tag>
              <el-tag v-if="group.node.tunnel_exit_enabled" size="small" type="success">出口</el-tag>
              <span class="subtle">{{ group.summary.online }} / {{ group.node.servers.length }} 台在线</span>
            </div>
            <div class="status-node-bandwidth" role="group" aria-label="实时带宽汇总">
              <div class="bandwidth-caption">实时带宽汇总<small v-if="group.summary.measured && group.summary.measured < group.summary.online">{{ group.summary.measured }}/{{ group.summary.online }} 台已采样</small></div>
              <div class="bandwidth-rate" title="上传合计">
                <span class="bandwidth-label">上传</span>
                <span class="bandwidth-value"><span class="bandwidth-up" aria-hidden="true">↑ </span><strong>{{ group.summary.measured ? num(group.summary.tx) : '—' }}</strong><small v-if="group.summary.measured"> Mbps</small></span>
              </div>
              <div class="bandwidth-rate" title="下载合计">
                <span class="bandwidth-label">下载</span>
                <span class="bandwidth-value"><span class="bandwidth-down" aria-hidden="true">↓ </span><strong>{{ group.summary.measured ? num(group.summary.rx) : '—' }}</strong><small v-if="group.summary.measured"> Mbps</small></span>
              </div>
            </div>
          </div>
          <div class="status-node-actions">
            <div v-if="groups.length > 1" class="status-node-order" role="group" :aria-label="`${group.node.name} 的节点排序`">
              <span class="node-grip" title="拖动调整节点顺序" draggable="true" aria-hidden="true"
                @dragstart="nodeDrag.start(0, group.node.id, $event)" @dragend="nodeDrag.end()">⠿</span>
              <el-button-group>
                <el-button size="small" :aria-label="`上移节点 ${group.node.name}`" :disabled="index === 0" @click="moveNode(group.node.id, groups[index - 1].node.id)">上移</el-button>
                <el-button size="small" :aria-label="`下移节点 ${group.node.name}`" :disabled="index === groups.length - 1" @click="moveNode(group.node.id, groups[index + 1].node.id)">下移</el-button>
              </el-button-group>
            </div>
            <el-button size="small" :loading="busy === group.node.id" @click="actions.upgradeNode(group.node)">升级所有服务器</el-button>
            <el-button v-if="deletable(group.node)" size="small" type="danger" plain :disabled="busy === group.node.id" @click="actions.removeOffline(group.node)">删除已停用/离线服务器（{{ deletable(group.node) }}）</el-button>
          </div>
        </div>
        <Transition name="status-collapse">
          <div v-show="!collapsed.has(group.node.id)" :id="`status-node-${group.node.id}`" class="status-node-body" :inert="collapsed.has(group.node.id)">
            <div class="status-node-body-inner">
              <NodeStatusTable v-if="prefs.view === 'table'" :node="group.node" :rows="group.rows" :busy="busy" :now="now" :drag="drag" :compact="compactTable"
                @move="(from, to) => move(group.node.id, from, to)" @weight="s => editWeight(group.node, s)" @info="s => showInfo(group.node, s)"
                @upgrade="s => actions.upgradeServer(s)" @remove="s => actions.removeServer(group.node, s)" />
              <div v-else class="status-cards">
                <NodeStatusCard v-for="(r, i) in group.rows" :key="r.server.id" :node="group.node" :server="r.server" :title="r.title" :subtitle="r.subtitle" :note="r.note"
                  :manual="prefs.sort === 'manual'" :first="i === 0" :last="i === group.rows.length - 1" :busy="busy === r.server.id || busy === group.node.id" :now="now"
                  :draggable="prefs.sort === 'manual'" @dragstart="drag.start(group.node.id, i, $event)" @dragover="drag.over(group.node.id, $event)"
                  @drop="drag.drop(group.node.id, i, $event)" @dragend="drag.end()" @move="(d: number) => move(group.node.id, i, i + d)"
                  @weight="editWeight(group.node, r.server)" @info="showInfo(group.node, r.server)" @upgrade="actions.upgradeServer(r.server)" @remove="actions.removeServer(group.node, r.server)" />
              </div>
              <p v-if="prefs.view === 'cards' && !group.rows.length" class="subtle status-none">此节点尚无服务器</p>
            </div>
          </div>
        </Transition>
      </section>
      <NodeStatusWeightDialog v-model="weightOpen" :node="weightFor?.node" :server="weightFor?.server" :title="weightFor ? title(weightFor.server) : ''" @saved="weightSaved" />
      <NodeStatusInfoDialog v-model="infoOpen" :node="info?.node" :server="info?.server" :title="info ? title(info.server) : ''" :note="info ? note(info.server) : ''" :now="now" @note="saveNote" />
      <NodeStatusSettingsDialog v-model="settingsOpen" :settings="settings" @save="saveSettings" @clear="clearAll" />
    </div>
  </PageContent>
</template>

<style scoped>
.status-page { display: grid; gap: 16px; min-width: 0; }
.status-toolbar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px 16px; }
.status-heading { display: flex; align-items: baseline; gap: 12px; flex-wrap: wrap; }
.status-heading h1 { margin: 0; font-size: 24px; line-height: 1.4; }
.status-live { display: inline-flex; align-items: center; gap: 6px; font-size: 12px; color: var(--muted); }
.status-live::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.status-live.socket::before { background: var(--el-color-success); }
.status-live.polling::before { background: var(--el-color-warning); }
.status-controls { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.status-filter { width: 180px; }
.status-sort { width: 150px; }
.status-summary { margin: -4px 0 0; font-size: 13px; color: var(--muted); }
.status-node-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px 18px; padding: 12px 18px; border-bottom: 1px solid var(--border); }
.status-node-title, .status-node-identity, .status-node-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; min-width: 0; }
.status-node-actions :deep(.el-button + .el-button) { margin-inline-start: 0; }
.status-node-order { display: inline-flex; align-items: center; gap: 3px; }
.node-grip { padding: 2px 4px; color: var(--el-text-color-secondary); cursor: grab; user-select: none; font-size: 18px; line-height: 1; }
.node-grip:active { cursor: grabbing; }
.status-node-title { column-gap: 20px; max-width: 100%; }
.status-node-title h2 { margin: 0; min-width: 0; font-size: 16px; line-height: 1.4; overflow-wrap: anywhere; }
.status-node-title .subtle { font-size: 12px; }
.status-node-bandwidth { display: grid; grid-template-columns: auto repeat(2, minmax(5.5rem, 1fr)); align-items: center; gap: 0 12px; max-width: 100%; box-sizing: border-box; padding: 6px 12px; border: 1px solid var(--border); border-radius: 10px; background: var(--el-fill-color-light); }
.bandwidth-caption, .bandwidth-label { color: var(--el-text-color-regular); font-size: 12px; line-height: 1.4; }
.bandwidth-caption { font-weight: 600; }
.bandwidth-caption small { display: block; margin-top: 2px; color: var(--el-text-color-secondary); font-weight: 400; }
.bandwidth-rate { min-width: 0; padding-inline-start: 12px; border-inline-start: 1px solid var(--el-border-color); }
.bandwidth-label, .bandwidth-value { display: block; }
.bandwidth-value { color: var(--el-text-color-primary); line-height: 1.3; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.bandwidth-value strong { font-size: 17px; font-weight: 650; }
.bandwidth-value small { font-size: 11px; color: var(--el-text-color-regular); white-space: nowrap; }
.bandwidth-up, .bandwidth-down { font-size: 14px; font-weight: 650; }
.bandwidth-up { color: var(--el-color-primary); }
.bandwidth-down { color: var(--el-color-success); }
.status-toggle { display: inline-flex; align-items: center; gap: 8px; padding: 3px 0; border: 0; font: inherit; color: inherit; background: none; cursor: pointer; text-align: left; }
.chevron { flex: none; width: 7px; height: 7px; border: solid currentColor; border-width: 0 1.5px 1.5px 0; transform: rotate(-45deg); transition: transform .22s ease; }
.chevron.expanded { transform: rotate(45deg); }
.status-node-body { display: grid; grid-template-rows: 1fr; }
.status-node-body-inner { min-width: 0; min-height: 0; overflow: hidden; }
.status-collapse-enter-active, .status-collapse-leave-active { transition: grid-template-rows .22s ease, opacity .22s ease; }
.status-collapse-enter-from, .status-collapse-leave-to { grid-template-rows: 0fr; opacity: 0; }
@media (prefers-reduced-motion: reduce) {
  .status-collapse-enter-active, .status-collapse-leave-active, .chevron { transition: none; }
}
.status-cards { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 320px), 1fr)); gap: 14px; padding: 16px; }
.status-cards > [draggable="true"] { cursor: grab; }
.status-none { margin: 0; padding: 16px 18px; font-size: 13px; }
@media (max-width: 600px) {
  .status-page { gap: 12px; }
  .status-heading h1 { font-size: 21px; }
  .status-controls { width: 100%; }
  .status-filter, .status-sort { width: calc(50% - 4px); }
  .status-cards { padding: 10px; gap: 10px; }
  .status-node-head { padding: 10px 12px; }
  .status-node-title, .status-node-bandwidth { width: 100%; }
  .status-node-bandwidth { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 5px 10px; padding: 8px 10px; }
  .bandwidth-caption { grid-column: 1 / -1; display: flex; flex-wrap: wrap; align-items: baseline; gap: 2px 8px; }
  .bandwidth-caption small { margin: 0; }
  .bandwidth-caption + .bandwidth-rate { padding-inline-start: 0; border: 0; }
}
</style>
