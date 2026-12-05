<script setup lang="ts">
import { reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import PageContent from '../PageContent.vue'
import PageHeader from '../PageHeader.vue'
import { usePage } from '../page'
import { api } from '../api'
import NodeConnectionFields from '../NodeConnectionFields.vue'
import NodeProtocolsDialog from '../NodeProtocolsDialog.vue'
import NodeSecurityDialog from '../NodeSecurityDialog.vue'
import {
  nodeTLSConfig,
  protocolDefaults,
  applyNodeTransport,
  applyNodeSecurity,
  type NodeProtocolsInput,
  type NodeSecurityInput,
  type NodeTransportInput,
} from '../node-protocol'

type Choice = { id: number; name: string; ingress_enabled: boolean }
type Details = { node_id: number; node_name: string; config: NodeProtocolsInput; ingress_nodes: Choice[] }

const editID = Number(location.pathname.match(/^\/admin\/nodes\/([1-9]\d*)\/protocols$/)?.[1] || 0)
const details = ref<Details | null>(null)
const nodes = ref<Choice[]>([])
const busy = ref(false)
const protocolDialog = ref(false)
const securityDialog = ref(false)
const nodeForm = reactive(protocolDefaults())

async function load() {
  if (!editID) throw Error('节点地址无效')
  details.value = await api<Details>(`admin/nodes/${editID}/protocols`)
  Object.assign(nodeForm, details.value.config)
  nodeForm.tls = nodeTLSConfig(details.value.config.tls)
  nodeForm.allowed_ingress_ids = [...details.value.config.allowed_ingress_ids]
  nodes.value = details.value.ingress_nodes
}

const { loading, error } = usePage(load)

async function save() {
  busy.value = true
  try {
    await api(`admin/nodes/${editID}/protocols`, 'PUT', nodeForm)
    await load()
    ElMessage.success('入口、出口与传输协议配置已保存并下发')
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    busy.value = false
  }
}

function protocolsSaved(config: NodeTransportInput) {
  applyNodeTransport(nodeForm, config)
}

function securitySaved(config: NodeSecurityInput) {
  applyNodeSecurity(nodeForm, config)
}
</script>

<template>
  <PageContent :loading="loading" :error="error">
    <PageHeader
      :title="`${details?.node_name || '节点'} · 连接配置`"
      description="配置入口节点、出口地址与传输协议"
      :back="{ label: '返回节点管理', to: '/admin/nodes' }"
    >
      <template #actions>
        <el-button type="primary" :loading="busy" @click="save">保存并下发</el-button>
      </template>
    </PageHeader>

    <nav class="admin-resource-tabs" aria-label="节点配置">
      <RouterLink to="/admin/nodes">节点管理</RouterLink>
      <RouterLink :to="`/admin/nodes/${editID}/protocols`" class="active">连接配置</RouterLink>
      <RouterLink :to="`/admin/nodes/${editID}/ddns`">DDNS</RouterLink>
      <RouterLink :to="`/admin/nodes/${editID}/ip-recovery`">自动换 IP</RouterLink>
    </nav>

    <section class="surface">
      <div class="section-header"><strong>连接参数</strong></div>
      <div class="section-body settings-form">
        <el-form label-position="top" @submit.prevent="save">
          <NodeConnectionFields
            :form="nodeForm"
            :nodes="nodes"
            :nodeID="editID"
            @edit-transport="protocolDialog = true"
            @edit-security="securityDialog = true"
          />
        </el-form>
      </div>
    </section>

    <NodeSecurityDialog v-model="securityDialog" :initial="nodeForm" @saved="securitySaved" />
    <NodeProtocolsDialog v-model="protocolDialog" :initial="nodeForm" :nodeID="editID" @saved="protocolsSaved" @refresh="load" />
  </PageContent>
</template>
