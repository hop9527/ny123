// Live data of the node status page. The panel pushes the whole page over
// /api/v1/admin/node-status/ws: one message holds every server, its state, its
// weight, its notes and its newest performance sample, and it arrives on the
// pace chosen in the page settings. "pull" asks for one immediately, which the
// refresh button uses. While the socket is unavailable the page polls with GET
// on the same pace and reconnects with backoff. Nothing is fetched while the
// tab is hidden.
import { onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { api, type StatusNode } from './api'
import { pushIntervalLimits } from './node-status'

export type FeedMode = 'connecting' | 'socket' | 'polling'

const connectTimeout = 8000 // a socket that does not open in time is given up
// The panel closes a socket that is silent for 120 s; the page says it is
// still there now and then.
const keepaliveInterval = 50000
const maxBackoff = 60000
// A push that never arrives is a broken socket, not a slow one: three paces,
// but at least this long, before the page reconnects.
const minExpectTimeout = 10000

// useStatusFeed keeps the page live. The panel decides nothing on its own: it
// sends the whole page on the pace this page asks for, so a slow setting really
// is slow however often the Agents report.
export function useStatusFeed(pushInterval: () => number = () => pushIntervalLimits.fallback) {
  const nodes = shallowRef<StatusNode[]>([])
  const loaded = ref(false)
  const error = ref('')
  const mode = ref<FeedMode>('connecting')
  const updated = ref(0)
  const paused = ref(typeof document !== 'undefined' && document.hidden)

  let socket: WebSocket | undefined
  let open = false, polling = false, disposed = false
  // again: fresh data was asked for while a fetch was in flight, which may
  // have read the database before the change the caller wants to see.
  let again = false
  let failures = 0
  let pollTimer: ReturnType<typeof setTimeout> | undefined
  let expectTimer: ReturnType<typeof setTimeout> | undefined
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined
  let keepaliveTimer: ReturnType<typeof setInterval> | undefined

  // The pace in milliseconds, clamped the way the panel clamps it.
  function pace() {
    const ms = Math.round(pushInterval())
    return Number.isFinite(ms) ? Math.min(pushIntervalLimits.max, Math.max(pushIntervalLimits.min, ms)) : pushIntervalLimits.fallback
  }

  function accept(data: unknown) {
    if (Array.isArray(data)) {
      nodes.value = data as StatusNode[]
      loaded.value = true
      error.value = ''
      updated.value = Date.now()
    } else if (data && typeof data === 'object' && typeof (data as { error?: unknown }).error === 'string') {
      error.value = (data as { error: string }).error
    }
  }

  // expectAnother re-arms the watchdog: a socket that stops sending is closed
  // so the poll fallback and the reconnect take over.
  function expectAnother(ws: WebSocket) {
    clearTimeout(expectTimer)
    expectTimer = setTimeout(() => ws.close(), Math.max(3 * pace(), minExpectTimeout))
  }

  // sendPace tells the panel how often to send the whole page.
  function sendPace(ws: WebSocket) {
    if (ws.readyState !== WebSocket.OPEN) return
    ws.send(`interval:${pace()}`)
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
      sendPace(ws)
      expectAnother(ws)
      ws.send('pull')
    }
    ws.onmessage = event => {
      if (socket !== ws || typeof event.data !== 'string') return
      let data: unknown
      try { data = JSON.parse(event.data) } catch { return }
      // Only a message that answers counts as working: one that a proxy
      // accepts and drops never answers.
      failures = 0
      expectAnother(ws)
      accept(data)
    }
    ws.onclose = () => {
      clearTimeout(giveUp)
      clearTimeout(expectTimer)
      if (socket !== ws) return
      socket = undefined
      // A pending refresh is kept: the poll in flight or about to start
      // answers it.
      open = false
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
      // A refresh asked for while the socket send is waiting is that send's.
      if (!open && !disposed && !document.hidden) {
        pollTimer = setTimeout(poll, again ? 0 : pace())
        again = false
      }
    }
  }

  // refresh asks for fresh data now, or right after the fetch in flight.
  function refresh() {
    if (open && socket) {
      if (socket.readyState === WebSocket.OPEN) socket.send('pull')
      return
    }
    if (polling) again = true
    else void poll()
  }

  function visibility() {
    paused.value = document.hidden
    if (document.hidden) {
      clearTimeout(pollTimer)
      pollTimer = undefined
      // A hidden tab needs nothing: closing the socket also stops the panel
      // from pushing the whole page at it. The next visit reconnects.
      open = false
      clearInterval(keepaliveTimer)
      const closing = socket
      socket = undefined
      closing?.close()
      mode.value = 'connecting'
      return
    }
    if (open) {
      refresh()
      return
    }
    failures = 0
    connect()
    if (!polling) void poll()
  }

  onMounted(() => {
    document.addEventListener('visibilitychange', visibility)
    // A new pace applies to the socket already open.
    watch(pushInterval, () => { if (socket) sendPace(socket) })
    if (document.hidden) return
    connect()
  })
  onBeforeUnmount(() => {
    disposed = true
    document.removeEventListener('visibilitychange', visibility)
    for (const timer of [pollTimer, expectTimer, reconnectTimer]) clearTimeout(timer)
    clearInterval(keepaliveTimer)
    socket?.close()
    socket = undefined
  })
  return { nodes, loaded, error, mode, updated, paused, refresh }
}
