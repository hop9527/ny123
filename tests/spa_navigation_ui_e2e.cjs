// Build web first and make Playwright available on NODE_PATH.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require('playwright');

const dist = path.resolve(__dirname, '../web/dist');
const termsURL = 'https://terms.example.test/policy';
const fixtures = {
  me: { id: 1, username: 'fixture@example.test', is_admin: false },
  site: { site_name: 'Fixture Panel' },
  profile: [],
  'profile/auto-renew': [],
  orders: { items: [], total: 0 },
  tickets: {
    items: ['low', 'medium', 'high'].map((priority, i) => ({
      id: i + 1, title: priority, priority, status: 'waiting_staff', updated_at: '2026-01-01T00:00:00Z',
    })),
    total: 3,
  },
  'tickets/config': { captcha_mode: 'off' },
  registration: { enabled: true, email_verification: false, captcha_mode: 'off', terms_url: termsURL },
};
const contentTypes = { '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.html': 'text/html; charset=utf-8' };
// The simulated earlier build has its own asset URLs and has lost its orders chunk.
let servePreviousEntry = false;
const server = http.createServer((req, res) => {
  const pathname = new URL(req.url, 'http://localhost').pathname;
  if (pathname.startsWith('/api/v1/')) {
    const fixture = fixtures[pathname.slice('/api/v1/'.length)];
    res.writeHead(fixture ? 200 : 404, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
    return res.end(JSON.stringify(fixture ?? {}));
  }
  const assetPath = pathname.replace(/^\/previous-assets\//, '/assets/');
  const asset = assetPath.startsWith('/assets/');
  if (/^\/previous-assets\/OrdersView-[^/]+\.js$/.test(pathname)) {
    res.writeHead(404);
    return res.end();
  }
  const file = asset ? path.resolve(dist, '.' + assetPath) : path.join(dist, 'index.html');
  if (!file.startsWith(dist + path.sep) || !fs.statSync(file, { throwIfNoEntry: false })?.isFile()) {
    res.writeHead(404);
    return res.end();
  }
  res.writeHead(200, {
    'Content-Type': contentTypes[path.extname(file)] || 'application/octet-stream',
    'Cache-Control': asset ? 'public, max-age=31536000, immutable' : 'no-store',
  });
  if (!asset && servePreviousEntry) {
    return res.end(fs.readFileSync(file, 'utf8').replaceAll('/assets/', '/previous-assets/'));
  }
  fs.createReadStream(file).pipe(res);
});

async function verifyChunkRecovery(browser, base, direct) {
  const page = await browser.newPage();
  page.setDefaultTimeout(10000);
  const target = direct ? '/orders?payment=return' : '/orders';
  const documents = [];
  page.on('request', request => {
    if (request.resourceType() === 'document') documents.push(request.url().slice(base.length));
  });
  try {
    servePreviousEntry = true;
    if (direct) {
      await page.goto(base + target);
    } else {
      await page.goto(base + '/profile');
      await page.locator('.el-descriptions').waitFor();
      await page.locator('nav a[href="/orders"]').click();
    }
    await page.getByText('页面资源加载失败', { exact: true }).waitFor();
    const retry = page.getByRole('link', { name: '重新加载此页' });
    assert.equal(await retry.evaluate(link => link.href), base + target);
    assert.deepEqual(documents, [direct ? target : '/profile'], 'a failed chunk should wait for a user retry');

    servePreviousEntry = false;
    await retry.click();
    await page.locator('.el-table').waitFor();
    assert.equal(page.url(), base + target);
    assert.deepEqual(documents, [direct ? target : '/profile', target], 'retry should fetch the new document');
    if (direct) await page.getByText('已从支付页面返回', { exact: false }).waitFor();
  } finally {
    servePreviousEntry = false;
    await page.close();
  }
}

async function verifyTicketTheme(page) {
  const colors = el => {
    const style = getComputedStyle(el);
    return [style.backgroundColor, style.color];
  };
  const root = page.locator('html');
  const dark = await root.evaluate(colors);
  await page.getByRole('button', { name: '切换浅色模式' }).click();
  const light = await root.evaluate(colors);
  assert.notDeepEqual(light, dark);
  await page.locator('nav a[href="/tickets"]').click();
  await page.locator('.priority-label.high').waitFor();
  assert.deepEqual(await root.evaluate(colors), light, 'loading tickets must preserve the light page colors');
  for (const [priority, background, text] of [
    ['low', 'rgb(233, 244, 255)', 'rgb(50, 111, 176)'],
    ['medium', 'rgb(255, 247, 223)', 'rgb(149, 114, 35)'],
    ['high', 'rgb(255, 237, 240)', 'rgb(180, 78, 96)'],
  ]) {
    assert.deepEqual(await page.locator('.priority-label.' + priority).evaluate(colors), [background, text]);
  }
  await page.getByRole('button', { name: '切换深色模式' }).click();
  assert.deepEqual(await root.evaluate(colors), dark);
  assert.deepEqual(await page.locator('.priority-label.high').evaluate(colors),
    ['rgba(248, 137, 151, 0.16)', 'rgb(239, 153, 162)'], 'dark theme should use its own high-priority badge colors');
  await page.getByRole('button', { name: '切换浅色模式' }).click();
  await page.goBack();
  await page.getByText('已从支付页面返回', { exact: false }).waitFor();
  assert.deepEqual(await root.evaluate(colors), light, 'leaving tickets must preserve the light page colors');
}

async function run() {
  assert.ok(fs.existsSync(path.join(dist, 'index.html')), 'build the SPA before running this test');
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const base = 'http://127.0.0.1:' + server.address().port;
  let browser;
  try {
    browser = await chromium.launch({ headless: true, executablePath: process.env.NEKOPASS_BROWSER });
    const context = await browser.newContext();
    const page = await context.newPage();
    page.setDefaultTimeout(10000);
    const errors = [], documents = [], resources = [];
    let siteRequests = 0;
    page.on('pageerror', err => errors.push(err.message));
    page.on('request', request => {
      const url = new URL(request.url());
      if (request.resourceType() === 'document') documents.push(url.pathname + url.search);
      if (/\.(js|css)$/.test(url.pathname)) resources.push(url.pathname);
      if (url.pathname === '/api/v1/site') siteRequests++;
    });

    await page.goto(base + '/profile');
    await page.locator('.el-descriptions').waitFor();
    await page.locator('.brand-site-name').filter({ hasText: 'Fixture Panel' }).waitFor();
    const shell = await page.evaluateHandle(() => ({
      header: document.querySelector('.topbar'),
      sidebar: document.querySelector('.sidebar'),
    }));
    const initialResources = new Set(resources);
    assert.ok([...initialResources].some(url => url.endsWith('.css')));
    assert.ok([...initialResources].some(url => url.endsWith('.js')));
    const initialRequestCount = resources.length;

    await page.locator('nav a[href="/orders"]').click();
    await page.waitForURL(base + '/orders');
    await page.locator('.el-table').waitFor();
    await page.goBack();
    await page.locator('.el-descriptions').waitFor();
    assert.equal(page.url(), base + '/profile');
    await page.goForward();
    await page.locator('.el-table').waitFor();
    assert.equal(page.url(), base + '/orders');
    assert.deepEqual(documents, ['/profile'], 'click, back and forward should reuse the document');
    assert.ok(await page.evaluate(first =>
      first.header === document.querySelector('.topbar') && first.sidebar === document.querySelector('.sidebar'), shell),
      'the original header and sidebar should remain mounted');
    assert.equal(siteRequests, 1, 'a route change should reuse site configuration');
    assert.deepEqual(resources.slice(initialRequestCount).filter(url => initialResources.has(url)), [],
      'the initial JS and CSS should not be requested again');

    // A modified click on the real sidebar link must keep the current view in place.
    const newTab = context.waitForEvent('page');
    await page.locator('nav a[href="/profile"]').click({ modifiers: ['ControlOrMeta'] });
    const profile = await newTab;
    await profile.waitForURL(base + '/profile');
    await profile.locator('.el-descriptions').waitFor();
    assert.equal(page.url(), base + '/orders');
    await profile.close();

    // Open a URL with a query directly, then return to it through browser history.
    await page.goto(base + '/orders?payment=return');
    const returned = page.getByText('已从支付页面返回', { exact: false });
    await returned.waitFor();
    await page.locator('nav a[href="/profile"]').click();
    await page.locator('.el-descriptions').waitFor();
    await page.goBack();
    await returned.waitFor();
    assert.equal(page.url(), base + '/orders?payment=return');
    assert.deepEqual(documents, ['/profile', '/orders?payment=return']);
    await verifyTicketTheme(page);
    assert.deepEqual(documents, ['/profile', '/orders?payment=return'], 'ticket navigation should reuse the document');

    // Keep the external terms link fully local using a browser response fixture.
    await context.route(termsURL, route => route.fulfill({ contentType: 'text/html', body: '<h1>Fixture terms</h1>' }));
    await page.goto(base + '/register');
    const termsTab = context.waitForEvent('page');
    await page.getByRole('link', { name: '用户条款' }).click();
    const terms = await termsTab;
    await terms.getByRole('heading', { name: 'Fixture terms' }).waitFor();
    assert.equal(terms.url(), termsURL);
    assert.equal(page.url(), base + '/register');
    assert.deepEqual(errors, []);
    await verifyChunkRecovery(browser, base, false);
    await verifyChunkRecovery(browser, base, true);
    console.log('PASS single-document navigation, ticket theme isolation, shared assets and shell, history, direct query URLs, native links and recovery from expired chunks');
  } finally {
    if (browser) await browser.close();
    await new Promise(resolve => server.close(resolve));
  }
}

run().catch(err => { console.error(err); process.exitCode = 1; });
