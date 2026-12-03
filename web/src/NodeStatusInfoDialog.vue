<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { api, bytes, type StatusNode, type StatusServer } from './api'
import { copyText } from './clipboard'
import { exitIP, noteLimit, num, sampleBandwidth, stamp, stateText, terminalHint, updateText, uptimeText, type StatusRow } from './node-status'
import { capacity } from './node-status-units'
import { shortVersion } from './source-version'

// Every detail of one server, and its note, which is kept only in this
// browser.
const props = defineProps<{ node?: StatusNode; server?: StatusServer; choices: StatusRow[]; title: string; note: string; now: number }>()
const open = defineModel<boolean>({ required: true })
const emit = defineEmits<{ note: [value: string]; select: [server: StatusServer] }>()
const draft = ref('')
const fetching = ref(false)
const details = ref<HTMLElement>()
watch([open, () => props.server?.id], ([visible]) => { if (visible) draft.value = props.note }, { immediate: true })

async function selectServer(server: StatusServer) {
  emit('select', server)
  await nextTick()
  details.value?.focus({ preventScroll: true })
}

const rows = computed(() => {
  const s = props.server, n = props.node
  if (!s || !n) return []
  const m = s.metrics
  const traffic = (v: number | null) => v == null ? '—' : bytes(v)
  return [
    ['服务器名称', s.name],
    ['主机名', s.hostname || '—'],
    ['所属节点', `${n.name}${s.primary ? '（首台服务器）' : ''}`],
    ['服务器 ID', String(s.id)],
    ['状态', stateText(s)],
    ...(n.tunnel_exit_enabled ? [['转发权重', s.weight === 0 ? '0（不参与隧道转发）' : String(s.weight)]] : []),
    ['上报 IPv4', s.reported_ipv4 || '—'],
    ['上报 IPv6', s.reported_ipv6 || '—'],
    ['控制连接 IP', s.peer_ip || '—'],
    ['配置地址', s.tunnel_public_host || s.public_address || '—'],
    ['节点端版本', s.agent_version ? shortVersion(s.agent_version) : '未知', s.agent_version],
    ['协议版本', s.protocol_version ? String(s.protocol_version) : '—'],
    ['升级状态', updateText(s.update_status) || (s.update_supported ? '可在面板升级' : '需在服务器上运行升级命令')],
    ['网页终端', s.terminal ? '可用' : terminalHint(s)],
    ['系统', s.platform || '—'],
    ['内核', s.kernel || '—'],
    ['架构', s.arch || '—'],
    ['CPU', s.cpu_cores ? `${s.cpu_cores} 核${m?.cpu_ready ? ` · 使用 ${num(m.cpu_percent)}%` : ''}` : '—'],
    ['负载', m?.load_ready ? [m.load1, m.load5, m.load15].map(v => num(v)).join(' / ') : '—'],
    ['内存', m?.memory_ready ? capacity(m.memory_used, m.memory_total) : '—'],
    ['Swap', m?.system_ready ? (m.swap_total ? capacity(m.swap_used, m.swap_total) : '未启用') : '—'],
    ['磁盘', m?.disk_ready ? capacity(m.disk_used, m.disk_total) : '—'],
    ['进程数', m?.system_ready ? num(m.process_count) : '—'],
    ['网络连接', m?.connections_ready ? `TCP ${num(m.tcp_connections)} · UDP ${num(m.udp_sockets)}` : '—'],
    ['网速', m?.network_ready ? `↑ ${sampleBandwidth(m, 'tx_mbps')} · ↓ ${sampleBandwidth(m, 'rx_mbps')}` : '—'],
    ['今日流量（UTC+8）', `↑ ${traffic(s.today_tx_bytes)} · ↓ ${traffic(s.today_rx_bytes)}`],
    ['开机时间', stamp(s.boot_time)],
    ['开机时长', uptimeText(s, props.now)],
    ['最近在线', s.last_seen ? stamp(s.last_seen) : '尚未上报'],
    ['最近同步', stamp(s.probe_received_at)],
  ] as [string, string, string?][]
})

function saveNote() {
  const value = draft.value.trim()
  emit('note', value)
  open.value = false
  ElMessage.success(value ? '备注已保存在此浏览器' : '备注已清除')
}

async function copyUpgradeCommand() {
  const s = props.server
  if (!s || fetching.value) return
  fetching.value = true
  try {
    const data = await api<{ command: string }>(`admin/nodes/${s.id}/upgrade-command`)
    await copyText(data.command)
    ElMessage.success('升级命令已复制，请在服务器上以 root 运行')
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    fetching.value = false
  }
}
</script>

<template>
  <el-dialog v-model="open" :title="server ? `服务器信息 · ${title}` : `选择服务器 · ${node?.name || ''}`" width="min(640px, 94vw)" top="6vh" append-to-body>
    <div v-if="!server" class="server-picker">
      <button v-for="choice in choices" :key="choice.server.id" type="button"
        :aria-label="`${choice.title}，服务器 ID ${choice.server.id}`" @click="selectServer(choice.server)">
        <span>{{ choice.title }}</span><small>#{{ choice.server.id }} {{ exitIP(choice.server) }}</small>
      </button>
      <el-empty v-if="!choices.length" description="此节点尚无服务器" />
    </div>
    <dl v-else ref="details" class="server-info" tabindex="-1">
      <div v-for="[label, value, full] in rows" :key="label"><dt>{{ label }}</dt><dd :title="full">{{ value }}</dd></div>
    </dl>
    <el-form v-if="server" label-position="top" class="server-note" @submit.prevent="saveNote">
      <el-form-item label="本地备注">
        <el-input v-model="draft" type="textarea" :rows="2" :maxlength="noteLimit" show-word-limit placeholder="仅保存在此浏览器，不会上传到面板" aria-label="本地备注" />
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button v-if="server?.bound" :loading="fetching" @click="copyUpgradeCommand">复制升级命令</el-button>
      <el-button @click="open = false">关闭</el-button>
      <el-button v-if="server" type="primary" @click="saveNote">保存备注</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.server-picker { display: grid; gap: 6px; max-height: 55vh; overflow-y: auto; padding: 2px; }
.server-picker button {
  display: grid; gap: 3px; min-height: 44px; padding: 7px 12px; text-align: start; overflow-wrap: anywhere;
  border: 1px solid var(--el-border-color); border-radius: 6px; color: inherit; background: var(--el-bg-color); cursor: pointer;
}
.server-picker button:is(:hover, :focus-visible) { color: var(--el-color-primary); border-color: var(--el-color-primary); }
.server-picker small { color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; }
.server-info { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0 24px; margin: 0 0 16px; font-size: 13px; }
.server-info > div { display: flex; justify-content: space-between; gap: 12px; padding: 7px 0; border-bottom: 1px solid var(--border); min-width: 0; }
.server-info dt { color: var(--muted); white-space: nowrap; }
.server-info dd { margin: 0; text-align: right; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
@media (max-width: 600px) { .server-info { grid-template-columns: minmax(0, 1fr); } }
</style>
