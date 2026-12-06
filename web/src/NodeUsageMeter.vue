<script setup lang="ts">
import { computed, ref } from 'vue'
import type { StatusServer } from './api'
import { level, num, percentOf } from './node-status'
import { capacity } from './node-status-units'

const props = defineProps<{
  server: Pick<StatusServer, 'enabled' | 'online' | 'metrics'> & { cpu_cores?: number; cpu_model?: string }
  kind: 'cpu' | 'memory' | 'disk' | 'swap'
  showLabel?: boolean
  tableCell?: boolean
}>()
const track = ref<HTMLElement>()
const labels = { cpu: 'CPU', memory: '内存', disk: '磁盘', swap: 'Swap' }
const sample = computed(() => {
  const { server, kind } = props
  const p = server.metrics
  if (!server.enabled || !server.online || !p) return
  if (kind === 'cpu') {
    const percent = p.cpu_percent ?? 0
    if (p.cpu_ready && Number.isFinite(percent) && percent >= 0) {
      return { percent: Math.min(percent, 100), detail: server.cpu_cores ? `${server.cpu_cores} 核` : '' }
    }
    return
  }
  if (!(kind === 'swap' ? p.system_ready : p[`${kind}_ready`])) return
  const total = p[`${kind}_total`]
  const used = p[`${kind}_used`] ?? 0
  if (kind === 'swap' && (total ?? 0) === 0) return { detail: '未启用' }
  if (total && total > 0 && Number.isFinite(total) && used >= 0 && Number.isFinite(used)) {
    return { percent: percentOf(used, total), detail: capacity(used, total) }
  }
})
const cpuDetails = computed(() => {
  if (!props.tableCell || props.kind !== 'cpu') return
  const s = props.server
  const m = s.enabled && s.online ? s.metrics : null
  const model = s.cpu_model || m?.cpu_model
  const cores = s.cpu_cores || m?.cpu_cores
  if (!model && !cores && !m) return
  return [
    ['CPU 型号', model || '—'],
    ['核数', cores ? `${cores} 核` : '—'],
    ['进程数', m?.system_ready ? num(m.process_count) : '—'],
    ['负载（1 / 5 / 15 分钟）', m?.load_ready ? [m.load1, m.load5, m.load15].map(v => num(v)).join(' / ') : '—'],
  ]
})
const hoverDetail = computed(() => props.tableCell && sample.value?.percent != null ? sample.value.detail : '')

// Interpolate one fill color for the whole bar. Its width still represents the measurement.
function mixFill(from: string, to: string, fraction: number) {
  return `color-mix(in srgb, var(--${from}-fill), var(--${to}-fill) ${fraction * 100}%)`
}
const tablePaint = computed(() => {
  const percent = sample.value?.percent
  if (!props.tableCell || percent == null) return
  if (percent <= 60) return { level: 'normal', fill: 'var(--normal-fill)' }
  if (percent < 80) return { level: 'elevated', fill: mixFill('normal', 'amber', (percent - 60) / 20) }
  if (percent < 90) return { level: 'warning', fill: mixFill('amber', 'red', (percent - 80) / 10) }
  if (percent < 95) return { level: 'danger', fill: mixFill('red', 'critical', (percent - 90) / 5) }
  return { level: 'critical', fill: 'var(--critical-fill)' }
})
</script>

<template>
  <div class="usage-meter">
    <span v-if="showLabel" class="usage-label">{{ labels[kind] }}</span>
    <div v-if="sample?.percent != null" ref="track" class="usage-track" role="meter" :aria-label="labels[kind]" :tabindex="cpuDetails || hoverDetail ? 0 : undefined"
      aria-valuemin="0" aria-valuemax="100" :aria-valuenow="sample.percent" :aria-valuetext="num(sample.percent) + '%'"
      :data-level="tablePaint?.level ?? level(sample.percent)" :class="{ 'resource-track': kind !== 'swap', 'table-track': tableCell }"
      :style="tablePaint && { '--table-fill': tablePaint.fill }">
      <span class="usage-fill" aria-hidden="true" :style="{ width: sample.percent + '%' }"></span>
      <span class="usage-value">{{ num(sample.percent) }}%</span>
    </div>
    <span v-else ref="track" class="usage-empty" :tabindex="cpuDetails ? 0 : undefined">—</span>
    <el-tooltip v-if="cpuDetails || hoverDetail" virtual-triggering :virtual-ref="track" :trigger="['hover', 'focus']" placement="top">
      <template #content>
        <dl v-if="cpuDetails" class="cpu-details">
          <template v-for="[label, value] in cpuDetails" :key="label"><dt>{{ label }}</dt><dd>{{ value }}</dd></template>
        </dl>
        <template v-else>{{ hoverDetail }}</template>
      </template>
    </el-tooltip>
    <small v-else-if="sample?.detail" class="usage-detail">{{ sample.detail }}</small>
  </div>
</template>

<style scoped>
.usage-meter { min-width: 0; font-size: 12px; font-variant-numeric: tabular-nums; }
.usage-label, .usage-detail { display: block; color: var(--muted-foreground); }
.usage-label { margin-bottom: 5px; }
.usage-detail { margin-top: 4px; font-size: 11px; white-space: nowrap; }
.usage-track {
  --accent: var(--el-color-success);
  --strength: 34%;
  --meter-height: 22px;
  position: relative; overflow: hidden; isolation: isolate; height: var(--meter-height); border-radius: 5px;
  background: color-mix(in srgb, var(--accent) 12%, var(--surface));
}
.usage-track[data-level="warning"] { --accent: var(--el-color-warning); --strength: 54%; }
.usage-track[data-level="danger"] { --accent: var(--el-color-danger); --strength: 66%; }
.usage-fill { position: absolute; inset: 0 auto 0 0; background: color-mix(in srgb, var(--accent) var(--strength), var(--surface)); transition: width .25s; }
.usage-value { position: relative; display: block; padding-inline: 7px; color: var(--el-text-color-primary); font-weight: 600; line-height: var(--meter-height); text-align: right; }
.usage-empty { color: var(--muted-foreground); line-height: 22px; }
.cpu-details { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 3px 12px; margin: 0; max-width: min(360px, calc(100vw - 52px)); }
.cpu-details dd { margin: 0; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }

.status-page .resource-track {
  --meter-height: 28px;
  --normal-fill: #bec9d5;
  --warning-fill: var(--el-color-warning-light-5);
  --danger-fill: var(--el-color-danger-light-5);
  --track-bg: #edf0f3;
  --resource-fill: var(--normal-fill);
  background: var(--track-bg);
}
.dark .status-page .resource-track {
  --normal-fill: #43566b;
  --track-bg: #253244;
}
.status-page .resource-track[data-level="warning"] { --resource-fill: var(--warning-fill); }
.status-page .resource-track[data-level="danger"] { --resource-fill: var(--danger-fill); }
.status-page .resource-track .usage-fill { background: var(--table-fill, var(--resource-fill)); }
.status-page .resource-track .usage-value { padding-inline: 8px; font-size: 13px; }
.status-page .table-track {
  --amber-fill: var(--el-color-warning-light-3);
  --red-fill: var(--el-color-danger-light-3);
  --critical-fill: var(--el-color-danger);
  --reading-color: #111c24;
  background: color-mix(in srgb, var(--track-bg) 84%, var(--table-fill));
}
.dark .status-page .table-track {
  --amber-fill: var(--el-color-warning-light-5);
  --red-fill: var(--el-color-danger-light-5);
  --critical-fill: var(--el-color-danger-light-3);
  --reading-color: #f4f6f9;
}
/* Table readings stay plain: only the fill colour signals the level. */
.status-page .table-track .usage-value { color: var(--reading-color); font-weight: 400; }
</style>
