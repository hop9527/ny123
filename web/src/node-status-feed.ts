// Live data of the node status page. The page pulls the inventory over
// /api/v1/admin/node-status/ws: it sends "pull", the panel answers with the
// same JSON as GET /api/v1/admin/node-status, and the next pull follows one
// interval after the answer. Between answers the panel pushes {"type":
// "metrics",...} with the newest sample of each server, on the pace the page
// asked for, which the page merges in place, so rates and gauges follow the
// servers while the inventory keeps its own slower pace. While the socket is
// unavailable the page polls with GET and reconnects with backoff. Nothing is
// fetched while the tab is hidden.
import { onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { api, type Probe, type StatusNode } from './api'
import { pushIntervalLimits } from './node-status'

export type FeedMode = 'connecting' | 'socket' | 'polling'

const connectTimeout = 8000 // a socket that does not open in time is given up
const answerTimeout = 15000 // a pull without an answer ends the socket
// The panel closes a socket that is silent for 120 s; the page says it is
// still there now and then.
const keepaliveInterval = 50000
// The inventory (servers, states, weights, notes) is read this often; the
// samples themselves arrive pushed at the pace chosen in the settings.
const inventoryInterval = 2000
const maxBackoff = 60000

// metricsFrame is the pushed sample of each server, keyed by server ID.
type MetricsFrame = {
  type: 'metrics'
  at: number
  servers?: Record<string, { metrics?: Probe | null; at?: number }>
}

// useStatusFeed keeps the page live. The panel pushes the newest sample of
// every server on the pace the page asks for, so an operator can slow a large
// deployment down; the inventory itself keeps its own slower pace.
export function useStatusFeed(pushInterval: () => number = () => pushIntervalLimits.fallback) {
  const nodes = shallowRef<StatusNode[]>([])
  const loaded = ref(false)
  const error = ref('')
  const mode = ref<FeedMode>('connecting')
  const updated = ref(0)
  const paused = ref(typeof document !== 'undefined' && document.hidden)

  let socket: WebSocket | undefined
  let open = false, waiting = false, polling = false, disposed = false
  // again: fresh data was asked for while a fetch was in flight, which may
  // have read the database before the change the caller wants to see.
  let again = false
  let failures = 0
  let pullTimer: ReturnType<typeof setTimeout> | undefined
  let answerTimer: ReturnType<typeof setTimeout> | undefined
  let pollTimer: ReturnType<typeof setTimeout> | undefined
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined
  let keepaliveTimer: ReturnType<typeof setInterval> | undefined
  // The frame of each server the page already drew, so a sample is not merged
  // twice and the list is not rebuilt while nothing new arrived.
  const appliedAt = new Map<number, number>()

  // mergeMetrics replaces the samples of the listed servers, keeping every
  // other field of the inventory it already has.
  function mergeMetrics(frame: MetricsFrame) {
    const servers = frame.servers
    if (!servers || !nodes.value.length) return
    let touched = false
    const next = nodes.value.map(node => {
      let changed = false
      const members = node.servers.map(server => {
        const entry = servers[String(server.id)]
        if (!entry || !entry.metrics) return server
        const at = entry.at ?? 0
        if (appliedAt.get(server.id) === at) return server
        appliedAt.set(server.id, at)
        changed = touched = true
        return { ...server, metrics: entry.metrics, probe_received_at: at ? new Date(at).toISOString() : server.probe_received_at }
      })
      return changed ? { ...node, servers: members } : node
    })
    if (touched) {
      nodes.value = next
      updated.value = frame.at || Date.now()
    }
  }

  function accept(data: unknown) {
    if (Array.isArray(data)) {
      nodes.value = data as StatusNode[]
      appliedAt.clear()
      loaded.value = true
      error.value = ''
      updated.value = Date.now()
    } else if (data && typeof data === 'object' && (data as MetricsFrame).type === 'metrics') {
      mergeMetrics(data as MetricsFrame)
    } else if (data && typeof data === 'object' && typeof (data as { error?: unknown }).error === 'string') {
      error.value = (data as { error: string }).error
    }
  }

  function connect() {
    if (disposed || socket || document.hidden) return
    clearTimeout(reconnectTimer)
    const scheme = location.protocol === 'https:' ? 'wss:' : 'ws:'
    let ws: WebSocket
    try {
      ws = new WebSocket(`${scheme}//${location.host}/api/v1/admin/node-status/ws`)
    } catch {
      mode.value = 'polling'
      if (!polling && pollTimer === undefined) void poll()
      return
    }
    socket = ws
    const giveUp = setTimeout(() => ws.close(), connectTimeout)
    ws.onopen = () => {
      clearTimeout(giveUp)
      if (socket !== ws) return
      open = true
      mode.value = 'socket'
      clearTimeout(pollTimer)
      pollTimer = undefined
      clearInterval(keepaliveTimer)
      keepaliveTimer = setInterval(() => { if (open && socket === ws && !document.hidden) ws.send('ping') }, keepaliveInterval)
      sendPushInterval()
      pull()
    }
    ws.onmessage = event => {
      if (socket !== ws || typeof event.data !== 'string') return
      let data: unknown
      try { data = JSON.parse(event.data) } catch { return }
      // A pushed sample answers nothing: the pull in flight is still waiting.
      const pushed = !!data && typeof data === 'object' && (data as MetricsFrame).type === 'metrics'
      if (!pushed) {
        waiting = false
        // Only a socket that answers counts as working: one that a proxy
        // accepts and drops keeps backing off.
        failures = 0
        clearTimeout(answerTimer)
      }
      accept(data)
      if (pushed) return
      if (again) {
        again = false
        pull()
      } else schedulePull()
    }
    ws.onclose = () => {
      clearTimeout(giveUp)
      if (socket !== ws) return
      socket = undefined
      // A pending refresh is kept: the poll in flight or about to start
      // answers it.
      open = waiting = false
      clearTimeout(pullTimer)
      clearTimeout(answerTimer)
      clearInterval(keepaliveTimer)
      if (disposed) return
      mode.value = 'polling'
      if (!polling && pollTimer === undefined) void poll()
      if (!document.hidden) {
        const backoff = Math.min(maxBackoff, 1000 * 2 ** Math.min(failures, 6))
        failures++
        reconnectTimer = setTimeout(connect, backoff * (0.8 + Math.random() * 0.4))
      }
    }
  }

  // sendPushInterval tells the panel how often to push samples. A socket that
  // has not opened yet is served when it does.
  function sendPushInterval() {
    if (!open || !socket) return
    const ms = Math.round(pushInterval())
    socket.send(`interval:${ms > 0 ? ms : pushIntervalLimits.fallback}`)
  }

  function pull() {
    clearTimeout(pullTimer)
    if (!open || waiting || document.hidden || !socket) return
    waiting = true
    // This pull answers a refresh asked for until now.
    again = false
    socket.send('pull')
    const current = socket
    answerTimer = setTimeout(() => current.close(), answerTimeout)
  }

  function schedulePull() {
    clearTimeout(pullTimer)
    if (open && !document.hidden) pullTimer = setTimeout(pull, inventoryInterval)
  }

  async function poll() {
    clearTimeout(pollTimer)
    pollTimer = undefined
    if (open || polling || disposed || document.hidden) return
    polling = true
    again = false
    try {
      accept(await api<StatusNode[]>('admin/node-status'))
    } catch (e) {
      error.value = (e as Error).message
    } finally {
      polling = false
      // A refresh asked for while the socket pull is waiting is that pull's.
      if (!open && !disposed && !document.hidden) {
        pollTimer = setTimeout(poll, again ? 0 : inventoryInterval)
        again = false
      }
    }
  }

  // refresh asks for fresh data now, or right after the fetch in flight.
  function refresh() {
    if (open) {
      if (waiting) again = true
      else pull()
    } else if (polling) again = true
    else void poll()
  }

  function visibility() {
    paused.value = document.hidden
    if (document.hidden) {
      clearTimeout(pullTimer)
      clearTimeout(pollTimer)
      pollTimer = undefined
      return
    }
    if (open) {
      pull()
      return
    }
    failures = 0
    connect()
    if (!polling) void poll()
  }

  function focusChanged() {
    if (document.hidden) return
    if (open) {
      if (!waiting) schedulePull()
    } else if (!polling) {
      clearTimeout(pollTimer)
      pollTimer = setTimeout(poll, inventoryInterval)
    }
  }

  onMounted(() => {
    document.addEventListener('visibilitychange', visibility)
    window.addEventListener('focus', focusChanged)
    window.addEventListener('blur', focusChanged)
    // A new pace applies to the socket already open.
    watch(pushInterval, sendPushInterval)
    if (document.hidden) return
    connect()
  })
  onBeforeUnmount(() => {
    disposed = true
    document.removeEventListener('visibilitychange', visibility)
    window.removeEventListener('focus', focusChanged)
    window.removeEventListener('blur', focusChanged)
    for (const timer of [pullTimer, answerTimer, pollTimer, reconnectTimer]) clearTimeout(timer)
    clearInterval(keepaliveTimer)
    socket?.close()
    socket = undefined
  })
  return { nodes, loaded, error, mode, updated, paused, refresh }
}
