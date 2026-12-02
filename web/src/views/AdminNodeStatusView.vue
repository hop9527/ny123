<script setup lang="ts">
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { api, bytes, type Probe } from '../api'
import Icon from '../Icon.vue'
import { usePage } from '../page'
import PageContent from '../PageContent.vue'

type Server = {
  id: number
  name: string
  public_address: string
  tunnel_public_host: string
  reported_ipv4?: string
  reported_ipv6?: string
  peer_ip?: string
  today_tx_bytes: number | null
  today_rx_bytes: number | null
  enabled: boolean
  online: boolean
  bound: boolean
  weight: number
  terminal_configured: boolean
  last_seen: string | null
  probe_received_at: string | null
  metrics: Probe | null
}
type StatusNode = { id: number; name: string; enabled: boolean; servers: Server[] }
const nodes = ref<StatusNode[]>([])
const fetching = ref(false)
const { loading, error, refresh } = usePage(async () => {
  fetching.value = true
  try {
    nodes.value = await api<StatusNode[]>('admin/node-status')
  } finally {
    fetching.value = false
  }
}, { interval: 5000 })

const collapsed = ref(new Set<number>())
const chooseTerminal = ref(false)
const terminalNodeID = ref(0)
const terminalNode = computed(() => nodes.value.find(n => n.id === terminalNodeID.value))
const editing = ref<{ nodeID: number; serverID: number; weight: number | undefined }>()
const savingWeight = ref(false)
function toggleNode(id: number) {
  if (collapsed.value.has(id)) collapsed.value.delete(id)
  else collapsed.value.add(id)
}
function chooseServer(node: StatusNode) {
  terminalNodeID.value = node.id
  chooseTerminal.value = true
}
function terminalURL(nodeID: number, serverID: number) {
  return `/admin/nodes/${nodeID}/servers/${serverID}/terminal`
}
function available(node: StatusNode, server: Server) {
  return node.enabled && server.enabled
}
function serverState(server: Server) {
  if (!server.enabled) return '已停用'
  if (!server.bound) return '待对接'
  return server.online ? '在线' : '离线'
}
async function saveWeight() {
  const entry = editing.value
  if (!entry || savingWeight.value) return
  if (entry.weight == null || !Number.isInteger(entry.weight) || entry.weight < 1 || entry.weight > 1000) {
    ElMessage.error('权重须为 1 至 1000 的整数')
    return
  }
  savingWeight.value = true
  try {
    await api(`admin/nodes/${entry.nodeID}/servers/${entry.serverID}/weight`, 'PUT', { weight: entry.weight })
    editing.value = undefined
    ElMessage.success('服务器权重已保存')
    await refresh()
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    savingWeight.value = false
  }
}
const date = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
const number = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 })
function capacity(used?: number, total?: number) {
  return total ? `${bytes(used ?? 0)} / ${bytes(total)}` : '—'
}
function uptime(seconds = 0) {
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor(seconds % 86400 / 3600)
  const minutes = Math.floor(seconds % 3600 / 60)
  return days ? `${days} 天 ${hours} 小时` : `${hours} 小时 ${minutes} 分`
}
</script>

<template>
  <PageContent :loading="loading" :error="error">
    <div class="server-status-page">
      <header class="status-heading">
        <h1>节点状态</h1>
        <div class="refresh-controls"><span class="subtle">每 5 秒刷新</span><el-button :loading="fetching" @click="refresh"><Icon name="refresh"/>刷新</el-button></div>
      </header>
      <template v-if="!error">
        <el-empty v-if="!nodes.length" description="尚未添加节点"/>
        <section v-for="node in nodes" :key="node.id" class="surface">
          <div class="section-header group-heading">
            <div class="node-heading">
              <h2><button type="button" class="node-toggle" :aria-expanded="!collapsed.has(node.id)" :aria-controls="`status-servers-${node.id}`" @click="toggleNode(node.id)"><span aria-hidden="true" class="chevron" :class="{ expanded: !collapsed.has(node.id) }"></span>{{ node.name }}</button></h2>
              <span v-if="!node.enabled" class="subtle">节点已停用</span>
            </div>
            <div class="node-actions">
              <span class="subtle">{{ node.servers.filter(s => s.enabled && s.online && s.bound).length }} / {{ node.servers.filter(s => s.bound).length }} 台在线</span>
              <a v-if="node.servers.length === 1 && available(node, node.servers[0])" class="terminal-link" :href="terminalURL(node.id,node.servers[0].id)" target="_blank" rel="noopener noreferrer" :aria-label="`${node.servers[0].terminal_configured ? '打开' : '配置'} ${node.servers[0].name} 的终端`">{{ node.servers[0].terminal_configured ? '打开终端' : '配置终端' }}</a>
              <el-button v-else size="small" :disabled="!node.servers.some(s => available(node,s))" @click="chooseServer(node)">打开终端</el-button>
            </div>
          </div>
          <div v-show="!collapsed.has(node.id)" :id="`status-servers-${node.id}`" class="server-table-scroll" tabindex="0" :aria-label="node.name + '服务器列表'">
            <table>
              <thead><tr><th scope="col">服务器 / 地址</th><th scope="col">状态</th><th scope="col">权重</th><th scope="col">CPU / 负载</th><th scope="col">内存 / 磁盘</th><th scope="col">带宽（Mbps）</th><th scope="col">今日流量</th><th scope="col">网络连接</th><th scope="col">运行时间 / 最后心跳</th></tr></thead>
              <tbody><tr v-for="server in node.servers" :key="server.id">
                <th scope="row" class="server-name">
                  <div><strong>{{ server.name }}</strong><a v-if="available(node,server)" :href="terminalURL(node.id,server.id)" target="_blank" rel="noopener noreferrer" :aria-label="`${server.terminal_configured ? '打开' : '配置'} ${server.name} 的终端`">{{ server.terminal_configured ? '终端' : '配置终端' }}</a></div>
                  <template v-if="server.reported_ipv4 || server.reported_ipv6">
                    <small v-if="server.reported_ipv4">上报 IPv4 · {{ server.reported_ipv4 }}</small>
                    <small v-if="server.reported_ipv6">上报 IPv6 · {{ server.reported_ipv6 }}</small>
                  </template>
                  <small v-else-if="server.peer_ip">控制连接 IP · {{ server.peer_ip }}</small>
                  <small v-else-if="server.tunnel_public_host || server.public_address">配置地址 · {{ server.tunnel_public_host || server.public_address }}</small>
                  <small v-else>—</small>
                </th>
                <td><span class="server-state" :class="{ online: server.enabled && server.online, offline: server.enabled && server.bound && !server.online }">{{ serverState(server) }}</span>
                  <small v-if="server.enabled && server.online && !server.metrics">{{ server.probe_received_at ? '采样已过期' : '等待采样' }}</small>
                </td>
                <td>
                  <form v-if="editing && editing.nodeID === node.id && editing.serverID === server.id" class="weight-editor" @submit.prevent="saveWeight">
                    <el-input-number v-model="editing.weight" :min="1" :max="1000" :precision="0" :controls="false" size="small" :disabled="savingWeight" :aria-label="`${server.name} 的权重`" />
                    <el-button link type="primary" native-type="submit" :loading="savingWeight">保存</el-button>
                    <el-button link :disabled="savingWeight" @click="editing = undefined">取消</el-button>
                  </form>
                  <button v-else type="button" class="weight-value" :disabled="savingWeight" :aria-label="`修改 ${server.name} 的权重，当前 ${server.weight}`" @click="editing = { nodeID: node.id, serverID: server.id, weight: server.weight }">{{ server.weight }} <Icon name="edit"/></button>
                </td>
                <td>{{ server.metrics?.cpu_ready ? number.format(server.metrics.cpu_percent ?? 0) + '%' : '—' }}
                  <small title="最近 1 / 5 / 15 分钟平均负载">{{ server.metrics?.load_ready ? [server.metrics.load1, server.metrics.load5, server.metrics.load15].map(v => number.format(v ?? 0)).join(' / ') : '—' }}</small>
                </td>
                <td>{{ server.metrics?.memory_ready ? capacity(server.metrics.memory_used, server.metrics.memory_total) : '—' }}
                  <small>{{ server.metrics?.disk_ready ? capacity(server.metrics.disk_used, server.metrics.disk_total) : '—' }}</small>
                </td>
                <td><span title="上传">↑ {{ server.metrics?.network_ready ? number.format(server.metrics.tx_mbps ?? 0) : '—' }}</span>
                  <small title="下载">↓ {{ server.metrics?.network_ready ? number.format(server.metrics.rx_mbps ?? 0) : '—' }}</small>
                </td>
                <td><span title="今日已上报的上传流量（UTC+8）">↑ {{ server.today_tx_bytes == null ? '—' : bytes(server.today_tx_bytes) }}</span>
                  <small title="今日已上报的下载流量（UTC+8）">↓ {{ server.today_rx_bytes == null ? '—' : bytes(server.today_rx_bytes) }}</small>
                </td>
                <td>TCP {{ server.metrics?.connections_ready ? number.format(server.metrics.tcp_connections ?? 0) : '—' }}
                  <small>UDP {{ server.metrics?.connections_ready ? number.format(server.metrics.udp_sockets ?? 0) : '—' }}</small>
                </td>
                <td>{{ server.metrics?.uptime_ready ? uptime(server.metrics.uptime_seconds) : '—' }}
                  <small><time v-if="server.last_seen" :datetime="server.last_seen" title="北京时间">{{ date.format(new Date(server.last_seen)) }}</time><template v-else>尚未上报</template></small>
                </td>
              </tr></tbody>
            </table>
          </div>
        </section>
      </template>
      <el-dialog v-model="chooseTerminal" :title="`选择终端服务器 · ${terminalNode?.name ?? ''}`" width="min(460px, 94vw)">
        <div v-if="terminalNode" class="terminal-choices">
          <div v-for="server in terminalNode.servers" :key="server.id">
            <span><strong>{{ server.name }}</strong><small>{{ server.reported_ipv4 || server.reported_ipv6 || server.peer_ip || server.tunnel_public_host || server.public_address || '—' }}</small></span>
            <a v-if="available(terminalNode,server)" class="terminal-link" :href="terminalURL(terminalNode.id,server.id)" target="_blank" rel="noopener noreferrer" @click="chooseTerminal = false">{{ server.terminal_configured ? '打开终端' : '配置终端' }}</a>
            <span v-else class="subtle">{{ terminalNode.enabled ? serverState(server) : '节点已停用' }}</span>
          </div>
        </div>
        <el-empty v-else description="节点已移除"/>
      </el-dialog>
    </div>
  </PageContent>
</template>

<style scoped>
.server-status-page { display: grid; gap: 18px; min-width: 0; }
.status-heading, .refresh-controls, .group-heading, .node-heading, .node-actions, .server-name > div { display: flex; align-items: center; gap: 12px; }
.status-heading { justify-content: space-between; flex-wrap: wrap; }
h1, h2 { margin: 0; line-height: 1.4; }
h1 { font-size: 24px; }
h2 { font-size: 16px; overflow-wrap: anywhere; }
.subtle, small { font-size: 12px; color: var(--muted); }
.group-heading { padding: 14px 18px; justify-content: space-between; flex-wrap: wrap; }
.node-actions { white-space: nowrap; }
.node-toggle, .weight-value { display: inline-flex; align-items: center; gap: 8px; border: 0; padding: 3px 0; font: inherit; color: inherit; background: none; cursor: pointer; }
.node-toggle { text-align: left; }
.chevron { width: 7px; height: 7px; border: solid currentColor; border-width: 0 1.5px 1.5px 0; transform: rotate(-45deg); }
.chevron.expanded { transform: rotate(45deg); }
.weight-value, .terminal-link { color: var(--el-color-primary); }
.weight-value :deep(svg) { width: 13px; height: 13px; }
.weight-editor { display: flex; align-items: center; gap: 6px; }
.weight-editor .el-input-number { width: 60px; }
.weight-editor .el-button + .el-button { margin: 0; }
.terminal-link { font-size: 13px; white-space: nowrap; }
.terminal-link:hover { text-decoration: underline; }
.terminal-choices > div { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding-block: 10px; }
.terminal-choices > div + div { border-top: 1px solid var(--border); }
.server-table-scroll { overflow-x: auto; }
table { width: 100%; border-collapse: collapse; text-align: left; font-size: 13px; font-variant-numeric: tabular-nums; }
th, td { padding: 10px 14px; white-space: nowrap; }
thead th { font-weight: 550; color: var(--el-text-color-secondary); background: var(--el-fill-color-light); }
thead th:first-child, .server-name { position: sticky; left: 0; z-index: 1; }
tbody tr + tr { border-top: 1px solid var(--border); }
tbody tr:hover, tbody tr:hover .server-name { background: var(--el-color-primary-light-9); }
.server-name { max-width: 270px; white-space: normal; overflow-wrap: anywhere; background: var(--surface); }
.server-name a { white-space: nowrap; font-size: 12px; font-weight: 500; color: var(--el-color-primary); }
.server-name a:hover { text-decoration: underline; }
.server-name strong { min-width: 48px; font-weight: 600; }
small { display: block; margin-top: 4px; font-weight: 400; }
.server-state { display: inline-flex; gap: 6px; align-items: center; color: var(--muted); }
.server-state::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.server-state.online { color: var(--el-color-success); }
.server-state.offline { color: var(--el-color-danger); }
@media (max-width: 600px) {
  .server-status-page { gap: 12px; }
  h1 { font-size: 21px; }
  .group-heading, th, td { padding: 10px; }
  .server-name { min-width: 135px; }
}
</style>
