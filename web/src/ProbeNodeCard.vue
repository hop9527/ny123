<script setup lang="ts">
import { bytes, type ProbeNode, type ProbeHistoryPoint } from './api'
import ProbeMetric from './ProbeMetric.vue'
import ProbeTrend from './ProbeTrend.vue'
import { decimal, ready, statusText, traffic, uptime } from './probe-display'
import type { ProbeSeries } from './probe-chart'

defineProps<{ node: ProbeNode; points: ProbeHistoryPoint[]; error?: string; now: number }>()
const ioSeries: ProbeSeries[] = [
  { key: 'disk_read', label: '读取', color: 'var(--probe-cpu)' },
  { key: 'disk_write', label: '写入', color: 'var(--probe-io-write)' },
]
function percent(used?: number, total?: number) {
  return total ? Math.max(0, Math.min(100, Number(used || 0) / total * 100)) : 0
}
function io(value = 0) {
  return value >= 1e9 ? decimal(value / 1e9) + ' GB/s' : decimal(value / 1e6) + ' MB/s'
}
function stamp(value?: string | null) {
  return value ? new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false }) : '—'
}
</script>

<template>
  <article class="surface probe-card" :data-node-id="node.id">
    <div class="probe-card-heading"><strong>{{node.name}}</strong><span :class="['probe-status',{online:node.online&&node.enabled}]">{{statusText(node)}}</span></div>
    <p v-if="(node.server_count ?? 1)>1" class="subtle probe-source">资源采样来自服务器 {{node.server_number}} / {{node.server_count}}</p>
    <div class="probe-bars">
     <ProbeMetric :points="points" :error="error" kind="cpu" label="CPU" :value="Number(node.metrics?.cpu_percent||0)" :ready="ready(node,'cpu_ready')"/>
     <ProbeMetric :points="points" :error="error" kind="memory" label="内存" :value="percent(node.metrics?.memory_used,node.metrics?.memory_total)" :ready="ready(node,'memory_ready')" :detail="ready(node,'memory_ready')?bytes(node.metrics?.memory_used||0)+' / '+bytes(node.metrics?.memory_total||0):'等待采样'"/>
     <ProbeMetric :points="points" :error="error" kind="disk" label="硬盘" :value="percent(node.metrics?.disk_used,node.metrics?.disk_total)" :ready="ready(node,'disk_ready')" :detail="ready(node,'disk_ready')?bytes(node.metrics?.disk_used||0)+' / '+bytes(node.metrics?.disk_total||0):'等待采样'"/>
    </div>
    <div class="probe-network" title="节点转发的速率"><div><span>↓ 下载</span><strong>{{ready(node,'forwarded_ready')?decimal(node.metrics?.forwarded_download_mbps):'—'}} <small>Mbps</small></strong></div><div><span>↑ 上传</span><strong>{{ready(node,'forwarded_ready')?decimal(node.metrics?.forwarded_upload_mbps):'—'}} <small>Mbps</small></strong></div></div>
    <div class="probe-traffic" data-testid="probe-traffic">
     <span></span><span>↑ 上传</span><span>↓ 下载</span>
     <span>今日</span><strong>{{traffic(node,node.traffic_today_tx_bytes)}}</strong><strong>{{traffic(node,node.traffic_today_rx_bytes)}}</strong>
     <span>近 30 天</span><strong>{{traffic(node,node.traffic_30d_tx_bytes)}}</strong><strong>{{traffic(node,node.traffic_30d_rx_bytes)}}</strong>
    </div>
    <div class="probe-io"><div class="probe-io-heading"><span>主磁盘 I/O</span><small>{{node.metrics?.disk_device||''}}</small></div><div class="probe-io-legend"><span class="probe-io-read">读 <strong>{{ready(node,'disk_io_ready')?io(node.metrics?.disk_read_bytes_per_second):'—'}}</strong></span><span class="probe-io-write">写 <strong>{{ready(node,'disk_io_ready')?io(node.metrics?.disk_write_bytes_per_second):'—'}}</strong></span></div><ProbeTrend :points="points" :series="ioSeries" label="io" :error="error"/></div>
    <div class="probe-bottom"><div><span>网络连接数</span><strong>{{ready(node,'connections_ready')?Number(node.metrics?.tcp_connections||0)+Number(node.metrics?.udp_sockets||0):'—'}}</strong><small>{{ready(node,'connections_ready')?`TCP ${node.metrics?.tcp_connections||0} · UDP ${node.metrics?.udp_sockets||0}`:'暂无数据'}}</small></div><div><span>服务器负载</span><strong>{{ready(node,'load_ready')?decimal(node.metrics?.load1):'—'}}</strong><small>{{ready(node,'load_ready')?`${decimal(node.metrics?.load1)} / ${decimal(node.metrics?.load5)} / ${decimal(node.metrics?.load15)}`:'暂无数据'}}</small></div></div>
    <dl class="probe-times"><div><dt>已运行</dt><dd>{{uptime(node, now)}}</dd></div><div><dt>最后上报</dt><dd>{{stamp(node.last_report_at)}}</dd></div><div><dt>首次上线</dt><dd>{{stamp(node.first_connected_at)}}</dd></div></dl>
    <div class="probe-timezone">统计与时间：UTC+8</div>
  </article>
</template>
