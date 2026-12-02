<script setup lang="ts">
import { computed } from 'vue'
import { bytes, type StatusNode, type StatusServer } from './api'
import NodeStatusActions from './NodeStatusActions.vue'
import { exitIP, level, num, percentOf, shortStamp, stamp, stateClass, stateText, uptimeText } from './node-status'
import { capacity } from './node-status-units'
import { shortVersion } from './source-version'

const props = defineProps<{ node: StatusNode; server: StatusServer; title: string; subtitle: string; note: string
  manual: boolean; first: boolean; last: boolean; busy: boolean; now: number }>()
const emit = defineEmits<{ weight: []; info: []; upgrade: []; remove: []; move: [delta: number] }>()
const m = computed(() => props.server.metrics)
const meters = computed(() => {
  const p = m.value
  return [
    { label: 'CPU', ready: !!p?.cpu_ready, percent: p?.cpu_percent ?? 0, detail: p?.cpu_ready && props.server.cpu_cores ? `${props.server.cpu_cores} 核` : '' },
    { label: '内存', ready: !!p?.memory_ready, percent: percentOf(p?.memory_used, p?.memory_total), detail: p?.memory_ready ? capacity(p.memory_used, p.memory_total) : '' },
    { label: '磁盘', ready: !!p?.disk_ready, percent: percentOf(p?.disk_used, p?.disk_total), detail: p?.disk_ready ? capacity(p.disk_used, p.disk_total) : '' },
    { label: 'Swap', ready: !!p?.system_ready && !!p.swap_total, percent: percentOf(p?.swap_used, p?.swap_total),
      detail: p?.system_ready ? (p.swap_total ? capacity(p.swap_used, p.swap_total) : '未启用') : '' },
  ]
})
const traffic = (v: number | null) => v == null ? '—' : bytes(v)
</script>

<template>
  <article class="surface status-card" :class="stateClass(server)" :data-server-id="server.id" :aria-label="title">
    <header class="status-card-head">
      <span class="status-dot" :class="stateClass(server)" aria-hidden="true"></span>
      <div class="status-card-title">
        <strong>{{ title }}</strong>
        <small v-if="subtitle">{{ subtitle }}</small>
      </div>
      <span class="status-chip" :class="stateClass(server)">{{ stateText(server) }}</span>
      <span v-if="manual" class="status-move">
        <button type="button" :disabled="first" :aria-label="`上移 ${title}`" @click="emit('move', -1)">↑</button>
        <button type="button" :disabled="last" :aria-label="`下移 ${title}`" @click="emit('move', 1)">↓</button>
      </span>
    </header>
    <p v-if="note && note !== title" class="status-note" title="本地备注">{{ note }}</p>
    <div class="status-meters">
      <div v-for="meter in meters" :key="meter.label" class="status-meter">
        <div><span>{{ meter.label }}</span><strong>{{ meter.ready ? num(meter.percent) + '%' : '—' }}</strong></div>
        <span class="status-bar" :class="level(meter.percent)"><i :style="{ width: (meter.ready ? meter.percent : 0) + '%' }"></i></span>
        <small>{{ meter.detail || ' ' }}</small>
      </div>
    </div>
    <dl class="status-facts">
      <div class="wide"><dt>网速</dt><dd>{{ m?.network_ready ? `↑ ${num(m.tx_mbps)} · ↓ ${num(m.rx_mbps)} Mbps` : '—' }}</dd></div>
      <div class="wide"><dt>今日流量</dt><dd>↑ {{ traffic(server.today_tx_bytes) }} · ↓ {{ traffic(server.today_rx_bytes) }}</dd></div>
      <div><dt>连接</dt><dd>{{ m?.connections_ready ? `TCP ${num(m.tcp_connections)} · UDP ${num(m.udp_sockets)}` : '—' }}</dd></div>
      <div><dt>进程</dt><dd>{{ m?.system_ready ? num(m.process_count) : '—' }}</dd></div>
      <div><dt>负载</dt><dd>{{ m?.load_ready ? [m.load1, m.load5, m.load15].map(v => num(v)).join(' / ') : '—' }}</dd></div>
      <div><dt>开机</dt><dd :title="stamp(server.boot_time)">{{ uptimeText(server, now) }}</dd></div>
      <div><dt>最近在线</dt><dd :title="stamp(server.last_seen)">{{ server.last_seen ? shortStamp(server.last_seen, now) : '尚未上报' }}</dd></div>
      <div><dt>最近同步</dt><dd :title="stamp(server.probe_received_at)">{{ shortStamp(server.probe_received_at, now) }}</dd></div>
      <div class="wide"><dt>出口 IP</dt><dd>{{ exitIP(server) || '—' }}</dd></div>
    </dl>
    <footer class="status-card-foot">
      <small class="status-meta" :title="server.agent_version">{{ [server.arch, server.agent_version ? shortVersion(server.agent_version) : '', server.platform].filter(Boolean).join(' · ') || '尚无系统信息' }}</small>
      <NodeStatusActions :node="node" :server="server" :title="title" :busy="busy" @weight="emit('weight')" @info="emit('info')" @upgrade="emit('upgrade')" @remove="emit('remove')" />
    </footer>
  </article>
</template>

<style scoped>
.status-card { display: flex; flex-direction: column; gap: 14px; padding: 16px 18px; border-radius: 12px; min-width: 0; }
.status-card.offline, .status-card.muted { opacity: .82; }
.status-card-head { display: flex; align-items: center; gap: 10px; min-width: 0; }
.status-card-title { display: grid; min-width: 0; flex: 1; }
.status-card-title strong { font-size: 15px; font-weight: 600; overflow-wrap: anywhere; }
.status-card-title small, .status-note, .status-meta { font-size: 12px; color: var(--muted); overflow-wrap: anywhere; }
.status-note { margin: -6px 0 0; }
.status-dot { width: 8px; height: 8px; flex: 0 0 8px; border-radius: 50%; background: var(--muted); }
.status-dot.online { background: var(--el-color-success); box-shadow: 0 0 0 3px color-mix(in srgb, var(--el-color-success) 18%, transparent); }
.status-dot.offline { background: var(--el-color-danger); }
.status-chip { flex-shrink: 0; font-size: 11px; padding: 3px 9px; border-radius: 20px; color: var(--muted); background: var(--el-fill-color-light); }
.status-chip.online { color: var(--el-color-success); }
.status-chip.offline { color: var(--el-color-danger); }
.status-move { display: inline-flex; gap: 4px; }
.status-move button { width: 26px; height: 26px; border: 1px solid var(--border); border-radius: 6px; background: var(--surface); color: inherit; cursor: pointer; }
.status-move button:disabled { opacity: .4; cursor: default; }
.status-meters { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px 18px; }
.status-meter > div { display: flex; justify-content: space-between; font-size: 12px; margin-bottom: 6px; }
.status-meter > div span, .status-meter small { color: var(--muted); }
.status-meter strong { font-weight: 550; font-variant-numeric: tabular-nums; }
.status-meter small { display: block; margin-top: 4px; font-size: 11px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.status-bar { display: block; height: 5px; border-radius: 3px; background: var(--el-fill-color-light); overflow: hidden; }
.status-bar i { display: block; height: 100%; border-radius: 3px; background: var(--el-color-primary); transition: width .4s; }
.status-bar.warning i { background: var(--el-color-warning); }
.status-bar.danger i { background: var(--el-color-danger); }
.status-facts { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px 18px; margin: 0; padding-top: 12px; border-top: 1px solid var(--border); font-size: 12px; }
.status-facts > div { display: flex; justify-content: space-between; gap: 8px; min-width: 0; }
.status-facts > .wide { grid-column: 1 / -1; }
.status-facts dt { color: var(--muted); white-space: nowrap; }
.status-facts dd { margin: 0; text-align: right; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.status-card-foot { display: grid; gap: 8px; margin-top: auto; padding-top: 12px; border-top: 1px solid var(--border); }
@media (max-width: 600px) {
  .status-card { padding: 14px; }
  .status-facts { grid-template-columns: minmax(0, 1fr); }
}
</style>
