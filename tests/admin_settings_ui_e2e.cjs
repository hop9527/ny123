// Build web first. This browser test mocks the API: system settings with the
// panel URL as the node connection address and an optional direct endpoint.
const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require('playwright');

const dist = path.resolve(__dirname, '../web/dist');
const base = 'https://panel.example.test';
const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' wss://panel.example.test; frame-ancestors 'none'";
const settings = {
  telegram: {enabled: false, token: '', admin_ids: [], notification_chat_ids: [], statistics_days: 7},
  force_invite: false, terms_url: '', privacy_url: '', registration_email_verification: true, registration_enabled: false,
  captcha_mode: 'image', smtp: {host: '', port: 587, security: 'starttls', username: '', password: '', from: '', from_name: ''},
  referral_enabled: false, referral_mode: 'first', referral_rate: '15', proxy_trusted_cidrs: [], proxy_nyanpass_compat: false,
  target_deny_cidrs: [], site_name: 'Settings test', panel_url: '', agent_host: '', agent_port: 9443, agent_transport: 'plain',
  installer_url: 'auto', release_base_url: 'auto', agent_version: 'latest', install_token_minutes: 30,
};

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
    const page = await browser.newPage({viewport: {width: 1200, height: 900}});
    const errors = [];
    page.on('pageerror', e => errors.push(e.message));
    page.on('console', m => { if (m.type() === 'error' && /Content Security Policy/i.test(m.text())) errors.push(m.text()); });
    const saved = [];
    let stored = {...settings};
    await page.route(base + '/**', async route => {
      const url = new URL(route.request().url());
      if (url.pathname.startsWith('/api/v1/')) {
        const api = url.pathname.slice('/api/v1/'.length);
        if (api === 'admin/settings' && route.request().method() === 'PUT') {
          stored = route.request().postDataJSON();
          saved.push(stored);
          return route.fulfill({json: stored});
        }
        const responses = {
          me: {id: 1, username: 'admin', is_admin: true}, site: {site_name: stored.site_name, copyright_number: stored.copyright_number},
          'admin/settings': {settings: stored, api_key_configured: false, agent_listener: {address: '0.0.0.0:9443', mode: 'plain'}, telegram_status: {state: 'disabled'}},
          'admin/updates/panel': {supported: false, current_version: 'b'.repeat(40), task: null},
        };
        return route.fulfill({json: responses[api] ?? {}});
      }
      if (url.pathname === '/admin/settings') return route.fulfill({path: path.join(dist, 'index.html'), headers: {'Content-Security-Policy': csp}});
      if (/^\/assets\/[\w.-]+$/.test(url.pathname)) return route.fulfill({path: path.join(dist, url.pathname), headers: {'Content-Security-Policy': csp}});
      return route.fulfill({status: 404});
    });

    await page.goto(base + '/admin/settings');
    await page.getByText('节点直连地址（可选，用于加速上报）', {exact: true}).waitFor();
    // The direct endpoint is an optional group; the old Agent address fields are gone.
    for (const label of ['直连域名 / IP', '直连端口', '直连方式']) assert.equal(await page.getByText(label, {exact: true}).count(), 1, label);
    for (const old of ['Agent 主控域名 / IP', 'Agent 控制端口']) assert.equal(await page.getByText(old).count(), 0, old);
    assert.match(await page.locator('.direct-endpoint-tip').innerText(), /留空时节点只通过面板地址连接.*连不通的节点继续使用面板地址/s);
    const direct = page.getByPlaceholder('留空则只用面板地址');
    assert.equal(await direct.inputValue(), '');
    const shots = process.env.NEKOPASS_UI_SCREENSHOT_DIR;
    if (shots) await page.screenshot({path: path.join(shots, 'settings-connection.png'), fullPage: true});
    assert.match(await page.locator('.settings-form').first().innerText(), /反向代理需放行 WebSocket/);

    // Saving reloads the settings; wait until the page is idle again.
    const saveButton = page.getByRole('button', {name: '保存设置'}).first();
    async function save(count) {
      await saveButton.click();
      await until(() => saved.length === count, 'settings saved');
      await until(async () => !(await saveButton.getAttribute('class')).includes('is-loading'), 'save finished');
      return saved[count - 1];
    }

    // "Use the current address" fills only the panel URL.
    await page.getByRole('button', {name: '填入当前面板地址'}).click();
    const copyrightField = page.getByRole('textbox', {name: '系统版权编号'});
    const footer = page.getByRole('contentinfo', {name: '系统版权'});
    await copyrightField.fill('TEST-0001');
    assert.equal(await page.getByPlaceholder('https://panel.example.com').inputValue(), base);
    assert.equal(await direct.inputValue(), '');
    let body = await save(1);
    assert.equal(body.copyright_number, 'TEST-0001');
    await footer.getByText(/TEST-0001/).waitFor();
    assert.equal(body.panel_url, base);
    assert.equal(body.agent_host, '');
    await page.getByText('系统设置已保存').first().waitFor();

    // A direct endpoint can be added and removed again.
    await direct.fill('203.0.113.9');
    await copyrightField.fill('');
    body = await save(2);
    assert.equal(body.copyright_number, '');
    await footer.getByText(/TEST-0001/).waitFor({state: 'detached'});
    assert.equal(body.agent_host, '203.0.113.9');
    assert.equal(body.agent_port, 9443);
    assert.equal(await direct.inputValue(), '203.0.113.9');
    await direct.fill('');
    body = await save(3);
    assert.equal(body.agent_host, '');
    assert.equal(await direct.inputValue(), '');

    // The installation tab explains the short command.
    await page.getByRole('tab', {name: '节点安装'}).click();
    await page.getByText("bash <(curl -fsSL '面板地址/install.sh') …", {exact: true}).waitFor();

    // Mobile: the form fits the screen.
    await page.getByRole('tab', {name: '站点与连接'}).click();
    await page.setViewportSize({width: 390, height: 844});
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
    assert.ok(await direct.isVisible());
    if (shots) {
      await page.waitForTimeout(400); // the menu slides away after the resize
      await page.screenshot({path: path.join(shots, 'settings-connection-mobile.png'), fullPage: true});
    }
    assert.deepEqual(errors, []);
    console.log('Settings: panel URL as node address, optional direct endpoint, save with and without it, install tip and mobile layout passed.');
  } finally {
    await browser.close();
  }
}
main().catch(error => {console.error(error); process.exitCode = 1;});
