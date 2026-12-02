<script setup lang="ts">
import { bytes, type StatusNode, type StatusServer } from './api'
import NodeStatusActions from './NodeStatusActions.vue'
import { exitIP, level, num, percentOf, shortStamp, stamp, stateClass, stateText, uptimeText, type Reorder, type StatusRow } from './node-status'
import { capacity } from './node-status-units'
import { shortVersion } from './source-version'

const props = defineProps<{ node: StatusNode; rows: StatusRow[]; busy: number; now: number; drag: Reorder }>()
const emit = defineEmits<{ weight: [StatusServer]; info: [StatusServer]; upgrade: [StatusServer]; remove: [StatusServer]; move: [from: number, to: number] }>()
const traffic = (v: number | null) => v == null ? '—' : bytes(v)
const percent = (s: StatusServer, kind: 'memory' | 'disk') => {
  const m = s.metrics
  return kind === 'memory' ? percentOf(m?.memory_used, m?.memory_total) : percentOf(m?.disk_used, m?.disk_total)
}
</script>

<template>
  <div class="status-table-scroll" tabindex="0" :aria-label="`${node.name} 的服务器`">
    <table class="status-table">
      <thead>
        <tr>
          <th scope="col" class="status-name">服务器</th><th scope="col">状态</th><th scope="col">v4 / v6</th><th scope="col">出口 IP</th>
          <th scope="col">速率</th><th scope="col">开机时长</th><th scope="col">今日流量</th><th scope="col">存储</th><th scope="col">信息</th>
          <th scope="col">调整顺序</th><th scope="col" class="status-action-cell">操作</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, i) in rows" :key="row.server.id" :data-server-id="row.server.id" @dragover="props.drag.over(node.id, $event)" @drop="props.drag.drop(node.id, i, $event)">
          <th scope="row" class="status-name">
            <strong>{{ row.title }}</strong>
            <small v-if="row.subtitle">{{ row.subtitle }}</small>
            <small v-if="row.server.primary" class="status-tag">首台</small>
          </th>
          <td>
            <span class="status-state" :class="stateClass(row.server)">{{ stateText(row.server) }}</span>
            <small v-if="row.server.metrics?.cpu_ready || row.server.metrics?.memory_ready">
              CPU {{ row.server.metrics?.cpu_ready ? num(row.server.metrics.cpu_percent) + '%' : '—' }} · 内存 {{ row.server.metrics?.memory_ready ? num(percent(row.server, 'memory')) + '%' : '—' }}
            </small>
            <small v-else-if="row.server.enabled && row.server.online">{{ row.server.probe_received_at ? '采样已过期' : '等待采样' }}</small>
          </td>
          <td>
            <span class="status-family" :class="{ on: !!row.server.reported_ipv4 }" :title="row.server.reported_ipv4 || '未上报 IPv4'">v4</span>
            <span class="status-family" :class="{ on: !!row.server.reported_ipv6 }" :title="row.server.reported_ipv6 || '未上报 IPv6'">v6</span>
          </td>
          <td class="status-ip">
            <template v-if="row.server.reported_ipv4 || row.server.reported_ipv6">
              <span v-if="row.server.reported_ipv4">{{ row.server.reported_ipv4 }}</span>
              <small v-if="row.server.reported_ipv6">{{ row.server.reported_ipv6 }}</small>
            </template>
            <span v-else-if="exitIP(row.server)" title="控制连接 IP">{{ exitIP(row.server) }}</span>
            <span v-else class="subtle">{{ row.server.tunnel_public_host || row.server.public_address || '—' }}</span>
          </td>
          <td>
            <span title="上传">↑ {{ row.server.metrics?.network_ready ? num(row.server.metrics.tx_mbps) : '—' }}</span>
            <small title="下载">↓ {{ row.server.metrics?.network_ready ? num(row.server.metrics.rx_mbps) : '—' }} Mbps</small>
          </td>
          <td :title="row.server.boot_time ? `开机于 ${stamp(row.server.boot_time)}` : undefined">
            {{ uptimeText(row.server, now) }}
            <small v-if="row.server.boot_time">{{ shortStamp(row.server.boot_time, now) }}</small>
          </td>
          <td>
            <span title="今日上传（UTC+8）">↑ {{ traffic(row.server.today_tx_bytes) }}</span>
            <small title="今日下载（UTC+8）">↓ {{ traffic(row.server.today_rx_bytes) }}</small>
          </td>
          <td>
            <template v-if="row.server.metrics?.disk_ready">
              <span :class="level(percent(row.server, 'disk'))">{{ num(percent(row.server, 'disk')) }}%</span>
              <small>{{ capacity(row.server.metrics.disk_used, row.server.metrics.disk_total) }}</small>
            </template>
            <template v-else>—</template>
          </td>
          <td class="status-info">
            <button type="button" class="status-info-open" title="信息 / 本地备注" :aria-label="`${row.title} 的信息与本地备注`" @click="emit('info', row.server)">信息</button>
            <span :title="row.server.agent_version">{{ [row.server.arch, row.server.agent_version ? shortVersion(row.server.agent_version) : ''].filter(Boolean).join(' · ') }}</span>
            <small v-if="row.note" title="本地备注">{{ row.note }}</small>
            <small v-else-if="row.server.platform">{{ row.server.platform }}</small>
          </td>
          <td><div class="status-order">
            <span class="status-grip" draggable="true" title="拖动调整顺序" aria-hidden="true" @dragstart="props.drag.start(node.id, i, $event)" @dragend="props.drag.end()">⠿</span>
            <button type="button" :disabled="i === 0" :aria-label="`上移 ${row.title}`" @click="emit('move', i, i - 1)">↑</button>
            <button type="button" :disabled="i === rows.length - 1" :aria-label="`下移 ${row.title}`" @click="emit('move', i, i + 1)">↓</button>
          </div></td>
          <td class="status-action-cell">
            <NodeStatusActions :node="node" :server="row.server" :title="row.title" :busy="busy === row.server.id || busy === node.id" :info="false"
              @weight="emit('weight', row.server)" @info="emit('info', row.server)" @upgrade="emit('upgrade', row.server)" @remove="emit('remove', row.server)" />
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.status-table-scroll { overflow-x: auto; max-width: 100%; }
.status-table { width: 100%; border-spacing: 0; text-align: left; font-size: 13px; font-variant-numeric: tabular-nums; }
.status-table th, .status-table td { padding: 10px 12px; white-space: nowrap; vertical-align: top; }
.status-table thead th { font-weight: 550; color: var(--el-text-color-secondary); background: var(--el-fill-color-light); }
.status-table tbody tr + tr > * { border-top: 1px solid var(--border); }
.status-table tbody tr:hover, .status-table tbody tr:hover :is(.status-name, .status-action-cell) { background: var(--el-color-primary-light-9); }
.status-table small { display: block; margin-top: 4px; font-size: 12px; font-weight: 400; color: var(--muted); }
.status-name { position: sticky; left: 0; z-index: 1; min-width: 140px; max-width: 240px; white-space: normal !important; overflow-wrap: anywhere; background: var(--surface); }
.status-name strong { font-weight: 600; }
.status-action-cell { position: sticky; right: 0; z-index: 1; border-left: 1px solid var(--border); background: var(--surface); }
.status-table td.status-action-cell { vertical-align: middle; }
.status-tag { display: inline-block !important; padding: 0 6px; border-radius: 4px; background: var(--el-fill-color-light); }
.status-order { display: flex; align-items: center; gap: 4px; }
.status-order button { width: 24px; height: 24px; padding: 0; border: 1px solid var(--border); border-radius: 6px; background: var(--surface); color: inherit; cursor: pointer; }
.status-order button:disabled { opacity: .4; cursor: default; }
.status-grip { cursor: grab; color: var(--muted); padding: 0 4px; user-select: none; }
.status-state { display: inline-flex; align-items: center; gap: 6px; color: var(--muted); }
.status-state::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.status-state.online { color: var(--el-color-success); }
.status-state.offline { color: var(--el-color-danger); }
.status-family { display: inline-block; margin-right: 4px; padding: 0 5px; border-radius: 4px; font-size: 11px; color: var(--muted); border: 1px solid var(--border); }
.status-family.on { color: var(--el-color-primary); border-color: var(--el-color-primary-light-5); }
.status-info small { max-width: 220px; overflow: hidden; text-overflow: ellipsis; }
.status-info-open { margin-right: 8px; padding: 0; border: 0; background: none; font: inherit; font-size: 12px; color: var(--el-color-primary); cursor: pointer; }
.status-info-open:hover { text-decoration: underline; }
.status-table :deep(.status-actions) { flex-wrap: nowrap; }
.warning { color: var(--el-color-warning); }
.danger { color: var(--el-color-danger); }
@media (max-width: 800px) {
  .status-name { position: static; }
  .status-table :deep(.status-actions) { display: grid; grid-template-columns: repeat(2, max-content); justify-items: start; gap: 2px 8px; }
}
@media (max-width: 600px) {
  .status-table th, .status-table td { padding: 9px 10px; }
  .status-name { min-width: 120px; }
}
</style>
