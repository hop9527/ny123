<script setup lang="ts">
import mark from './assets/brand/fast-n3-mark.svg?no-inline'
withDefaults(defineProps<{ size?: 'small' | 'large' }>(), { size: 'small' })
</script>

<template>
 <img :src="mark" alt="" class="brand-logo" :class="`brand-logo--${size}`" width="64" height="64" />
</template>
