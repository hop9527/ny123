<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { api } from './api'
import { copyText } from './clipboard'

// warning: why no command can be shown (the token was still created or reset).
type JoinCommand = { command: string; node_id: number; existing_node: boolean; warning?: string }

const props = defineProps<{ nodeId: number; exit: boolean }>()
const answer = ref<JoinCommand>(), error = ref(''), loading = ref(true), resetting = ref(false)
const connectHost = ref('')

// The installer accepts a domain name or an IP address (IPv6 with or
// without brackets) for --connect-host.
const hostPattern = /^(\[?[0-9A-Fa-f:.]+\]?|[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\.?)$/
const host = computed(() => connectHost.value.trim())
const hostInvalid = computed(() => host.value !== '' && (host.value.length > 253 || !hostPattern.test(host.value)))
const shellQuote = (value: string) => `'${value.replaceAll("'", `'"'"'`)}'`
const command = computed(() => {
  if (!answer.value) return ''
  return host.value && !hostInvalid.value ? `${answer.value.command} --connect-host ${shellQuote(host.value)}` : answer.value.command
})

async function load(reset = false) {
  try {
    answer.value = await api<JoinCommand>(`admin/nodes/${props.nodeId}/${reset ? 'join-token/reset' : 'install-command'}`, 'POST', {})
    error.value = ''
  } catch (e) {
    if (!reset) error.value = (e as Error).message
    else throw e
  } finally {
    loading.value = false
  }
}
onMounted(() => load())

async function copy() {
  if (hostInvalid.value) { ElMessage.warning('连接地址须为域名或 IP'); return }
  try { await copyText(command.value); ElMessage.success('对接命令已复制') }
  catch { ElMessage.warning('复制失败，请手动选择复制') }
}

async function reset() {
  try {
    await ElMessageBox.confirm('重置后，之前复制的对接命令不能再加入服务器；已加入的服务器使用各自的凭据，保持连接，不受影响。', '重置对接命令', { type: 'warning', confirmButtonText: '重置', cancelButtonText: '取消' })
  } catch { return }
  resetting.value = true
  try {
    await load(true)
    error.value = ''
    ElMessage.success(answer.value?.warning ? '对接命令已重置；旧命令已失效' : '对接命令已重置，请复制新命令')
  }
  catch (e) { ElMessage.error((e as Error).message) }
  finally { resetting.value = false }
}
</script>

<template>
  <section class="join-command" aria-label="对接命令">
    <div class="join-command-head">
      <strong>对接命令</strong>
      <!-- A reset revokes a leaked command even while no new command can be shown. -->
      <el-button v-if="!loading" link type="danger" :loading="resetting" @click="reset">重置对接命令</el-button>
    </div>
    <p class="field-tip">在服务器上以 root 运行此命令，服务器会自动加入本节点；重新运行可升级。</p>
    <el-skeleton v-if="loading" :rows="2" animated />
    <el-alert v-else-if="error || answer?.warning" type="warning" :closable="false" show-icon :title="error || answer?.warning">
      <RouterLink class="text-link" to="/admin/settings">前往系统设置</RouterLink>
    </el-alert>
    <template v-else-if="answer">
      <label v-if="exit" class="join-connect-host">
        <span>连接地址 (--connect-host)</span>
        <el-input v-model="connectHost" maxlength="253" clearable placeholder="可选：入口节点连接这台服务器所用的域名或 IP" aria-label="连接地址 (--connect-host)" />
      </label>
      <p v-if="hostInvalid" class="field-tip danger">连接地址须为域名或 IP，不含协议和端口。</p>
      <el-input :model-value="command" type="textarea" :autosize="{ minRows: 2, maxRows: 5 }" readonly class="install-command" aria-label="对接命令内容" />
      <div class="join-command-actions">
        <span class="field-tip">{{ answer.existing_node ? '新服务器运行后作为附加服务器加入本节点。' : '首台服务器尚未接入：第一台运行此命令的服务器将成为首台服务器。' }}</span>
        <el-button type="primary" :disabled="hostInvalid" @click="copy">复制命令</el-button>
      </div>
      <p class="field-tip">已用单独密钥安装的服务器请用「更新」升级，不要改用此命令重装，否则会作为新服务器加入。</p>
    </template>
  </section>
</template>

<style scoped>
.join-command{border:1px solid var(--border);border-radius:12px;padding:14px 16px;margin-bottom:16px}
.join-command-head,.join-command-actions{display:flex;align-items:center;justify-content:space-between;gap:12px}
.join-command-head + .field-tip{margin:4px 0 12px}
.join-connect-host{display:flex;flex-direction:column;gap:6px;margin-bottom:10px;font-size:13px}
.join-command-actions{margin-top:10px;flex-wrap:wrap}
.join-command-actions .field-tip{margin:0;flex:1;min-width:200px}
</style>
