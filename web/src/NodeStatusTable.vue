<script setup lang="ts">
import { bytes, type StatusNode, type StatusServer } from './api'
import Icon from './Icon.vue'
import NodeStatusActions from './NodeStatusActions.vue'
import NodeStatusBadge from './NodeStatusBadge.vue'
import NodeStatusCellText from './NodeStatusCellText.vue'
import NodeUsageMeter from './NodeUsageMeter.vue'
import { exitIP, sampleBandwidth, shortStamp, stamp, stateText, uptimeText, type Reorder, type StatusRow } from './node-status'
import { shortVersion } from './source-version'

const props = defineProps<{ node: StatusNode; rows: StatusRow[]; busy: number; now: number; drag: Reorder; compact: boolean }>()
const emit = defineEmits<{ weight: [StatusServer]; info: [StatusServer]; upgrade: [StatusServer]; remove: [StatusServer]; move: [from: number, to: number] }>()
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

function versionText(server: StatusServer, full = false) {
  const version = server.agent_version
  return [server.arch, version && (full ? version : shortVersion(version))].filter(Boolean).join(' · ')
}

function dropRow(event: DragEvent) {
  if (!(event.target instanceof Element)) return
  const marker = event.target.closest('tr')?.querySelector<HTMLElement>('[data-server-id]')
  if (!marker) return
  const index = props.rows.findIndex(row => row.server.id === Number(marker.dataset.serverId))
  if (index >= 0) props.drag.drop(props.node.id, index, event)
}
</script>

<template>
  <el-table :data="rows" row-key="server.id" stripe flexible class="status-table"
    :aria-label="`${node.name} 的服务器`" :scrollbar-tabindex="0" empty-text="此节点尚无服务器"
    @dragover="drag.over(node.id, $event)" @drop="dropRow">
    <el-table-column label="服务器" class-name="status-name" :fixed="compact ? false : 'left'" min-width="152">
      <template #default="{ row }">
        <NodeStatusCellText :data-server-id="row.server.id" :primary="row.title">
          <strong>{{ row.title }}</strong>
        </NodeStatusCellText>
      </template>
    </el-table-column>
    <el-table-column label="状态" width="96">
      <template #default="{ row }">
        <NodeStatusCellText :primary="stateText(row.server)"
          :secondary="!row.server.metrics && row.server.enabled && row.server.online ? (row.server.probe_received_at ? '采样已过期' : '等待采样') : undefined">
          <NodeStatusBadge :server="row.server" plain />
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
    <el-table-column v-for="resource in resources" :key="resource.kind" :label="resource.label" :min-width="resource.width">
      <template #default="{ row }"><NodeUsageMeter :server="row.server" :kind="resource.kind" table-cell /></template>
    </el-table-column>
    <el-table-column label="出口 IP" min-width="180">
      <template #default="{ row }">
        <NodeStatusCellText v-if="row.server.reported_ipv4 || row.server.reported_ipv6"
          :primary="row.server.reported_ipv4 || row.server.reported_ipv6"
          :secondary="row.server.reported_ipv4 ? row.server.reported_ipv6 : undefined" />
        <NodeStatusCellText v-else-if="exitIP(row.server)" :primary="exitIP(row.server)" primary-title="控制连接 IP" />
        <NodeStatusCellText v-else class="subtle" :primary="row.server.tunnel_public_host || row.server.public_address || '—'" />
      </template>
    </el-table-column>
    <el-table-column label="开机时长" min-width="128">
      <template #default="{ row }">
        <NodeStatusCellText :primary="uptimeText(row.server, now)" :secondary="row.server.boot_time ? shortStamp(row.server.boot_time, now) : undefined"
          :primary-title="row.server.boot_time ? `开机于 ${stamp(row.server.boot_time)}` : undefined" />
      </template>
    </el-table-column>
    <el-table-column label="今日流量" min-width="120">
      <template #default="{ row }">
        <NodeStatusCellText :primary="`↑ ${traffic(row.server.today_tx_bytes)}`" primary-title="今日上传（UTC+8）"
          :secondary="`↓ ${traffic(row.server.today_rx_bytes)}`" secondary-title="今日下载（UTC+8）" />
      </template>
    </el-table-column>
    <el-table-column label="信息" class-name="status-info" min-width="158">
      <template #default="{ row }">
        <NodeStatusCellText :primary="versionText(row.server)" :primary-title="row.server.agent_version" :full-primary="versionText(row.server, true)"
          :secondary="row.note || row.server.platform">
          <template #prefix>
            <el-button link type="primary" title="信息 / 本地备注" :aria-label="`${row.title} 的信息与本地备注`" @click="emit('info', row.server)">信息</el-button>
          </template>
        </NodeStatusCellText>
      </template>
    </el-table-column>
    <el-table-column label="调整顺序" width="108" align="center">
      <template #default="{ row, $index }">
        <div class="status-order">
          <span class="status-grip" draggable="true" title="拖动调整顺序" aria-hidden="true" @dragstart="drag.start(node.id, $index, $event)" @dragend="drag.end()">⠿</span>
          <button type="button" :disabled="$index === 0" :aria-label="`上移 ${row.title}`" @click="emit('move', $index, $index - 1)">↑</button>
          <button type="button" :disabled="$index === rows.length - 1" :aria-label="`下移 ${row.title}`" @click="emit('move', $index, $index + 1)">↓</button>
        </div>
      </template>
    </el-table-column>
    <el-table-column label="操作" class-name="status-action-cell" fixed="right" :width="compact ? 132 : 184">
      <template #default="{ row }">
        <NodeStatusActions :node="node" :server="row.server" :title="row.title" :busy="busy === row.server.id || busy === node.id" :info="false"
          @weight="emit('weight', row.server)" @info="emit('info', row.server)" @upgrade="emit('upgrade', row.server)" @remove="emit('remove', row.server)" />
      </template>
    </el-table-column>
  </el-table>
</template>

<style scoped>
.status-table { width: 100%; font-variant-numeric: tabular-nums; }
.status-table strong { font-weight: 600; }
.status-order { display: flex; justify-content: center; align-items: center; gap: 4px; }
.status-order button { width: 24px; height: 24px; padding: 0; border: 1px solid var(--el-border-color); border-radius: 6px; background: var(--surface); color: inherit; cursor: pointer; }
.status-order button:disabled { opacity: .4; cursor: default; }
.status-grip { cursor: grab; color: var(--muted); padding: 0 4px; user-select: none; }
.status-rate { display: flex; align-items: center; justify-content: space-between; gap: 6px; line-height: 20px; }
.rate-direction { display: inline-flex; flex: none; color: var(--el-text-color-regular); }
.rate-direction .ui-icon { width: 15px; height: 15px; stroke-width: 2; }
.rate-value { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-primary); }
.status-table :deep(.status-info .el-button) { flex: none; margin-right: 4px; }
.status-table :deep(.status-action-cell .cell) { padding-inline: 8px; }
.status-table :deep(.status-actions) { gap: 0 6px; }
.status-table :deep(.status-action) { line-height: 20px; padding-block: 0; }
@media (max-width: 800px) {
  .status-table :deep(.status-actions) { display: grid; grid-template-columns: repeat(2, max-content); justify-items: start; }
}
</style>
