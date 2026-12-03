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
  site: { site_name: 'Fixture Panel', copyright_number: 'TEST-0001' },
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
const contentTypes = { '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.ico': 'image/x-icon', '.html': 'text/html; charset=utf-8' };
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
  const file = asset || pathname === '/favicon.ico' ? path.resolve(dist, '.' + assetPath) : path.join(dist, 'index.html');
  if (!file.startsWith(dist + path.sep) || !fs.statSync(file, { throwIfNoEntry: false })?.isFile()) {
    res.writeHead(404);
    return res.end();
  }
  res.writeHead(200, {
    'Content-Type': contentTypes[path.extname(file)] || 'application/octet-stream',
    'Cache-Control': asset ? 'public, max-age=31536000, immutable' : 'no-store',
  });
  if (path.extname(file) === '.html' && servePreviousEntry) {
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
  async function checkStatusColors(darkMode) {
    const sheet = fs.readFileSync(path.resolve(__dirname, '../web/node_modules/element-plus/theme-chalk',
      darkMode ? 'dark/css-vars.css' : 'el-var.css'), 'utf8');
    const official = Object.fromEntries([...sheet.matchAll(/(--el-color-(?:success|warning|danger)(?:-(?:light|dark)-\d+)?):([^;}]+)/g)]
      .map(([, name, value]) => [name, value.trim()]));
    assert.ok(Object.keys(official).length >= 18);
    const actual = await root.evaluate((el, names) => Object.fromEntries(
      names.map(key => [key, getComputedStyle(el).getPropertyValue(key).trim()])), Object.keys(official));
    assert.deepEqual(actual, official, 'the page inherits the installed Element Plus semantic palette');
    for (const [priority, token] of [['medium','warning'], ['high','danger']]) {
      const expected = await root.evaluate((el, token) => {
        const sample = document.createElement('span');
        sample.style.backgroundColor = 'var(--el-color-' + token + '-light-9)';
        sample.style.color = 'var(--el-color-' + token + '-dark-2)';
        el.appendChild(sample);
        const values = [getComputedStyle(sample).backgroundColor, getComputedStyle(sample).color];
        sample.remove();
        return values;
      }, token);
      assert.deepEqual(await page.locator('.priority-label.' + priority).evaluate(colors), expected);
    }
  }
  const dark = await root.evaluate(colors);
  await page.getByRole('button', { name: '切换浅色模式' }).click();
  const light = await root.evaluate(colors);
  assert.notDeepEqual(light, dark);
  await page.locator('nav a[href="/tickets"]').click();
  await page.locator('.priority-label.high').waitFor();
  assert.deepEqual(await root.evaluate(colors), light, 'loading tickets must preserve the light page colors');
  assert.deepEqual(await page.locator('.priority-label.low').evaluate(colors), ['rgb(233, 244, 255)', 'rgb(50, 111, 176)']);
  await checkStatusColors(false);
  await page.getByRole('button', { name: '切换深色模式' }).click();
  assert.deepEqual(await root.evaluate(colors), dark);
  await checkStatusColors(true);
  await page.getByRole('button', { name: '切换浅色模式' }).click();
  await page.goBack();
  await page.getByText('已从支付页面返回', { exact: false }).waitFor();
  assert.deepEqual(await root.evaluate(colors), light, 'leaving tickets must preserve the light page colors');
}

async function verifyLoginView(browser, base) {
  const context = await browser.newContext();
  try {
    const page = await context.newPage();
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    page.setDefaultTimeout(10000);
    const email = 'login@example.test';
    const next = '/orders?payment=return';
    const url = new URL('/login', base);
    url.search = new URLSearchParams({ email, next }).toString();
    const username = page.locator('input[autocomplete="username"]');
    const password = page.locator('input[autocomplete="current-password"]');
    const login = page.getByRole('button', { name: '登录', exact: true });
    const register = page.locator('a[href="/register"]');
    const favicon = page.locator('link[rel="icon"]');
    const brand = page.getByRole('heading', {level:1,name:'fast_n3'});
    await page.goto(url.href);
    const iconURL = base + '/favicon.ico';
    const iconFile = await context.request.get(iconURL);
    assert.equal(iconFile.status(), 200);
    assert.deepEqual([...(await iconFile.body()).subarray(0, 4)], [0, 0, 1, 0]);
    let loginLogo;
    for (const [width,height,theme] of [[1440,900,'light'],[1440,900,'dark'],[360,740,'light'],[360,740,'dark']]) {
      await page.setViewportSize({width,height});
      await page.getByRole('button',{name:theme==='light'?'切换浅色模式':'切换深色模式'}).click();
      await page.reload();
      await brand.waitFor();
      await register.waitFor();
      assert.match(await page.title(), /fast_n3/i);
      assert.equal(await favicon.evaluate(link => link.href), iconURL);
      const logo = brand.locator('img');
      await logo.evaluate(img => img.decode());
      loginLogo = await logo.evaluate(img => img.currentSrc);
      assert.equal(await page.locator('html').evaluate(el => el.classList.contains('dark')), theme === 'dark');
      if (theme === 'dark') {
        for (const selector of ['html', '.sign-in']) {
          assert.equal(await page.locator(selector).evaluate(el => getComputedStyle(el).backgroundColor), 'rgb(24, 27, 28)');
        }
        assert.equal((await page.locator('meta[name="theme-color"]').getAttribute('content')).toLowerCase(), '#181b1c');
      }
      assert.equal(await username.inputValue(), email);
      assert.equal(await password.getAttribute('type'), 'password');
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, theme+' '+width+'px overflow');
      const buttonContrast = await login.evaluate(button => {
        const luminance = element => {
          const rgb = getComputedStyle(element).backgroundColor.match(/[\d.]+/g).slice(0,3);
          const [r,g,b] = rgb.map(n => Number(n)/255).map(c => c <= .04045 ? c/12.92 : ((c+.055)/1.055)**2.4);
          return .2126*r + .7152*g + .0722*b;
        };
        const buttonLight = luminance(button);
        const pageLight = luminance(button.closest('main'));
        return (Math.max(buttonLight,pageLight)+.05)/(Math.min(buttonLight,pageLight)+.05);
      });
      assert.ok(buttonContrast >= 3, theme+' login action should stand out from the surrounding panel');
      for (const control of [username,password,login,register]) {
        const box = await control.boundingBox();
        assert.ok(box && box.width && box.x >= 0 && box.x + box.width <= width + 1, 'form control outside the viewport');
      }
    }
    await register.click();
    await page.waitForURL(base + '/register');
    assert.equal(await favicon.evaluate(link => link.href), iconURL);
    assert.equal(await page.locator('.brand-logo--large').evaluate(async img => { await img.decode(); return img.currentSrc; }), loginLogo);
    await page.getByRole('link', {name:'已有账号，返回登录'}).click();
    await page.waitForURL(base + '/login');
    assert.equal(await favicon.evaluate(link => link.href), iconURL);
    await page.route('**/api/v1/registration', route => route.fulfill({json:{enabled:false}}));
    await Promise.all([
      page.waitForResponse(res => new URL(res.url()).pathname === '/api/v1/registration'),
      page.goto(url.href),
    ]);
    assert.equal(await register.count(), 0);
    const requests = [];
    await page.route('**/api/v1/login', route => {
      requests.push(route.request().postDataJSON());
      if (requests.length === 1) return route.fulfill({status:401,json:{error:'账号或密码错误'}});
      return route.fulfill({json:fixtures.me});
    });
    await password.fill('fixture-invalid');
    await password.press('Enter');
    await page.getByText('账号或密码错误', {exact:true}).waitFor();
    assert.equal(page.url(), url.href);
    await password.fill('fixture-valid');
    await login.click();
    await page.waitForURL(base + next);
    await page.getByText('已从支付页面返回', {exact:false}).waitFor();
    assert.equal(await favicon.evaluate(link => link.href), iconURL);
    assert.equal(await page.locator('.topbar .brand-logo--small').evaluate(async img => { await img.decode(); return img.currentSrc; }), loginLogo);
    assert.deepEqual(requests, [{username:email,password:'fixture-invalid'},{username:email,password:'fixture-valid'}]);
    assert.deepEqual(errors, []);
  } finally {
    await context.close();
  }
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
    const footer = page.getByRole('contentinfo', { name: '系统版权' });
    await footer.getByText('© ' + new Date().getFullYear() + ' Fixture Panel', { exact: true }).waitFor();
    assert.ok((await footer.innerText()).includes(fixtures.site.copyright_number));
    assert.equal(await footer.evaluate(el => {
      const rect = el.getBoundingClientRect();
      return rect.height === 100 && Math.abs(rect.bottom - innerHeight) < 1;
    }), true, 'on a short orders page the 100px footer reaches the bottom of the viewport');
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
    await verifyLoginView(browser, base);
    await verifyChunkRecovery(browser, base, false);
    await verifyChunkRecovery(browser, base, true);
    console.log('PASS responsive branded login, sign-in and registration links, single-document navigation, ticket themes and recovery from expired chunks');
  } finally {
    if (browser) await browser.close();
    await new Promise(resolve => server.close(resolve));
  }
}

run().catch(err => { console.error(err); process.exitCode = 1; });
