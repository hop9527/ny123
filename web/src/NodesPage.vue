<script setup lang="ts">
import { copyText } from './clipboard'
import { ref, reactive, watch,computed,onMounted } from 'vue'
import {consumeCreateIntent, replacePageURL} from './page'
import { ElMessage, ElMessageBox } from 'element-plus'
import { api, APIError, type Node, type NodeInput, type NodeGroup,type NodeGroupMember } from './api'
import Icon from './Icon.vue'
import ExitServerGroups from './ExitServerGroups.vue'
import { exitBalanceLabels } from './balance'
import LimitInput from './LimitInput.vue'
import NodeProtocolsDialog from './NodeProtocolsDialog.vue'
import NodeSecurityDialog from './NodeSecurityDialog.vue'
import NodeConnectionFields from './NodeConnectionFields.vue'
import TLSInboundsDialog from './TLSInboundsDialog.vue'
import type {NodeTransportInput,NodeSecurityInput} from './node-protocol'
import {nodeTLSDefaults as tlsDefaults,nodeTLSConfig as tlsConfig,applyNodeTransport,applyNodeSecurity} from './node-protocol'
import { isSourceVersion, shortVersion, versionManifestURL, type UpdateInfo } from './source-version'
const props=withDefaults(defineProps<{ nodes: Node[]; groups: NodeGroup[]; view?: 'nodes' | 'groups' }>(), {view:'nodes'})
const nodeScope=ref(new URLSearchParams(location.search).get('status')==='offline'?'offline':'')
const visibleNodes=computed(()=>nodeScope.value==='offline'?props.nodes.filter(n=>n.enabled&&!n.online):props.nodes)
function clearNodeScope(){nodeScope.value='';const url=new URL(location.href);url.searchParams.delete('status');replacePageURL(url.pathname+url.search)}
onMounted(()=>{if(props.view==='nodes'&&consumeCreateIntent())editNode()})
const emit = defineEmits<{ refresh: [] }>()
const updateInfo=ref<UpdateInfo|null>(null),checkingUpdate=ref(false),updatingNode=ref(0)
const supportsSourceUpdate=(n:Node)=>n.update_supported && isSourceVersion(n.agent_version)
async function checkUpdates(){
 checkingUpdate.value=true
 try{updateInfo.value=await api<UpdateInfo>('admin/updates')}
 catch(e){updateInfo.value=null;ElMessage.error((e as Error).message)}
 finally{checkingUpdate.value=false}
}
async function updateNode(n:Node){
 updatingNode.value=n.id
 try{
  if(!supportsSourceUpdate(n)){
   const data=await api<{command:string}>(`admin/nodes/${n.id}/upgrade-command`)
   installMode.value='migrate';installCommand.value=data.command;installDialog.value=true;return
  }
  await checkUpdates()
  const info=updateInfo.value
  if(!info)return
  const target=info.latest.version,version=shortVersion(target)
  if(info.update_available){
   await ElMessageBox.confirm(`部署 ${version} 后，面板和已接入源码更新的启用节点都将更新。重启可能中断转发连接。`,'更新面板和节点',{confirmButtonText:'部署更新',cancelButtonText:'取消'})
   await api('admin/updates/panel','POST',{version:target})
   ElMessage.success('面板更新已提交，可在系统设置的「软件更新」查看进度')
  }else{
   if(n.agent_version===target){ElMessage.info('此节点已是面板当前版本');return}
   await ElMessageBox.confirm(`将节点「${n.name}」更新到 ${version} 并重启，现有转发连接可能中断。`,'更新节点',{confirmButtonText:'更新',cancelButtonText:'取消'})
   await api(`admin/nodes/${n.id}/update`,'POST',{version:target})
   ElMessage.success('节点更新任务已提交');emit('refresh')
  }
 }catch(e){if(e instanceof Error)ElMessage.error(e.message)}finally{updatingNode.value=0}
}
const updateStates:Record<string,string>={queued:'等待更新',running:'更新中',completed:'已更新',failed:'更新失败',unconfirmed:'更新结果未确认'}
const nodeDialog = ref(false), groupDialog = ref(false), editID = ref(0), groupID = ref(0), busy = ref(false), interfaces = ref('')
const installDialog = ref(false), installCommand = ref(''), installExisting = ref(false)
const installMode = ref<'install'|'migrate'>('install')
async function installation(id: number) { await act(async () => { const data = await api<{command: string; existing_node: boolean}>(`admin/nodes/${id}/install-command`, 'POST', {}); installMode.value='install';installCommand.value = data.command; installExisting.value = data.existing_node; installDialog.value = true }) }
async function copyInstall() { try { await copyText(installCommand.value); ElMessage.success('安装命令已复制') } catch { ElMessage.warning('复制失败，请手动选择复制') } }
async function copyToken(value:string) { try { await copyText(value);ElMessage.success('节点密钥已复制') } catch { ElMessage.warning('复制失败，请手动选择复制') } }
const protocolDialog=ref(false),securityDialog=ref(false),tlsInboundDialog=ref(false)
watch(nodeDialog,open=>{if(!open){protocolDialog.value=false;securityDialog.value=false;tlsInboundDialog.value=false}})
function protocolsSaved(config:NodeTransportInput){applyNodeTransport(nodeForm,config)}
function securitySaved(config:NodeSecurityInput){applyNodeSecurity(nodeForm,config)}
const defaults = (): NodeInput => ({mux:{enabled:false,max_connections:0,max_streams:128,idle_timeout_seconds:60},bandwidth_up_mbps:0,bandwidth_down_mbps:0,brutal_enabled:false,client_tcp_brutal_enabled:false,ingress_multiplier:'1',egress_multiplier:'0',random:{cipher:'chacha20-poly1305',key:''},tls:tlsDefaults(), token:'', ingress_enabled:true, deny_udp_ingress_creation:false, allow_direct:true, tunnel_exit_enabled:false, tunnel_protocol:'plain_tcp',tunnel_transport:'raw_tcp',tunnel_security:'none', tunnel_listen_host:'0.0.0.0', tunnel_listen_port:0, tunnel_public_host:'', allowed_ingress_ids:[], name: '', public_address: '', notes: '', enabled: true, group_ids: [], listen_host: '0.0.0.0', port_min: 1024, port_max: 65535, max_connections: 10000, dial_timeout_seconds: 8, idle_timeout_seconds: 300, udp_idle_timeout_seconds:60, probe_interval_seconds: 5, disk_path: '/', network_interfaces: [] })
const nodeForm = reactive(defaults()), groupForm = reactive({ name: '', description: '', enabled: true, sort_order: 0, node_ids: [] as number[],members:[] as NodeGroupMember[],strategy:'least_connections',health_interval_seconds:5,health_failures:3,health_successes:2 })
const serverGroup = ref<NodeGroup>()
const editingExit = ref(false)
const exitIDs = computed(() => new Set(props.nodes.filter(n => n.tunnel_exit_enabled).map(n => n.id)))
const groupChoices = computed(() => editingExit.value ? props.nodes.filter(n => n.tunnel_exit_enabled) : props.nodes)
const selectedMembers = computed({
 get: () => groupForm.node_ids.filter(id => !editingExit.value || exitIDs.value.has(id)),
 set: (ids: number[]) => {
  const otherMembers = editingExit.value ? groupForm.node_ids.filter(id => !exitIDs.value.has(id)) : []
  groupForm.node_ids = [...otherMembers, ...ids]
 },
})
const visibleMembers = computed(() => groupForm.members.filter(m => !editingExit.value || exitIDs.value.has(m.node_id)))
function connectServer(g: NodeGroup) {
 editNode()
 serverGroup.value = g
 Object.assign(nodeForm, { group_ids: [g.id], ingress_enabled: false, allow_direct: false, tunnel_exit_enabled: true })
}
function manageExit(g?: NodeGroup) {
 editGroup(g)
 editingExit.value = true
}
function editNode(n?: Node) { serverGroup.value=undefined;editID.value = n?.id || 0; for (const k of Object.keys(defaults()) as (keyof NodeInput)[]) (nodeForm as any)[k] = n ? JSON.parse(JSON.stringify(n[k]??defaults()[k])) : defaults()[k]; nodeForm.tls=tlsConfig(nodeForm.tls);nodeForm.group_ids = [...nodeForm.group_ids]; nodeForm.allowed_ingress_ids=[...(nodeForm.allowed_ingress_ids||[])]; nodeForm.network_interfaces = [...nodeForm.network_interfaces]; interfaces.value = nodeForm.network_interfaces.join('\n'); nodeDialog.value = true }
function editGroup(g?: NodeGroup) { editingExit.value=false;groupID.value = g?.id || 0; Object.assign(groupForm, { name: g?.name || '', description: g?.description || '', enabled: g?.enabled ?? true, sort_order: g?.sort_order || 0, node_ids: [...(g?.node_ids || [])],members:JSON.parse(JSON.stringify(g?.members||[])),strategy:g?.strategy==='manual'?'least_connections':g?.strategy||'least_connections',health_interval_seconds:g?.health_interval_seconds||5,health_failures:g?.health_failures||3,health_successes:g?.health_successes||2 });syncGroupMembers(); groupDialog.value = true }
function syncGroupMembers(){groupForm.members=groupForm.node_ids.map(node_id=>groupForm.members.find(m=>m.node_id===node_id)||{node_id,role:'active',weight:1})}
watch(()=>[...groupForm.node_ids],syncGroupMembers)
async function act(f: () => Promise<void>) { busy.value = true; try { await f(); emit('refresh') } catch (e) { ElMessage.error((e as Error).message) } finally { busy.value = false } }
async function saveNode() {
 if (busy.value) return
 const connecting = !!serverGroup.value && !editID.value
 let createdID = 0
 await act(async () => {
  nodeForm.network_interfaces = interfaces.value.split(/[,\s]+/).filter(Boolean)
  if (connecting && !nodeForm.tunnel_exit_enabled) throw new Error('请启用「作为出口节点」以对接此服务器。')
  if (connecting && (!nodeForm.tunnel_public_host.trim() || !nodeForm.tunnel_listen_port)) {
   throw new Error('请填写这台服务器的隧道对外地址和出口监听端口。')
  }
  const creating = !editID.value
  const data = await api<{id: number; token: string; random?: {cipher: string; key: string}}>(
   creating ? 'admin/nodes' : `admin/nodes/${editID.value}`, creating ? 'POST' : 'PUT', nodeForm,
  )
  editID.value = data.id
  nodeForm.token = data.token
  if (data.random) nodeForm.random = {...data.random}
  if (connecting) {
   createdID = data.id
   nodeDialog.value = false
   ElMessage.success('服务器已绑定')
  } else {
   ElMessage.success(creating ? '节点已创建，密钥已填入下方' : '节点配置已保存，密钥可在下方复制')
  }
 })
 if (createdID) await installation(createdID)
}

async function saveGroup() { await act(async () => { await api(`admin/node-groups${groupID.value ? '/' + groupID.value : ''}`, groupID.value ? 'PUT' : 'POST', groupForm); groupDialog.value = false; ElMessage.success('节点组已保存') }) }
async function remove(kind: 'nodes' | 'node-groups', id: number) {
 try {
  await ElMessageBox.confirm(kind==='nodes'?'删除节点？请先停用节点，并迁移或删除仍使用它的转发规则。':'删除节点组？正在被套餐使用的组无法删除。','确认删除',{confirmButtonText:'删除',cancelButtonText:'取消'})
  busy.value=true
  try{await api(`admin/${kind}/${id}`,'DELETE',{})}
  catch(e){
   if(kind!=='nodes'||!(e instanceof APIError)||e.code!=='node_delete_confirmation_required')throw e
   busy.value=false
   await ElMessageBox.confirm('此节点有历史用量或额度授权。强制删除后，节点及密钥将被移除，历史账本仍保留；已下发但未归还的额度不会因删除返还。是否继续？','强制删除节点',{type:'warning',confirmButtonText:'确认强制删除',cancelButtonText:'取消'})
   busy.value=true
   await api(`admin/nodes/${id}?force=true`,'DELETE',{})
  }
  emit('refresh');ElMessage.success(kind==='nodes'?'节点已删除':'节点组已删除')
 }catch(e){if(e instanceof Error)ElMessage.error(e.message)}finally{busy.value=false}
}
</script>
<template>
 <ExitServerGroups v-if="view === 'nodes' && !nodeScope" :nodes="nodes" :groups="groups" @manage="manageExit" @create-server="connectServer" @edit-server="editNode" @install="installation" />
 <section class="surface"><div class="section-header"><strong>{{view === 'groups' ? '节点组管理' : '节点管理'}}</strong><div class="admin-actions"><el-button :loading="checkingUpdate" @click="checkUpdates">检查更新</el-button><el-button @click="editGroup()"><Icon name="folder" />创建节点组</el-button><el-button type="primary" @click="editNode()"><Icon name="add" />添加节点</el-button></div></div><div class="section-body"><nav class="admin-resource-tabs"><RouterLink to="/admin/nodes" :class="{active:view==='nodes'}">节点列表</RouterLink><RouterLink to="/admin/node_groups" :class="{active:view==='groups'}">节点组</RouterLink></nav><div v-if="view==='nodes'"><p class="subtle management-intro">入口与出口关系、隧道端口、转发限制和探针配置均由主控下发。节点只需配置主控连接信息。</p><p class="field-tip">更新来源 <a :href="versionManifestURL" target="_blank" rel="noopener">ny333.fluxapi.pro/version.json</a><template v-if="updateInfo"> · 已发布版本 <a :href="updateInfo.latest.url" :title="updateInfo.latest.version" target="_blank" rel="noopener">{{shortVersion(updateInfo.latest.version)}}</a> · 面板当前 <code :title="updateInfo.current_version">{{shortVersion(updateInfo.current_version)}}</code></template></p><p v-if="nodeScope" class="field-tip">仅显示已启用的离线节点 <el-button link type="primary" @click="clearNodeScope">显示全部节点</el-button></p><el-table :data="visibleNodes" empty-text="暂无节点"><el-table-column prop="name" label="名称" min-width="150" /><el-table-column prop="public_address" label="公网地址" min-width="170"><template #default="{ row }">{{ row.public_address || '未配置' }}</template></el-table-column><el-table-column label="节点组" min-width="200"><template #default="{ row }"><span v-if="!row.group_ids.length" class="subtle">未分组</span><el-tag v-for="id in row.group_ids" :key="id" class="group-chip">{{ groups.find(g => g.id === id)?.name || id }}</el-tag></template></el-table-column><el-table-column label="用途" width="130"><template #default="{ row }"><el-tag v-if="row.ingress_enabled" class="group-chip">入口</el-tag><el-tag v-if="row.tunnel_exit_enabled" class="group-chip" type="success">出口</el-tag><span v-if="!row.ingress_enabled && !row.tunnel_exit_enabled" class="subtle">未启用</span></template></el-table-column><el-table-column label="状态" width="100"><template #default="{ row }">{{ !row.enabled ? '已停用' : row.online ? '在线' : '离线' }}</template></el-table-column><el-table-column label="配置同步" min-width="180"><template #default="{ row }"><span :class="{ danger: row.sync_error }">{{ row.sync_error || (row.applied_revision >= row.config_revision && row.applied_revision ? '已同步' : '等待同步') }}</span></template></el-table-column><el-table-column label="节点版本" min-width="170"><template #default="{row}"><div :title="row.agent_version">{{shortVersion(row.agent_version || '未知版本')}}</div><small v-if="row.update_status" :class="{danger:row.update_status.state==='failed'}">{{updateStates[row.update_status.state]}} {{row.update_status.error}}</small><small v-else-if="row.bound && !supportsSourceUpdate(row)" class="subtle">需首次接入源码更新</small></template></el-table-column><el-table-column label="TLS 证书" min-width="170"><template #default="{row}"><span v-if="row.tunnel_security==='tls'">{{row.tls_error || row.tls_status}}<small v-if="row.tls_not_after"> · {{new Date(row.tls_not_after).toLocaleDateString()}}</small></span><span v-else>—</span></template></el-table-column><el-table-column prop="active_connections" label="转发连接" width="100" /><el-table-column label="操作" width="410"><template #default="{ row }"><el-button link type="primary" @click="installation(row.id)">安装命令</el-button><el-button link type="primary" @click="editNode(row)">编辑</el-button><el-button link type="primary" tag="RouterLink" :to="`/admin/nodes/${row.id}/ddns`">DDNS</el-button><el-button link type="primary" tag="RouterLink" :to="`/admin/nodes/${row.id}/ip-recovery`">自动换 IP</el-button><el-button link type="primary" :loading="updatingNode===row.id" :disabled="!row.bound || (supportsSourceUpdate(row) && (!row.online || ['queued','running'].includes(row.update_status?.state || '')))" @click="updateNode(row)">更新</el-button><el-button link type="danger" @click="remove('nodes', row.id)">删除</el-button></template></el-table-column></el-table></div><div v-else><el-table :data="groups" empty-text="暂无节点组"><el-table-column prop="name" label="名称" min-width="170" /><el-table-column prop="description" label="说明" min-width="200" /><el-table-column label="节点数" width="100"><template #default="{ row }">{{ row.node_ids.length }}</template></el-table-column><el-table-column label="负载策略" min-width="150"><template #default="{row}">{{ exitBalanceLabels[row.strategy] || exitBalanceLabels.least_connections }}</template></el-table-column><el-table-column prop="plan_count" label="关联套餐" width="100" /><el-table-column prop="sort_order" label="显示顺序" width="100" /><el-table-column label="状态" width="100"><template #default="{ row }">{{ row.enabled ? '启用' : '停用' }}</template></el-table-column><el-table-column label="操作" width="130"><template #default="{ row }"><el-button link type="primary" @click="editGroup(row)">编辑</el-button><el-button link type="danger" :disabled="row.plan_count > 0" @click="remove('node-groups', row.id)">删除</el-button></template></el-table-column></el-table></div></div></section>
 <el-dialog v-model="nodeDialog" :title="serverGroup ? '对接新服务器 · ' + serverGroup.name : editID ? '编辑节点' : '添加节点'" width="700px" top="4vh" class="managed-form-dialog"><el-form label-position="top" @submit.prevent="saveNode"><p v-if="serverGroup" class="field-tip">请在「出口配置」填写本机的隧道对外地址和监听端口。保存后可获取专用安装命令。选择允许的入口后，该服务器可参与转发。</p><div class="form-grid"><el-form-item label="节点名称"><el-input v-model="nodeForm.name" maxlength="80" /></el-form-item><el-form-item label="公网 IP / 域名"><el-input v-model="nodeForm.public_address" placeholder="用于转发入口地址" /></el-form-item></div><el-form-item label="节点密钥"><el-input v-model="nodeForm.token" placeholder="留空保存后自动生成"><template #append><el-button :disabled="!nodeForm.token" @click="copyToken(nodeForm.token)">复制</el-button></template></el-input><span class="field-tip">留空保存会生成新密钥；修改已安装节点的密钥后，还需更新节点端的 NEKOPASS_NODE_TOKEN 并重启服务。</span></el-form-item><el-form-item label="备注（仅管理员可见）"><el-input v-model="nodeForm.notes" type="textarea" :rows="2" /></el-form-item><el-form-item label="所属节点组"><el-select v-model="nodeForm.group_ids" multiple filterable :disabled="!!serverGroup"><el-option v-for="g in groups" :key="g.id" :label="g.name" :value="g.id" /></el-select></el-form-item><div class="form-section-title">转发设置</div><div class="form-grid"><el-form-item label="监听地址"><el-input v-model="nodeForm.listen_host" placeholder="0.0.0.0 或 ::" /></el-form-item><el-form-item label="节点总连接数上限"><LimitInput v-model="nodeForm.max_connections" unit="条" :max="1000000" /></el-form-item><el-form-item label="可分配端口起始"><el-input-number v-model="nodeForm.port_min" :min="1024" :max="65535" /></el-form-item><el-form-item label="可分配端口结束"><el-input-number v-model="nodeForm.port_max" :min="nodeForm.port_min" :max="65535" /></el-form-item><el-form-item label="目标建连超时 / 秒"><el-input-number v-model="nodeForm.dial_timeout_seconds" :min="1" :max="120" /></el-form-item><el-form-item label="UDP 会话空闲超时 / 秒"><el-input-number v-model="nodeForm.udp_idle_timeout_seconds" :min="10" :max="3600" /></el-form-item><el-form-item label="空闲连接超时 / 秒"><el-input-number v-model="nodeForm.idle_timeout_seconds" :min="10" :max="86400" /></el-form-item></div><NodeConnectionFields :form="nodeForm" :nodes="nodes" :nodeID="editID" @edit-transport="protocolDialog=true" @edit-security="securityDialog=true"><template #ingress-actions><el-form-item label="TLS 入站"><el-button :disabled="!editID" plain @click="tlsInboundDialog=true">编辑 TLS 入站</el-button></el-form-item></template></NodeConnectionFields><div class="form-section-title">探针设置</div><div class="form-grid"><el-form-item label="采样间隔 / 秒"><el-input-number v-model="nodeForm.probe_interval_seconds" :min="2" :max="60" /></el-form-item><el-form-item label="磁盘监测路径"><el-input v-model="nodeForm.disk_path" placeholder="/" /></el-form-item></div><el-form-item label="统计网卡"><el-input v-model="interfaces" type="textarea" :rows="2" placeholder="留空自动选择默认路由网卡；手动填写时一行一个，如 eth0" /></el-form-item><el-form-item label="启用节点"><el-switch v-model="nodeForm.enabled" /><span class="field-tip switch-hint">停用会关闭该节点上的转发，保留主控连接和探针上报。</span></el-form-item></el-form><template #footer><el-button @click="nodeDialog = false">关闭</el-button><el-button type="primary" :loading="busy" @click="saveNode">{{ serverGroup ? '保存并获取安装命令' : '保存并下发' }}</el-button></template></el-dialog>
 <NodeSecurityDialog v-model="securityDialog" :initial="nodeForm" @saved="securitySaved"/>
 <TLSInboundsDialog v-model="tlsInboundDialog" :nodeID="editID" @saved="emit('refresh')" />
 <NodeProtocolsDialog v-model="protocolDialog" :initial="nodeForm" @saved="protocolsSaved" />
 <el-dialog v-model="groupDialog" :title="editingExit ? (groupID ? '管理绑定 · ' + groupForm.name : '创建逻辑出口') : groupID ? '编辑节点组' : '创建节点组'" width="720px" top="4vh" class="managed-form-dialog"><el-form label-position="top"><el-form-item :label="editingExit ? '逻辑出口名称' : '节点组名称'"><el-input v-model="groupForm.name" /></el-form-item><el-form-item label="说明"><el-input v-model="groupForm.description" type="textarea" :rows="2" /></el-form-item><el-form-item :label="editingExit ? '绑定已有出口服务器' : '组内节点'"><el-select v-model="selectedMembers" multiple filterable :placeholder="editingExit ? '选择要绑定的出口服务器' : '选择节点'"><el-option v-for="n in groupChoices" :key="n.id" :label="n.name" :value="n.id" /></el-select><span v-if="editingExit" class="field-tip">移除选中的服务器并保存即可解绑。成员变更也会更新分配此组的用户的节点访问权限。</span></el-form-item><el-form-item label="出口负载策略"><el-select v-model="groupForm.strategy"><el-option v-for="(label, value) in exitBalanceLabels" :key="value" :label="label" :value="value"/></el-select></el-form-item>
 <el-table v-if="visibleMembers.length" :data="visibleMembers" class="group-members-table"><el-table-column label="节点" min-width="150"><template #default="{row}">{{nodes.find(n=>n.id===row.node_id)?.name}}<small v-if="!nodes.find(n=>n.id===row.node_id)?.tunnel_exit_enabled" class="subtle"> · 未启用出口</small></template></el-table-column><el-table-column label="出口职责" width="170"><template #default="{row}"><el-select v-model="row.role"><el-option label="正常出口" value="active"/><el-option label="容灾备用" value="standby"/><el-option label="不参与出口转发" value="disabled"/></el-select></template></el-table-column><el-table-column label="权重" width="160"><template #default="{row}"><el-input-number v-model="row.weight" :min="1" :max="1000" :disabled="row.role==='disabled'"/></template></el-table-column></el-table>
 <p v-if="groupForm.strategy === 'ip_hash'" class="field-tip">同一来源 IP 的新连接优先使用同一台可用服务器。</p>
 <p class="field-tip">所有正常出口不可用时才使用备用出口。职责只影响本组的出口调度，不改变套餐的节点访问权限。</p>
 <div class="group-health-fields"><el-form-item label="探测间隔（秒）"><el-input-number v-model="groupForm.health_interval_seconds" :min="2" :max="60"/></el-form-item><el-form-item label="连续失败次数"><el-input-number v-model="groupForm.health_failures" :min="1" :max="20"/></el-form-item><el-form-item label="连续恢复次数"><el-input-number v-model="groupForm.health_successes" :min="1" :max="20"/></el-form-item></div>
 <el-form-item label="显示顺序"><el-input-number v-model="groupForm.sort_order" /></el-form-item><el-form-item label="启用节点组"><el-switch v-model="groupForm.enabled" /></el-form-item></el-form><template #footer><el-button @click="groupDialog = false">取消</el-button><el-button type="primary" :loading="busy" @click="saveGroup">{{ editingExit ? '保存逻辑出口' : '保存节点组' }}</el-button></template></el-dialog>
 
<el-dialog v-model="installDialog" :title="installMode==='migrate'?'接入源码更新':'节点一键安装命令'" width="780px" @closed="installCommand=''">
 <template v-if="installMode==='migrate'"><p>在此节点服务器执行一次以下命令。它会保留当前节点密钥和配置，安装本面板提交对应的节点程序和更新服务。重启时转发连接可能中断。</p><p class="field-tip">使用自定义 systemd 服务名时，请在命令末尾加上 --service-name 服务名。</p></template>
 <template v-else>
 <p>在节点服务器上以 root 运行。命令已包含面板地址、主控端口、此节点密钥和连接方式。</p>
 <p v-if="installExisting" class="field-tip">重复执行会覆盖程序和连接配置，连接信息不变时保留原状态。服务器完全重建后，可使用原密钥恢复此节点；旧服务器应已离线，主控与节点均需支持状态恢复。无法确认用量的旧流量授权会按已消耗处理。</p>
 <p v-else class="field-tip">wget 下载脚本后由 bash 执行；命令可重复使用，更换节点密钥后重新复制。</p>
 </template>
 <el-input :model-value="installCommand" type="textarea" :rows="6" readonly class="install-command" />
 <p v-if="installMode==='install'" class="field-tip">下载源、版本、主控地址和连接方式来自 <RouterLink class="text-link" to="/admin/settings">系统设置</RouterLink>。</p>
 <template #footer><el-button @click="installDialog=false">关闭</el-button><el-button type="primary" @click="copyInstall">复制安装命令</el-button></template>
 </el-dialog>
</template>

<style scoped>
.group-health-fields{display:flex;gap:14px;flex-wrap:wrap;margin-top:18px}.group-members-table{margin-top:6px}
</style>
