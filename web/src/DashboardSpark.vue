<script setup lang="ts">
import { computed } from 'vue'
import type { EChartsOption } from 'echarts'
import EChart from './EChart.vue'
import { sparkSamples } from './dashboard-chart'
import { darkTheme } from './site'
import { yuan } from './commerce'

const props = defineProps<{
  points: ReadonlyArray<[number, number | null]>
  unit?: 'percent' | 'yuan'
  label: string
}>()
const clock = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })
const number = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 2 })
function amount(value: unknown) {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '暂无采样'
  if (props.unit === 'yuan') return yuan(value) + ' 元'
  return number.format(value) + (props.unit === 'percent' ? '%' : '')
}

const option = computed<EChartsOption>(() => {
  const { samples, min, max } = sparkSamples(props.points.map(point => point[1]), props.unit === 'percent')
  return {
    grid: { left: 3, right: 3, top: 3, bottom: 3 },
    xAxis: { type: 'category', show: false, boundaryGap: false, data: props.points.map(point => clock.format(point[0])) },
    yAxis: { type: 'value', show: false, min, max },
    tooltip: { trigger: 'axis', appendTo: 'body', valueFormatter: amount },
    series: [{ type: 'line', name: props.label, data: samples }],
  }
})
</script>

<template>
  <EChart class="dashboard-spark" :theme="darkTheme ? 'dark' : 'default'" :option="option" :label="label" />
</template>

<style scoped>
.dashboard-spark { display: block; width: 80px; height: 30px; flex-shrink: 0; }
</style>
