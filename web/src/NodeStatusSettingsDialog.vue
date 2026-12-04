<script setup lang="ts">
import { reactive, watch } from 'vue'
import { ElMessageBox } from 'element-plus'
import { intervalLimits, titleLabels, viewLabels, type StatusPrefs } from './node-status'

// Settings of the status page, all kept in this browser.
type Settings = Pick<StatusPrefs, 'view' | 'foreground' | 'background' | 'title'>
const props = defineProps<{ settings: Settings }>()
const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ save: [Settings]; clear: [] }>()
const form = reactive<Settings>({ ...props.settings })
watch(open, value => { if (value) Object.assign(form, props.settings) }, { immediate: true })

function clamp(value: number | undefined, limits: { min: number; max: number; fallback: number }) {
  return value == null || !Number.isFinite(value) ? limits.fallback : Math.round(Math.min(limits.max, Math.max(limits.min, value)))
}

function save() {
  emit('save', { ...form, foreground: clamp(form.foreground, intervalLimits.foreground), background: clamp(form.background, intervalLimits.background) })
  open.value = false
}

async function clear() {
  try {
    await ElMessageBox.confirm('清除此浏览器保存的视图、筛选、排序、手动顺序、刷新间隔、标题偏好和全部本地备注？', '清除本地偏好',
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
      <el-form-item label="前台刷新间隔（毫秒）">
        <el-input-number v-model="form.foreground" :min="intervalLimits.foreground.min" :max="intervalLimits.foreground.max" :step="500" :precision="0" aria-label="前台刷新间隔（毫秒）" />
        <span class="field-tip">窗口处于焦点时使用。</span>
      </el-form-item>
      <el-form-item label="后台刷新间隔（毫秒）">
        <el-input-number v-model="form.background" :min="intervalLimits.background.min" :max="intervalLimits.background.max" :step="1000" :precision="0" aria-label="后台刷新间隔（毫秒）" />
        <span class="field-tip">页面可见但窗口未聚焦时使用；标签页隐藏时暂停刷新。</span>
      </el-form-item>
      <el-form-item label="节点标题显示优先度">
        <el-radio-group v-model="form.title" aria-label="节点标题显示优先度">
          <el-radio v-for="(label, value) in titleLabels" :key="value" :value="value">{{ label }}</el-radio>
        </el-radio-group>
        <span class="field-tip">所选内容为空时显示服务器名称。</span>
      </el-form-item>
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
.settings-clear { margin-right: auto; }
</style>
