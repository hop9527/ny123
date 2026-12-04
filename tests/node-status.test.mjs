import test from 'node:test'
import assert from 'node:assert/strict'

// A Storage stand-in: stored keys are own properties, as in browsers.
class MemoryStorage {
  getItem(key) { return Object.hasOwn(this, key) ? this[key] : null }
  setItem(key, value) { this[key] = String(value) }
  removeItem(key) { delete this[key] }
}
const storage = new MemoryStorage()
Object.defineProperty(globalThis, 'localStorage', { value: storage, configurable: true })

const { bandwidthParts, clearPrefs, forwardedBandwidth, forwardedRate, inSavedOrder, loadPrefs, matchingServers, moveItem, pushIntervalLimits, pushIntervalOf, sampleBandwidth, savePrefs, serverSubtitle, serverTitle, shortStamp, snapshotPrefs, terminalHint, uptimeText } = await import('../web/src/node-status.ts')

const server = (id, extra = {}) => ({ id, name: `server-${id}`, hostname: '', enabled: true, online: true, bound: true, terminal: false,
  reported_ipv4: '', reported_ipv6: '', peer_ip: '', boot_time: null, ...extra })
const ids = list => list.map(s => s.id)

test('bandwidth uses decimal bit-rate units independently for each direction', () => {
  const cases = [
    [0, '0.00', 'Mbps'], [0.0005, '500.00', 'bps'], [0.001, '1.00', 'kbps'], [0.25, '250.00', 'kbps'],
    [1, '1.00', 'Mbps'], [8.126, '8.13', 'Mbps'], [999.99, '999.99', 'Mbps'], [1000, '1.00', 'Gbps'],
    [1250, '1.25', 'Gbps'], [1e6, '1.00', 'Tbps'],
  ]
  for (const [rate, value, unit] of cases) assert.deepEqual(bandwidthParts(rate), { value, unit })
  for (const rate of [null, -1, NaN, Infinity]) assert.deepEqual(bandwidthParts(rate), { value: '—', unit: '' })
  const sample = { network_ready: true, tx_mbps: 1250 }
  assert.equal(sampleBandwidth(sample, 'tx_mbps'), '1.25 Gbps')
  assert.equal(sampleBandwidth(sample, 'rx_mbps'), '0.00 Mbps')
  assert.equal(sampleBandwidth({ ...sample, network_ready: false }, 'tx_mbps'), '—')
  assert.equal(sampleBandwidth(null, 'rx_mbps'), '—')
})

test('forwarded rates come from what the server relays, not its network interfaces', () => {
  const sample = { network_ready: true, tx_mbps: 900, rx_mbps: 800, forwarded_ready: true, forwarded_upload_mbps: 1250 }
  assert.equal(forwardedBandwidth(sample, 'upload'), '1.25 Gbps')
  // A valid sample omits a zero rate.
  assert.equal(forwardedBandwidth(sample, 'download'), '0.00 Mbps')
  assert.equal(forwardedRate(sample, 'download'), 0)
  // Older Agents report only interface rates.
  assert.equal(forwardedBandwidth({ ...sample, forwarded_ready: false }, 'upload'), '—')
  assert.equal(forwardedRate({ network_ready: true, tx_mbps: 5 }, 'upload'), null)
  assert.equal(forwardedBandwidth(null, 'download'), '—')
})

test('manual order follows the saved IDs and puts new servers last', () => {
  const list = [server(1), server(2), server(3), server(4)]
  assert.deepEqual(ids(inSavedOrder(list, [])), [1, 2, 3, 4])
  assert.deepEqual(ids(inSavedOrder(list, [3, 99, 1])), [3, 1, 2, 4])
  assert.deepEqual(ids(list), [1, 2, 3, 4], 'the incoming order stays intact')
  assert.deepEqual(moveItem(list, 3, 0), [4, 1, 2, 3])
  assert.deepEqual(moveItem(list, 0, 2), [2, 3, 1, 4])
  assert.deepEqual(moveItem(list, 0, 9), [1, 2, 3, 4])
  assert.deepEqual(moveItem([list[0], list[2]], 1, 0, list), [3, 2, 1, 4], 'filtered-out items keep their positions')
})

test('node names match whole groups and addresses or hostnames match individual members', () => {
  const servers = [
    server(1, { hostname: 'Edge-HK', reported_ipv4: '192.0.2.7', reported_ipv6: '2001:DB8::7' }),
    server(2, { peer_ip: '198.51.100.4' }),
    server(3, { public_address: 'relay.example.test', tunnel_public_host: '203.0.113.1' }),
  ]
  const node = { name: 'HK 出口', servers }
  for (const match of ['', 'hk 出', '出口']) assert.equal(matchingServers(node, match), servers)
  for (const [term, id] of [['edge-hk', 1], ['.0.2.', 1], ['db8::7', 1], ['198.51.', 2],
    ['server-2', 2], ['203.0.', 3], ['relay.example', 3]]) {
    assert.deepEqual(ids(matchingServers(node, term)), [id])
  }
  assert.equal(matchingServers(node, 'unmatched'), undefined)
  assert.deepEqual(matchingServers({ name: 'Empty', servers: [] }, 'emp'), [])
})

test('a saved node order survives inventory changes and is independent of member order', () => {
  clearPrefs()
  const nodes = [{ id: 8 }, { id: 40 }, { id: 15 }]
  const nodeOrder = moveItem(nodes, 2, 0)
  savePrefs({ ...loadPrefs(), nodeOrder, order: { 15: [37, 15] } })
  const saved = loadPrefs()
  assert.deepEqual(saved.order, { 15: [37, 15] })
  assert.deepEqual(ids(inSavedOrder([{ id: 5 }, { id: 40 }, { id: 15 }, { id: 16 }], saved.nodeOrder)), [15, 40, 5, 16])
  storage.setItem('nekopass.status.nodeOrder', '[15, "invalid"]')
  assert.deepEqual(loadPrefs().nodeOrder, [])
  clearPrefs()
})

test('titles follow the chosen priority and fall back to the name', () => {
  const s = server(7, { hostname: 'hk-7', reported_ipv6: '2001:db8::7', peer_ip: '198.51.100.7' })
  assert.equal(serverTitle(s, 'name'), 'server-7')
  assert.equal(serverTitle(s, 'hostname'), 'hk-7')
  assert.equal(serverTitle(s, 'ip'), '2001:db8::7')
  assert.equal(serverTitle(s, 'note', '备用'), '备用')
  assert.equal(serverTitle(s, 'note', ''), 'server-7')
  assert.equal(serverTitle(server(8), 'ip'), 'server-8')
  assert.equal(serverSubtitle(s, 'hk-7'), 'server-7')
  assert.equal(serverSubtitle(s, 'server-7'), 'hk-7')
  assert.equal(serverSubtitle(server(9, { hostname: 'server-9' }), 'server-9'), '')
})

test('a terminal that cannot open says why', () => {
  assert.equal(terminalHint(server(1, { terminal: true })), '')
  assert.equal(terminalHint(server(1, { enabled: false })), '服务器已停用，无法打开终端')
  assert.equal(terminalHint(server(1, { online: false })), '服务器离线，无法打开终端')
  assert.equal(terminalHint(server(1)), '未启用终端：请在服务器上重新运行升级命令')
})

test('times are shown in UTC+8', () => {
  const now = Date.parse('2026-12-02T10:00:00Z') // 18:00 in UTC+8
  assert.equal(shortStamp('2026-12-02T09:58:07Z', now), '17:58:07')
  assert.equal(shortStamp('2026-12-01T16:30:00Z', now), '00:30:00')
  assert.equal(shortStamp('2026-12-01T15:30:00Z', now), '12/01 23:30:00')
  assert.equal(shortStamp(null, now), '—')
  assert.equal(uptimeText(server(1, { boot_time: '2026-11-30T08:30:00Z' }), now), '2 天 1 小时')
  assert.equal(uptimeText(server(1, { boot_time: '2026-12-02T09:15:00Z' }), now), '45 分')
  assert.equal(uptimeText(server(1), now), '—')
})

test('preferences are validated, stored only when changed and cleared completely', () => {
  clearPrefs()
  const defaults = loadPrefs()
  // The panel pushes samples on this pace, three seconds by default.
  assert.deepEqual(defaults, { view: 'cards', node: 0, title: 'name', pushInterval: 3000, nodeOrder: [], order: {}, notes: {} })
  savePrefs(defaults)
  assert.deepEqual(Object.keys(storage), [], 'defaults are not stored')
  savePrefs({ ...defaults, view: 'table', pushInterval: 5000, order: { 10: [3, 1] }, notes: { 22: '备用' } })
  assert.deepEqual(Object.keys(storage).sort(), ['nekopass.status.notes', 'nekopass.status.order', 'nekopass.status.pushInterval', 'nekopass.status.view'])
  assert.deepEqual(loadPrefs(), { ...defaults, view: 'table', pushInterval: 5000, order: { 10: [3, 1] }, notes: { 22: '备用' } })
  // Intervals from the old refresh settings are ignored, not resurrected.
  storage.setItem('nekopass.status.foreground', '1500')
  assert.equal('foreground' in loadPrefs(), false)
  storage.removeItem('nekopass.status.foreground')
  // A pace outside the bounds falls back to the default instead of sticking.
  storage.setItem('nekopass.status.pushInterval', '1')
  assert.equal(loadPrefs().pushInterval, pushIntervalLimits.fallback)
  storage.removeItem('nekopass.status.pushInterval')
  // Edited or stale values fall back to the defaults.
  storage.setItem('nekopass.status.view', 'grid')
  storage.setItem('nekopass.status.node', '-4')
  storage.setItem('nekopass.status.foreground', '10')
  storage.setItem('nekopass.status.background', '1e9')
  storage.setItem('nekopass.status.order', '{"10":[1,"x"],"abc":[1],"12":[5,6]}')
  storage.setItem('nekopass.status.notes', '{"22":"ok","23":"","24":7}')
  storage.setItem('nekopass.status.title', '{')
  const repaired = loadPrefs()
  assert.deepEqual(repaired, { ...defaults, order: { 12: [5, 6] }, notes: { 22: 'ok' } })
  storage.setItem('unrelated', 'kept')
  clearPrefs()
  assert.deepEqual(Object.keys(storage), ['unrelated'])
})

test('the push pace is clamped so the panel is never asked to go faster than it samples', () => {
  assert.equal(pushIntervalLimits.fallback, 3000)
  assert.equal(pushIntervalOf(500), pushIntervalLimits.min)
  assert.equal(pushIntervalOf(pushIntervalLimits.min), pushIntervalLimits.min)
  assert.equal(pushIntervalOf(4500.4), 4500)
  assert.equal(pushIntervalOf(10 * pushIntervalLimits.max), pushIntervalLimits.max)
  assert.equal(pushIntervalOf(NaN), pushIntervalLimits.fallback)
})

test('legacy automatic sort preferences leave saved server order intact', () => {
  clearPrefs()
  storage.setItem('nekopass.status.sort', 'hostname')
  storage.setItem('nekopass.status.desc', '1')
  storage.setItem('nekopass.status.order', '{"10":[24,10]}')
  const saved = loadPrefs()
  assert.equal('sort' in saved || 'desc' in saved, false)
  assert.deepEqual(ids(inSavedOrder([server(10), server(22), server(24)], saved.order[10])), [24, 10, 22])
  clearPrefs()
  assert.equal(storage.getItem('nekopass.status.sort'), null)
  assert.equal(storage.getItem('nekopass.status.desc'), null)
})

test('saving in one tab keeps notes and orders saved in another', () => {
  clearPrefs()
  // Two tabs load the same preferences.
  const a = loadPrefs(), b = loadPrefs()
  let lastA = snapshotPrefs(a), lastB = snapshotPrefs(b)
  // Tab A adds a note and an order.
  a.notes = { 22: '备用线路' }
  a.order = { 10: [3, 1] }
  lastA = savePrefs(a, lastA)
  // Tab B, still holding no notes, changes only the view.
  b.view = 'table'
  lastB = savePrefs(b, lastB)
  assert.deepEqual(loadPrefs().notes, { 22: '备用线路' }, 'note from the other tab kept')
  assert.deepEqual(loadPrefs().order, { 10: [3, 1] }, 'order from the other tab kept')
  assert.equal(loadPrefs().view, 'table')
  // Tab B then adds its own note: both notes are stored.
  b.notes = { 23: '主线路' }
  lastB = savePrefs(b, lastB)
  assert.deepEqual(loadPrefs().notes, { 22: '备用线路', 23: '主线路' })
  // Tab A removes its note: only that one goes.
  a.notes = {}
  savePrefs(a, lastA)
  assert.deepEqual(loadPrefs().notes, { 23: '主线路' })
  clearPrefs()
})
