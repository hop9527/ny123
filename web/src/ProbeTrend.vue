<script setup lang="ts">
import { computed } from 'vue'
import type { EChartsOption } from 'echarts'
import EChart from './EChart.vue'
import type { ProbeHistoryPoint } from './api'
import { probeScale, probeTrendPoints, probeWindow, type ProbeSeries } from './probe-chart'

const props = withDefaults(defineProps<{
  points: ProbeHistoryPoint[]
  series: ProbeSeries[]
  label: string
  percentage?: boolean
  error?: string
}>(), { percentage: false, error: '' })

const window = computed(() => probeWindow(props.points))
const scale = computed(() => probeScale(props.points, props.series.map(s => s.key), props.percentage))
const lines = computed(() => props.series.map(series => ({
  ...series, data: probeTrendPoints(props.points, series.key, window.value),
})))
const hasSamples = computed(() => lines.value.some(series => series.data.some(([, value]) => value !== null)))
const chartLabel = computed(() => props.percentage ? `${props.series[0]?.label}使用率趋势` : '主磁盘读写速率趋势')
const clock = new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false, timeZone: 'Asia/Shanghai' })

function rate(value: number, reference: number, precision: number) {
  const [divisor, unit] = reference >= 1e9 ? [1e9, 'GB/s'] as const
    : reference >= 1e6 ? [1e6, 'MB/s'] as const
    : reference >= 1e3 ? [1e3, 'KB/s'] as const : [1, 'B/s'] as const
  return `${Number((value / divisor).toFixed(precision))} ${unit}`
}

const option = computed<EChartsOption>(() => ({
  animation: false,
  grid: { top: 8, right: 6, bottom: 5, left: props.percentage ? 38 : 64 },
  xAxis: { type: 'time', min: window.value.start * 1000, max: window.value.end * 1000, boundaryGap: [0, 0], axisLine: { show: false }, axisTick: { show: false }, axisLabel: { show: false }, splitLine: { show: false } },
  yAxis: {
    type: 'value', min: 0, max: scale.value, interval: scale.value / 2,
    axisLine: { show: false }, axisTick: { show: false },
    axisLabel: { margin: 5, fontSize: 10, color: 'var(--muted)', formatter: (value: number) => props.percentage ? `${value}%` : rate(value, scale.value, 2) },
    splitLine: { lineStyle: { color: 'var(--border)', type: 'dashed' } },
  },
  tooltip: {
    trigger: 'axis', confine: true,
    padding: [5, 8], backgroundColor: 'var(--surface)', borderColor: 'var(--border)',
    textStyle: { color: 'var(--el-text-color-primary)', fontSize: 11 },
    axisPointer: { type: 'line', lineStyle: { color: 'var(--muted)', width: 1 }, label: { formatter: params => clock.format(Number(params.value)) } },
    valueFormatter: value => typeof value === 'number'
      ? props.percentage ? `${value.toFixed(2)}%` : rate(value, value, 2)
      : '—',
  },
  series: lines.value.map(line => ({
    id: line.key, name: line.label, type: 'line', data: line.data,
    encode: { x: 0, y: 1, tooltip: [1] }, connectNulls: false,
    symbol: 'circle', symbolSize: 3, showSymbol: true,
    itemStyle: { color: line.color }, lineStyle: { color: line.color, width: 1.8 },
    areaStyle: props.percentage ? { color: line.color, opacity: .12 } : undefined,
    emphasis: { lineStyle: { color: line.color }, itemStyle: { color: line.color }, areaStyle: { color: line.color } },
  })),
}))
</script>

<template>
  <div class="probe-trend" :data-testid="`probe-chart-${label}`">
    <template v-if="hasSamples">
      <EChart :option="option" :label="chartLabel" class="probe-trend-plot" />
      <div class="probe-trend-times" :class="{ percentage }">
        <span>{{ Math.round(window.end - window.start) }} 秒前</span><span>最近采样</span>
      </div>
    </template>
    <div v-else class="probe-trend-empty" role="img" :aria-label="`${chartLabel}，等待采样`">等待采样</div>
    <span v-if="error" class="probe-trend-error" :title="error">历史暂不可用，显示当前采样</span>
  </div>
</template>
