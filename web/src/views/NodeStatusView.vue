<script setup lang="ts">
import {ref} from 'vue'
import PageContent from '../PageContent.vue'
import ProbePage from '../ProbePage.vue'
import {usePage} from '../page'
import {api,type ProbeNode} from '../api'
const nodes=ref<ProbeNode[]>([])
const {loading,error}=usePage(async()=>{nodes.value=await api<ProbeNode[]>('node-status')},{interval:5000})
</script>
<template><PageContent :loading="loading" :error="error"><ProbePage :nodes="nodes" /></PageContent></template>
