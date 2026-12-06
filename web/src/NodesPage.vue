<script setup lang="ts">
import { copyText } from './clipboard'
import { ref, reactive, watch,computed,onMounted } from 'vue'
import {consumeCreateIntent, replacePageURL} from './page'
import { ElMessage, ElMessageBox } from 'element-plus'
import { api, APIError, bytes, type Node, type NodeInput, type NodeGroup,type NodeGroupMember } from './api'
import Icon from './Icon.vue'
import NodeServersDialog from './NodeServersDialog.vue'
import { exitBalanceLabels } from './balance'
import LimitInput from './LimitInput.vue'
import NodeProtocolsDialog from './NodeProtocolsDialog.vue'
import NodeSecurityDialog from './NodeSecurityDialog.vue'
import NodeConnectionFields from './NodeConnectionFields.vue'
import TLSInboundsDialog from './TLSInboundsDialog.vue'
import type {NodeTransportInput,NodeSecurityInput,NodeProtocolsInput} from './node-protocol'
import {nodeTLSDefaults as tlsDefaults,nodeTLSConfig as tlsConfig,applyNodeTransport,applyNodeSecurity} from './node-protocol'
import { shortVersion, versionManifestURL, type UpdateInfo } from './source-version'
import { nodeVersionLabel, nodeVersionTitle, nodeUpdateNote, nodeSyncLabel, nodeSyncHint, nodeSupportsSourceUpdate, nodeHasOtherVersion } from './node-aggregates'
const props=withDefaults(defineProps<{ nodes: Node[]; groups: NodeGroup[]; view?: 'nodes' | 'groups' }>(), {view:'nodes'})
const nodeScope=ref(new URLSearchParams(location.search).get('status')==='offline'?'offline':'')
const visibleNodes=computed(()=>nodeScope.value==='offline'?props.nodes.filter(n=>n.enabled && !(n.online_server_count ?? Number(n.online))):props.nodes)
function clearNodeScope(){nodeScope.value='';const url=new URL(location.href);url.searchParams.delete('status');replacePageURL(url.pathname+url.search)}
onMounted(()=>{if(props.view==='nodes'&&consumeCreateIntent())editNode()})
const emit = defineEmits<{ refresh: [] }>()
const updateInfo=ref<UpdateInfo|null>(null),checkingUpdate=ref(false),updatingNode=ref(0)
const supportsSourceUpdate=nodeSupportsSourceUpdate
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
   installCommand.value=data.command;installDialog.value=true;return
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
   if(!nodeHasOtherVersion(n,target)){ElMessage.info('此节点的所有服务器已是面板当前版本');return}
   await ElMessageBox.confirm(`将节点「${n.name}」下的服务器更新到 ${version} 并重启，现有转发连接可能中断。`,'更新节点',{confirmButtonText:'更新',cancelButtonText:'取消'})
   await api(`admin/nodes/${n.id}/update`,'POST',{version:target})
   ElMessage.success('节点更新任务已提交，服务器重启后完成更新');emit('refresh')
  }
 }catch(e){if(e instanceof Error)ElMessage.error(e.message)}finally{updatingNode.value=0}
}
const nodeLinks = [{path: 'ddns', label: 'DDNS'}, {path: 'ip-recovery', label: '自动换 IP'}]
const nodeDialog = ref(false), groupDialog = ref(false), editID = ref(0), groupID = ref(0), busy = ref(false), interfacesRx = ref(''), interfacesTx = ref('')
const installDialog = ref(false), installCommand = ref('')
async function copyInstall() { try { await copyText(installCommand.value); ElMessage.success('命令已复制') } catch { ElMessage.warning('复制失败，请手动选择复制') } }
async function copyToken(value:string) { try { await copyText(value);ElMessage.success('节点密钥已复制') } catch { ElMessage.warning('复制失败，请手动选择复制') } }
const protocolDialog=ref(false),securityDialog=ref(false),tlsInboundDialog=ref(false)
watch(nodeDialog,open=>{if(!open){protocolDialog.value=false;securityDialog.value=false;tlsInboundDialog.value=false}})
function protocolsSaved(config:NodeTransportInput){applyNodeTransport(nodeForm,config)}
function securitySaved(config:NodeSecurityInput){applyNodeSecurity(nodeForm,config)}
const defaults = (): NodeInput => ({mux:{enabled:false,max_connections:0,max_streams:128,idle_timeout_seconds:60},bandwidth_up_mbps:0,bandwidth_down_mbps:0,brutal_enabled:false,client_tcp_brutal_enabled:false,ingress_multiplier:'1',egress_multiplier:'0',random:{cipher:'chacha20-poly1305',key:''},tls:tlsDefaults(), token:'', ingress_enabled:true, deny_udp_ingress_creation:false, allow_direct:true, tunnel_exit_enabled:false, tunnel_protocol:'plain_tcp',tunnel_transport:'raw_tcp',tunnel_security:'none', tunnel_listen_host:'0.0.0.0', tunnel_listen_port:0, tunnel_public_host:'', allowed_ingress_ids:[], name: '', public_address: '', notes: '', enabled: true, group_ids: [], listen_host: '0.0.0.0', port_min: 1024, port_max: 65535, max_connections: 10000, dial_timeout_seconds: 8, idle_timeout_seconds: 300, udp_idle_timeout_seconds:60, probe_interval_seconds: 1, disk_path: '/', network_interfaces: [], probe_rx_interfaces: [], probe_tx_interfaces: [] })
const nodeForm = reactive(defaults()), groupForm = reactive({ name: '', description: '', enabled: true, sort_order: 0, node_ids: [] as number[],members:[] as NodeGroupMember[],strategy:'least_connections',health_interval_seconds:5,health_failures:3,health_successes:2 })
const serversForNode = ref<Node>()
function editPrimaryServer() {
 const node = serversForNode.value
 serversForNode.value = undefined
 if (node) editNode(node)
}
function editNode(n?: Node) { editID.value = n?.id || 0; for (const k of Object.keys(defaults()) as (keyof NodeInput)[]) (nodeForm as any)[k] = n ? JSON.parse(JSON.stringify(n[k]??defaults()[k])) : defaults()[k]; nodeForm.tls=tlsConfig(nodeForm.tls);nodeForm.group_ids = [...nodeForm.group_ids]; nodeForm.allowed_ingress_ids=[...(nodeForm.allowed_ingress_ids||[])]; nodeForm.network_interfaces = [...nodeForm.network_interfaces]; nodeForm.probe_rx_interfaces = [...(nodeForm.probe_rx_interfaces||[])]; nodeForm.probe_tx_interfaces = [...(nodeForm.probe_tx_interfaces||[])]; interfacesRx.value = nodeForm.probe_rx_interfaces.join('\n'); interfacesTx.value = nodeForm.probe_tx_interfaces.join('\n'); nodeDialog.value = true }
function editGroup(g?: NodeGroup) { groupID.value = g?.id || 0; Object.assign(groupForm, { name: g?.name || '', description: g?.description || '', enabled: g?.enabled ?? true, sort_order: g?.sort_order || 0, node_ids: [...(g?.node_ids || [])],members:JSON.parse(JSON.stringify(g?.members||[])),strategy:g?.strategy==='manual'?'least_connections':g?.strategy||'least_connections',health_interval_seconds:g?.health_interval_seconds||5,health_failures:g?.health_failures||3,health_successes:g?.health_successes||2 });syncGroupMembers(); groupDialog.value = true }
function syncGroupMembers(){groupForm.members=groupForm.node_ids.map(node_id=>groupForm.members.find(m=>m.node_id===node_id)||{node_id,role:'active',weight:1})}
watch(()=>[...groupForm.node_ids],syncGroupMembers)
async function act(f: () => Promise<void>) { busy.value = true; try { await f(); emit('refresh') } catch (e) { ElMessage.error((e as Error).message) } finally { busy.value = false } }
async function saveNode() {
 if (busy.value) return
 await act(async () => {
  nodeForm.probe_rx_interfaces = interfacesRx.value.split(/[,\s]+/).filter(Boolean)
  nodeForm.probe_tx_interfaces = interfacesTx.value.split(/[,\s]+/).filter(Boolean)
  const creating = !editID.value
  const data = await api<{id: number; token: string; random?: {cipher: string; key: string}}>(
   creating ? 'admin/nodes' : `admin/nodes/${editID.value}`, creating ? 'POST' : 'PUT', nodeForm,
  )
  editID.value = data.id
  nodeForm.token = data.token
  if (data.random) nodeForm.random = {...data.random}
  // The bridge is saved through the transport partial, which is the only
  // request that carries it; a new node has no protocols row until now.
  const bridge = (nodeForm as unknown as NodeProtocolsInput).udp_over_tcp
  if (bridge?.enabled) await api(`admin/nodes/${editID.value}/protocols`, 'PUT', { udp_over_tcp: bridge })
  ElMessage.success(creating ? '节点已创建，密钥已填入下方' : '节点配置已保存，密钥可在下方复制')
 })
}

async function saveGroup() { await act(async () => { await api(`admin/node-groups${groupID.value ? '/' + groupID.value : ''}`, groupID.value ? 'PUT' : 'POST', groupForm); groupDialog.value = false; ElMessage.success('节点组已保存') }) }
async function remove(kind: 'nodes' | 'node-groups', id: number): Promise<boolean> {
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
  emit('refresh');ElMessage.success(kind==='nodes'?'节点已删除':'节点组已删除');return true
 }catch(e){if(e instanceof Error)ElMessage.error(e.message);return false}finally{busy.value=false}
}
</script>
<template>
 <NodeServersDialog v-if="serversForNode" :key="serversForNode.id" :node="serversForNode" @close="serversForNode = undefined" @edit-node="editPrimaryServer" @refresh="emit('refresh')" />
 <section class="surface"><div class="section-header"><strong>{{view === 'groups' ? '节点组管理' : '节点管理'}}</strong><div class="admin-actions"><el-button :loading="checkingUpdate" @click="checkUpdates">检查更新</el-button><el-button @click="editGroup()"><Icon name="folder" />创建节点组</el-button><el-button type="primary" @click="editNode()"><Icon name="add" />添加节点</el-button></div></div><div class="section-body"><nav class="admin-resource-tabs"><RouterLink to="/admin/nodes" :class="{active:view==='nodes'}">节点列表</RouterLink><RouterLink to="/admin/node_groups" :class="{active:view==='groups'}">节点组</RouterLink></nav><div v-if="view==='nodes'"><p class="subtle management-intro">每个节点可以对接多台服务器。转发规则选择出口节点后，入口按该节点的负载策略分配新连接。</p><p class="field-tip">更新来源 <a :href="versionManifestURL" target="_blank" rel="noopener">ny333.fluxapi.pro/version.json</a><template v-if="updateInfo"> · 已发布版本 <a :href="updateInfo.latest.url" :title="updateInfo.latest.version" target="_blank" rel="noopener">{{shortVersion(updateInfo.latest.version)}}</a> · 面板当前 <code :title="updateInfo.current_version">{{shortVersion(updateInfo.current_version)}}</code></template></p><p v-if="nodeScope" class="field-tip">仅显示已启用的离线节点 <el-button link type="primary" @click="clearNodeScope">显示全部节点</el-button></p><el-table :data="visibleNodes" row-key="id" empty-text="暂无节点"><el-table-column prop="name" label="名称" min-width="140" />
 <el-table-column prop="total_traffic_bytes" label="已用流量" min-width="144" class-name="node-metric">
   <template #header><span title="本节点各服务器累计转发的上传与下载流量">已用流量 <small class="subtle">累计</small></span></template>
   <template #default="{row}">{{ row.total_traffic_bytes == null ? '—' : bytes(row.total_traffic_bytes) }}</template>
 </el-table-column>
 <el-table-column prop="online_server_count" label="在线设备" min-width="112" class-name="node-metric">
   <template #header><span title="在线服务器数 / 节点服务器总数">在线设备</span></template>
   <template #default="{row}">
   <el-button link type="primary" :aria-label="`查看${row.name}的服务器`" @click="serversForNode = row">{{ row.online_server_count ?? Number(!!row.online) }} / {{ row.server_count ?? 1 }}</el-button>
 </template>
 </el-table-column><el-table-column prop="public_address" label="公网地址" min-width="170"><template #default="{ row }">{{ row.public_address || '未配置' }}</template></el-table-column><el-table-column label="节点组" min-width="200"><template #default="{ row }"><span v-if="!row.group_ids.length" class="subtle">未分组</span><el-tag v-for="id in row.group_ids" :key="id" class="group-chip">{{ groups.find(g => g.id === id)?.name || id }}</el-tag></template></el-table-column><el-table-column label="用途" width="130"><template #default="{ row }"><el-tag v-if="row.ingress_enabled" class="group-chip">入口</el-tag><el-tag v-if="row.tunnel_exit_enabled" class="group-chip" type="success">出口</el-tag><span v-if="!row.ingress_enabled && !row.tunnel_exit_enabled" class="subtle">未启用</span></template></el-table-column><el-table-column label="状态" width="100"><template #default="{ row }">{{ !row.enabled ? '已停用' : (row.online_server_count ?? Number(row.online)) ? '在线' : '离线' }}</template></el-table-column><el-table-column label="配置同步" min-width="180"><template #header><span title="节点下每台服务器是否已应用最新配置">配置同步</span></template><template #default="{ row }"><span :class="{ danger: !!row.server_sync_errors }" :title="nodeSyncHint(row)">{{ nodeSyncLabel(row) }}</span></template></el-table-column><el-table-column label="版本" min-width="190"><template #header><span title="节点下各服务器上报的节点程序版本">版本</span></template><template #default="{row}"><div :title="nodeVersionTitle(row)" :class="{ danger: row.agent_versions && Object.keys(row.agent_versions).length > 1 }">{{ nodeVersionLabel(row) }}</div><small v-if="nodeUpdateNote(row)" :class="{danger: nodeUpdateNote(row)?.danger}">{{ nodeUpdateNote(row)?.text }}</small></template></el-table-column><el-table-column label="TLS 证书" min-width="170"><template #header><span title="节点隧道 TLS 证书的状态与到期时间">TLS 证书</span></template><template #default="{row}"><span v-if="row.tunnel_security==='tls'">{{row.tls_error || row.tls_status}}<small v-if="row.tls_not_after"> · {{new Date(row.tls_not_after).toLocaleDateString()}}</small></span><span v-else>—</span></template></el-table-column><el-table-column prop="active_connections" label="连接数" width="110" class-name="node-metric"><template #header><span title="节点下所有服务器当前的转发连接数之和">连接数</span></template></el-table-column>
<el-table-column label="操作" fixed="right" width="128" align="center" class-name="node-action-column">
   <template #default="{ row }">
     <div class="node-row-actions">
       <el-button link type="primary" @click="serversForNode = row">对接服务器</el-button>
       <el-dropdown trigger="click" placement="bottom-end">
         <el-button link type="primary" :aria-label="`${row.name}的更多操作`">更多</el-button>
         <template #dropdown>
           <el-dropdown-menu>
             <el-dropdown-item @click="editNode(row)">编辑</el-dropdown-item>
             <RouterLink v-for="link in nodeLinks" :key="link.path" :to="`/admin/nodes/${row.id}/${link.path}`" custom v-slot="{ href, navigate }">
               <el-dropdown-item @click.self="navigate"><a class="node-menu-link" :href="href" tabindex="-1" @click="navigate">{{ link.label }}</a></el-dropdown-item>
             </RouterLink>
             <el-dropdown-item :disabled="updatingNode === row.id || !row.bound || (supportsSourceUpdate(row) && (!row.online || !!row.update_summary?.running || !!row.update_summary?.queued))" @click="updateNode(row)">{{ updatingNode === row.id ? '正在更新' : '更新节点' }}</el-dropdown-item>
             <el-dropdown-item divided @click="remove('nodes', row.id)"><span class="danger">删除</span></el-dropdown-item>
           </el-dropdown-menu>
         </template>
       </el-dropdown>
     </div>
   </template>
 </el-table-column></el-table></div><div v-else><el-table :data="groups" empty-text="暂无节点组"><el-table-column prop="name" label="名称" min-width="170" /><el-table-column prop="description" label="说明" min-width="200" /><el-table-column label="节点数" width="100"><template #default="{ row }">{{ row.node_ids.length }}</template></el-table-column><el-table-column label="负载策略" min-width="150"><template #default="{row}">{{ exitBalanceLabels[row.strategy] || exitBalanceLabels.least_connections }}</template></el-table-column><el-table-column prop="plan_count" label="关联套餐" width="100" /><el-table-column prop="sort_order" label="显示顺序" width="100" /><el-table-column label="状态" width="100"><template #default="{ row }">{{ row.enabled ? '启用' : '停用' }}</template></el-table-column><el-table-column label="操作" fixed="right" width="114" align="center"><template #default="{ row }"><el-button link type="primary" @click="editGroup(row)">编辑</el-button><el-button link type="danger" :disabled="row.plan_count > 0" @click="remove('node-groups', row.id)">删除</el-button></template></el-table-column></el-table></div></div></section>
 <el-dialog v-model="nodeDialog" :title="editID ? '编辑节点' : '添加节点'" width="700px" top="4vh" class="managed-form-dialog"><el-form label-position="top" @submit.prevent="saveNode"><div class="form-grid"><el-form-item label="节点名称"><el-input v-model="nodeForm.name" maxlength="80" /></el-form-item><el-form-item label="公网 IP / 域名"><el-input v-model="nodeForm.public_address" placeholder="用于转发入口地址" /></el-form-item></div><el-form-item label="节点密钥"><el-input v-model="nodeForm.token" placeholder="留空保存后自动生成"><template #append><el-button :disabled="!nodeForm.token" @click="copyToken(nodeForm.token)">复制</el-button></template></el-input><span class="field-tip">此密钥用于节点自身那台服务器（即节点身份）。其他服务器请在节点列表点击「对接服务器」复制对接命令，运行后自动加入本节点。更换密钥会同时重置对接命令，旧命令随即失效。</span></el-form-item><el-form-item label="备注（仅管理员可见）"><el-input v-model="nodeForm.notes" type="textarea" :rows="2" /></el-form-item><el-form-item label="所属节点组"><el-select v-model="nodeForm.group_ids" multiple filterable><el-option v-for="g in groups" :key="g.id" :label="g.name" :value="g.id" /></el-select></el-form-item><div class="form-section-title">转发设置</div><div class="form-grid"><el-form-item label="监听地址"><el-input v-model="nodeForm.listen_host" placeholder="0.0.0.0 或 ::" /></el-form-item><el-form-item label="节点总连接数上限"><LimitInput v-model="nodeForm.max_connections" unit="条" :max="1000000" /></el-form-item><el-form-item label="可分配端口起始"><el-input-number v-model="nodeForm.port_min" :min="1024" :max="65535" /></el-form-item><el-form-item label="可分配端口结束"><el-input-number v-model="nodeForm.port_max" :min="nodeForm.port_min" :max="65535" /></el-form-item><el-form-item label="目标建连超时 / 秒"><el-input-number v-model="nodeForm.dial_timeout_seconds" :min="1" :max="120" /></el-form-item><el-form-item label="UDP 会话空闲超时 / 秒"><el-input-number v-model="nodeForm.udp_idle_timeout_seconds" :min="10" :max="3600" /></el-form-item><el-form-item label="空闲连接超时 / 秒"><el-input-number v-model="nodeForm.idle_timeout_seconds" :min="10" :max="86400" /></el-form-item></div><NodeConnectionFields :form="nodeForm" :nodes="nodes" :nodeID="editID" @edit-transport="protocolDialog=true" @edit-security="securityDialog=true"><template #ingress-actions><el-form-item label="TLS 入站"><el-button :disabled="!editID" plain @click="tlsInboundDialog=true">编辑 TLS 入站</el-button></el-form-item></template></NodeConnectionFields><div class="form-section-title">探针设置</div><div class="form-grid"><el-form-item label="采样间隔 / 秒"><el-input-number v-model="nodeForm.probe_interval_seconds" :min="1" :max="60" /></el-form-item><el-form-item label="磁盘监测路径"><el-input v-model="nodeForm.disk_path" placeholder="/" /></el-form-item></div><el-form-item label="下载（入口）网卡"><el-input v-model="interfacesRx" type="textarea" :rows="2" placeholder="统计接收速率；留空沿用原有网卡列表，再退回默认路由网卡，一行一个，如 eth0" /><span class="field-tip">多网卡服务器填写公网网卡，下载速率即入口流量。</span></el-form-item><el-form-item label="上传（出口）网卡"><el-input v-model="interfacesTx" type="textarea" :rows="2" placeholder="统计发送速率；留空沿用原有网卡列表，再退回默认路由网卡，一行一个，如 eth0" /><span class="field-tip">多网卡服务器填写内网网卡，上传速率即出口流量。</span></el-form-item><el-form-item label="启用节点"><el-switch v-model="nodeForm.enabled" /><span class="field-tip switch-hint">停用会关闭该节点上的转发，保留主控连接和探针上报。</span></el-form-item></el-form><template #footer><el-button @click="nodeDialog = false">关闭</el-button><el-button type="primary" :loading="busy" @click="saveNode">保存并下发</el-button></template></el-dialog>
 <NodeSecurityDialog v-model="securityDialog" :initial="nodeForm" @saved="securitySaved"/>
 <TLSInboundsDialog v-model="tlsInboundDialog" :nodeID="editID" @saved="emit('refresh')" />
 <NodeProtocolsDialog v-model="protocolDialog" :initial="nodeForm" :nodeID="editID" @saved="protocolsSaved" @refresh="emit('refresh')" />
 <el-dialog v-model="groupDialog" :title="groupID ? '编辑节点组' : '创建节点组'" width="720px" top="4vh" class="managed-form-dialog"><el-form label-position="top"><el-form-item label="节点组名称"><el-input v-model="groupForm.name" /></el-form-item><el-form-item label="说明"><el-input v-model="groupForm.description" type="textarea" :rows="2" /></el-form-item><el-form-item label="组内节点"><el-select v-model="groupForm.node_ids" multiple filterable placeholder="选择节点"><el-option v-for="n in nodes" :key="n.id" :label="n.name" :value="n.id" /></el-select></el-form-item><el-form-item label="出口负载策略"><el-select v-model="groupForm.strategy"><el-option v-for="(label, value) in exitBalanceLabels" :key="value" :label="label" :value="value"/></el-select></el-form-item>
 <el-table v-if="groupForm.members.length" :data="groupForm.members" class="group-members-table"><el-table-column label="节点" min-width="150"><template #default="{row}">{{nodes.find(n=>n.id===row.node_id)?.name}}<small v-if="!nodes.find(n=>n.id===row.node_id)?.tunnel_exit_enabled" class="subtle"> · 未启用出口</small></template></el-table-column><el-table-column label="出口职责" width="170"><template #default="{row}"><el-select v-model="row.role"><el-option label="正常出口" value="active"/><el-option label="容灾备用" value="standby"/><el-option label="不参与出口转发" value="disabled"/></el-select></template></el-table-column><el-table-column label="权重" width="160"><template #default="{row}"><el-input-number v-model="row.weight" :min="1" :max="1000" :disabled="row.role==='disabled'"/></template></el-table-column></el-table>
 <p v-if="groupForm.strategy === 'ip_hash'" class="field-tip">同一来源 IP 的新连接优先使用同一台可用服务器。</p>
 <p class="field-tip">所有正常出口不可用时才使用备用出口。职责只影响本组的出口调度，不改变套餐的节点访问权限。</p>
 <div class="group-health-fields"><el-form-item label="探测间隔（秒）"><el-input-number v-model="groupForm.health_interval_seconds" :min="2" :max="60"/></el-form-item><el-form-item label="连续失败次数"><el-input-number v-model="groupForm.health_failures" :min="1" :max="20"/></el-form-item><el-form-item label="连续恢复次数"><el-input-number v-model="groupForm.health_successes" :min="1" :max="20"/></el-form-item></div>
 <el-form-item label="显示顺序"><el-input-number v-model="groupForm.sort_order" /></el-form-item><el-form-item label="启用节点组"><el-switch v-model="groupForm.enabled" /></el-form-item></el-form><template #footer><el-button @click="groupDialog = false">取消</el-button><el-button type="primary" :loading="busy" @click="saveGroup">保存节点组</el-button></template></el-dialog>
 
<el-dialog v-model="installDialog" title="接入源码更新" width="780px" @closed="installCommand=''">
 <p>在此节点服务器执行一次以下命令。它会保留当前节点密钥和配置，安装本面板提交对应的节点程序和更新服务。重启时转发连接可能中断。</p><p class="field-tip">使用自定义 systemd 服务名时，请在命令末尾加上 --service-name 服务名。</p>
 <el-input :model-value="installCommand" type="textarea" :rows="6" readonly class="install-command" />
 <template #footer><el-button @click="installDialog=false">关闭</el-button><el-button type="primary" @click="copyInstall">复制命令</el-button></template>
 </el-dialog>
</template>

<style scoped>
:deep(.node-metric .cell) { font-variant-numeric: tabular-nums; white-space: nowrap; }
.node-row-actions { display: flex; align-items: center; justify-content: center; gap: 10px; }
:deep(.node-action-column .cell) { padding-inline: 6px; }
.node-row-actions .el-button { margin: 0; padding: 4px 0; }
.node-menu-link { display: block; flex: 1; color: inherit; text-decoration: none; }
.group-health-fields{display:flex;gap:14px;flex-wrap:wrap;margin-top:18px}.group-members-table{margin-top:6px}
</style>
