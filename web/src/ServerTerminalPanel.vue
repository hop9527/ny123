<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { api } from './api'

// A root shell on one server, carried by the panel between this page and
// the server's Agent. Binary messages are terminal bytes; text messages are
// JSON control events (see internal/control/terminal_hub.go).
type TerminalSession = { session_id: string; token: string; node_name: string; server_name: string; hostname?: string; address?: string }
type Event = { type?: string; message?: string }

const props = defineProps<{ nodeId: number; serverId: number; embedded?: boolean }>()
const emit = defineEmits<{ serverName: [name: string] }>()
const host = ref<HTMLElement>()
const state = ref<'connecting' | 'connected' | 'closed'>('connecting')
const reason = ref('')
const session = ref<TerminalSession>()
const stateText = computed(() => ({ connecting: '连接中', connected: '已连接', closed: '已断开' })[state.value])
const meta = computed(() => [session.value?.node_name, session.value?.address, session.value?.hostname].filter(Boolean).join(' · '))

let term: Terminal | undefined
let fit: FitAddon | undefined
let socket: WebSocket | undefined
let pinger: ReturnType<typeof setInterval> | undefined
let observer: ResizeObserver | undefined
let frame = 0
let attempt = 0
const encoder = new TextEncoder()

function send(data: string | Uint8Array) {
  if (socket?.readyState === WebSocket.OPEN) socket.send(data)
}
function sendSize() {
  if (term) send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }))
}
function input(bytes: Uint8Array) {
  if (state.value === 'connected') send(bytes)
}
function disconnect() {
  attempt++
  clearInterval(pinger)
  const ws = socket
  socket = undefined
  if (ws && ws.readyState < WebSocket.CLOSING) ws.close()
}
function closed(message: string) {
  state.value = 'closed'
  if (!reason.value) reason.value = message
}

async function connect() {
  disconnect()
  const current = attempt
  state.value = 'connecting'
  reason.value = ''
  term?.reset()
  let opened: TerminalSession
  try {
    opened = await api<TerminalSession>(`admin/nodes/${props.nodeId}/servers/${props.serverId}/terminal`, 'POST', {})
  } catch (e) {
    if (current === attempt) closed((e as Error).message)
    return
  }
  if (current !== attempt) return
  session.value = opened
  emit('serverName', opened.server_name)
  const scheme = location.protocol === 'https:' ? 'wss:' : 'ws:'
  const ws = new WebSocket(`${scheme}//${location.host}/api/v1/admin/terminal/${opened.session_id}/ws?token=${encodeURIComponent(opened.token)}`)
  ws.binaryType = 'arraybuffer'
  socket = ws
  let reached = false
  ws.onopen = () => {
    if (socket !== ws) return
    reached = true
    sendSize()
    // The panel drops connections it has not heard from in a few minutes.
    pinger = setInterval(() => send('{"type":"ping"}'), 25000)
  }
  ws.onmessage = message => {
    if (socket !== ws) return
    if (typeof message.data !== 'string') {
      term?.write(new Uint8Array(message.data as ArrayBuffer))
      return
    }
    let event: Event
    try { event = JSON.parse(message.data) } catch { return }
    if (event.type === 'ready') {
      state.value = 'connected'
      fit?.fit()
      sendSize()
      term?.focus()
    } else if (event.type === 'exit' || event.type === 'error') {
      reason.value = event.message || (event.type === 'exit' ? '会话已结束' : '连接出错')
    }
  }
  ws.onclose = () => {
    if (socket !== ws) return
    socket = undefined
    clearInterval(pinger)
    closed(reached ? '连接已断开' : '无法连接终端：请确认反向代理已放行 WebSocket')
  }
}

onMounted(() => {
  if (!host.value) return
  term = new Terminal({
    cursorBlink: true,
    fontSize: 14,
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, "Liberation Mono", "Noto Sans Mono CJK SC", monospace',
    scrollback: 5000,
    theme: { background: '#0b1322', foreground: '#dce7f7', cursor: '#78afff', selectionBackground: '#2c4262' },
  })
  fit = new FitAddon()
  term.loadAddon(fit)
  term.open(host.value)
  fit.fit()
  term.onData(data => input(encoder.encode(data)))
  // Some mouse reports are bytes that are not UTF-8.
  term.onBinary(data => input(Uint8Array.from(data, c => c.charCodeAt(0) & 255)))
  term.onResize(sendSize)
  observer = new ResizeObserver(() => {
    cancelAnimationFrame(frame)
    frame = requestAnimationFrame(() => fit?.fit())
  })
  observer.observe(host.value)
  void connect()
})
onBeforeUnmount(() => {
  disconnect()
  observer?.disconnect()
  cancelAnimationFrame(frame)
  term?.dispose()
})
</script>
<template>
  <div class="terminal-page" :class="{ 'terminal-embedded': embedded }">
    <header class="terminal-bar">
      <div v-if="!embedded || meta" class="terminal-name">
        <strong v-if="!embedded">{{ session?.server_name || '服务器终端' }}</strong>
        <span v-if="meta" class="terminal-meta">{{ meta }}</span>
      </div>
      <div class="terminal-state" :class="state" role="status" aria-live="polite">
        <span class="terminal-dot" aria-hidden="true"></span>{{ stateText }}<span v-if="state === 'closed' && reason" class="terminal-reason">：{{ reason }}</span>
      </div>
      <el-button v-if="state === 'closed'" type="primary" size="small" @click="connect">重新连接</el-button>
    </header>
    <div ref="host" class="terminal-host" aria-label="服务器终端" @keydown.esc.stop></div>
  </div>
</template>
<style scoped>
.terminal-page { display: flex; flex-direction: column; background: #0b1322; color: #dce7f7; }
.terminal-page:not(.terminal-embedded) { position: fixed; inset: 0; }
.terminal-embedded { height: 100%; min-width: 0; overflow: hidden; }
.terminal-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 16px; padding: 8px 14px; border-bottom: 1px solid #253650; background: #111c2e; }
.terminal-name { display: flex; align-items: baseline; gap: 10px; min-width: 0; flex: 1 1 auto; }
.terminal-name strong { font-size: 15px; white-space: nowrap; }
.terminal-meta { color: #8ea6c8; font-size: 13px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.terminal-state { display: flex; align-items: center; gap: 6px; font-size: 13px; color: #8ea6c8; min-width: 0; }
.terminal-dot { width: 8px; height: 8px; border-radius: 50%; background: var(--el-color-warning); flex: none; }
.terminal-state.connected .terminal-dot { background: var(--el-color-success); }
.terminal-state.closed .terminal-dot { background: var(--el-color-danger); }
.terminal-reason { color: var(--el-color-danger); }
.terminal-host { flex: 1; min-height: 0; padding: 6px 4px 4px 10px; }
.terminal-host :deep(.xterm) { height: 100%; }
</style>
