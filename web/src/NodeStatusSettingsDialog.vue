<script setup lang="ts">
import { reactive, watch } from 'vue'
import { ElMessageBox } from 'element-plus'
import { pushIntervalLimits, pushIntervalOf, titleLabels, viewLabels, type StatusPrefs } from './node-status'

// Settings of the status page, all kept in this browser. The panel pushes the
// newest sample of every server at the pace chosen here.
type Settings = Pick<StatusPrefs, 'view' | 'title' | 'pushInterval'>
const props = defineProps<{ settings: Settings }>()
const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ save: [Settings]; clear: [] }>()
const form = reactive<Settings>({ ...props.settings })
watch(open, value => { if (value) Object.assign(form, props.settings) }, { immediate: true })

function save() {
  emit('save', { ...form, pushInterval: pushIntervalOf(form.pushInterval) })
  open.value = false
}

async function clear() {
  try {
    await ElMessageBox.confirm('清除此浏览器保存的视图、筛选、排序、手动顺序、标题偏好和全部本地备注？', '清除本地偏好',
      { confirmButtonText: '清除', cancelButtonText: '取消', type: 'warning' })
  } catch {
    return
  }
  emit('clear')
  open.value = false
}
</script>

<template>
  <el-dialog v-model="open" title="状态页设置" width="min(480px, 94vw)" append-to-body draggable>
    <el-form label-position="top" @submit.prevent="save">
      <el-form-item label="显示方式">
        <el-radio-group v-model="form.view" aria-label="显示方式">
          <el-radio-button v-for="(label, value) in viewLabels" :key="value" :value="value">{{ label }}</el-radio-button>
        </el-radio-group>
      </el-form-item>
      <el-form-item label="节点标题显示优先度">
        <el-radio-group v-model="form.title" aria-label="节点标题显示优先度">
          <el-radio v-for="(label, value) in titleLabels" :key="value" :value="value">{{ label }}</el-radio>
        </el-radio-group>
        <span class="field-tip">所选内容为空时显示服务器名称。</span>
      </el-form-item>
      <el-form-item label="性能数据推送间隔（毫秒）">
        <el-input-number v-model="form.pushInterval" :min="pushIntervalLimits.min" :max="pushIntervalLimits.max" :step="500" step-strictly
          aria-label="性能数据推送间隔（毫秒）" />
        <span class="field-tip">默认 {{ pushIntervalLimits.fallback }} 毫秒，最低 {{ pushIntervalLimits.min }} 毫秒。服务器每秒采样一次，设得更快不会多出数据。</span>
      </el-form-item>
      <p class="field-tip push-hint">CPU、内存、磁盘、负载与网卡速率随服务器采样推送更新，服务器列表本身每 2 秒刷新一次。</p>
    </el-form>
    <template #footer>
      <el-button type="danger" plain class="settings-clear" @click="clear">清除本地偏好</el-button>
      <el-button @click="open = false">取消</el-button>
      <el-button type="primary" @click="save">保存</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.field-tip { display: block; width: 100%; }
.push-hint { margin: 0; color: var(--el-text-color-secondary); font-size: 12px; }
.settings-clear { margin-right: auto; }
</style>
