<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { api, type Node } from './api'
import { exitBalanceLabels } from './balance'

type Server = {
  id: number
  name: string
  primary: boolean
  bound: boolean
  enabled: boolean
  online: boolean
  weight: number
  public_address: string
  tunnel_public_host: string
  tunnel_listen_port: number
}
type Inventory = { id: number; name: string; strategy: string; servers: Server[] }

const props = defineProps<{ node: Node; removeServer: (id: number, name: string) => Promise<boolean> }>()
const emit = defineEmits<{ close: []; refresh: []; install: [id: number]; editNode: [] }>()
const endpoint = `admin/nodes/${props.node.id}/servers`
const inventory = ref<Inventory>(), error = ref(''), pending = ref(false), loading = ref(true)
const editing = ref<number | null>(null)
let initialWeight: number | undefined
const blank = () => ({ name: '', public_address: '', tunnel_public_host: '', weight: 1, enabled: true })
const form = reactive(blank())
const editingPrimary = () => Boolean(inventory.value?.servers.find(server => server.id === editing.value)?.primary)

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
function edit(server?: Server) {
  editing.value = server?.id ?? 0
  initialWeight = server?.weight
  Object.assign(form, blank())
  if (server) Object.assign(form, {
    name: server.name, public_address: server.public_address, tunnel_public_host: server.tunnel_public_host,
    weight: server.weight, enabled: server.enabled,
  })
}
async function save() {
  const id = editing.value
  if (id === null) return
  const data = { name: form.name.trim(), public_address: form.public_address.trim(), tunnel_public_host: form.tunnel_public_host.trim(), weight: form.weight }
  if (!data.name) { ElMessage.warning('请输入服务器名称'); return }
  if (!Number.isInteger(data.weight) || data.weight < 1 || data.weight > 1000) { ElMessage.warning('权重须为 1 至 1000 的整数'); return }
  let created = 0
  await write(async () => {
    if (!id) {
      const server = await api<{ id: number }>(endpoint, 'POST', data)
      created = server.id
    } else if (editingPrimary()) {
      if (data.weight !== initialWeight) await api(`${endpoint}/${id}/weight`, 'PUT', { weight: data.weight })
    } else {
      await api(`${endpoint}/${id}`, 'PUT', { ...data, enabled: form.enabled, weight: data.weight === initialWeight ? undefined : data.weight })
    }
    editing.value = null
    ElMessage.success(created ? '服务器已添加' : '服务器配置已保存')
  })
  if (created) emit('install', created)
}
async function saveStrategy(strategy: string) {
  await write(async () => {
    await api(endpoint + '/strategy', 'PUT', { strategy })
    ElMessage.success('出口负载策略已保存')
  })
}
async function remove(server: Server) {
  if (pending.value || server.primary || server.enabled) return
  pending.value = true
  try { if (await props.removeServer(server.id, server.name)) await load() }
  finally { pending.value = false }
}
</script>

<template>
  <el-dialog :model-value="true" @close="emit('close')" :title="`${node.name} · 对接服务器`" width="800px" top="8vh" class="managed-form-dialog">
    <el-alert v-if="error" :title="error" type="error" :closable="false" />
    <template v-if="inventory">
      <template v-if="editing === null">
        <div class="server-toolbar">
          <label v-if="node.tunnel_exit_enabled">出口负载策略
            <el-select :model-value="inventory.strategy" :disabled="pending" aria-label="出口负载策略" @update:model-value="saveStrategy">
              <el-option v-for="(label, value) in exitBalanceLabels" :key="value" :label="label" :value="value" />
            </el-select>
          </label>
          <el-button type="primary" :disabled="pending" @click="edit()">添加服务器</el-button>
        </div>
        <el-table :data="inventory.servers" row-key="id" empty-text="暂无服务器">
          <el-table-column label="服务器" min-width="140"><template #default="{ row }">
            <strong>{{ row.name }}</strong><small v-if="row.primary" class="subtle"> · 首台</small>
          </template></el-table-column>
          <el-table-column :label="node.tunnel_exit_enabled ? '隧道对外地址' : '公网地址'" min-width="145"><template #default="{ row }">
            {{ node.tunnel_exit_enabled ? row.tunnel_public_host || '—' : row.public_address || '—' }}
          </template></el-table-column>
          <el-table-column label="状态" width="85"><template #default="{ row }">
            {{ !row.enabled ? '已停用' : row.online ? '在线' : row.bound ? '离线' : '待接入' }}
          </template></el-table-column>
          <el-table-column prop="weight" label="权重" width="70" />
          <el-table-column label="操作" min-width="230"><template #default="{ row }">
            <el-button link type="primary" @click="emit('install', row.id)">安装命令</el-button>
            <el-button link type="primary" @click="edit(row)">编辑</el-button>
            <el-button link type="primary" tag="a" :href="`/admin/nodes/${node.id}/servers/${row.id}/terminal?settings=1`" target="_blank" rel="noopener noreferrer">终端设置</el-button>
            <el-button v-if="!row.primary && !row.enabled" link type="danger" :disabled="pending" @click="remove(row)">移除</el-button>
          </template></el-table-column>
        </el-table>
      </template>
      <el-form v-else label-position="top" @submit.prevent="save">
        <strong>{{ editing === 0 ? '添加服务器' : '编辑服务器' }}</strong>
        <div class="form-grid">
          <el-form-item label="服务器名称"><el-input v-model="form.name" maxlength="80" :disabled="editingPrimary()" /></el-form-item>
          <el-form-item label="权重"><el-input-number v-model="form.weight" :min="1" :max="1000" :precision="0" /></el-form-item>
          <el-form-item label="公网 IP / 域名"><el-input v-model="form.public_address" :disabled="editingPrimary()" /></el-form-item>
          <el-form-item v-if="node.tunnel_exit_enabled" label="隧道对外地址"><el-input v-model="form.tunnel_public_host" :disabled="editingPrimary()" placeholder="可填专线地址，留空使用上报公网地址" />
            <span class="field-tip">与节点共用隧道协议和监听端口 {{ node.tunnel_listen_port || '（尚未设置）' }}。</span>
          </el-form-item>
          <el-form-item v-if="editing && !editingPrimary()" label="启用服务器"><el-switch v-model="form.enabled" /></el-form-item>
        </div>
        <p v-if="editingPrimary()" class="field-tip">首台服务器沿用节点的名称和地址。<el-button link type="primary" @click="emit('editNode')">编辑节点</el-button></p>
        <div class="server-form-actions">
          <el-button :disabled="pending" @click="editing = null">返回</el-button>
          <el-button type="primary" native-type="submit" :loading="pending">{{ editing === 0 ? '添加并获取安装命令' : '保存' }}</el-button>
        </div>
      </el-form>
    </template>
    <el-skeleton v-else-if="loading" :rows="3" animated />
    <el-button v-else @click="load">重新加载</el-button>
  </el-dialog>
</template>

<style scoped>
.server-toolbar,.server-form-actions{display:flex;align-items:center;justify-content:flex-end;gap:12px}
.server-toolbar{flex-wrap:wrap;margin-bottom:12px}
.server-toolbar label{display:flex;align-items:center;gap:10px;margin-right:auto}
.server-toolbar .el-select{width:170px}
.form-grid{margin-top:14px}
</style>
