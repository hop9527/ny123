<script setup lang="ts">
import {ref} from 'vue'
import PageContent from '../PageContent.vue'
import PlansPage from '../PlansPage.vue'
import {usePage} from '../page'
import {api,type Plan,type NodeGroup} from '../api'
const plans=ref<Plan[]>([]),groups=ref<NodeGroup[]>([])
const {loading,error,refresh}=usePage(async()=>{const[p,g]=await Promise.all([api<Plan[]>('admin/plans'),api<NodeGroup[]>('admin/node-groups')]);plans.value=p;groups.value=g},{interval:5000})
</script>
<template><PageContent :loading="loading" :error="error"><PlansPage :plans="plans" :groups="groups" @refresh="refresh" /></PageContent></template>
