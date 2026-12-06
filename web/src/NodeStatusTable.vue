<script setup lang="ts">
import { bytes, type StatusNode, type StatusServer } from './api'
import Icon from './Icon.vue'
import NodeStatusActions from './NodeStatusActions.vue'
import NodeStatusCellText from './NodeStatusCellText.vue'
import NodeStatusFlag from './NodeStatusFlag.vue'
import NodeUsageMeter from './NodeUsageMeter.vue'
import { exitIP, sampleBandwidth, shortStamp, stamp, stateClass, uptimeText, type StatusRow } from './node-status'

defineProps<{ node: StatusNode; rows: StatusRow[]; busy: number; now: number; compact: boolean }>()
const emit = defineEmits<{ terminal: [StatusServer]; weight: [StatusServer]; info: [StatusServer]; upgrade: [StatusServer]; remove: [StatusServer] }>()
const traffic = (value: number | null) => value == null ? '—' : bytes(value)
const directions = [
  { field: 'tx_mbps', label: '上传', icon: 'arrow-up' },
  { field: 'rx_mbps', label: '下载', icon: 'arrow-down' },
] as const
const resources = [
  { kind: 'cpu', label: 'CPU', width: 108 },
  { kind: 'memory', label: '内存', width: 132 },
  { kind: 'disk', label: '磁盘', width: 132 },
] as const
</script>

<template>
  <el-table :data="rows" row-key="server.id" stripe flexible class="status-table"
    :aria-label="`${node.name} 的服务器`" :scrollbar-tabindex="0" empty-text="此节点尚无服务器">
    <!-- No status column: a server that is offline says so by turning its
         name red, which the eye finds faster than a separate badge column. -->
    <el-table-column label="服务器" class-name="status-name" :fixed="compact ? false : 'left'" min-width="152">
      <template #default="{ row }">
        <NodeStatusCellText :data-server-id="row.server.id" :primary="row.title"
          :class="{ 'is-offline': stateClass(row.server) === 'offline' }">
          <template #prefix><NodeStatusFlag :code="row.server.country_code" /></template>
          <strong>{{ row.title }}</strong>
        </NodeStatusCellText>
      </template>
    </el-table-column>
    <el-table-column label="速率" width="152">
      <template #default="{ row }">
        <div v-for="direction in directions" :key="direction.field" class="status-rate">
          <span class="rate-direction" role="img" :aria-label="direction.label" :title="direction.label">
            <Icon :name="direction.icon" />
          </span>
          <strong class="rate-value" :title="sampleBandwidth(row.server.metrics, direction.field)">{{ sampleBandwidth(row.server.metrics, direction.field) }}</strong>
        </div>
      </template>
    </el-table-column>
    <el-table-column label="开机时长" min-width="128">
      <template #default="{ row }">
        <NodeStatusCellText :primary="uptimeText(row.server, now)" :secondary="row.server.boot_time ? shortStamp(row.server.boot_time, now) : undefined"
          :primary-title="row.server.boot_time ? `开机于 ${stamp(row.server.boot_time)}` : undefined" />
      </template>
    </el-table-column>
    <el-table-column v-for="resource in resources" :key="resource.kind" :label="resource.label" :min-width="resource.width">
      <template #default="{ row }"><NodeUsageMeter :server="row.server" :kind="resource.kind" table-cell /></template>
    </el-table-column>
    <el-table-column label="今日转发" min-width="130">
      <template #default="{ row }">
        <NodeStatusCellText :primary="`↑ ${traffic(row.server.today_tx_bytes)}`" primary-title="今日转发上传（UTC+8）"
          :secondary="`↓ ${traffic(row.server.today_rx_bytes)}`" secondary-title="今日转发下载（UTC+8）" />
      </template>
    </el-table-column>
    <el-table-column label="出口 IP" min-width="130">
      <template #default="{ row }">
        <NodeStatusCellText v-if="row.server.reported_ipv4 || row.server.reported_ipv6"
          :primary="row.server.reported_ipv4 || row.server.reported_ipv6"
          :secondary="row.server.reported_ipv4 ? row.server.reported_ipv6 : undefined" />
        <NodeStatusCellText v-else-if="exitIP(row.server)" :primary="exitIP(row.server)" primary-title="控制连接 IP" />
        <NodeStatusCellText v-else class="subtle" :primary="row.server.tunnel_public_host || row.server.public_address || '—'" />
      </template>
    </el-table-column>
    <el-table-column label="操作" class-name="status-action-cell" fixed="right" align="right" :width="compact ? 100 : 134">
      <template #default="{ row }">
        <NodeStatusActions table :node="node" :server="row.server" :title="row.title" :busy="busy === row.server.id || busy === node.id"
          @terminal="emit('terminal', $event)" @weight="emit('weight', row.server)" @info="emit('info', row.server)" @upgrade="emit('upgrade', row.server)" @remove="emit('remove', row.server)" />
      </template>
    </el-table-column>
  </el-table>
</template>

<style scoped>
.status-table { width: 100%; font-variant-numeric: tabular-nums; }
/* Values are plain text: only the muted/dark colour split carries hierarchy. */
.status-table strong { font-weight: 400; }
/* Every value reads as secondary text; the server name is the only dark one.
   Progress bar fills keep their own colours so a high load still stands out. */
.status-table :deep(.status-cell-primary),
.status-table :deep(.status-cell-secondary),
.status-table :deep(.status-name .status-cell-primary) { color: var(--foreground); }
.dark .status-table :deep(.status-name .status-cell-primary) { color: #fff; }
/* An offline server's name is red in both themes; the rest of the row keeps
   its ordinary ink so the name is what draws the eye. */
.status-table :deep(.status-name .is-offline .status-cell-primary),
.status-table :deep(.status-name .is-offline strong) { color: var(--el-color-danger); }
/* In the dark theme Element Plus mixes its -light-N steps toward black and
   its -dark-N steps toward white, so the readable (lighter) red here is the
   -dark-2 step; the plain danger fill is too dim against the row. */
.dark .status-table :deep(.status-name .is-offline .status-cell-primary),
.dark .status-table :deep(.status-name .is-offline strong) { color: var(--el-color-danger-dark-2, #f78989); }
.status-table :deep(.status-cell-first) { column-gap: 6px; }
/* Element Plus paints a hovered row's fixed columns and its middle cells from
   two different variables, which drift apart in the dark theme. One tone per
   hovered row keeps the whole row even. */
.status-table :deep(.el-table__body tr.hover-row > td.el-table__cell) {
  background-color: var(--el-fill-color-light) !important;
}
.status-rate { display: flex; align-items: center; gap: 6px; line-height: 20px; text-align: left; }
.rate-direction { display: inline-flex; flex: none; color: var(--el-text-color-regular); }
.rate-direction .ui-icon { flex: none; width: 12px; height: 12px; stroke-width: 2; }
.rate-value { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.status-table :deep(.status-action-cell .cell) { padding-inline: 4px; }
.status-table :deep(th.status-action-cell .cell) { padding-right: 30px; }
.status-table :deep(.status-action-cell.is-first-column) { border-inline-start: 0; }
</style>
