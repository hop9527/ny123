<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { EChartsOption } from 'echarts'
import EChart from './EChart.vue'
import { bytes } from './api'
import { trafficBuckets, type DashboardPeriod, type TrafficPoint } from './dashboard-chart'

const props = defineProps<{ points: TrafficPoint[]; period: DashboardPeriod; unit: 'mbps' | 'bytes'; at: number }>()
const chart = ref<InstanceType<typeof EChart>>()
const selected = ref<number | null>(null)
const buckets = computed(() => trafficBuckets(props.points, props.period, props.at))
const measured = computed(() => buckets.value.filter(point => point.rx !== null || point.tx !== null))
const focusPoint = computed(() => measured.value.find(point => point.at === selected.value))
const lines = [
  { key: 'rx', name: '下载', color: 'var(--dashboard-blue)' },
  { key: 'tx', name: '上传', color: 'var(--dashboard-mint)' },
] as const

const date = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit' })
const clock = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
const number = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 })
function time(at: number, full = false) {
  const ms = at * 1000
  if (props.period !== '24h') return date.format(ms)
  return full ? date.format(ms) + ' ' + clock.format(ms) : clock.format(ms)
}
function amount(value: number | null) {
  if (value === null) return '暂无采样'
  return props.unit === 'bytes' ? bytes(value) : number.format(value) + ' Mbps'
}
function axisAmount(value: number) {
  if (props.unit === 'bytes') return bytes(Math.round(value))
  return value >= 1000 ? number.format(value / 1000) + ' Gbps' : number.format(value) + ' Mbps'
}

const option = computed<EChartsOption>(() => ({
  animation: false,
  grid: { left: 4, right: 16, top: 16, bottom: 8, outerBoundsMode: 'same', outerBoundsContain: 'axisLabel' },
  xAxis: {
    type: 'category', boundaryGap: false, data: buckets.value.map(point => String(point.at)),
    axisTick: { show: false }, axisLine: { lineStyle: { color: 'var(--border)' } },
    axisLabel: { color: 'var(--muted)', fontSize: 11, hideOverlap: true, formatter: value => time(Number(value)) },
  },
  yAxis: {
    type: 'value', min: 0, max: ({ max }) => max > 0 ? undefined : 1, splitNumber: 4,
    axisLabel: { color: 'var(--muted)', fontSize: 11, formatter: axisAmount },
    splitLine: { lineStyle: { color: 'var(--border)', type: 'dashed' } },
  },
  tooltip: {
    show: measured.value.length > 0, trigger: 'axis', confine: true, className: 'dashboard-chart-tooltip',
    backgroundColor: 'var(--surface)', borderColor: 'var(--border)', textStyle: { color: 'var(--el-text-color-primary)', fontSize: 12 },
    axisPointer: { type: 'line', lineStyle: { color: 'var(--muted)', type: 'dashed' } },
    formatter: params => {
      const first = Array.isArray(params) ? params[0] : params
      const point = first && buckets.value[Number(first.dataIndex)]
      if (!point) return ''
      return '<strong>' + time(point.at, true) + '</strong>' + lines.map(line =>
        '<div class="traffic-tip-row"><i class="' + line.key + '"></i>' + line.name + '<b>' + amount(point[line.key]) + '</b></div>'
      ).join('')
    },
  },
  series: lines.map(line => ({
    name: line.name, type: 'line', data: buckets.value.map(point => point[line.key]), connectNulls: false,
    symbol: 'circle', showAllSymbol: true, symbolSize: 4,
    lineStyle: { color: line.color, width: 2 }, itemStyle: { color: line.color }, areaStyle: { color: line.color, opacity: 0.09 },
    // ECharts cannot derive its default highlight color from a CSS variable.
    emphasis: { lineStyle: { color: line.color }, itemStyle: { color: line.color }, areaStyle: { color: line.color } },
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
  if (!['ArrowLeft', 'ArrowRight'].includes(event.key) || !measured.value.length) return
  event.preventDefault()
  const current = measured.value.findIndex(point => point.at === selected.value)
  const next = Math.max(0, Math.min(measured.value.length - 1, current + (event.key === 'ArrowLeft' ? -1 : 1)))
  const point = measured.value[next]
  selected.value = point.at
  chart.value?.dispatchAction({ type: 'showTip', seriesIndex: point.rx !== null ? 0 : 1, dataIndex: buckets.value.indexOf(point) })
}
</script>

<template>
  <div class="dashboard-traffic-chart" data-testid="dashboard-traffic-chart">
    <div class="dashboard-plot">
      <EChart ref="chart" class="dashboard-plot-canvas" :option="option" label="全网上传下载流量趋势，可使用左右方向键查看采样"
        tabindex="0" @keydown="key" @blur="hideTip" />
      <span v-if="!measured.length" class="dashboard-chart-empty">等待流量采样</span>
      <span class="sr-only" aria-live="polite">{{ focusPoint ? time(focusPoint.at, true) + '，下载 ' + amount(focusPoint.rx) + '，上传 ' + amount(focusPoint.tx) : '' }}</span>
    </div>
    <div class="dashboard-chart-legend">
      <span v-for="line in lines" :key="line.key"><i :class="line.key" />{{ line.name }}</span>
      <small>{{ period === '24h' ? '小时采样平均速率' : '每日累计流量' }} · UTC+8</small>
    </div>
  </div>
</template>

<style scoped>
.dashboard-traffic-chart { min-width: 0; padding-top: 6px; }
.dashboard-plot { position: relative; }
.dashboard-plot-canvas { width: 100%; height: 220px; outline-offset: 2px; }
.dashboard-chart-empty { position: absolute; inset: 0; display: grid; place-content: center; color: var(--muted); font-size: 13px; pointer-events: none; }
.sr-only { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip-path: inset(50%); white-space: nowrap; }
.dashboard-chart-legend { display: flex; justify-content: center; align-items: center; gap: 8px 22px; font-size: 12px; color: var(--muted); margin-top: 4px; flex-wrap: wrap; }
.dashboard-chart-legend > span, :deep(.traffic-tip-row) { display: flex; align-items: center; gap: 7px; }
.dashboard-chart-legend small { font-size: 11px; }
.dashboard-chart-legend i, :deep(.traffic-tip-row i) { display: inline-block; width: 15px; height: 3px; border-radius: 2px; }
.rx, :deep(.traffic-tip-row .rx) { background: var(--dashboard-blue); }
.tx, :deep(.traffic-tip-row .tx) { background: var(--dashboard-mint); }
:deep(.traffic-tip-row) { margin-top: 4px; }
:deep(.traffic-tip-row b) { margin-left: auto; padding-left: 10px; font-weight: 550; font-variant-numeric: tabular-nums; }
@media (max-width: 600px) { .dashboard-plot-canvas { height: 190px; } }
</style>
