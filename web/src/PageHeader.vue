<script setup lang="ts">
import Icon from './Icon.vue'

type Crumb = { label: string; to?: string }
defineProps<{
  title: string
  description?: string
  crumbs?: Crumb[]
  back?: { label: string; to: string }
}>()
</script>

<template>
  <header class="page-header">
    <div class="page-header-main">
      <nav v-if="crumbs?.length || back" class="page-header-crumbs" aria-label="面包屑">
        <RouterLink v-if="back" class="page-back" :to="back.to">
          <Icon name="arrow-left" />
          {{ back.label }}
        </RouterLink>
        <template v-else>
          <template v-for="(crumb, index) in crumbs" :key="crumb.label">
            <RouterLink v-if="crumb.to" :to="crumb.to">{{ crumb.label }}</RouterLink>
            <span v-else aria-current="page">{{ crumb.label }}</span>
            <span v-if="index < crumbs!.length - 1" class="sep" aria-hidden="true">/</span>
          </template>
        </template>
      </nav>
      <h1>{{ title }}</h1>
      <p v-if="description">{{ description }}</p>
    </div>
    <div v-if="$slots.actions" class="page-header-actions">
      <slot name="actions" />
    </div>
  </header>
</template>
