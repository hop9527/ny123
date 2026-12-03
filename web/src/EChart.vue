<script lang="ts">
import { init, use, type EChartsType } from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import { SVGRenderer } from 'echarts/renderers'

use([LineChart, GridComponent, LegendComponent, TooltipComponent, SVGRenderer])
</script>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { EChartsOption } from 'echarts'

const props = defineProps<{ option: EChartsOption; label: string; theme?: 'default' | 'dark' }>()
const emit = defineEmits<{ legendChange: [selected: Record<string, boolean>] }>()
const host = ref<HTMLDivElement>()
let chart: EChartsType | undefined
let observer: ResizeObserver | undefined
let rendered: EChartsOption | undefined
let renderedTheme: typeof props.theme

function render() {
  const el = host.value
  if (!el || !el.clientWidth || !el.clientHeight) return
  if (!chart) {
    chart = init(el, props.theme, { renderer: 'svg' })
    renderedTheme = props.theme
    chart.on('legendselectchanged', params => emit('legendChange', (params as { selected: Record<string, boolean> }).selected))
  } else if (chart.getWidth() !== el.clientWidth || chart.getHeight() !== el.clientHeight) {
    chart.resize()
  }
  if (renderedTheme !== props.theme) {
    chart.setTheme(props.theme ?? 'default')
    renderedTheme = props.theme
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
watch([() => props.option, () => props.theme], render, { flush: 'post' })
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
