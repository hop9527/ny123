// Build web first. This browser test uses only in-memory API responses.
const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require('playwright');

const dist = path.resolve(__dirname, '../web/dist');
const base = 'http://status.example.test';
const member = (id, name, extra = {}) => ({
  id, name, enabled: true, bound: true, online: true, weight: 1, terminal_configured: false,
  public_address: '', tunnel_public_host: '', today_rx_bytes: null, today_tx_bytes: null,
  metrics: null, probe_received_at: null, last_seen: null, ...extra,
});

async function main() {
  const browser = await chromium.launch({executablePath: process.env.NEKOPASS_BROWSER});
  try {
    const page = await browser.newPage();
    const fixture = [
      {id: 10, name: '香港出口', enabled: true, servers: [
        member(10, '香港 1', {weight: 2, terminal_configured: true}),
        member(22, '香港 2', {weight: 4, online: false}),
      ]},
      {id: 12, name: '东京出口', enabled: true, servers: [member(12, '东京 1', {bound: false, online: false})]},
    ];
    const writes = [], terminalReads = [];
    const errors = [];
    page.on('pageerror', e => errors.push(e.message));
    await page.route(base + '/**', async route => {
      const url = new URL(route.request().url());
      if (url.pathname.startsWith('/api/v1/')) {
        if (url.pathname.endsWith('/terminal')) {
          terminalReads.push([route.request().method(), url.pathname]);
          return url.pathname === '/api/v1/admin/nodes/10/servers/10/terminal'
            ? route.fulfill({json: {url: 'https://console.example.test/terminal'}})
            : route.fulfill({status:404, json: {error:'服务器终端不可用'}});
        }
        if (url.pathname.endsWith('/weight')) {
          const body = route.request().postDataJSON();
          writes.push({method: route.request().method(), path: url.pathname, body});
          fixture[0].servers[1].weight = body.weight;
          return route.fulfill({json: {ok:true}});
        }
        const responses = {
          me: {id: 1, username: 'admin', is_admin: true},
          site: {site_name: 'Node status test'},
          'admin/node-status': fixture,
        };
        return route.fulfill({json: responses[url.pathname.slice('/api/v1/'.length)] ?? []});
      }
      if (url.pathname === '/admin/node_status' || /^\/admin\/nodes\/\d+\/servers\/\d+\/terminal$/.test(url.pathname)) {
        return route.fulfill({path: path.join(dist, 'index.html')});
      }
      if (/^\/assets\/[\w.-]+$/.test(url.pathname)) return route.fulfill({path: path.join(dist, url.pathname)});
      return route.fulfill({status: 404});
    });
    await page.goto(base + '/admin/node_status');
    const section = page.locator('section.surface').filter({has: page.getByRole('heading', {name:'香港出口'})});
    const table = section.getByRole('table');
    await table.waitFor();
    assert.equal(await section.getByText('1 / 2 台在线').count(), 1);
    assert.equal(await page.getByText('0 / 0 台在线').count(), 1);
    await section.getByRole('button', {name:'香港出口'}).click();
    await table.waitFor({state:'hidden'});
    await section.getByRole('button', {name:'香港出口'}).click();
    await table.waitFor();
    const row = table.getByRole('row').filter({hasText:'香港 2'});
    assert.equal(await row.getByRole('link').count(), 0);
    const primaryPath = '/admin/nodes/10/servers/10/terminal';
    assert.equal(await section.locator('.node-actions a').getAttribute('href'), primaryPath);
    assert.equal(await page.getByText('配置终端', {exact:true}).count(), 0);
    await row.getByRole('button', {name:/修改.*权重/}).click();
    await row.getByRole('spinbutton').fill('7');
    // A probe refresh must not reset an unfinished weight edit.
    await page.getByRole('button', {name:'刷新', exact: true}).click();
    assert.equal(await row.getByRole('spinbutton').inputValue(), '7');
    await row.getByRole('button', {name:'保存', exact:true}).click();
    await row.getByRole('button', {name:/当前 7/}).waitFor();
    assert.deepEqual(writes, [{method:'PUT', path:'/api/v1/admin/nodes/10/servers/22/weight', body:{weight:7}}]);
    fixture[0].servers[1].terminal_configured = true;
    fixture[0].servers.push(member(23, '停用服务器', {enabled:false, terminal_configured:true}));
    await page.getByRole('button', {name:'刷新', exact:true}).click();
    await section.getByRole('button', {name:'打开终端'}).click();
    const dialog = page.getByRole('dialog');
    await dialog.waitFor();
    assert.deepEqual(await dialog.getByRole('link', {name:'打开终端'}).evaluateAll(links => links.map(a => a.getAttribute('href'))),
      [primaryPath, '/admin/nodes/10/servers/22/terminal']);
    await page.keyboard.press('Escape');
    await dialog.waitFor({state:'hidden'});
    const solo = page.locator('section.surface').filter({has: page.getByRole('heading', {name:'东京出口'})});
    assert.equal(await solo.getByRole('link').count(), 0);
    assert.equal(await solo.getByRole('button', {name:'打开终端'}).count(), 0);
    await page.setViewportSize({width:390,height:844});
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
    await page.goto(base + primaryPath + '?settings=1');
    await page.getByText('页面不存在', {exact:true}).waitFor();
    assert.equal(await page.getByRole('textbox').count(), 0);
    assert.deepEqual(terminalReads, []);
    await page.goto(base + '/admin/nodes/12/servers/12/terminal');
    await page.getByText('服务器终端不可用', {exact:true}).waitFor();
    assert.equal(await page.getByRole('textbox').count(), 0);
    await page.route('https://console.example.test/terminal', route => route.fulfill({contentType:'text/html', body:'<h1>Fixture console</h1>'}));
    await page.goto(base + primaryPath);
    await page.getByRole('heading', {name:'Fixture console'}).waitFor();
    assert.deepEqual(terminalReads, [['GET','/api/v1/admin/nodes/12/servers/12/terminal'], ['GET','/api/v1' + primaryPath]]);
    assert.deepEqual(errors, []);
    console.log('Node status: member identity, weight edits across refresh, offline consoles, chooser and mobile layout passed.');
  } finally {
    await browser.close();
  }
}
main().catch(error => {console.error(error); process.exitCode=1;});
