<script setup lang="ts">
import { computed, ref } from 'vue'
import type { StatusServer } from './api'
import { level, num, percentOf } from './node-status'
import { capacity } from './node-status-units'

const props = defineProps<{
  server: Pick<StatusServer, 'enabled' | 'online' | 'metrics'> & { cpu_cores?: number }
  kind: 'cpu' | 'memory' | 'disk' | 'swap'
  showLabel?: boolean
  detailsOnHover?: boolean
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
const hoverDetail = computed(() => props.detailsOnHover && sample.value?.percent != null ? sample.value.detail : '')
const tone = computed(() => {
  const percent = sample.value?.percent
  if (props.kind === 'swap' || percent == null) return
  const severity = level(percent)
  if (severity !== 'normal') return severity
  if (percent <= 20) return 'blue'
  if (percent <= 40) return 'teal'
  if (percent <= 60) return 'green'
  return 'lime'
})
</script>

<template>
  <div class="usage-meter">
    <span v-if="showLabel" class="usage-label">{{ labels[kind] }}</span>
    <div v-if="sample?.percent != null" ref="track" class="usage-track" role="meter" :aria-label="labels[kind]" :tabindex="hoverDetail ? 0 : undefined"
      aria-valuemin="0" aria-valuemax="100" :aria-valuenow="sample.percent" :aria-valuetext="num(sample.percent) + '%'"
      :data-level="level(sample.percent)" :data-tone="tone">
      <span class="usage-fill" aria-hidden="true" :style="{ width: sample.percent + '%' }"></span>
      <span class="usage-value">{{ num(sample.percent) }}%</span>
    </div>
    <span v-else class="usage-empty">—</span>
    <el-tooltip v-if="hoverDetail" virtual-triggering :virtual-ref="track" :content="hoverDetail" :trigger="['hover', 'focus']" placement="top" />
    <small v-else-if="sample?.detail" class="usage-detail">{{ sample.detail }}</small>
  </div>
</template>

<style scoped>
.usage-meter { min-width: 0; font-size: 12px; font-variant-numeric: tabular-nums; }
.usage-label, .usage-detail { display: block; color: var(--muted); }
.usage-label { margin-bottom: 5px; }
.usage-detail { margin-top: 4px; font-size: 11px; white-space: nowrap; }
.usage-track {
  --accent: #16856b;
  --strength: 34%;
  --meter-height: 22px;
  position: relative; overflow: hidden; isolation: isolate; height: var(--meter-height); border-radius: 5px;
  background: color-mix(in srgb, var(--accent) 12%, var(--surface));
}
.usage-track[data-level="warning"] { --accent: #ec8619; --strength: 54%; }
.usage-track[data-level="danger"] { --accent: #e94b51; --strength: 66%; }
.usage-fill { position: absolute; inset: 0 auto 0 0; background: color-mix(in srgb, var(--accent) var(--strength), var(--surface)); transition: width .25s; }
.usage-value { position: relative; display: block; padding-inline: 7px; color: var(--el-text-color-primary); font-weight: 600; line-height: var(--meter-height); text-align: right; }
.usage-empty { color: var(--muted); line-height: 22px; }

.status-page .usage-track[data-tone] {
  --meter-height: 28px;
  --strength: 54%;
  border-radius: 7px;
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--accent) 24%, transparent);
}
.status-page .usage-track[data-tone="blue"] { --accent: #3a91da; }
.status-page .usage-track[data-tone="teal"] { --accent: #12949b; }
.status-page .usage-track[data-tone="green"] { --accent: #239d63; }
.status-page .usage-track[data-tone="lime"] { --accent: #80a62a; }
.status-page .usage-track[data-tone] .usage-fill {
  border-radius: inherit;
  background-image: linear-gradient(90deg, color-mix(in srgb, var(--surface) 22%, transparent), transparent);
}
.status-page .usage-track[data-tone] .usage-value { padding-inline: 8px; font-size: 13px; }
</style>
