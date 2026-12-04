<script setup lang="ts">
import {reactive,ref,watch} from 'vue'
import {ElMessage} from 'element-plus'
import NodeProtocolsForm from './NodeProtocolsForm.vue'
import {api} from './api'
import {nodeTLSConfig,nodeUDPOverTCPConfig,nodeTransportInput,protocolDefaults,type NodeProtocolsInput,type NodeTransportInput} from './node-protocol'
const props=defineProps<{modelValue:boolean;initial:NodeProtocolsInput;nodeID:number}>()
const emit=defineEmits<{'update:modelValue':[value:boolean];saved:[config:NodeTransportInput];refresh:[]}>()
const form=reactive(protocolDefaults()),saving=ref(false)
function fill(source:NodeProtocolsInput){
 const copy=JSON.parse(JSON.stringify(source))
 Object.assign(form,copy)
 form.tls=nodeTLSConfig(copy.tls)
 form.udp_over_tcp=nodeUDPOverTCPConfig(copy.udp_over_tcp)
}
watch(()=>props.modelValue,async open=>{
 if(!open)return
 fill(props.initial)
 if(!props.nodeID)return
 try{
  const data=await api<{config:NodeProtocolsInput}>(`admin/nodes/${props.nodeID}/protocols`)
  fill(data.config)
 }catch(e){if(e instanceof Error)ElMessage.error(e.message)}
})
async function save(){
 const payload=nodeTransportInput(form)
 if(props.nodeID){
  saving.value=true
  try{
   await api(`admin/nodes/${props.nodeID}/protocols`,'PUT',payload)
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
  <NodeProtocolsForm :form="form" @submit="save"/>
  <template #footer>
   <el-button @click="emit('update:modelValue',false)">取消</el-button>
   <el-button type="primary" :loading="saving" @click="save">确定</el-button>
  </template>
 </el-dialog>
</template>
