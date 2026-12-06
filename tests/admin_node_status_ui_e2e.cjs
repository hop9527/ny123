// Build web first. This browser test uses only in-memory API responses and a
// mocked WebSockets for status and terminal sessions.
const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require('playwright');

const dist = path.resolve(__dirname, '../web/dist');
const base = 'http://status.example.test';
// The policy the panel sends with every page (internal/control/server.go).
const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws://status.example.test; frame-ancestors 'none'";
const oldVersion = 'c'.repeat(40), panelVersion = 'd'.repeat(40);
const now = Date.now(), iso = ms => new Date(ms).toISOString();
const metrics = () => ({sampled_at: Math.floor(now / 1000), cpu_ready: true, cpu_percent: 12.5, memory_ready: true, memory_total: 8e9, memory_used: 2e9,
  disk_ready: true, disk_total: 100e9, disk_used: 40e9, network_ready: true, rx_mbps: 91.5, tx_mbps: 92.5,
  forwarded_ready: true, forwarded_download_mbps: 1.5, forwarded_upload_mbps: 2.5, connections_ready: true, tcp_connections: 10,
  udp_sockets: 3, load_ready: true, load1: 0.5, load5: 0.4, load15: 0.3, uptime_ready: true, uptime_seconds: 3600, system_ready: true, process_count: 99,
  swap_total: 2e9, swap_used: 1e9, arch: 'amd64', platform: 'Debian GNU/Linux 12 (bookworm)', kernel: '6.1.0-27-amd64', cpu_cores: 4});
const server = (id, name, extra = {}) => ({id, name, primary: false, enabled: true, online: true, bound: true, weight: 1, hostname: name,
  agent_version: oldVersion, protocol_version: 42, update_supported: true, update_status: null, terminal_supported: true, terminal: false,
  deletable: false, arch: 'amd64', platform: 'Debian GNU/Linux 12 (bookworm)', kernel: '6.1.0-27-amd64', cpu_cores: 4, cpu_model: 'AMD EPYC 7R13',
  public_address: '', tunnel_public_host: '', last_seen: iso(now), probe_received_at: iso(now), boot_time: iso(now - 3 * 86400e3),
  today_tx_bytes: 5 << 20, today_rx_bytes: 9 << 20, metrics: metrics(), ...extra});
const offline = {online: false, metrics: null, boot_time: null};
function inventory() {
  return [
    {id: 10, name: '香港出口', enabled: true, ingress_enabled: false, tunnel_exit_enabled: true, servers: [
      server(10, 'hk-edge-1', {primary: true, weight: 2, terminal: true, country_code: 'HK', reported_ipv4: '203.0.113.10', boot_time: iso(now - 9 * 86400e3),
        metrics: {...metrics(), cpu_percent: 80, memory_total: 100e9, memory_used: 90e9, disk_used: 91e9}}),
      server(22, 'hk-edge-2', {weight: 4, terminal_supported: false, reported_ipv4: '203.0.113.2', reported_ipv6: '2001:db8::2', boot_time: iso(now - 86400e3),
        metrics: {...metrics(), disk_ready: false}}),
      server(23, 'hk-edge-3', {...offline, weight: 0, deletable: true, reported_ipv6: '2001:db8::1', last_seen: iso(now - 600e3)}),
      server(24, 'hk-edge-4', {...offline, enabled: false, deletable: true}),
    ]},
    {id: 12, name: '东京入口', enabled: true, ingress_enabled: true, tunnel_exit_enabled: false, servers: [
      server(12, '东京 1', {...offline, primary: true, bound: false, hostname: '', last_seen: null, probe_received_at: null, agent_version: '',
        protocol_version: 0, update_supported: false, terminal_supported: false, arch: '', platform: '', kernel: '', cpu_cores: 0}),
      server(30, 'tokyo-2', {agent_version: 'v1.8.0', protocol_version: 41, update_supported: false, terminal_supported: false, country_code: 'JP', peer_ip: '198.51.100.30',
        metrics: {...metrics(), tx_mbps: 1250, rx_mbps: 0.25, cpu_percent: 80.1, memory_used: 0, disk_total: 0, disk_used: 0}}),
    ]},
  ];
}

async function until(check, message, timeout = 8000) {
  const deadline = Date.now() + timeout;
  for (;;) {
    const value = await check();
    if (value) return value;
    if (Date.now() > deadline) throw new Error('timed out: ' + message);
    await new Promise(resolve => setTimeout(resolve, 50));
  }
}

// mockPanel serves the built app and an in-memory panel API. With socket
// false the status WebSocket closes at once, so the page has to poll.
async function mockPanel(context, {socket = true} = {}) {
  const state = {nodes: inventory(), writes: [], gets: 0, pulls: 0, sockets: 0, terminals: []};
  const find = (node, id) => state.nodes.find(n => n.id === node)?.servers.find(s => s.id === id);
  await context.route(base + '/**', async route => {
    const request = route.request(), url = new URL(request.url()), method = request.method();
    if (url.pathname.startsWith('/api/v1/')) {
      const api = url.pathname.slice('/api/v1/'.length);
      let m;
      if (api === 'admin/node-status') {
        state.gets++;
        return route.fulfill({json: state.nodes});
      }
      if ((m = api.match(/^admin\/nodes\/(\d+)\/servers\/(\d+)\/terminal$/)) && method === 'POST') {
        const node = state.nodes.find(n => n.id === +m[1]), server = find(+m[1], +m[2]);
        assert.ok(server?.terminal, 'terminal opened for an unavailable server');
        const id = String(state.terminals.length + 1).padStart(32,'0');
        state.terminals.push({id, node: node.id, server: server.id, closed: false, input: []});
        return route.fulfill({json: {session_id: id, token: 'fixture-' + id, node_name: node.name,
          server_name: server.name, hostname: server.hostname, address: server.reported_ipv4}});
      }
      if ((m = api.match(/^admin\/nodes\/(\d+)\/servers\/(\d+)\/weight$/)) && method === 'PUT') {
        const body = request.postDataJSON(), node = state.nodes.find(n => n.id === +m[1]), target = find(+m[1], +m[2]);
        state.writes.push([method, api, body]);
        // As the panel does: an exit node keeps an enabled server with weight > 0.
        if (body.weight === 0 && !node.servers.some(s => s !== target && s.enabled && s.weight > 0)) {
          return route.fulfill({status: 409, json: {error: '出口节点至少需要一台权重大于 0 的启用服务器'}});
        }
        target.weight = body.weight;
        return route.fulfill({json: {id: target.id}});
      }
      if ((m = api.match(/^admin\/nodes\/(\d+)\/servers\/(\d+)$/)) && method === 'DELETE') {
        state.writes.push([method, api]);
        const node = state.nodes.find(n => n.id === +m[1]);
        node.servers = node.servers.filter(s => s.id !== +m[2]);
        return route.fulfill({json: {ok: true}});
      }
      if ((m = api.match(/^admin\/nodes\/(\d+)\/update$/)) && method === 'POST') {
        const body = request.postDataJSON();
        state.writes.push([method, api, body]);
        for (const n of state.nodes) for (const s of n.servers) if (s.id === +m[1]) s.update_status = {generation: 1, version: body.version, state: 'queued', error: ''};
        return route.fulfill({json: {generation: 1, version: body.version, state: 'queued'}});
      }
      if ((m = api.match(/^admin\/nodes\/(\d+)\/upgrade-command$/))) {
        return route.fulfill({json: {command: `sudo bash nekopass-install-agent.sh --upgrade-existing # ${m[1]}`, version: 'latest'}});
      }
      const responses = {
        me: {id: 1, username: 'admin', is_admin: true},
        site: {site_name: 'Node status test'},
        'admin/updates': {current_version: panelVersion, latest: {version: panelVersion, url: 'https://releases.example.test'}, update_available: false},
      };
      return route.fulfill({json: responses[api] ?? {}});
    }
    if (url.pathname === '/admin/node_status' || /^\/admin\/nodes\/\d+\/servers\/\d+\/terminal$/.test(url.pathname))
      return route.fulfill({path: path.join(dist, 'index.html'), headers: {'Content-Security-Policy': csp}});
    if (/^\/assets\/[\w.-]+$/.test(url.pathname)) return route.fulfill({path: path.join(dist, url.pathname), headers: {'Content-Security-Policy': csp}});
    return route.fulfill({status: 404});
  });
  await context.routeWebSocket(/\/api\/v1\/admin\/node-status\/ws$/, ws => {
    state.sockets++;
    if (!socket) {
      ws.close();
      return;
    }
    // As the panel does: 'interval:ms' starts the push timer, 'pull' answers
    // at once, 'ping' keeps the socket alive.
    let timer;
    const push = () => {
      state.pulls++;
      ws.send(JSON.stringify(state.feedError ? {error: state.feedError} : state.nodes));
    };
    ws.onMessage(message => {
      if (typeof message !== 'string') return;
      const pace = message.match(/^interval:(\d+)$/);
      if (pace) {
        clearInterval(timer);
        timer = setInterval(push, Math.max(2000, Number(pace[1])));
        return;
      }
      if (message === 'pull') push();
    });
    ws.onClose(() => clearInterval(timer));
  });
  await context.routeWebSocket(/\/api\/v1\/admin\/terminal\/\w+\/ws/, ws => {
    const id = new URL(ws.url()).pathname.split('/').at(-2);
    const session = state.terminals.find(s => s.id === id);
    assert.ok(session, 'socket must belong to a requested session');
    ws.onMessage(data => {
      if (typeof data !== 'string') session.input.push(...data);
    });
    ws.onClose(() => { session.closed = true; });
    ws.send(JSON.stringify({type:'ready'}));
  });
  return state;
}

async function openPage(browser, options) {
  const context = await browser.newContext({viewport: {width: 1366, height: 900}});
  if (options?.preferences) await context.addInitScript(preferences => {
    for (const [key, value] of Object.entries(preferences)) localStorage.setItem('nekopass.status.' + key, value);
  }, options.preferences);
  const state = await mockPanel(context, options);
  const page = await context.newPage();
  const errors = [];
  page.on('pageerror', e => errors.push(e.message));
  page.on('console', m => { if (m.type() === 'error' && /Content Security Policy/i.test(m.text())) errors.push(m.text()); });
  await page.goto(base + '/admin/node_status');
  return {context, page, state, errors};
}

const section = (page, name) => page.locator('section.status-node').filter({has: page.getByRole('heading', {name, exact: true})});
const idsOf = locator => locator.evaluateAll(els => els.map(e => Number(e.dataset.serverId)));
const fits = page => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
const resourceDetails = {CPU: '4 核', 内存: '83.82 GiB / 93.13 GiB', 磁盘: '84.75 GiB / 93.13 GiB'};

async function hoverDetails(trigger, ...parts) {
  const page = trigger.page();
  await trigger.hover();
  const tip = page.getByRole('tooltip').filter({hasText: parts[parts.length - 1]});
  await tip.waitFor();
  for (const part of parts) assert.ok((await tip.textContent()).includes(part), 'tooltip should include ' + part);
  await page.mouse.move(0, 0);
  await tip.waitFor({state: 'hidden'});
}

async function atMostTwoLines(cell) {
  const fits = await cell.locator(':scope > .cell').evaluate(el =>
    el.getBoundingClientRect().height <= 2 * parseFloat(getComputedStyle(el).lineHeight) + 4);
  assert.ok(fits, 'cell text exceeds two visible lines');
}

async function checkRowHover(table) {
  const page = table.page();
  const rowColors = row => row.evaluate(async el => {
    const transitions = el.getAnimations({subtree: true}).filter(a => a.transitionProperty === 'background-color');
    await Promise.all(transitions.map(a => a.finished));
    return ['td.el-table-fixed-column--left', 'td:not([class*="el-table-fixed-column--"])', 'td.el-table-fixed-column--right'].map(selector => {
      let cell = el.querySelector(selector);
      if (!cell) throw new Error('Missing table cell: ' + selector);
      // A transparent ordinary cell shows the background of its row.
      while (cell && getComputedStyle(cell).backgroundColor === 'rgba(0, 0, 0, 0)') cell = cell.parentElement;
      return cell && getComputedStyle(cell).backgroundColor;
    });
  });
  const baseColors = [];
  for (const selector of ['.el-table__row:not(.el-table__row--striped)', '.el-table__row--striped']) {
    const row = table.locator(selector).first();
    await row.scrollIntoViewIfNeeded();
    await page.mouse.move(0, 0);
    await until(() => row.evaluate(el => !el.matches(':hover, .hover-row')), 'row leaves hover');
    const before = await rowColors(row);
    assert.ok(before.every(color => color && color === before[1]), 'fixed cells match their row background');
    baseColors.push(before[1]);
    await row.locator('td.el-table-fixed-column--left').first().hover();
    await until(() => row.evaluate(el => el.matches(':hover.hover-row')), 'pointer hovers the row');
    const hovered = await rowColors(row);
    assert.ok(hovered.every(color => color === hovered[1]), 'hover paints the left, ordinary and right cells alike');
  }
  assert.notEqual(baseColors[0], baseColors[1], 'the stripe keeps its distinct background');
  await page.mouse.move(0, 0);
}

async function bandwidth(node, upload, download) {
  const summary = node.getByRole('group', {name: '实时带宽汇总'});
  await summary.getByTitle('上传合计').getByText('↑ ' + upload, {exact: true}).waitFor();
  await summary.getByTitle('下载合计').getByText('↓ ' + download, {exact: true}).waitFor();
}

async function usageMeter(container, label, value, level) {
  const meter = container.getByRole('meter', {name: label, exact: true});
  await meter.waitFor();
  const measured = await meter.getAttribute('aria-valuenow');
  assert.ok(measured !== null && Math.abs(Number(measured) - value) < 1e-8, label + ' meter reading');
  if (level) assert.equal(await meter.getAttribute('data-level'), level);
  await meter.getByText(value + '%', {exact: true}).waitFor();
  assert.ok((await meter.boundingBox()).height >= 26, label + ' meter should be taller than the old 22px track');
  const fill = meter.locator('.usage-fill');
  await until(() => fill.evaluate((bar, percent) => {
    const width = bar.parentElement.getBoundingClientRect().width;
    return width > 0 && Math.abs(bar.getBoundingClientRect().width - width * percent / 100) < 1;
  }, value), label + ' fill width at ' + value + '%');
  return fill.evaluate(fill => {
    const ctx = document.createElement('canvas').getContext('2d');
    ctx.fillStyle = getComputedStyle(fill).backgroundColor;
    ctx.fillRect(0, 0, 1, 1);
    return [...ctx.getImageData(0, 0, 1, 1).data];
  });
}

async function choose(page, combobox, option) {
  await page.locator('.el-select').filter({has: page.getByRole('combobox', {name: combobox})}).click();
  await page.getByRole('option', {name: option, exact: true}).click();
}

async function confirm(page, title, button) {
  const box = page.getByRole('dialog', {name: title});
  await box.waitFor();
  await box.getByRole('button', {name: button, exact: true}).click();
  await box.waitFor({state: 'hidden'});
  return box;
}

async function setHidden(page, hidden) {
  await page.evaluate(value => {
    Object.defineProperty(document, 'hidden', {configurable: true, get: () => value});
    document.dispatchEvent(new Event('visibilitychange'));
  }, hidden);
}

async function main() {
  const browser = await chromium.launch({executablePath: process.env.NEKOPASS_BROWSER});
  try {
    const {page, state, errors} = await openPage(browser);
    const hk = section(page, '香港出口'), tokyo = section(page, '东京入口');
    const nodeNames = () => page.locator('section.status-node .status-toggle').allTextContents();
    await hk.locator('article.status-card').first().waitFor();
    const primaryCard = hk.locator('article[data-server-id="10"]');
    const cardColors = [
      await usageMeter(primaryCard, 'CPU', 80, 'normal'),
      await usageMeter(primaryCard, '内存', 90, 'warning'),
      await usageMeter(primaryCard, '磁盘', 91, 'danger'),
    ];
    for (const detail of Object.values(resourceDetails)) await primaryCard.getByText(detail, {exact: true}).waitFor();
    assert.equal(new Set(cardColors.map(c => c.join(','))).size, 3, 'each usage tier needs a distinct fill');
    const [, warning, danger] = cardColors;
    assert.ok(warning[0] > warning[2] && warning[1] > warning[2] && warning[3] > 0, 'warning fill should be orange');
    assert.ok(danger[0] > danger[1] && danger[0] > danger[2] && danger[3] > 0, 'critical fill should be red');
    assert.ok(warning[1] / warning[0] > danger[1] / danger[0]);
    // Live data comes over the WebSocket; nothing polls.
    await page.getByRole('status').filter({hasText: '实时连接'}).waitFor();
    assert.ok(state.pulls >= 1 && state.gets === 0, `pulls ${state.pulls}, GETs ${state.gets}`);
    assert.equal(await page.locator('.status-summary').count(), 0);
    assert.equal(await page.getByText('共 6 个服务器，3 个在线').count(), 0);
    const controls = page.locator('.status-controls');
    assert.equal(await controls.getByRole('combobox', {name: '排序方式'}).count(), 0);
    assert.equal(await controls.getByRole('button', {name: /^(升序|降序)/}).count(), 0);
    assert.equal(await controls.getByRole('button', {name: '刷新', exact: true}).count(), 0);
    assert.deepEqual(await idsOf(hk.locator('article.status-card')), [10, 22, 23, 24]);
    await bandwidth(hk, '185.00 Mbps', '183.00 Mbps');
    await bandwidth(tokyo, '1.25 Gbps', '250.00 kbps');
    await tokyo.locator('article[data-server-id="30"]').getByText('↑ 1.25 Gbps · ↓ 250.00 kbps', {exact: true}).waitFor();
    const settings = page.getByRole('dialog', {name: '状态页设置'});
    const viewGroup = settings.getByRole('radiogroup', {name: '显示方式'});
    assert.equal(await controls.getByRole('radiogroup', {name: '显示方式'}).count(), 0);
    const changeView = async (label, save = true) => {
      await controls.getByRole('button', {name: '设置', exact: true}).click();
      await viewGroup.getByText(label, {exact: true}).click();
      await settings.getByRole('button', {name: save ? '保存' : '取消', exact: true}).click();
      await settings.waitFor({state: 'hidden'});
    };
    await changeView('表格', false);
    assert.equal(await hk.locator('article.status-card').count(), 4, 'cancelling the display change preserves cards');
    const setIntervals = async ms => {
      await page.getByRole('button', {name: '设置'}).click();
      await settings.getByRole('spinbutton', {name: '性能数据推送间隔（毫秒）'}).fill(String(ms));
      await settings.getByRole('button', {name: '保存', exact: true}).click();
      await settings.waitFor({state: 'hidden'});
    };
    // A slow interval means almost no pulls; the value itself is kept in
    // this browser.
    await setIntervals(30000);
    const scheduled = state.pulls;
    await new Promise(resolve => setTimeout(resolve, 3000));
    assert.ok(state.pulls <= scheduled + 1, `pulled ${state.pulls - scheduled} times with a 30-second interval`);
    // Back to the default pace for the rest of the test.
    await setIntervals(3000);
    assert.equal(await page.evaluate(() => localStorage.getItem('nekopass.status.pushInterval')), null, 'the default pace stores nothing');
    await until(() => state.pulls > scheduled, 'the next pull arrives', 15000);
    state.feedError = '节点数据暂时不可用';
    const feedAlert = page.getByRole('alert').filter({hasText: state.feedError});
    await feedAlert.waitFor();
    assert.equal(await hk.locator('article.status-card').count(), 4, 'a feed error preserves the last inventory');
    state.feedError = '';
    await feedAlert.waitFor({state: 'hidden'});

    // The collapsed title still follows fresh samples. Cached offline, disabled
    // and not-ready rates must not contribute to the sum.
    const hkToggle = hk.getByRole('button', {name: '香港出口', exact: true});
    const hkBody = hk.locator('.status-node-body');
    await page.emulateMedia({reducedMotion: 'no-preference'});
    await hkBody.evaluate(body => {
      body.addEventListener('transitionrun', event => {
        if (event.target === body && event.propertyName === 'grid-template-rows')
          body.dataset.heightTransition = body.inert ? 'collapse' : 'expand';
      });
    });
    await hkToggle.click();
    assert.equal(await hkToggle.getAttribute('aria-expanded'), 'false');
    await hkBody.waitFor({state: 'hidden'});
    assert.equal(await hkBody.getAttribute('data-height-transition'), 'collapse');
    assert.ok(await hk.getByRole('button', {name: '上移节点 香港出口'}).isDisabled());
    await hk.getByRole('button', {name: '下移节点 香港出口'}).press('Enter');
    assert.deepEqual(await nodeNames(), ['东京入口', '香港出口']);
    assert.ok(await hk.getByRole('button', {name: '下移节点 香港出口'}).isDisabled());
    assert.equal(await hkToggle.getAttribute('aria-expanded'), 'false', 'a group stays collapsed when moved');
    assert.deepEqual(await idsOf(hk.locator('article.status-card')), [10, 22, 23, 24], 'moving a group preserves server order');
    const [firstHK, secondHK, offlineHK, disabledHK] = state.nodes[0].servers;
    firstHK.metrics.tx_mbps = 700;
    secondHK.metrics.tx_mbps = 300;
    await bandwidth(hk, '1.00 Gbps', '183.00 Mbps');
    firstHK.metrics.tx_mbps = 8.25;
    delete firstHK.metrics.rx_mbps;
    secondHK.metrics.network_ready = false;
    offlineHK.metrics = metrics();
    disabledHK.metrics = metrics();
    disabledHK.online = true;
    await bandwidth(hk, '8.25 Mbps', '0.00 Mbps');
    await bandwidth(tokyo, '1.25 Gbps', '250.00 kbps');
    delete firstHK.metrics.tx_mbps;
    await bandwidth(hk, '0.00 Mbps', '0.00 Mbps');
    // Forwarded rates never stand in for the interface ones.
    firstHK.metrics.network_ready = false;
    await bandwidth(hk, '—', '—');
    state.nodes = inventory();
    await hkToggle.click();
    await until(async () => await hkBody.getAttribute('data-height-transition') === 'expand', 'expanding height transition');
    await bandwidth(hk, '185.00 Mbps', '183.00 Mbps');

    await page.emulateMedia({reducedMotion: 'reduce'});
    const durations = await hkToggle.evaluate(async button => {
      button.click();
      await Promise.resolve(); // Vue has applied the leave transition classes.
      const body = document.getElementById(button.getAttribute('aria-controls'));
      return [body, button.querySelector('.chevron')].map(el => getComputedStyle(el).transitionDuration);
    });
    assert.ok(durations.every(value => value.split(',').every(time => parseFloat(time) === 0)), 'reduced motion disables panel and arrow animation');
    await hkBody.waitFor({state: 'hidden'});
    await hkToggle.press('Enter');
    await hkBody.waitFor({state: 'visible'});
    await page.emulateMedia({reducedMotion: 'no-preference'});

    // The node filter.
    await choose(page, '按节点筛选', '东京入口');
    await hk.waitFor({state: 'detached'});
    assert.equal(await tokyo.getByRole('group', {name: '东京入口 的节点排序'}).count(), 0);
    assert.deepEqual(await nodeNames(), ['东京入口']);
    // Weights only matter on exit nodes.
    assert.equal(await tokyo.getByRole('button', {name: /的权重/}).count(), 0);
    const search = page.getByRole('textbox', {name: '搜索 IP 或节点名称'});
    await search.fill('203.0.113.2');
    await page.getByText('没有匹配的节点或服务器', {exact: true}).waitFor();
    await choose(page, '按节点筛选', '所有分组');
    const hkCards = hk.locator('article.status-card');
    assert.deepEqual(await idsOf(hkCards), [22], 'IPv4 matches only its server');
    await bandwidth(hk, '185.00 Mbps', '183.00 Mbps');
    await search.fill('  2001:DB8::1  ');
    assert.deepEqual(await idsOf(hkCards), [23], 'IPv6 search includes offline hosts and ignores case');
    await search.fill('香港出');
    assert.deepEqual(await idsOf(hkCards), [10, 22, 23, 24], 'node name matches all its servers');
    await search.fill('HK-EDGE-2');
    assert.deepEqual(await idsOf(hkCards), [22], 'server names are case insensitive');
    await changeView('表格');
    assert.deepEqual(await idsOf(hk.locator('td.status-name [data-server-id]')), [22], 'table keeps the same search');
    await search.fill('198.51.100.30');
    assert.deepEqual(await idsOf(tokyo.locator('td.status-name [data-server-id]')), [30], 'control-connection IP is searchable');
    await search.fill('no-such-fixture-node');
    await page.getByText('没有匹配的节点或服务器', {exact: true}).waitFor();
    assert.deepEqual(await nodeNames(), []);
    await search.fill('');
    await changeView('卡片');
    assert.deepEqual(await nodeNames(), ['东京入口', '香港出口']);
    assert.equal(await page.evaluate(() => localStorage.getItem('nekopass.status.nodeOrder')), '[12,10]');
    const samples = [[10,60,70], [80,90,95], [85,92,99]];
    const sampleNode = {id: 91, name: '新增节点', enabled: true, servers: samples.map(([cpu,memory,disk], i) =>
      server(91 + i, '颜色样本' + i, {metrics: {...metrics(), cpu_percent: cpu, memory_total: 100, memory_used: memory, disk_total: 100, disk_used: disk}}))};
    state.nodes.unshift(sampleNode);
    const added = section(page, '新增节点');
    await added.waitFor();
    assert.deepEqual(await nodeNames(), ['东京入口', '香港出口', '新增节点']);
    const activeTheme = () => page.locator('html').evaluate(el => el.classList.contains('dark') ? '深色' : '浅色');
    // The theme switch lives in the shell, out of reach here; toggling the
    // document class is what it does.
    const setTheme = async dark => {
      await page.evaluate(value => {
        document.documentElement.classList.toggle('dark', value);
        try { localStorage.setItem('nekopass.theme', value ? 'dark' : 'light') } catch { /* storage unavailable */ }
      }, dark);
      await page.waitForTimeout(150);
    };
    const palettes = [];
    for (const nextTheme of ['浅色', '深色']) {
      const colors = [];
      for (const [index, readings] of samples.entries()) {
        const card = added.locator('article.status-card').nth(index);
        for (const [metric, value] of Object.entries({CPU: readings[0], 内存: readings[1], 磁盘: readings[2]})) {
          colors.push(await usageMeter(card, metric, value, value > 90 ? 'danger' : value > 80 ? 'warning' : 'normal'));
        }
      }
      assert.equal(new Set(colors.slice(0, 4).map(c => c.join(','))).size, 1, 'all ordinary readings use the same fill');
      assert.equal(new Set(colors.map(c => c.join(','))).size, 3, 'only warnings and critical readings introduce color on ' + await activeTheme());
      const tracks = await added.locator('.resource-track').evaluateAll(bars => bars.map(el => getComputedStyle(el).backgroundColor));
      assert.equal(new Set(tracks).size, 1, 'tracks stay neutral across severity levels');
      palettes.push(colors);
      await setTheme(nextTheme === '深色');
    }
    assert.notDeepEqual(palettes[0], palettes[1], 'the resource fills adapt to the active theme');
    state.nodes = state.nodes.filter(n => n.id !== 91);
    await added.waitFor({state: 'detached'});

    // Opening from a card keeps the status page, title and tab intact.
    const pageTitle = await page.title();
    await hk.getByRole('button', {name: '打开 hk-edge-1 的终端',exact:true}).click();
    const primaryTerminal = page.getByRole('dialog', {name:'终端 · hk-edge-1',exact:true});
    await primaryTerminal.getByRole('status').filter({hasText:'已连接'}).waitFor();
    assert.equal(page.url(), base + '/admin/node_status');
    assert.equal(await page.title(), pageTitle);
    assert.equal(page.context().pages().length, 1);
    assert.deepEqual(state.terminals.map(s => [s.node, s.server]), [[10,10]]);
    await primaryTerminal.locator('.el-dialog__headerbtn').click();
    await primaryTerminal.waitFor({state:'hidden'});
    await until(() => state.terminals[0].closed, 'closing the dialog releases its socket');
    const hint = '未启用终端：请在服务器上重新运行升级命令';
    const unavailable = hk.getByRole('button', {name: `打开 hk-edge-2 的终端：${hint}`});
    assert.equal(await unavailable.getAttribute('aria-disabled'), 'true');
    assert.equal(await unavailable.getAttribute('title'), hint);
    // aria-disabled: still clickable for the explanation.
    await unavailable.click({force: true});
    await page.locator('.el-message').filter({hasText: hint}).waitFor();
    assert.equal(state.terminals.length, 1, 'the disabled action cannot create a terminal');
    assert.equal(await hk.getByRole('button', {name: '打开 hk-edge-3 的终端：服务器离线，无法打开终端'}).count(), 1);
    assert.equal(await hk.getByRole('button', {name: '打开 hk-edge-4 的终端：服务器已停用，无法打开终端'}).count(), 1);
    assert.equal(await tokyo.getByRole('button', {name: `打开 tokyo-2 的终端：${hint}`}).count(), 1);

    // Weights: an unfinished edit survives refreshes, 0 is allowed, and
    // the panel's refusal is shown.
    await hk.getByRole('button', {name: '调整 hk-edge-2 的权重，当前 4'}).click();
    const weight = page.getByRole('dialog', {name: '调整权重 · hk-edge-2'});
    await weight.getByText('权重 0 即不在隧道转发中使用此服务器。建议：组内配置最低的机器设为 1，高配机器按 CPU 核心数等适量增加。').waitFor();
    await weight.getByRole('spinbutton', {name: '权重'}).fill('7');
    const pulled = state.pulls;
    await until(() => state.pulls >= pulled + 2, 'refreshes while the weight is edited');
    assert.equal(await weight.getByRole('spinbutton', {name: '权重'}).inputValue(), '7');
    await weight.getByRole('button', {name: '保存', exact: true}).click();
    await weight.waitFor({state: 'hidden'});
    await hk.getByRole('button', {name: '调整 hk-edge-2 的权重，当前 7'}).click();
    await weight.getByRole('spinbutton', {name: '权重'}).fill('0');
    await weight.getByRole('button', {name: '保存', exact: true}).click();
    await weight.waitFor({state: 'hidden'});
    await page.locator('.el-message').filter({hasText: '权重已设为 0'}).waitFor();
    await hk.getByRole('button', {name: '调整 hk-edge-2 的权重，当前 0'}).waitFor();
    await hk.getByRole('button', {name: '调整 hk-edge-1 的权重，当前 2'}).click();
    const primary = page.getByRole('dialog', {name: '调整权重 · hk-edge-1'});
    await primary.getByRole('spinbutton', {name: '权重'}).fill('0');
    await primary.getByRole('button', {name: '保存', exact: true}).click();
    await primary.getByRole('alert').filter({hasText: '出口节点至少需要一台权重大于 0 的启用服务器'}).waitFor();
    await primary.getByRole('button', {name: '取消'}).click();
    await primary.waitFor({state: 'hidden'});
    await hk.getByRole('button', {name: '调整 hk-edge-1 的权重，当前 2'}).waitFor();
    assert.deepEqual(state.writes, [
      ['PUT', 'admin/nodes/10/servers/22/weight', {weight: 7}],
      ['PUT', 'admin/nodes/10/servers/22/weight', {weight: 0}],
      ['PUT', 'admin/nodes/10/servers/10/weight', {weight: 0}],
    ]);

    // Each server can still be upgraded individually.
    await hk.getByRole('button', {name: '升级 hk-edge-2 的节点端'}).click();
    const upgrade = page.getByRole('dialog', {name: '升级节点端'});
    await upgrade.getByText(/hk-edge-2.*dddddddddddd/).waitFor();
    await confirm(page, '升级节点端', '升级');
    await until(() => state.writes.length === 4, 'upgrade request');
    assert.deepEqual(state.writes[3], ['POST', 'admin/nodes/22/update', {version: panelVersion}]);
    await hk.getByRole('button', {name: '升级 hk-edge-2 的节点端'}).filter({hasText: '升级中'}).waitFor();
    assert.equal(await page.getByRole('button', {name: '升级所有服务器', exact: true}).count(), 0);
    assert.equal(await page.getByRole('menuitem', {name: '升级所有服务器', exact: true}).count(), 0);
    await tokyo.getByRole('button', {name: '升级 tokyo-2 的节点端'}).click();
    const command = page.getByRole('dialog', {name: '在服务器上升级'});
    await command.getByText('--upgrade-existing # 30').waitFor();
    await confirm(page, '在服务器上升级', '关闭');
    await hk.getByRole('button', {name: '升级 hk-edge-3 的节点端'}).click({force: true});
    await page.locator('.el-message').filter({hasText: '服务器离线，请上线后升级'}).waitFor();
    assert.equal(state.writes.length, 4);

    // The table uses the same server order, with a continuous resource palette.
    await changeView('表格');
    const table = hk.locator('.el-table.status-table');
    await table.waitFor();
    await bandwidth(hk, '185.00 Mbps', '183.00 Mbps');
    for (const name of ['服务器', '状态', 'CPU', '内存', '磁盘', '出口 IP', '速率', '开机时长', '今日转发', '操作']) {
      assert.equal(await table.getByRole('columnheader', {name, exact: true}).count(), 1, name);
    }
    const headers = (await table.getByRole('columnheader').allTextContents()).map(text => text.trim());
    assert.ok(!headers.includes('调整顺序'), 'server ordering is only available from cards');
    assert.equal(await table.locator('.status-grip, [draggable="true"]').count(), 0);
    assert.equal(await table.getByRole('button', {name: /^(上移|下移) /}).count(), 0);
    assert.ok(!headers.includes('信息'), 'server details are available from the node menu');
    assert.deepEqual(headers, ['状态', '服务器', '速率', '开机时长', 'CPU', '内存', '磁盘', '今日转发', '出口 IP', '操作']);
    const statusHeader = await table.getByRole('columnheader', {name: '状态', exact: true}).boundingBox();
    assert.ok(Math.round(statusHeader.width) <= 56, 'the state column is a narrow icon column');
    const serverRow = (nodeTable, id) => nodeTable.locator('.el-table__body tr.el-table__row')
      .filter({has: page.locator(`.status-name [data-server-id="${id}"]`)});
    const cell = (nodeTable, id, label) => serverRow(nodeTable, id).locator(':scope > td').nth(headers.indexOf(label));
    assert.equal(await table.getByRole('columnheader', {name: 'v4 / v6', exact: true}).count(), 0);
    assert.ok(!(await cell(table, 10, '服务器').innerText()).includes('首台'));
    const flagIn = (nodeTable, id) => cell(nodeTable, id, '服务器').locator('img.status-country-flag');
    for (const [nodeTable, id, code] of [[table, 10, 'HK'], [tokyo.locator('.status-table'), 30, 'JP']]) {
      const flag = flagIn(nodeTable, id);
      await flag.waitFor();
      assert.equal(await flag.getAttribute('data-country-code'), code);
      assert.match(await flag.getAttribute('src'), new RegExp('^/assets/' + code.toLowerCase() + '-[\\w-]+\\.svg$'));
      await flag.evaluate(el => el.decode());
      const name = await cell(nodeTable, id, '服务器').locator('strong').boundingBox();
      const icon = await flag.boundingBox();
      assert.ok(icon.width > 0 && icon.x + icon.width <= name.x + 1, 'flag precedes server name');
    }
    assert.equal(await flagIn(table, 24).count(), 0, 'unknown server location has no flag');
    for (const [label, detail] of Object.entries(resourceDetails)) {
      const resource = cell(table, 10, label);
      assert.ok(!(await resource.innerText()).includes(detail), 'table shows inline ' + label + ' detail');
      const meter = resource.getByRole('meter', {name: label});
      if (label === 'CPU') await hoverDetails(meter, 'CPU 型号', 'AMD EPYC 7R13', '核数', detail, '进程数', '99', '负载', '0.5 / 0.4 / 0.3');
      else await hoverDetails(meter, detail);
    }
    const tokyoTable = tokyo.locator('.el-table.status-table');
    const tokyoRates = cell(tokyoTable, 30, '速率');
    const rateIcons = [];
    for (const [direction, value] of [['上传','1.25 Gbps'],['下载','250.00 kbps']]) {
      const line = tokyoRates.locator('.status-rate').filter({has: page.getByRole('img', {name: direction, exact: true})});
      await line.getByText(value, {exact: true}).waitFor();
      const icon = line.getByRole('img', {name: direction, exact: true});
      assert.equal(await icon.getAttribute('title'), direction);
      const svg = icon.locator('svg');
      assert.ok(await svg.isVisible());
      const {width, height} = await svg.boundingBox();
      assert.deepEqual([width, height], [12, 12], 'the compact direction icon must not stretch');
      rateIcons.push(await svg.innerHTML());
      assert.equal((await line.innerText()).trim(), value, 'only the numerical rate should be printed');
    }
    assert.notEqual(rateIcons[0], rateIcons[1], 'direction glyphs should be visually distinct');
    const leftEdges = await tokyoRates.locator('.rate-value').evaluateAll(els => els.map(el => el.getBoundingClientRect().left));
    assert.equal(leftEdges[0], leftEdges[1], 'upload and download values start at the same x position');
    await atMostTwoLines(tokyoRates);
    assert.equal(await cell(table, 23, '速率').getByText('—', {exact: true}).count(), 2);
    state.nodes.push(sampleNode);
    const sampleTable = added.locator('.el-table.status-table');
    await sampleTable.waitFor();
    for (const nextTheme of ['浅色', '深色']) {
      await checkRowHover(table);
      for (const [id, label, stateClass] of [[10,'在线','online'],[23,'离线','offline'],[24,'已停用','muted']]) {
        const statusCell = cell(table, id, '状态');
        const badge = statusCell.locator('.status-badge.swatch.' + stateClass);
        await badge.waitFor();
        assert.equal(await badge.getAttribute('title'), label);
        assert.equal(await badge.getAttribute('role'), 'img', 'the tile names the state for assistive tech');
        assert.equal(await badge.getAttribute('aria-label'), label);
        assert.equal(await badge.locator('.status-badge-label').count(), 0, 'the tile never prints the state');
        assert.equal((await statusCell.innerText()).trim(), '', 'the state column holds only the tile');
        const box = await badge.boundingBox();
        assert.deepEqual([Math.round(box.width), Math.round(box.height)], [22, 22], 'the status tile is 22px square');
        const icon = badge.locator('svg.status-badge-icon');
        assert.ok(await icon.isVisible(), 'the tile carries a ring icon');
        assert.equal(await icon.locator('circle').count(), stateClass === 'online' ? 2 : 1, 'a ring, with a centre dot when online');
        assert.equal(await icon.locator('line').count(), stateClass === 'offline' ? 1 : 0, 'an offline tile is slashed');
        for (const ring of await icon.locator('circle[stroke], line').all())
          assert.equal(await ring.getAttribute('stroke'), 'currentColor', 'the icon follows the tile colour');
        assert.equal(await icon.locator('circle[fill="currentColor"]').count(), stateClass === 'online' ? 1 : 0, 'the centre dot is filled');
        const [r,g,b] = await badge.evaluate(el => getComputedStyle(el).backgroundColor.match(/[\d.]+/g).map(Number));
        if (stateClass === 'online') assert.ok(g > r && g > b, 'online badge is green');
        if (stateClass === 'offline') assert.ok(r > g && r > b, 'offline badge is red');
        if (stateClass === 'muted') assert.ok(Math.max(r, g, b) - Math.min(r, g, b) < 16, 'a stopped server keeps a neutral tile');
      }
      const fills = new Map();
      for (const [index, readings] of samples.entries()) {
        for (const [offset, metric] of ['CPU','内存','磁盘'].entries()) {
          const value = readings[offset];
          fills.set(value, await usageMeter(cell(sampleTable, 91 + index, metric), metric, value));
        }
      }
      assert.deepEqual(fills.get(10), fills.get(60), '60% still uses the neutral fill');
      assert.equal(new Set([60,70,80,85,90,92,95].map(value => fills.get(value).join(','))).size, 7, 'fill should vary gradually past 60%');
      const red = fills.get(90), critical = fills.get(95);
      assert.ok(red[0] > 1.35 * Math.max(red[1], red[2]) && Math.abs(red[1] - red[2]) < .3 * (red[0] - red[2]), '90% is red');
      assert.ok(critical[1] / critical[0] < red[1] / red[0], '95% uses a stronger red than 90%');
      assert.deepEqual(fills.get(95), fills.get(99), 'at and above 95% keep the critical color');
      const trackColors = await sampleTable.getByRole('meter').evaluateAll(meters => meters.map(el => getComputedStyle(el).backgroundColor));
      assert.deepEqual(trackColors[0], trackColors[1], 'neutral tracks through 60%');
      assert.ok(new Set(trackColors).size > 3, 'track tints reflect the utilization ramp');
      if (process.env.NEKOPASS_UI_SCREENSHOT_DIR) {
        await hk.screenshot({animations: 'disabled', path: path.join(process.env.NEKOPASS_UI_SCREENSHOT_DIR, 'status-metrics-' + await activeTheme() + '.png')});
        await added.screenshot({animations: 'disabled', path: path.join(process.env.NEKOPASS_UI_SCREENSHOT_DIR, 'status-ramp-' + await activeTheme() + '.png')});
      }
      await setTheme(nextTheme === '深色');
    }
    state.nodes = state.nodes.filter(n => n.id !== 91);
    await added.waitFor({state: 'detached'});
    await usageMeter(cell(tokyoTable, 30, 'CPU'), 'CPU', 80.1);
    await usageMeter(cell(tokyoTable, 30, '内存'), '内存', 0);
    for (const missing of [cell(tokyoTable, 30, '磁盘'), cell(table, 22, '磁盘'),
      ...['CPU','内存','磁盘'].map(label => cell(table, 23, label))]) {
      assert.equal(await missing.getByRole('meter').count(), 0);
      assert.equal((await missing.innerText()).trim(), '—');
    }
    state.nodes[0].servers[0].metrics.cpu_percent = 90.1;
    const cpuCell = cell(table, 10, 'CPU');
    await until(async () => await cpuCell.getByRole('meter').getAttribute('aria-valuenow') === '90.1',
      'live CPU reading over 90 percent');
    const liveColor = await usageMeter(cpuCell, 'CPU', 90.1);
    assert.ok(liveColor[0] > liveColor[1] && liveColor[0] > liveColor[2], 'live CPU fill should turn red');
    const rows = () => idsOf(table.locator('.el-table__body .status-name [data-server-id]'));
    assert.deepEqual(await rows(), [10, 22, 23, 24]);
    const exitAddresses = cell(table, 22, '出口 IP');
    await exitAddresses.getByText('203.0.113.2', {exact: true}).waitFor();
    await exitAddresses.getByText('2001:db8::2', {exact: true}).waitFor();
    const longIPv6 = '2001:0db8:ffff:abcd:1234:5678:90ab:cdef';
    const longName = 'hk-edge-2-' + 'production-relay-'.repeat(5);
    const secondServer = state.nodes[0].servers.find(s => s.id === 22);
    Object.assign(secondServer, {reported_ipv6: longIPv6, hostname: longName});
    const nameCell = cell(table, 22, '服务器');
    await exitAddresses.getByText(longIPv6, {exact: true}).waitFor();
    assert.equal((await nameCell.innerText()).trim(), 'hk-edge-2', 'server column contains only the preferred name');
    await atMostTwoLines(nameCell);
    await atMostTwoLines(exitAddresses);
    await hoverDetails(exitAddresses.locator('.status-cell-text'), '203.0.113.2', longIPv6);
    secondServer.name = longName;
    await until(async () => await nameCell.locator('strong').textContent() === longName, 'long primary name');
    await atMostTwoLines(nameCell);
    await hoverDetails(nameCell.locator('.status-cell-text'), longName);
    Object.assign(secondServer, {reported_ipv6: '2001:db8::2', hostname: 'hk-edge-2', name: 'hk-edge-2'});
    await exitAddresses.getByText('2001:db8::2', {exact: true}).waitFor();
    const fourActions = cell(table, 23, '操作').locator('.status-actions');
    assert.equal(await fourActions.locator('.status-action').count(), 4);
    const inheritedInk = await fourActions.evaluate(el => getComputedStyle(el).color);
    for (const button of await fourActions.getByRole('button').all()) {
      assert.equal((await button.innerText()).trim(), '');
      assert.ok(await button.locator('svg').isVisible());
      assert.ok((await button.getAttribute('aria-label'))?.includes('hk-edge-3'));
      if (await button.getAttribute('aria-disabled') !== 'true') {
        await button.hover();
        assert.deepEqual(await button.evaluate(el => [getComputedStyle(el).color, getComputedStyle(el).backgroundColor]),
          [inheritedInk, 'rgba(0, 0, 0, 0)'], 'active actions use table text color with a clear background');
      }
    }
    await hoverDetails(fourActions.getByRole('button', {name:/打开.*终端/}), '服务器离线，无法打开终端');
    assert.equal(await fourActions.getByRole('button', {name: /权重/}).count(), 0, 'table weights are inside the server menu');
    const rowMore = (scope, title) => scope.getByRole('button', {name: title + ' 的更多', exact: true});
    const weightMenuItem = page.getByRole('menuitem', {name: '调整权重', exact: true});
    const infoMenuItem = page.getByRole('menuitem', {name: '信息', exact: true});
    const childMore = rowMore(cell(table, 22, '操作'), 'hk-edge-2');
    await childMore.focus();
    await page.keyboard.press('Enter');
    await weightMenuItem.waitFor();
    await infoMenuItem.waitFor();
    await weightMenuItem.click();
    await weight.waitFor();
    assert.equal(await weight.getByRole('spinbutton', {name: '权重'}).inputValue(), '0');
    await weight.getByRole('button', {name: '取消', exact: true}).click();
    await weight.waitFor({state:'hidden'});
    for (const width of [320,390,1366]) {
      await page.setViewportSize({width, height: 900});
      const actionsFit = await fourActions.evaluate(group => {
        const bounds = group.getBoundingClientRect();
        const actions = [...group.children].map(action => action.getBoundingClientRect());
        const touchSize = innerWidth <= 800 ? 44 : 28;
        return new Set(actions.map(rect => Math.round(rect.top))).size <= 2 &&
          actions.every(rect => rect.width >= touchSize && rect.height >= touchSize && rect.left >= bounds.left - 1 && rect.right <= bounds.right + 1);
      });
      assert.ok(actionsFit, 'all four actions must fit in two lines at ' + width);
      const actionColumn = await cell(table, 23, '操作').boundingBox();
      assert.ok(actionColumn.width <= (width <= 800 ? 101 : 135), 'icon column should be compact');
    }
    // A member's terminal opens from the icon in the same page. The explicit
    // new-tab action creates an independent session on that same member.
    Object.assign(secondServer, {terminal:true, terminal_supported:true});
    const memberButton = cell(table,22,'操作').getByRole('button',{name:'打开 hk-edge-2 的终端',exact:true});
    await memberButton.focus();
    await page.keyboard.press('Enter');
    const member = page.getByRole('dialog',{name:'终端 · hk-edge-2',exact:true});
    await member.getByRole('status').filter({hasText:'已连接'}).waitFor();
    assert.equal(page.context().pages().length, 1);
    await member.locator('.xterm-helper-textarea').focus();
    await page.keyboard.press('Escape');
    await until(() => state.terminals[1].input.length > 0, 'terminal receives Escape');
    assert.deepEqual(state.terminals[1].input, [0x1b]);
    assert.ok(await member.isVisible(), 'Escape inside the terminal keeps the dialog open');
    const newTab = member.getByRole('link',{name:'在新标签页打开独立终端'});
    const terminalPath = '/admin/nodes/10/servers/22/terminal';
    assert.equal(await newTab.getAttribute('href'), terminalPath);
    assert.equal(await newTab.getAttribute('target'), '_blank');
    assert.match(await newTab.getAttribute('rel'), /noopener/);
    assert.ok(await newTab.locator('svg').isVisible());
    const [popup] = await Promise.all([page.context().waitForEvent('page'),newTab.click()]);
    await popup.waitForURL(base + terminalPath);
    await popup.getByRole('status').filter({hasText:'已连接'}).waitFor();
    assert.equal(await popup.evaluate(() => window.opener === null), true);
    assert.equal(await member.isVisible(), true);
    assert.deepEqual(state.terminals.map(s => [s.node,s.server]), [[10,10],[10,22],[10,22]]);
    assert.deepEqual(state.terminals.map(s => s.closed), [true,false,false]);
    await member.locator('.el-dialog__headerbtn').click();
    await member.waitFor({state:'hidden'});
    await until(() => state.terminals[1].closed, 'closing the member dialog releases only its session');
    assert.equal(state.terminals[2].closed, false);
    assert.match(await popup.getByRole('status').innerText(), /已连接/);
    await popup.close();
    Object.assign(secondServer, {terminal:false, terminal_supported:false});
    await changeView('卡片');
    await hk.getByRole('button', {name: '上移 hk-edge-3'}).click();
    assert.deepEqual(await idsOf(hkCards), [10, 23, 22, 24], 'move a server card up');
    assert.equal(await page.evaluate(() => localStorage.getItem('nekopass.status.order')), '{"10":[10,23,22,24]}');
    const firstCard = hk.locator('article[data-server-id="10"]');
    // Bring both card headers into view before the browser begins the native drag.
    await firstCard.evaluate(card => card.scrollIntoView({block: 'center'}));
    await hk.locator('article[data-server-id="24"] .status-card-head').dragTo(firstCard.locator('.status-card-head'));
    assert.deepEqual(await idsOf(hkCards), [24, 10, 23, 22], 'drag a card to the top');
    await changeView('表格');
    await table.waitFor();
    assert.deepEqual(await rows(), [24, 10, 23, 22], 'the table follows the card order');
    await page.reload();
    await table.waitFor();
    assert.deepEqual(await rows(), [24, 10, 23, 22]);
    assert.deepEqual(await nodeNames(), ['东京入口', '香港出口'], 'server reordering and reload preserve the node order');

    // Delete offline servers individually and check both requests.
    // The dialogs say that a server whose Agent still runs joins again.
    await hk.getByRole('button', {name: '删除已停用或离线的服务器 hk-edge-3'}).click();
    await page.getByRole('dialog', {name: '删除服务器'}).getByText(/hk-edge-3.*作为新服务器重新加入/).waitFor();
    await confirm(page, '删除服务器', '删除');
    await serverRow(table, 23).waitFor({state: 'detached'});
    await hk.getByRole('button', {name: '删除已停用或离线的服务器 hk-edge-4'}).click();
    await confirm(page, '删除服务器', '删除');
    await serverRow(table, 24).waitFor({state: 'detached'});
    assert.deepEqual(state.writes.filter(w => w[0] === 'DELETE'), [['DELETE', 'admin/nodes/10/servers/23'], ['DELETE', 'admin/nodes/10/servers/24']]);

    // Details and a note kept only in this browser; the note can title the server.
    await childMore.click();
    await infoMenuItem.click();
    const info = page.getByRole('dialog', {name: '服务器信息 · hk-edge-2'});
    for (const text of ['Debian GNU/Linux 12 (bookworm)', '6.1.0-27-amd64', '2001:db8::2', '等待升级', '4 核 · 使用 12.5%', '99', '↑ 2.50 Mbps · ↓ 1.50 Mbps', '↑ 92.50 Mbps · ↓ 91.50 Mbps']) {
      await info.getByText(text, {exact: true}).first().waitFor();
    }
    await info.getByRole('textbox', {name: '本地备注'}).fill('备用线路');
    await info.getByRole('button', {name: '保存备注'}).click();
    await info.waitFor({state: 'hidden'});
    assert.equal(await page.evaluate(() => localStorage.getItem('nekopass.status.notes')), '{"22":"备用线路"}');
    await page.getByRole('button', {name: '设置'}).click();
    await settings.getByText('本地备注', {exact: true}).click();
    await settings.getByRole('button', {name: '保存', exact: true}).click();
    await settings.waitFor({state: 'hidden'});
    const named = serverRow(table, 22).locator('.status-name');
    assert.equal((await named.innerText()).trim(), '备用线路');
    assert.equal(await serverRow(table, 10).locator('.status-name strong').innerText(), 'hk-edge-1');

    const single = {id: 99, name: '单机节点', enabled: true, ingress_enabled: true, tunnel_exit_enabled: false,
      servers: [server(99, 'single-member', {primary: true})]};
    state.nodes.push(single);
    const singleNode = section(page, single.name);
    await rowMore(singleNode, 'single-member').click();
    await infoMenuItem.waitFor();
    assert.equal(await weightMenuItem.count(), 0, 'an ingress-only server has no exit weight');
    await infoMenuItem.click();
    const singleInfo = page.getByRole('dialog', {name: '服务器信息 · single-member', exact: true});
    await singleInfo.getByRole('button', {name: '关闭', exact: true}).last().click();
    await singleInfo.waitFor({state: 'hidden'});
    state.nodes = state.nodes.filter(n => n.id !== single.id);
    await singleNode.waitFor({state: 'detached'});

    // A hidden tab pulls nothing; it pulls again once visible.
    await setHidden(page, true);
    await page.getByRole('status').filter({hasText: '已暂停刷新'}).waitFor();
    await page.waitForTimeout(400);
    const paused = state.pulls;
    await page.waitForTimeout(2500);
    assert.equal(state.pulls, paused, 'pulled while hidden');
    await setHidden(page, false);
    await until(() => state.pulls > paused, 'pull after the tab is shown again');

    // Element Plus pins the server name on desktop and keeps actions reachable
    // on phones, where the rest of the row must still have space to scroll.
    const scrollFrame = table.locator('.el-table__body-wrapper .el-scrollbar__wrap');
    const rightAction = table.locator('.el-table__body td.status-action-cell').first();
    const leftStatus = table.locator('.el-table__body tr.el-table__row').first().locator('td').first();
    const leftName = table.locator('.el-table__body td.status-name').first();
    const actionHeading = table.getByRole('columnheader', {name:'操作',exact:true});
    const hasShadow = el => getComputedStyle(el,'::before').boxShadow !== 'none';
    for (const width of [2200,1366,390,320]) {
      await page.setViewportSize({width, height: 844});
      assert.ok(await fits(page), 'the table view overflows the screen');
      assert.equal(await actionHeading.evaluate(el => getComputedStyle(el.querySelector('.cell')).textAlign), 'right');
      assert.equal((await leftStatus.boundingBox()).width, 56, 'status column is 56px wide');
      assert.equal(await actionHeading.locator('.cell').evaluate(el => getComputedStyle(el).paddingRight), '30px');
      assert.equal(await rightAction.locator('.cell').evaluate(el => getComputedStyle(el).paddingRight), '4px');
      const maxScroll = await scrollFrame.evaluate(wrap => wrap.scrollWidth - wrap.clientWidth);
      for (const scroll of new Set([0, Math.floor(maxScroll / 2), maxScroll])) {
        await scrollFrame.evaluate(async (wrap, left) => {
          wrap.scrollLeft = left;
          await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        }, scroll);
        const frame = await scrollFrame.boundingBox(), action = await rightAction.boundingBox(), name = await leftName.boundingBox();
        const left = await scrollFrame.evaluate(wrap => wrap.scrollLeft);
        if (scroll) assert.ok(left > 0, 'the table does not scroll sideways');
        assert.ok(Math.abs(frame.x + frame.width - action.x - action.width) < 2, 'server actions scroll out of view');
        assert.ok(action.width < frame.width / 2, 'server actions cover most of the table');
        const shadow = scroll < maxScroll - 1;
        await until(async () => (await rightAction.evaluate(hasShadow)) === shadow &&
          (await actionHeading.evaluate(hasShadow)) === shadow, 'right shadow follows remaining horizontal content');
        if (width > 800) assert.equal(await leftName.evaluate(hasShadow), scroll > 0, 'left shadow follows hidden columns');
        const aligned = await rightAction.locator('.table-actions').evaluate(group => {
          const rows = new Map();
          for (const button of group.querySelectorAll('button')) {
            const box = button.getBoundingClientRect(), y = Math.round(box.top);
            rows.set(y, Math.max(rows.get(y) || 0, box.right));
          }
          const right = group.getBoundingClientRect().right;
          return rows.size > 0 && [...rows.values()].every(edge => Math.abs(edge - right) < 1);
        });
        assert.ok(aligned, 'the last action in each wrapped line aligns with the right edge');
        if (width > 800) {
          const status = await leftStatus.boundingBox();
          assert.ok(Math.abs(status.x - frame.x) < 2, 'status stays fixed on desktop');
          assert.ok(Math.abs(name.x - status.x - status.width) < 2, 'server stays fixed immediately after status');
        } else if (scroll) assert.ok(name.x < frame.x - 2, 'server names still occupy the left side on mobile');
      }
    }
    await changeView('卡片');
    await hk.locator('article.status-card').first().waitFor();
    assert.ok(await fits(page), 'the cards overflow the phone screen');
    const lefts = await hk.locator('article.status-card').evaluateAll(cards => cards.map(c => Math.round(c.getBoundingClientRect().left)));
    assert.equal(new Set(lefts).size, 1, 'cards are not stacked in one column');
    // Cards follow the manual order and can be moved as well.
    assert.deepEqual(await idsOf(hk.locator('article.status-card')), [10, 22]);
    await hk.getByRole('button', {name: '上移节点 香港出口'}).click();
    assert.deepEqual(await nodeNames(), ['香港出口', '东京入口']);
    await hk.getByRole('button', {name: '下移节点 香港出口'}).click();
    await hk.getByRole('button', {name: '下移 hk-edge-1'}).click();
    await until(async () => JSON.stringify(await idsOf(hk.locator('article.status-card'))) === '[22,10]', 'card moved down');
    assert.equal(await page.evaluate(() => localStorage.getItem('nekopass.status.order')), '{"10":[22,10]}');
    await page.setViewportSize({width: 1366, height: 900});

    // Clearing the local preferences removes everything this page stored.
    await page.getByRole('button', {name: '设置'}).click();
    await settings.getByRole('button', {name: '清除本地偏好'}).click();
    await confirm(page, '清除本地偏好', '清除');
    await hk.locator('article[data-server-id="22"] .status-card-title strong').filter({hasText: 'hk-edge-2'}).waitFor();
    assert.deepEqual(await nodeNames(), ['香港出口', '东京入口']);
    assert.deepEqual(await page.evaluate(() => Object.keys(localStorage).filter(k => k.startsWith('nekopass.status.'))), []);
    assert.deepEqual(errors, []);

    // Without the WebSocket the page polls with GET and keeps reconnecting.
    const fallback = await openPage(browser, {socket: false, preferences: {sort: 'hostname', desc: '1', order: '{"12":[30,12]}'}});
    const fallbackHK = section(fallback.page, '香港出口');
    await fallbackHK.locator('article.status-card').first().waitFor();
    await fallback.page.getByRole('status').filter({hasText: '轮询刷新'}).waitFor();
    assert.deepEqual(await idsOf(fallbackHK.locator('article.status-card')), [10,22,23,24], 'legacy sorting does not change the default order');
    assert.deepEqual(await idsOf(section(fallback.page, '东京入口').locator('article.status-card')), [30,12], 'legacy manual order is still honored');
    const gets = fallback.state.gets;
    assert.ok(gets >= 1 && fallback.state.pulls === 0, `GETs ${gets}, pulls ${fallback.state.pulls}`);
    await until(() => fallback.state.sockets >= 2, 'reconnect attempt');
    await until(() => fallback.state.gets > gets, 'next poll', 15000);
    assert.deepEqual(fallback.errors, []);
    console.log('Node status: terminal dialogs, independent tabs, cleanup, compact fixed actions, live socket and polling, weights, upgrades, notes and mobile layouts passed.');
  } finally {
    await browser.close();
  }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
