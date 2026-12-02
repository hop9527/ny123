<script setup lang="ts">
import { ref } from 'vue'
import { api, bytes, type Probe } from '../api'
import Icon from '../Icon.vue'
import { usePage } from '../page'
import PageContent from '../PageContent.vue'

type MemberRole = 'active' | 'standby' | 'disabled'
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
  role: MemberRole | null
  last_seen: string | null
  probe_received_at: string | null
  metrics: Probe | null
}
type Group = { id: number | null; name: string | null; enabled: boolean | null; servers: Server[] }
const roles: Record<MemberRole, string> = { active: '主用', standby: '备用', disabled: '停用成员' }
const groups = ref<Group[]>([])
const fetching = ref(false)
const { loading, error, refresh } = usePage(async () => {
  fetching.value = true
  try {
    groups.value = await api<Group[]>('admin/node-status')
  } finally {
    fetching.value = false
  }
}, { interval: 5000 })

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
        <el-empty v-if="!groups.length" description="尚未添加节点或服务器"/>
        <section v-for="group in groups" :key="group.id ?? 'ungrouped'" class="surface">
          <div class="section-header group-heading">
            <div><h2>{{ group.name ?? '未分组服务器' }}</h2><span v-if="group.enabled === false" class="subtle">节点已停用</span></div>
            <span class="subtle">{{ group.servers.filter(s => s.enabled && s.online).length }} / {{ group.servers.length }} 台在线</span>
          </div>
          <p v-if="!group.servers.length" class="group-empty subtle">尚未绑定服务器</p>
          <div v-else class="server-table-scroll" tabindex="0" :aria-label="(group.name ?? '未分组') + '服务器列表'">
            <table>
              <thead><tr><th scope="col">服务器 / 地址</th><th scope="col">状态</th><th scope="col">CPU / 负载</th><th scope="col">内存 / 磁盘</th><th scope="col">带宽（Mbps）</th><th scope="col">今日流量</th><th scope="col">网络连接</th><th scope="col">运行时间 / 最后心跳</th></tr></thead>
              <tbody><tr v-for="server in group.servers" :key="server.id">
                <th scope="row" class="server-name">
                  <div><strong>{{ server.name }}</strong></div>
                  <template v-if="server.reported_ipv4 || server.reported_ipv6">
                    <small v-if="server.reported_ipv4">上报 IPv4 · {{ server.reported_ipv4 }}</small>
                    <small v-if="server.reported_ipv6">上报 IPv6 · {{ server.reported_ipv6 }}</small>
                  </template>
                  <small v-else-if="server.peer_ip">控制连接 IP · {{ server.peer_ip }}</small>
                  <small v-else-if="server.tunnel_public_host || server.public_address">配置地址 · {{ server.tunnel_public_host || server.public_address }}</small>
                  <small v-else>—</small>
                </th>
                <td><span class="server-state" :class="{ online: server.enabled && server.online, offline: server.enabled && !server.online }">{{ !server.enabled ? '已停用' : server.online ? '在线' : '离线' }}</span>
                  <small v-if="server.enabled && server.online && !server.metrics">{{ server.probe_received_at ? '采样已过期' : '等待采样' }}</small>
                  <small v-else-if="server.role">{{ roles[server.role] }}</small>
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
    </div>
  </PageContent>
</template>

<style scoped>
.server-status-page { display: grid; gap: 18px; min-width: 0; }
.status-heading, .refresh-controls, .group-heading, .group-heading > div, .server-name > div { display: flex; align-items: center; gap: 12px; }
.status-heading { justify-content: space-between; flex-wrap: wrap; }
h1, h2 { margin: 0; line-height: 1.4; }
h1 { font-size: 24px; }
h2 { font-size: 16px; overflow-wrap: anywhere; }
.subtle, small { font-size: 12px; color: var(--muted); }
.group-heading { padding: 14px 18px; }
.group-heading > span { white-space: nowrap; }
.group-empty { padding: 5px 18px; }
.server-table-scroll { overflow-x: auto; }
table { width: 100%; border-collapse: collapse; text-align: left; font-size: 13px; font-variant-numeric: tabular-nums; }
th, td { padding: 10px 14px; white-space: nowrap; }
thead th { font-weight: 550; color: var(--el-text-color-secondary); background: var(--el-fill-color-light); }
tbody tr + tr { border-top: 1px solid var(--border); }
tbody tr:hover { background: var(--el-color-primary-light-9); }
.server-name { max-width: 270px; white-space: normal; overflow-wrap: anywhere; }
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
