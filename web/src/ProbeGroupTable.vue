<script setup lang="ts">
import type { ProbeNode } from './api'
import NodeUsageMeter from './NodeUsageMeter.vue'
import { decimal, ready, statusText, traffic, uptime } from './probe-display'

defineProps<{ nodes: ProbeNode[]; groupName: string; now: number; compact: boolean }>()
defineEmits<{ details: [node: ProbeNode] }>()
const resources = [
  { kind: 'cpu', label: 'CPU', width: 104 },
  { kind: 'memory', label: '内存', width: 144 },
  { kind: 'disk', label: '硬盘', width: 144 },
] as const
</script>

<template>
  <el-table :data="nodes" row-key="id" class="probe-table" stripe flexible
    :aria-label="groupName + ' 的节点'" :scrollbar-tabindex="0">
    <el-table-column label="节点" min-width="154" :fixed="compact ? false : 'left'">
      <template #default="{ row }">
        <strong :data-node-id="row.id">{{ row.name }}</strong>
        <small v-if="row.server_count > 1" class="probe-table-note">采样服务器 {{ row.server_number }} / {{ row.server_count }}</small>
      </template>
    </el-table-column>
    <el-table-column label="状态" width="78">
      <template #default="{ row }">
        <span class="probe-status" :class="{ online: row.enabled && row.online }">{{ statusText(row) }}</span>
      </template>
    </el-table-column>
    <el-table-column v-for="resource in resources" :key="resource.kind" :label="resource.label" :min-width="resource.width">
      <template #default="{ row }"><NodeUsageMeter :server="row" :kind="resource.kind" /></template>
    </el-table-column>
    <el-table-column label="转发速率" min-width="140">
      <template #default="{ row }">
        <template v-if="ready(row, 'forwarded_ready')">
          <span title="转发上传">↑ {{ decimal(row.metrics.forwarded_upload_mbps) }} Mbps</span>
          <small class="probe-table-note" title="转发下载">↓ {{ decimal(row.metrics.forwarded_download_mbps) }} Mbps</small>
        </template>
        <span v-else>—</span>
      </template>
    </el-table-column>
    <el-table-column label="今日流量" min-width="132">
      <template #default="{ row }">
        <template v-if="row.traffic_ready">
          <span title="今日上传（UTC+8）">↑ {{ traffic(row, row.traffic_today_tx_bytes) }}</span>
          <small class="probe-table-note" title="今日下载（UTC+8）">↓ {{ traffic(row, row.traffic_today_rx_bytes) }}</small>
        </template>
        <span v-else>—</span>
      </template>
    </el-table-column>
    <el-table-column label="连接数" width="88">
      <template #default="{ row }">{{ ready(row, 'connections_ready') ? (row.metrics.tcp_connections || 0) + (row.metrics.udp_sockets || 0) : '—' }}</template>
    </el-table-column>
    <el-table-column label="已运行" min-width="136">
      <template #default="{ row }">{{ uptime(row, now) }}</template>
    </el-table-column>
    <el-table-column label="操作" fixed="right" width="68" align="center">
      <template #default="{ row }">
        <el-button link type="primary" :aria-label="'查看 ' + row.name + ' 详情'" @click="$emit('details', row)">详情</el-button>
      </template>
    </el-table-column>
  </el-table>
</template>

<style scoped>
.probe-table { width: 100%; border: 1px solid var(--border); border-radius: 12px; font-variant-numeric: tabular-nums; }
.probe-table strong { font-weight: 600; }
.probe-table-note { display: block; margin-top: 3px; color: var(--muted-foreground); font-size: 12px; }
.probe-status { white-space: nowrap; }
</style>
