<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { EChartsOption } from 'echarts'
import EChart from './EChart.vue'
import { bytes } from './api'
import { bandwidthText } from './node-status'
import { darkTheme } from './site'
import { dashboardPeriods, trafficBuckets, type DashboardPeriod, type TrafficPoint } from './dashboard-chart'

const props = defineProps<{ points: TrafficPoint[]; period: DashboardPeriod; at: number }>()
const range = computed(() => dashboardPeriods[props.period])
const chart = ref<InstanceType<typeof EChart>>()
const selected = ref<number | null>(null)
const buckets = computed(() => trafficBuckets(props.points, props.period, props.at))
const measured = computed(() => buckets.value.filter(point => point.rx !== null || point.tx !== null))
const enabled = ref<Record<string, boolean>>({})
const lines = [
  { key: 'rx', name: '下载' },
  { key: 'tx', name: '上传' },
] as const

const date = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit' })
const clock = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
const visibleLines = computed(() => lines.filter(line => enabled.value[line.name] !== false))
const visiblePoints = computed(() => measured.value.filter(point => visibleLines.value.some(line => point[line.key] !== null)))
const focusText = computed(() => {
  const point = visiblePoints.value.find(point => point.at === selected.value)
  if (!point) return ''
  return [time(point.at, true), ...visibleLines.value.map(line => line.name + ' ' + amount(point[line.key]))].join('，')
})
function time(at: number, full = false) {
  const ms = at * 1000
  if (range.value.unit === 'bytes') return date.format(ms)
  return full ? date.format(ms) + ' ' + clock.format(ms) : clock.format(ms)
}
function amount(value: unknown): string {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '暂无采样'
  return range.value.unit === 'bytes' ? bytes(value) : bandwidthText(value)
}

const option = computed<EChartsOption>(() => ({
  grid: { left: 8, right: 16, top: 16, bottom: 42, outerBoundsMode: 'same', outerBoundsContain: 'axisLabel' },
  legend: { bottom: 0 },
  xAxis: {
    type: 'category', boundaryGap: false, data: buckets.value.map(point => time(point.at, true)),
    axisLabel: { hideOverlap: true, formatter: value => range.value.unit === 'mbps' ? value.slice(-5) : value },
  },
  yAxis: {
    type: 'value', min: 0, minInterval: range.value.unit === 'bytes' ? 1 : undefined,
    axisLabel: { formatter: amount },
  },
  tooltip: {
    show: measured.value.length > 0, trigger: 'axis', confine: true,
    className: 'dashboard-chart-tooltip', valueFormatter: amount,
  },
  series: lines.map(line => ({
    name: line.name, type: 'line', showAllSymbol: true, data: buckets.value.map(point => point[line.key]),
  })),
}))

function hideTip() {
  selected.value = null
  chart.value?.dispatchAction({ type: 'hideTip' })
  chart.value?.dispatchAction({ type: 'updateAxisPointer', currTrigger: 'leave' })
}
watch(() => props.period, hideTip)
function key(event: KeyboardEvent) {
  if (event.key === 'Escape') return hideTip()
  if (!['ArrowLeft', 'ArrowRight'].includes(event.key) || !visiblePoints.value.length) return
  event.preventDefault()
  const points = visiblePoints.value
  const current = points.findIndex(point => point.at === selected.value)
  const next = Math.max(0, Math.min(points.length - 1, current + (event.key === 'ArrowLeft' ? -1 : 1)))
  const point = points[next]
  selected.value = point.at
  chart.value?.dispatchAction({ type: 'showTip', seriesIndex: lines.findIndex(line => enabled.value[line.name] !== false && point[line.key] !== null), dataIndex: buckets.value.indexOf(point) })
}
</script>

<template>
  <div class="dashboard-traffic-chart" data-testid="dashboard-traffic-chart">
    <div class="dashboard-plot">
      <EChart ref="chart" :theme="darkTheme ? 'dark' : 'default'" @legend-change="enabled = $event" class="dashboard-plot-canvas" :option="option" label="全网上传下载流量趋势，可使用左右方向键查看采样"
        tabindex="0" @keydown="key" @blur="hideTip" />
      <span v-if="!measured.length" class="dashboard-chart-empty">等待流量采样</span>
      <span class="sr-only" aria-live="polite">{{ focusText }}</span>
    </div>
    <small class="dashboard-chart-caption">{{ range.caption }} · UTC+8</small>
  </div>
</template>

<style scoped>
.dashboard-traffic-chart { min-width: 0; padding-top: 6px; }
.dashboard-plot { position: relative; }
.dashboard-plot-canvas { width: 100%; height: 220px; outline-offset: 2px; }
.dashboard-chart-empty { position: absolute; inset: 0; display: grid; place-content: center; color: var(--muted); font-size: 13px; pointer-events: none; }
.sr-only { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip-path: inset(50%); white-space: nowrap; }
.dashboard-chart-caption { display: block; text-align: center; margin-top: 4px; color: var(--muted); }
@media (max-width: 600px) { .dashboard-plot-canvas { height: 190px; } }
</style>
