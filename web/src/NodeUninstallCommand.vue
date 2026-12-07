<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { api } from './api'
import { copyText } from './clipboard'

// The panel answers the command; {command} already carries --service-name when
// a named instance is selected.
type UninstallCommand = { command: string; service: string; node_id: number }

const props = defineProps<{ nodeId: number }>()

// Collapsed by default: uninstalling is destructive and should not be a
// button an administrator hits while looking for the connect command.
const open = ref(false)
const instance = ref('')
const answer = ref<UninstallCommand>()
const error = ref('')
const loading = ref(false)

// Mirrors the server rule: the default service or one named suffix.
const servicePattern = /^nekopass-agent(-[a-z0-9]{1,16})?$/
const service = computed(() => instance.value.trim())
const invalid = computed(() => service.value !== '' && !servicePattern.test(service.value))

let reloadTimer: number | undefined

async function load() {
  if (invalid.value) return
  loading.value = true
  try {
    const query = service.value && service.value !== 'nekopass-agent' ? `?service=${encodeURIComponent(service.value)}` : ''
    answer.value = await api<UninstallCommand>(`admin/nodes/${props.nodeId}/uninstall-command${query}`)
    error.value = ''
  } catch (e) {
    answer.value = undefined
    error.value = (e as Error).message
  } finally {
    loading.value = false
  }
}

// Typing a service name re-asks the panel, so the shown command always matches
// the instance the administrator selected.
watch(service, () => {
  window.clearTimeout(reloadTimer)
  if (invalid.value) return
  reloadTimer = window.setTimeout(load, 250)
})
watch(open, (shown) => { if (shown && !answer.value && !loading.value) load() })
onBeforeUnmount(() => window.clearTimeout(reloadTimer))

async function copy() {
  if (!answer.value || invalid.value) return
  try {
    await copyText(answer.value.command)
    ElMessage.success('卸载命令已复制')
  } catch {
    ElMessage.warning('复制失败，请手动选择复制')
  }
}
</script>

<template>
  <section class="uninstall-command" aria-label="卸载命令">
    <div class="uninstall-head">
      <div class="uninstall-title">
        <strong>卸载命令</strong>
        <small class="subtle">在服务器上彻底卸载节点程序</small>
      </div>
      <el-button link type="danger" :aria-expanded="open" @click="open = !open">{{ open ? '收起' : '显示卸载命令' }}</el-button>
    </div>
    <template v-if="open">
      <el-alert class="uninstall-warning" type="warning" :closable="false" show-icon
        title="卸载会停止并删除节点服务、程序、配置和本地状态，无法撤销；该服务器将不能继续转发。" />
      <label class="uninstall-instance">
        <span>服务实例名</span>
        <el-input v-model="instance" maxlength="34" clearable placeholder="nekopass-agent" aria-label="服务实例名" />
      </label>
      <p v-if="invalid" class="field-tip danger">实例名须为 nekopass-agent，或 nekopass-agent 加连字符和小写字母/数字后缀。</p>
      <el-skeleton v-else-if="loading" :rows="2" animated />
      <el-alert v-else-if="error" :title="error" type="error" :closable="false" show-icon>
        <RouterLink class="text-link" to="/admin/settings">前往系统设置</RouterLink>
      </el-alert>
      <template v-else-if="answer">
        <el-input :model-value="answer.command" type="textarea" :autosize="{ minRows: 2, maxRows: 5 }" readonly
          class="install-command" aria-label="卸载命令内容" />
        <div class="uninstall-actions">
          <span class="field-tip">在服务器上以 root 执行，可重复执行。</span>
          <el-button type="danger" plain @click="copy">复制命令</el-button>
        </div>
        <p class="field-tip">
          卸载后面板中的服务器会显示离线，需在列表中删除该记录；同一节点的其他服务器不受影响。
          以自定义服务名安装的实例请填写后缀，否则只卸载默认实例。
        </p>
      </template>
    </template>
  </section>
</template>

<style scoped>
.uninstall-command{border:1px solid var(--border);border-radius:12px;padding:10px 16px;margin-bottom:16px}
.uninstall-head{display:flex;align-items:center;justify-content:space-between;gap:12px}
.uninstall-title{display:flex;align-items:baseline;gap:8px;flex-wrap:wrap}
.uninstall-warning{margin:10px 0 12px}
.uninstall-instance{display:flex;flex-direction:column;gap:6px;margin-bottom:10px;font-size:13px}
.uninstall-actions{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:10px;flex-wrap:wrap}
.uninstall-actions .field-tip{margin:0;flex:1;min-width:200px}
</style>
