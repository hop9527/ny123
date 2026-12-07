<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { api, type Node } from './api'
import { exitBalanceLabels } from './balance'
import { shortVersion } from './source-version'
import NodeJoinCommand from './NodeJoinCommand.vue'
import NodeUninstallCommand from './NodeUninstallCommand.vue'

type Server = {
  id: number
  name: string
  hostname: string
  primary: boolean
  bound: boolean
  enabled: boolean
  online: boolean
  removable: boolean
  weight: number
  public_address: string
  tunnel_public_host: string
  tunnel_listen_port: number
  reported_ipv4: string
  reported_ipv6: string
  agent_version: string
  protocol_version: number
  last_seen: string | null
}
type Inventory = { id: number; name: string; strategy: string; servers: Server[] }

const props = defineProps<{ node: Node }>()
const emit = defineEmits<{ close: []; refresh: []; editNode: [] }>()
const endpoint = `admin/nodes/${props.node.id}/servers`
const inventory = ref<Inventory>(), error = ref(''), pending = ref(false), loading = ref(true)
const editing = ref<Server | null>(null)
let initialWeight = 0
const form = reactive({ name: '', public_address: '', tunnel_public_host: '', weight: 1, enabled: true })

const status = (server: Server) => !server.enabled ? '已停用' : server.online ? '在线' : server.bound ? '离线' : '待接入'
// The address ingress nodes use for the server, else the one it reported.
function address(server: Server) {
  const configured = props.node.tunnel_exit_enabled ? server.tunnel_public_host : server.public_address
  return { value: configured || server.reported_ipv4 || server.reported_ipv6, reported: !configured }
}

async function load() {
  loading.value = true
  try { inventory.value = await api<Inventory>(endpoint); error.value = '' }
  catch (e) { error.value = (e as Error).message }
  finally { loading.value = false }
}
async function write(task: () => Promise<void>) {
  if (pending.value) return
  pending.value = true
  try { await task(); emit('refresh'); await load() }
  catch (e) { ElMessage.error((e as Error).message) }
  finally { pending.value = false }
}
onMounted(load)

function edit(server: Server) {
  editing.value = server
  initialWeight = server.weight
  Object.assign(form, {
    name: server.name, public_address: server.public_address, tunnel_public_host: server.tunnel_public_host,
    weight: server.weight, enabled: server.enabled,
  })
}
async function save() {
  const server = editing.value
  if (!server) return
  const data = { name: form.name.trim(), public_address: form.public_address.trim(), tunnel_public_host: form.tunnel_public_host.trim() }
  if (!data.name) { ElMessage.warning('请输入服务器名称'); return }
  if (!Number.isInteger(form.weight) || form.weight < 0 || form.weight > 1000) { ElMessage.warning('权重须为 0 至 1000 的整数'); return }
  await write(async () => {
    if (server.primary) {
      if (form.weight !== initialWeight) await api(`${endpoint}/${server.id}/weight`, 'PUT', { weight: form.weight })
    } else {
      await api(`${endpoint}/${server.id}`, 'PUT', { ...data, enabled: form.enabled, weight: form.weight === initialWeight ? undefined : form.weight })
    }
    editing.value = null
    ElMessage.success('服务器配置已保存')
  })
}
async function saveStrategy(strategy: string) {
  await write(async () => {
    await api(endpoint + '/strategy', 'PUT', { strategy })
    ElMessage.success('出口负载策略已保存')
  })
}
async function remove(server: Server) {
  if (pending.value || !server.removable) return
  try {
    await ElMessageBox.confirm(`删除服务器「${server.name}」？它的用量记录会归档保留。若这台服务器上的 Agent 仍在运行，它会用对接命令重新加入本节点；要彻底移除，请先在服务器上卸载 Agent，或重置对接命令。`, '删除服务器', { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' })
  } catch { return }
  await write(async () => {
    await api(`${endpoint}/${server.id}`, 'DELETE', {})
    ElMessage.success('服务器已删除')
  })
}
</script>

<template>
  <el-dialog :model-value="true" @close="emit('close')" :title="`${node.name} · 对接服务器`" width="860px" top="6vh" class="managed-form-dialog">
    <!-- Kept while a server is edited, so the typed connect host stays. -->
    <NodeJoinCommand v-show="!editing" :node-id="node.id" :exit="node.tunnel_exit_enabled" />
    <NodeUninstallCommand v-show="!editing" :node-id="node.id" />
    <template v-if="!editing">
      <el-alert v-if="error" :title="error" type="error" :closable="false" />
      <template v-if="inventory">
        <div class="server-toolbar">
          <strong>已加入的服务器 <small class="subtle">{{ inventory.servers.length }} 台</small></strong>
          <label v-if="node.tunnel_exit_enabled">出口负载策略
            <el-select :model-value="inventory.strategy" :disabled="pending" aria-label="出口负载策略" @update:model-value="saveStrategy">
              <el-option v-for="(label, value) in exitBalanceLabels" :key="value" :label="label" :value="value" />
            </el-select>
          </label>
        </div>
        <el-table :data="inventory.servers" row-key="id" empty-text="暂无服务器">
          <el-table-column label="服务器" min-width="150"><template #default="{ row }">
<strong>{{ row.name }}</strong><small v-if="row.primary" class="subtle"> · 主服务器</small>
            <div v-if="row.hostname && row.hostname !== row.name" class="subtle small">{{ row.hostname }}</div>
          </template></el-table-column>
          <el-table-column :label="node.tunnel_exit_enabled ? '隧道对外地址' : '公网地址'" min-width="150"><template #default="{ row }">
            <template v-if="address(row).value">{{ address(row).value }}<small v-if="address(row).reported" class="subtle"> · 上报</small></template>
            <span v-else class="subtle">—</span>
          </template></el-table-column>
          <el-table-column label="状态" width="80"><template #default="{ row }">
            <span :class="{ subtle: !row.online }">{{ status(row) }}</span>
          </template></el-table-column>
          <el-table-column prop="weight" label="权重" width="70" />
          <el-table-column label="版本" min-width="115"><template #default="{ row }">
            <span :title="row.agent_version">{{ row.agent_version ? shortVersion(row.agent_version) : '—' }}</span>
          </template></el-table-column>
          <el-table-column label="操作" fixed="right" width="114" align="center"><template #default="{ row }">
            <el-button link type="primary" :disabled="pending" @click="edit(row)">编辑</el-button>
            <el-button v-if="row.removable" link type="danger" :disabled="pending" @click="remove(row)">删除</el-button>
          </template></el-table-column>
        </el-table>
<p class="field-tip">离线超过 1 分钟或已停用的附加服务器可以删除；主服务器随节点一起删除，也可以由另一台在线服务器接管。</p>
      </template>
      <el-skeleton v-else-if="loading" :rows="3" animated />
      <el-button v-else @click="load">重新加载</el-button>
    </template>
    <el-form v-else label-position="top" @submit.prevent="save">
      <strong>编辑服务器 · {{ editing.name }}</strong>
      <div class="form-grid">
        <el-form-item label="服务器名称"><el-input v-model="form.name" maxlength="80" :disabled="editing.primary" /></el-form-item>
        <el-form-item label="权重"><el-input-number v-model="form.weight" :min="0" :max="1000" :precision="0" />
          <span v-if="node.tunnel_exit_enabled" class="field-tip">权重 0 即不在隧道转发中使用此服务器，连接保持。</span>
        </el-form-item>
        <el-form-item label="公网 IP / 域名"><el-input v-model="form.public_address" :disabled="editing.primary" /></el-form-item>
        <el-form-item v-if="node.tunnel_exit_enabled" label="隧道对外地址"><el-input v-model="form.tunnel_public_host" :disabled="editing.primary" placeholder="可填专线地址，留空使用上报公网地址" />
          <span class="field-tip">与节点共用隧道协议和监听端口 {{ node.tunnel_listen_port || '（尚未设置）' }}。</span>
        </el-form-item>
        <el-form-item v-if="!editing.primary" label="启用服务器"><el-switch v-model="form.enabled" /></el-form-item>
      </div>
<p v-if="editing.primary" class="field-tip">主服务器沿用节点的名称和地址。<el-button link type="primary" @click="emit('editNode')">编辑节点</el-button></p>
      <div class="server-form-actions">
        <el-button :disabled="pending" @click="editing = null">返回</el-button>
        <el-button type="primary" native-type="submit" :loading="pending">保存</el-button>
      </div>
    </el-form>
  </el-dialog>
</template>

<style scoped>
.server-toolbar,.server-form-actions{display:flex;align-items:center;justify-content:flex-end;gap:12px}
.server-toolbar{flex-wrap:wrap;margin-bottom:10px}
.server-toolbar strong{margin-right:auto}
.server-toolbar label{display:flex;align-items:center;gap:10px}
.server-toolbar .el-select{width:170px}
.form-grid{margin-top:14px}
</style>
