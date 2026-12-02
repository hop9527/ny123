<script setup lang="ts">
import {ref} from 'vue'
import PageContent from '../PageContent.vue'
import NodesPage from '../NodesPage.vue'
import {usePage} from '../page'
import {api,type Node,type NodeGroup} from '../api'
withDefaults(defineProps<{view?:'nodes'|'groups'}>(),{view:'nodes'})
const nodes=ref<Node[]>([]),groups=ref<NodeGroup[]>([])
const {loading,error,refresh}=usePage(async()=>{const[n,g]=await Promise.all([api<Node[]>('admin/nodes'),api<NodeGroup[]>('admin/node-groups')]);nodes.value=n;groups.value=g},{interval:5000})
</script>
<template><PageContent :loading="loading" :error="error"><NodesPage :nodes="nodes" :groups="groups" :view="view" @refresh="refresh" /></PageContent></template>
