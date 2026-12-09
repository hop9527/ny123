<script setup lang="ts">
import {reactive,ref,watch} from 'vue'
import {ElMessage,ElMessageBox} from 'element-plus'
import NodeProtocolsForm from './NodeProtocolsForm.vue'
import {api} from './api'
import {nodeTLSConfig,nodeUDPOverTCPConfig,nodeTransportInput,protocolDefaults,type NodeProtocolsInput,type NodeTransportInput} from './node-protocol'
const props=defineProps<{modelValue:boolean;initial:NodeProtocolsInput;nodeID:number}>()
const emit=defineEmits<{'update:modelValue':[value:boolean];saved:[config:NodeTransportInput];refresh:[]}>()
const form=reactive(protocolDefaults()),saving=ref(false)
const formRef=ref<InstanceType<typeof NodeProtocolsForm>|null>(null)
const savedTransport=ref(''),impact=reactive({ingress:0,rules:0})
function fill(source:NodeProtocolsInput){
 const copy=JSON.parse(JSON.stringify(source))
 Object.assign(form,copy)
 form.tls=nodeTLSConfig(copy.tls)
 form.udp_over_tcp=nodeUDPOverTCPConfig(copy.udp_over_tcp)
 savedTransport.value=form.tunnel_transport
 formRef.value?.resetTransportState()
}
watch(()=>props.modelValue,async open=>{
 if(!open)return
 impact.ingress=0;impact.rules=0
 fill(props.initial)
 if(!props.nodeID)return
 try{
  const data=await api<{config:NodeProtocolsInput;linked_ingress_count?:number;egress_rule_count?:number}>(`admin/nodes/${props.nodeID}/protocols`)
  impact.ingress=data.linked_ingress_count||0
  impact.rules=data.egress_rule_count||0
  fill(data.config)
 }catch(e){if(e instanceof Error)ElMessage.error(e.message)}
})
// The panel cannot infer a usable HTTP authority, so refuse to save one that
// would leave the agent without a host to hand shake against.
function transportError():string{
 if(!['h2','h3'].includes(form.tunnel_transport))return ''
 if((form.tls.server_name||'').trim()||(form.tls.host||'').trim())return ''
 return `${form.tunnel_transport==='h3'?'HTTP/3':'HTTP/2'} 需要填写域名（服务器名称或 HTTP Host）`
}
async function confirmTransportChange():Promise<boolean>{
 if(form.tunnel_transport===savedTransport.value)return true
 const affected=impact.ingress+impact.rules
 const scope=affected?`该出口当前有 ${impact.ingress} 个入口节点、${impact.rules} 条规则在使用它，切换后它们需要同步调整。`:'该出口当前没有入口节点或规则在使用。'
 try{
  await ElMessageBox.confirm(`${scope}\n\n传输协议将从 ${savedTransport.value||'未知'} 改为 ${form.tunnel_transport}。`, '确认切换传输协议', {type:'warning',confirmButtonText:'仍然保存',cancelButtonText:'取消'})
  return true
 }catch{return false}
}
async function save(){
 const invalid=transportError()
 if(invalid){ElMessage.error(invalid);return}
 const payload=nodeTransportInput(form)
 if(props.nodeID){
  if(!await confirmTransportChange())return
  saving.value=true
  try{
   await api(`admin/nodes/${props.nodeID}/protocols`,'PUT',payload)
   savedTransport.value=form.tunnel_transport
   emit('refresh')
   ElMessage.success('传输协议已保存')
  }catch(e){if(e instanceof Error)ElMessage.error(e.message);return}
  finally{saving.value=false}
 }
 emit('saved',payload);emit('update:modelValue',false)
}
</script>
<template>
 <el-dialog :model-value="modelValue" @update:model-value="emit('update:modelValue',$event)" title="编辑传输协议" width="680px" top="8vh" append-to-body class="managed-form-dialog">
  <NodeProtocolsForm ref="formRef" :form="form" @submit="save"/>
  <template #footer>
   <el-button @click="emit('update:modelValue',false)">取消</el-button>
   <el-button type="primary" :loading="saving" @click="save">确定</el-button>
  </template>
 </el-dialog>
</template>
