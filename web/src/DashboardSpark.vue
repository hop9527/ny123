<script setup lang="ts">
import { computed } from 'vue'
import type { EChartsOption } from 'echarts'
import EChart from './EChart.vue'
import { sparkSamples } from './dashboard-chart'

const props = withDefaults(defineProps<{
  values: ReadonlyArray<number | null>
  color?: string
  percentage?: boolean
  label?: string
}>(), { color: 'var(--el-color-primary)', percentage: false, label: '最近采样趋势' })

const option = computed<EChartsOption>(() => {
  const { samples, min, max } = sparkSamples(props.values, props.percentage)
  const last = samples.map(value => value !== null).lastIndexOf(true)
  return {
    animation: false,
    grid: { left: 3, right: 3, top: 3, bottom: 3 },
    xAxis: { type: 'category', show: false, boundaryGap: false, data: samples.map((_, index) => index) },
    yAxis: { type: 'value', show: false, min, max },
    series: [{
      type: 'line', data: samples, silent: true, clip: false, connectNulls: false,
      symbol: 'circle', showAllSymbol: true,
      symbolSize: (_, { dataIndex }) => dataIndex === last || (samples[dataIndex - 1] == null && samples[dataIndex + 1] == null) ? 3 : 0,
      itemStyle: { color: props.color }, lineStyle: { color: props.color, width: 1.6 },
    }],
  }
})
</script>

<template>
  <EChart class="dashboard-spark" :option="option" :label="label" />
</template>

<style scoped>
.dashboard-spark { display: block; width: 80px; height: 30px; flex-shrink: 0; pointer-events: none; }
</style>
