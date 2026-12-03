<script lang="ts">
// Emit separate SVG files. Only flags for displayed servers are fetched.
const flagURLs = import.meta.glob<string>('/node_modules/flag-icons/flags/4x3/[a-z][a-z].svg', {
  eager: true, query: '?url&no-inline', import: 'default',
})
const regions = new Intl.DisplayNames('zh-CN', { type: 'region' })
</script>

<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{ code?: string }>()
const flag = computed(() => {
  const code = props.code
  if (!code || !/^[A-Z]{2}$/.test(code)) return
  const url = flagURLs[`/node_modules/flag-icons/flags/4x3/${code.toLowerCase()}.svg`]
  if (url) return { code, url, label: regions.of(code) ?? code }
})
</script>

<template>
  <img v-if="flag" class="status-country-flag" :data-country-code="flag.code" :src="flag.url"
    :alt="flag.label" :title="flag.label" width="18" height="14">
</template>

<style scoped>
.status-country-flag { display: block; width: 18px; height: auto; flex: none; border-radius: 2px; }
</style>
