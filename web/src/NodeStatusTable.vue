<script setup lang="ts">
import { bytes, type StatusNode, type StatusServer } from './api'
import NodeStatusActions from './NodeStatusActions.vue'
import NodeUsageMeter from './NodeUsageMeter.vue'
import { exitIP, num, shortStamp, stamp, stateClass, stateText, uptimeText, type Reorder, type StatusRow } from './node-status'
import { shortVersion } from './source-version'

const props = defineProps<{ node: StatusNode; rows: StatusRow[]; busy: number; now: number; drag: Reorder; compact: boolean }>()
const emit = defineEmits<{ weight: [StatusServer]; info: [StatusServer]; upgrade: [StatusServer]; remove: [StatusServer]; move: [from: number, to: number] }>()
const traffic = (value: number | null) => value == null ? '—' : bytes(value)
const resources = [
  { kind: 'cpu', label: 'CPU', width: 108 },
  { kind: 'memory', label: '内存', width: 132 },
  { kind: 'disk', label: '磁盘', width: 132 },
] as const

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
        <div :data-server-id="row.server.id">
          <strong>{{ row.title }}</strong>
          <small v-if="row.subtitle" class="status-detail">{{ row.subtitle }}</small>
        </div>
      </template>
    </el-table-column>
    <el-table-column label="状态" width="96">
      <template #default="{ row }">
        <span class="status-state" :class="stateClass(row.server)">{{ stateText(row.server) }}</span>
        <small v-if="!row.server.metrics && row.server.enabled && row.server.online" class="status-detail">{{ row.server.probe_received_at ? '采样已过期' : '等待采样' }}</small>
      </template>
    </el-table-column>
    <el-table-column v-for="resource in resources" :key="resource.kind" :label="resource.label" :min-width="resource.width">
      <template #default="{ row }"><NodeUsageMeter :server="row.server" :kind="resource.kind" /></template>
    </el-table-column>
    <el-table-column label="出口 IP" min-width="180">
      <template #default="{ row }">
        <template v-if="row.server.reported_ipv4 || row.server.reported_ipv6">
          <span v-if="row.server.reported_ipv4">{{ row.server.reported_ipv4 }}</span>
          <small v-if="row.server.reported_ipv6" class="status-detail">{{ row.server.reported_ipv6 }}</small>
        </template>
        <span v-else-if="exitIP(row.server)" title="控制连接 IP">{{ exitIP(row.server) }}</span>
        <span v-else class="subtle">{{ row.server.tunnel_public_host || row.server.public_address || '—' }}</span>
      </template>
    </el-table-column>
    <el-table-column label="速率" min-width="120">
      <template #default="{ row }">
        <span title="上传">↑ {{ row.server.metrics?.network_ready ? num(row.server.metrics.tx_mbps) : '—' }}</span>
        <small class="status-detail" title="下载">↓ {{ row.server.metrics?.network_ready ? num(row.server.metrics.rx_mbps) : '—' }} Mbps</small>
      </template>
    </el-table-column>
    <el-table-column label="开机时长" min-width="128">
      <template #default="{ row }">
        <span :title="row.server.boot_time ? `开机于 ${stamp(row.server.boot_time)}` : undefined">{{ uptimeText(row.server, now) }}</span>
        <small v-if="row.server.boot_time" class="status-detail">{{ shortStamp(row.server.boot_time, now) }}</small>
      </template>
    </el-table-column>
    <el-table-column label="今日流量" min-width="120">
      <template #default="{ row }">
        <span title="今日上传（UTC+8）">↑ {{ traffic(row.server.today_tx_bytes) }}</span>
        <small class="status-detail" title="今日下载（UTC+8）">↓ {{ traffic(row.server.today_rx_bytes) }}</small>
      </template>
    </el-table-column>
    <el-table-column label="信息" class-name="status-info" min-width="158">
      <template #default="{ row }">
        <el-button link type="primary" title="信息 / 本地备注" :aria-label="`${row.title} 的信息与本地备注`" @click="emit('info', row.server)">信息</el-button>
        <span :title="row.server.agent_version">{{ [row.server.arch, row.server.agent_version ? shortVersion(row.server.agent_version) : ''].filter(Boolean).join(' · ') }}</span>
        <small v-if="row.note" class="status-detail" :title="row.note">{{ row.note }}</small>
        <small v-else-if="row.server.platform" class="status-detail">{{ row.server.platform }}</small>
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
    <el-table-column label="操作" class-name="status-action-cell" fixed="right" :width="compact ? 124 : 184">
      <template #default="{ row }">
        <NodeStatusActions :node="node" :server="row.server" :title="row.title" :busy="busy === row.server.id || busy === node.id" :info="false"
          @weight="emit('weight', row.server)" @info="emit('info', row.server)" @upgrade="emit('upgrade', row.server)" @remove="emit('remove', row.server)" />
      </template>
    </el-table-column>
  </el-table>
</template>

<style scoped>
.status-table { width: 100%; font-variant-numeric: tabular-nums; }
.status-detail { display: block; margin-top: 3px; color: var(--muted); font-size: 12px; }
.status-table strong { font-weight: 600; }
.status-order { display: flex; justify-content: center; align-items: center; gap: 4px; }
.status-order button { width: 24px; height: 24px; padding: 0; border: 1px solid var(--el-border-color); border-radius: 6px; background: var(--surface); color: inherit; cursor: pointer; }
.status-order button:disabled { opacity: .4; cursor: default; }
.status-grip { cursor: grab; color: var(--muted); padding: 0 4px; user-select: none; }
.status-state { display: inline-flex; align-items: center; gap: 6px; color: var(--muted); }
.status-state::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.status-state.online { color: var(--el-color-success); }
.status-state.offline { color: var(--el-color-danger); }
.status-table :deep(.status-info .el-button) { margin-right: 4px; }
.status-table :deep(.status-info .status-detail) { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.status-table :deep(.status-action-cell .cell) { padding-inline: 8px; }
.status-table :deep(.status-actions) { gap: 4px 8px; }
@media (max-width: 800px) {
  .status-table :deep(.status-actions) { display: grid; grid-template-columns: repeat(2, max-content); justify-items: start; }
}
</style>
