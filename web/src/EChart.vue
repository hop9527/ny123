<script lang="ts">
import { init, use, type EChartsType } from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { GridComponent, TooltipComponent } from 'echarts/components'
import { SVGRenderer } from 'echarts/renderers'

use([LineChart, GridComponent, TooltipComponent, SVGRenderer])
</script>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { EChartsOption } from 'echarts'

const props = defineProps<{ option: EChartsOption; label: string }>()
const host = ref<HTMLDivElement>()
let chart: EChartsType | undefined
let observer: ResizeObserver | undefined
let rendered: EChartsOption | undefined

function render() {
  const el = host.value
  if (!el || !el.clientWidth || !el.clientHeight) return
  if (!chart) {
    chart = init(el, undefined, { renderer: 'svg' })
  } else if (chart.getWidth() !== el.clientWidth || chart.getHeight() !== el.clientHeight) {
    chart.resize()
  }
  if (rendered !== props.option) {
    chart.setOption(props.option, { replaceMerge: ['series'] })
    rendered = props.option
  }
}

onMounted(() => {
  observer = new ResizeObserver(render)
  observer.observe(host.value!)
  render()
})
watch(() => props.option, render, { flush: 'post' })
onBeforeUnmount(() => {
  observer?.disconnect()
  chart?.dispose()
})
defineExpose({
  dispatchAction(action: { type: string; [key: string]: unknown }) {
    chart?.dispatchAction(action)
  },
})
</script>

<template>
  <div ref="host" class="echart" role="img" :aria-label="label"></div>
</template>
