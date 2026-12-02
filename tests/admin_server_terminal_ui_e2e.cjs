// Build web first. This browser test mocks the API and the terminal WebSocket.
const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require('playwright');

const dist = path.resolve(__dirname, '../web/dist');
const base = 'http://terminal.example.test';
const terminalPath = '/admin/nodes/10/servers/22/terminal';
// The policy the panel sends with every page (internal/control/server.go).
const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws://terminal.example.test; frame-ancestors 'none'";

async function until(check, message, timeout = 5000) {
  const deadline = Date.now() + timeout;
  for (;;) {
    const value = await check();
    if (value) return value;
    if (Date.now() > deadline) throw new Error('timed out: ' + message);
    await new Promise(resolve => setTimeout(resolve, 25));
  }
}

async function main() {
  const browser = await chromium.launch({executablePath: process.env.NEKOPASS_BROWSER});
  try {
    const page = await browser.newPage({viewport: {width: 1100, height: 640}});
    const errors = [];
    page.on('pageerror', e => errors.push(e.message));
    page.on('console', m => { if (m.type() === 'error' && /Content Security Policy/i.test(m.text())) errors.push(m.text()); });
    const posts = [];
    let refusal = '', sessions = 0;
    await page.route(base + '/**', async route => {
      const url = new URL(route.request().url());
      if (url.pathname.startsWith('/api/v1/')) {
        const api = url.pathname.slice('/api/v1/'.length);
        if (api.endsWith('/terminal')) {
          posts.push([route.request().method(), api, route.request().postDataJSON()]);
          if (refusal) return route.fulfill({status: 409, json: {error: refusal}});
          sessions++;
          return route.fulfill({json: {session_id: String(sessions).padStart(32, 'a'), token: 'token-' + sessions,
            node_name: '香港出口', server_name: '香港 2', hostname: 'hk-2', address: '203.0.113.20'}});
        }
        const responses = {me: {id: 1, username: 'admin', is_admin: true}, site: {site_name: 'Terminal test'}};
        return route.fulfill({json: responses[api] ?? {}});
      }
      if (/^\/admin\/nodes\/\d+\/servers\/\d+\/terminal$/.test(url.pathname)) {
        return route.fulfill({path: path.join(dist, 'index.html'), headers: {'Content-Security-Policy': csp}});
      }
      if (/^\/assets\/[\w.-]+$/.test(url.pathname)) return route.fulfill({path: path.join(dist, url.pathname), headers: {'Content-Security-Policy': csp}});
      return route.fulfill({status: 404});
    });
    // The panel side of the terminal WebSocket.
    const sockets = [];
    await page.routeWebSocket(/\/api\/v1\/admin\/terminal\/[0-9a-f]{32}\/ws/, ws => {
      const conn = {ws, url: new URL(ws.url()), events: [], input: ''};
      sockets.push(conn);
      ws.onMessage(message => {
        if (typeof message === 'string') conn.events.push(JSON.parse(message));
        else conn.input += Buffer.from(message).toString();
      });
    });
    const status = page.getByRole('status');

    await page.goto(base + terminalPath);
    const first = await until(() => sockets[0], 'terminal WebSocket opened');
    assert.deepEqual(posts, [['POST', 'admin/nodes/10/servers/22/terminal', {}]]);
    assert.equal(first.url.protocol, 'ws:');
    assert.equal(first.url.pathname, '/api/v1/admin/terminal/' + '1'.padStart(32, 'a') + '/ws');
    assert.equal(first.url.searchParams.get('token'), 'token-1');
    assert.match(await status.textContent(), /连接中/);
    // Full window: no navigation shell.
    assert.equal(await page.locator('.sidebar, .topbar').count(), 0);
    const size = await until(() => first.events.find(e => e.type === 'resize'), 'initial size');
    assert.ok(size.cols > 40 && size.rows > 10, JSON.stringify(size));
    // Input before the server is attached is not sent.
    await page.locator('.xterm-helper-textarea').focus();
    await page.keyboard.type('early');

    first.ws.send(JSON.stringify({type: 'ready'}));
    await until(async () => /已连接/.test(await status.textContent()), 'connected state');
    first.ws.send(Buffer.from('root@hk-2:~# 你好\r\n'));
    await until(async () => (await page.locator('.xterm-rows').innerText()).includes('root@hk-2:~#'), 'output shown');
    assert.ok((await page.locator('.xterm-rows').innerText()).includes('你好'), 'UTF-8 output decoded');
    await page.keyboard.type('uptime');
    await page.keyboard.press('Enter');
    await until(() => first.input === 'uptime\r', 'typed input sent as bytes, got ' + JSON.stringify(first.input));
    await until(() => page.evaluate(() => document.title === '终端 · 香港 2'), 'title');
    assert.equal(await page.locator('.terminal-meta').innerText(), '香港出口 · 203.0.113.20 · hk-2');

    // The terminal follows the window size.
    const resizes = first.events.filter(e => e.type === 'resize').length;
    await page.setViewportSize({width: 700, height: 500});
    const smaller = await until(() => first.events.filter(e => e.type === 'resize').slice(resizes).find(e => e.cols < size.cols), 'resize after window change');
    assert.ok(smaller.rows < size.rows);

    first.ws.send(JSON.stringify({type: 'ping'}));
    first.ws.send(JSON.stringify({type: 'exit', message: '会话已结束（退出码 0）'}));
    await first.ws.close();
    await until(async () => /已断开：会话已结束（退出码 0）/.test(await status.textContent()), 'exit shown');

    // Reconnecting opens a new session.
    await page.getByRole('button', {name: '重新连接'}).click();
    const second = await until(() => sockets[1], 'second WebSocket');
    assert.equal(second.url.searchParams.get('token'), 'token-2');
    second.ws.send(JSON.stringify({type: 'ready'}));
    await until(async () => /已连接/.test(await status.textContent()), 'reconnected');
    assert.equal(await page.getByRole('button', {name: '重新连接'}).count(), 0);
    second.ws.send(JSON.stringify({type: 'error', message: '服务器连接已断开'}));
    await second.ws.close();
    await until(async () => /已断开：服务器连接已断开/.test(await status.textContent()), 'server error shown');

    // A refusal from the panel is shown and no WebSocket is opened.
    refusal = '未启用终端：请在服务器上重新运行升级命令';
    await page.getByRole('button', {name: '重新连接'}).click();
    await until(async () => (await status.textContent()).includes(refusal), 'refusal shown');
    assert.equal(sockets.length, 2);
    assert.equal(posts.length, 3);

    // Mobile: the page fits the screen.
    await page.setViewportSize({width: 390, height: 844});
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
    assert.ok(await page.getByRole('button', {name: '重新连接'}).isVisible());

    await page.goto(base + terminalPath + '?settings=1');
    await page.getByText('页面不存在', {exact: true}).waitFor();
    assert.equal(posts.length, 3);
    assert.deepEqual(errors, []);
    console.log('Server terminal: session request, WebSocket, output, input, resize, exit, reconnect, refusal and mobile layout passed.');
  } finally {
    await browser.close();
  }
}
main().catch(error => {console.error(error); process.exitCode = 1;});
