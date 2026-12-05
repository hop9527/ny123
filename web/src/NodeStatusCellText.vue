<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'

defineOptions({ inheritAttrs: false })
const props = defineProps<{
  primary: string
  secondary?: string
  primaryTitle?: string
  secondaryTitle?: string
  fullPrimary?: string
}>()
const trigger = ref<HTMLElement>()
const primaryLine = ref<HTMLElement>()
const secondaryLine = ref<HTMLElement>()
const clipped = ref(false)
let observer: ResizeObserver | undefined

const tooltip = computed(() => [props.fullPrimary || props.primary, props.secondary].filter(Boolean).join('\n'))

function measure() {
  clipped.value = [primaryLine.value, secondaryLine.value].some(el =>
    el && (el.scrollWidth > el.clientWidth || el.scrollHeight > el.clientHeight),
  )
}

onMounted(() => {
  observer = new ResizeObserver(measure)
  if (primaryLine.value) observer.observe(primaryLine.value)
})
watch(() => [props.primary, props.secondary], measure, { flush: 'post' })
onBeforeUnmount(() => observer?.disconnect())
</script>

<template>
  <div ref="trigger" v-bind="$attrs" class="status-cell-text" :tabindex="clipped ? 0 : undefined">
    <div class="status-cell-first">
      <slot name="prefix" />
      <span ref="primaryLine" class="status-cell-primary" :class="{ 'single-line': secondary }"
        :title="clipped ? undefined : primaryTitle"><slot>{{ primary }}</slot></span>
    </div>
    <small v-if="secondary" ref="secondaryLine" class="status-cell-secondary" :title="clipped ? undefined : secondaryTitle">{{ secondary }}</small>
  </div>
  <el-tooltip v-if="clipped" :content="tooltip" virtual-triggering :virtual-ref="trigger" placement="top" :trigger="['hover', 'focus']"
    :show-after="180" :popper-style="{ maxWidth: 'min(32rem, calc(100vw - 24px))', whiteSpace: 'pre-line', overflowWrap: 'anywhere' }" />
</template>

<style scoped>
.status-cell-text { min-width: 0; line-height: 20px; }
.status-cell-first { display: flex; align-items: center; min-width: 0; }
.status-cell-primary { flex: 1; min-width: 0; display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; overflow-wrap: anywhere; white-space: normal; }
.status-cell-primary.single-line, .status-cell-secondary { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.status-cell-secondary { color: var(--muted-foreground); font-size: 12px; }
</style>
