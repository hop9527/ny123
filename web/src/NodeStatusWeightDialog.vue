<script setup lang="ts">
import { ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { api, APIError, type StatusNode, type StatusServer } from './api'

// Edits the forwarding weight of one exit server. The value is copied when
// the dialog opens, so live refreshes do not reset an unfinished edit.
const props = defineProps<{ node?: StatusNode; server?: StatusServer; title: string }>()
const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ saved: [weight: number] }>()
const weight = ref<number | undefined>(0)
const saving = ref(false)
const refusal = ref('')
watch(open, value => {
  if (value) {
    weight.value = props.server?.weight ?? 1
    refusal.value = ''
  }
}, { immediate: true })

async function save() {
  const node = props.node, server = props.server
  if (!node || !server || saving.value) return
  const value = weight.value
  if (value == null || !Number.isInteger(value) || value < 0 || value > 1000) {
    refusal.value = '权重须为 0 至 1000 的整数'
    return
  }
  saving.value = true
  refusal.value = ''
  try {
    await api(`admin/nodes/${node.id}/servers/${server.id}/weight`, 'PUT', { weight: value })
    open.value = false
    emit('saved', value)
  } catch (e) {
    refusal.value = (e as Error).message
    if (!(e instanceof APIError) || e.status !== 409) ElMessage.error(refusal.value)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <el-dialog v-model="open" :title="`调整权重 · ${title}`" width="min(440px, 94vw)" append-to-body draggable>
    <p class="weight-help">权重 0 即不在隧道转发中使用此服务器。建议：组内配置最低的机器设为 1，高配机器按 CPU 核心数等适量增加。</p>
    <el-form label-position="top" @submit.prevent="save">
      <el-form-item label="权重（0–1000）">
        <el-input-number v-model="weight" :min="0" :max="1000" :precision="0" :step="1" :disabled="saving" aria-label="权重" />
        <span v-if="server?.cpu_cores" class="field-tip weight-cores">此服务器 {{ server.cpu_cores }} 核</span>
      </el-form-item>
    </el-form>
    <el-alert v-if="refusal" class="weight-refusal" type="error" :title="refusal" :closable="false" show-icon role="alert" />
    <template #footer>
      <el-button :disabled="saving" @click="open = false">取消</el-button>
      <el-button type="primary" :loading="saving" @click="save">保存</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.weight-help { margin: 0 0 16px; line-height: 1.7; color: var(--el-text-color-regular); }
.weight-cores { margin-left: 12px; }
.weight-refusal { margin-top: 4px; }
</style>
