// Build web first. Synthetic data is confined to this local browser fixture.
const {chromium}=require('playwright');
const assert=require('node:assert/strict');
const http=require('node:http'),fs=require('node:fs'),path=require('node:path');
const echarts=require('../web/node_modules/echarts');
const root=path.resolve(__dirname,'../web/dist');
const pages=new Set(['/admin','/admin/nodes','/admin/users','/admin/announcements','/admin/tickets','/admin/orders']);
const server=http.createServer((req,res)=>{
 const name=new URL(req.url,'http://localhost').pathname,file=path.resolve(root,'.'+(pages.has(name)?'/index.html':name));
 if(!file.startsWith(root+path.sep)||!fs.existsSync(file)){res.writeHead(404);res.end();return}
 res.setHeader('Content-Type',({'.html':'text/html; charset=utf-8','.js':'text/javascript; charset=utf-8','.css':'text/css','.svg':'image/svg+xml'})[path.extname(file)]||'application/octet-stream');fs.createReadStream(file).pipe(res);
});

function defaultChartColors(dark) {
 const reference=echarts.init(null,dark?'dark':undefined,{renderer:'svg',ssr:true,width:400,height:220});
 try {
  reference.setOption({animation:false,legend:{bottom:0},tooltip:{trigger:'axis'},xAxis:{data:['a','b']},yAxis:{},
   series:['下载','上传'].map(name=>({type:'line',name,data:[1,2]}))});
  const option=reference.getOption();
  return [...[0,1].map(seriesIndex=>reference.getVisual({seriesIndex},'color')),
   option.tooltip[0].backgroundColor,option.legend[0].textStyle.color];
 } finally { reference.dispose(); }
}

async function checkGroupedTraffic(traffic, payload, count) {
 const hourly = payload.range === '24h';
 assert.equal(payload.unit, 'bytes');
 await traffic.getByText(hourly ? /每小时累计流量/ : /每日累计流量/).waitFor();
 const plot = traffic.getByRole('img', {name:/全网上传下载流量趋势/});
 const tooltip = traffic.locator('.dashboard-chart-tooltip');
 const axisLabels = plot.locator('svg text').filter({hasText:hourly ? /^\d{2}时$/ : /^\d{1,2}月\d{1,2}日$/});
 await axisLabels.first().waitFor();
 assert.equal(await plot.locator('svg text').filter({hasText:/^\d{2}:\d{2}$/}).count(), 0, 'no minute ticks in aggregated views');
 await plot.focus();
 await plot.press('Escape');
 assert.equal(payload.traffic.length, count);
 for (const [index,point] of payload.traffic.entries()) {
  const local = new Date((point.at + 8 * 3600) * 1000);
  const date = local.getUTCFullYear() + '年' + (local.getUTCMonth()+1) + '月' + local.getUTCDate() + '日';
  const hour = local.getUTCHours(), pad = n => String(n).padStart(2,'0');
  const label = hourly ? date + ' ' + pad(hour) + '时至' + pad(hour+1) + '时' : date + ' · 当日累计';
  await plot.press('ArrowRight');
  await tooltip.getByText(label + (index === count-1 ? '（统计中）' : ''), {exact:true}).waitFor();
  assert.equal(await tooltip.getByText(/bps$/).count(), 0, 'bucket traffic is a byte count');
  if (!hourly && index === 1) {
   await tooltip.getByText('256.00 MiB', {exact:true}).waitFor();
   await tooltip.getByText('128.00 MiB', {exact:true}).waitFor();
  }
 }
 await plot.press('Escape');
}

async function checkHoverLines(page, traffic, dark) {
 const plot=traffic.getByRole('img',{name:/全网上传下载流量趋势/});
 const tooltip=traffic.locator('.dashboard-chart-tooltip');
 const [rx,tx,tooltipBackground,legendText]=await plot.evaluate((host,colors)=>{
  const probe=host.ownerDocument.createElement('span');
  host.appendChild(probe);
  const results=colors.map(color=>{probe.style.color=color;return getComputedStyle(probe).color;});
  probe.remove();
  return results;
 },defaultChartColors(dark));
 const legend=plot.locator('svg text').filter({hasText:/^下载$/});
 await legend.waitFor();
 assert.equal(await legend.evaluate(el=>getComputedStyle(el).fill),legendText,'native legend uses the ECharts theme');
 const chartBox=await plot.boundingBox(),legendBox=await legend.boundingBox();
 assert.ok(legendBox.y > chartBox.y+chartBox.height*.7,'legend belongs below the plot');
 function readLines(){
  return plot.evaluate((host,colors)=>colors.map(color=>{
   const path=[...host.querySelectorAll('svg path')].find(el=>getComputedStyle(el).stroke===color && el.getBoundingClientRect().width>100 && el.getAttribute('d')?.includes('L'));
   if(!path)return null;
   const point=path.getPointAtLength(path.getTotalLength()*.45).matrixTransform(path.getScreenCTM());
   return {shape:path.getAttribute('d'),x:point.x,y:point.y};
  }),[rx,tx]);
 }
 const lines=await readLines();
 assert.ok(lines.every(Boolean),'both series use the official palette');
 for(const line of lines){
  await page.mouse.move(line.x,line.y);
  await tooltip.waitFor();
  assert.equal(await tooltip.evaluate(el=>getComputedStyle(el).backgroundColor),tooltipBackground,'default tooltip surface');
  assert.ok(await plot.evaluate((host,lines)=>{
   const paths=[...host.querySelectorAll('svg path')];
   return lines.every(line=>{
    const path=paths.find(el=>el.getAttribute('d')===line.shape);
    if(!path)return false;
    const style=getComputedStyle(path);
    return style.stroke!=='none' && Number(style.opacity)>0 && Number(style.strokeOpacity)>0 && parseFloat(style.strokeWidth)>0;
   });
  },lines),'both traffic lines stay visible on pointer hover');
  await page.mouse.move(0,0);
  await tooltip.waitFor({state:'hidden'});
 }
 // Click the actual SVG legend. A toggle can change the automatic Y scale.
 const clickLegend=()=>page.mouse.click(legendBox.x+legendBox.width/2,legendBox.y+legendBox.height/2);
 await clickLegend();
 await page.waitForFunction(color=>![...document.querySelectorAll('.dashboard-plot svg path')].some(el=>el.getBoundingClientRect().width>100 && getComputedStyle(el).stroke===color),rx);
 assert.ok((await readLines())[1],'hiding downloads leaves uploads visible');
 await plot.focus();
 await plot.press('ArrowRight');
 await tooltip.getByText('上传',{exact:true}).waitFor();
 assert.equal(await tooltip.getByText('下载',{exact:true}).count(),0,'keyboard navigation respects the native legend selection');
 await plot.press('Escape');
 await clickLegend();
 await page.mouse.move(0,0);
 await page.waitForFunction(color=>[...document.querySelectorAll('.dashboard-plot svg path')].some(el=>el.getBoundingClientRect().width>100 && getComputedStyle(el).stroke===color),rx);
}

(async()=>{
 await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));let browser;
 try{
  browser=await chromium.launch({headless:true,...(process.env.NEKOPASS_BROWSER?{executablePath:process.env.NEKOPASS_BROWSER}:{})});
  const page=await browser.newPage({viewport:{width:1720,height:1080}}),errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  await page.addInitScript(()=>localStorage.setItem('nekopass-theme-v3','dark'));
  let revision=0,active=0,maxActive=0,empty=false;const ranges=[],requests=[],responses=new Map();
  function dashboard(range){
   const now=Date.now(),at=Math.floor(now/1000),day=Math.floor((at+28800)/86400)*86400-28800;
   const metrics={sampled_at:at,cpu_ready:true,cpu_percent:18.4,memory_ready:true,memory_total:4*1024**3,memory_used:2*1024**3,disk_ready:true,disk_total:40*1024**3,disk_used:10*1024**3,network_ready:true,rx_mbps:7,tx_mbps:9,forwarded_ready:true,forwarded_download_mbps:.25,forwarded_upload_mbps:1500,uptime_ready:true,uptime_seconds:12*86400};
   const rate=range==='1h';
   const step=range==='1h'?60:range==='24h'?3600:86400;
   const length={ '1h':60, '24h':24, '7d':7, '30d':30 }[range];
   const last=step===86400?day:Math.floor(at/step)*step;
   const traffic=Array.from({length},(_,i)=>{
    const timestamp=last-(length-1-i)*step;
    if(rate)return {at:timestamp,rx:.5+i,tx:2250+i};
    if(step===86400){
     if(i===1)return {at:timestamp,rx:256*1024**2,tx:128*1024**2};
     return {at:timestamp,rx:i===0?512*1024:(i+1)*1024**3,tx:(i+2)*1024**3};
    }
    if(i===0)return {at:timestamp,rx:256*1024,tx:1.5*1024**3};
    if(i===2)return {at:timestamp,rx:null,tx:0};
    return {at:timestamp,rx:Math.round((200+i*15+Math.sin(i)*90)*1024**2),tx:Math.round((100+i*9+Math.sin(i)*40)*1024**2)};
   });
   return {generated_at:new Date(now+revision).toISOString(),timezone:'Asia/Shanghai',range,unit:rate?'mbps':'bytes',stats:{users:1284+revision,new_users:12,nodes:20,enabled_nodes:20,online_nodes:18,offline_nodes:2,rules:312,connections:8642,recharge_cents:128000,recharge_orders:24,waiting_tickets:empty?0:3,high_tickets:empty?0:1,medium_tickets:empty?0:1,low_tickets:empty?0:1,today_rx:864*1024**3,today_tx:1.02*1024**4,traffic_ready:!empty},traffic:empty?[]:traffic,nodes:empty?[]:['香港 01','香港 02','东京 01','新加坡 01','洛杉矶 01'].map((name,i)=>({id:i+1,name,enabled:true,online:i!==1,metrics:i===1?null:{...metrics,cpu_percent:18+i*9},history:Array.from({length:20},(_,j)=>({at:at-100+j*5,cpu:15+i*9+j/4+Math.sin(j)*3,memory:50+i+j/6,disk:25,disk_read:0,disk_write:0}))})),orders:empty?[]:[['recharge',10000,'paid'],['purchase',6000,'paid'],['renewal',12000,'paid'],['recharge',20000,'pending']].map((v,i)=>({id:i+1,order_no:'R-fixture-'+i,user_id:1024-i,username:'用户 #'+(1024-i),kind:v[0],amount_cents:v[1],status:v[2],created_at:new Date(now-i*3600000).toISOString()})),host:{...metrics,cpu_percent:12.6,memory_total:2*1024**3,memory_used:834*1024**2}};
  }
  await page.route('**/api/v1/**',async route=>{
   const url=new URL(route.request().url()),endpoint=url.pathname;requests.push(url.pathname+url.search);
   if(endpoint.endsWith('/me'))return route.fulfill({json:{id:1,username:'管理员',is_admin:true}});
   if(endpoint.endsWith('/admin/dashboard')){
    const range=url.searchParams.get('range')||'24h';ranges.push(range);active++;maxActive=Math.max(maxActive,active);await new Promise(r=>setTimeout(r,80));const data=dashboard(range);responses.set(range,data);active--;return route.fulfill({json:data});
   }
   if(endpoint.endsWith('/admin/nodes'))return route.fulfill({json:[{id:1,name:'在线节点',enabled:true,online:true,public_address:'example.test',group_ids:[],allowed_ingress_ids:[],network_interfaces:[],tunnel_security:'none',update_status:null,update_supported:true,agent_version:'dev',sync_error:'',applied_revision:1,config_revision:1,ingress_enabled:true,port_min:1024,port_max:65535},{id:2,name:'离线节点',enabled:true,online:false,group_ids:[],allowed_ingress_ids:[],network_interfaces:[],tunnel_security:'none',update_status:null,sync_error:'',applied_revision:1,config_revision:1,port_min:1024,port_max:65535}]});
   if(endpoint.endsWith('/admin/announcements')||endpoint.endsWith('/admin/tickets')||endpoint.endsWith('/admin/orders'))return route.fulfill({json:{items:[],total:0,page:1}});
   if(endpoint.endsWith('/admin/users')||endpoint.endsWith('/admin/plans')||endpoint.endsWith('/admin/node-groups'))return route.fulfill({json:[]});
   return route.fulfill({json:{site_name:'Nekopass'}});
  });
  const base='http://127.0.0.1:'+server.address().port;
  await page.goto(base+'/admin');await page.getByTestId('admin-overview').waitFor();
  assert.equal(await page.evaluate(()=>document.visibilityState),'visible');
  await page.waitForTimeout(11_000); // Stay idle beyond the former 10-second polling interval.
  assert.deepEqual(ranges,['24h'],'the overview loads once while idle');
  for(const text of ['后台概览','全网流量','待处理工单','服务器资源','最近订单','面板主机'])assert.equal(await page.getByText(text,{exact:true}).isVisible(),true,text);
  assert.equal(await page.locator('.dashboard-stat').count(),4);
  assert.ok((await page.getByTestId('dashboard-recharge').innerText()).includes('1,280.00'));
  const recharge=new URL(await page.getByTestId('dashboard-recharge').getAttribute('href'),base);assert.equal(recharge.searchParams.get('time_field'),'paid');assert.ok(recharge.searchParams.has('from'));
  assert.equal(await page.locator('.sidebar-pending-count').innerText(),'3');
  const traffic=page.getByTestId('dashboard-traffic-chart');
  const periods=page.getByRole('group',{name:'流量时间范围'});
  assert.deepEqual(await periods.getByRole('button').allTextContents(), ['近1小时','24 小时','7 天','30 天']);
  assert.equal(await periods.getByRole('button',{name:'24 小时'}).getAttribute('aria-pressed'),'true');
  const plot=traffic.getByRole('img',{name:/全网上传下载流量趋势/});
  await plot.locator('svg path').first().waitFor({state:'attached'});
  assert.ok(await plot.getAttribute('_echarts_instance_'),'traffic chart uses ECharts');
  assert.equal(await page.locator('.dashboard-stats .dashboard-spark[_echarts_instance_] svg').count(),4);
  assert.equal(await page.locator('.dashboard-resource .dashboard-spark[_echarts_instance_] svg').count(),8);
  await page.getByRole('img',{name:'最近五分钟今日充值金额'}).hover();
  await page.getByText('1280.00 元',{exact:true}).waitFor();
  await page.getByRole('img',{name:'CPU 最近采样趋势'}).first().hover();
  const cpuTooltipRow=page.getByText('CPU 最近采样趋势',{exact:true}).locator('..');
  await cpuTooltipRow.getByText(/^\d+(?:\.\d+)?%$/).waitFor();
  await page.mouse.move(0,0);
  await checkHoverLines(page,traffic,true);
  await traffic.getByText(/每小时累计流量/).waitFor();
  await plot.locator('svg text').filter({hasText:/GiB$/}).first().waitFor();
  const network=page.locator('.dashboard-network').first();
  await network.getByText(/9.00 Mbps/).waitFor();await network.getByText(/7.00 Mbps/).waitFor();
  await plot.focus();await plot.press('ArrowRight');
  const tooltip=traffic.locator('.dashboard-chart-tooltip');
  await tooltip.getByText('256.00 KiB',{exact:true}).waitFor();
  await tooltip.getByText('1.50 GiB',{exact:true}).waitFor();
  await plot.press('ArrowRight');await tooltip.getByText('290.73 MiB',{exact:true}).waitFor();
  await plot.press('ArrowRight');await tooltip.getByText('0 B',{exact:true}).waitFor();
  assert.equal(await tooltip.getByText('0 B',{exact:true}).count(),1,'missing samples remain distinct from measured zero');
  await plot.press('ArrowLeft');await tooltip.getByText('290.73 MiB',{exact:true}).waitFor();
  await plot.press('ArrowLeft');await tooltip.getByText('256.00 KiB',{exact:true}).waitFor();
  const hourlyTooltip=await tooltip.elementHandle();
  const lastHour = periods.getByRole('button',{name:'近1小时',exact:true});
  await lastHour.click();
  await traffic.getByText(/每分钟平均速率/).waitFor();
  assert.ok(await hourlyTooltip.evaluate(el=>!el.isConnected || getComputedStyle(el).visibility==='hidden' || getComputedStyle(el).opacity==='0'),
   'the hourly tooltip disappears when the minute range becomes active');
  await page.waitForFunction(()=>!document.querySelector('.dashboard-chart-empty'));
  assert.equal(await lastHour.getAttribute('aria-pressed'),'true');
  await plot.focus();await plot.press('ArrowRight');
  await tooltip.getByText('500.00 kbps',{exact:true}).waitFor();
  await tooltip.getByText('2.25 Gbps',{exact:true}).waitFor();
  await plot.press('ArrowRight');await tooltip.getByText('1.50 Mbps',{exact:true}).waitFor();
  await plot.press('Escape');
  await page.getByRole('button',{name:'7 天',exact:true}).click();await traffic.getByText(/每日累计流量/).waitFor();
  await page.waitForFunction(()=>!document.querySelector('.dashboard-chart-empty'));
  await plot.locator('svg text').filter({hasText:/GiB$/}).first().waitFor();
  await plot.focus();await plot.press('ArrowRight');await tooltip.getByText('512.00 KiB',{exact:true}).waitFor();await tooltip.getByText('2.00 GiB',{exact:true}).waitFor();
  await checkGroupedTraffic(traffic,responses.get('7d'),7);
  for(const [name,range] of [['30 天','30d'],['24 小时','24h']]){
   await Promise.all([
    page.waitForResponse(response=>response.url()===base+'/api/v1/admin/dashboard?range='+range),
    page.getByRole('button',{name,exact:true}).click(),
   ]);
   await checkGroupedTraffic(traffic,responses.get(range),range==='30d'?30:24);
  }
  assert.deepEqual(ranges,['24h','1h','7d','30d','24h'],'each range change loads its data once');assert.equal(maxActive,1);
  revision=1;await page.getByRole('button',{name:'刷新',exact:true}).click();await page.waitForFunction(()=>document.querySelector('[data-testid="dashboard-users"]')?.textContent.includes('1,285'));
  assert.deepEqual(ranges,['24h','1h','7d','30d','24h','24h'],'manual refresh reloads the selected range once');
  const tickets=page.getByTestId('dashboard-tickets');
  assert.equal(await tickets.locator('.dashboard-count').innerText(),'3');
  assert.equal(await tickets.getByText('离线节点',{exact:true}).count(),0);
  assert.equal(await tickets.getByText('DDNS 异常',{exact:true}).count(),0);
  assert.equal(await tickets.getByText('快捷操作',{exact:true}).count(),0);
  for(const [priority,label]of [['high','高优先级'],['medium','中优先级'],['low','低优先级']])assert.ok((await tickets.getByRole('link',{name:new RegExp(label)}).getAttribute('href')).includes('priority='+priority));
  const output=path.resolve(__dirname,'../.local/dashboard-preview');fs.mkdirSync(output,{recursive:true});
  await page.screenshot({path:path.join(output,'desktop-dark.png'),fullPage:true});
  await page.getByRole('button',{name:'切换浅色模式'}).click();await page.waitForTimeout(220);await checkHoverLines(page,traffic,false);await page.screenshot({path:path.join(output,'desktop-light.png'),fullPage:true});
  await page.setViewportSize({width:390,height:1080});await page.waitForFunction(()=>document.querySelector('.sidebar').getBoundingClientRect().right<=1);assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true,'mobile page overflow');await page.screenshot({path:path.join(output,'mobile.png'),fullPage:true});
  await page.setViewportSize({width:320,height:1080});assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true,'small mobile page overflow');
  await page.setViewportSize({width:1440,height:1000});
  empty=true;await page.getByRole('button',{name:'刷新',exact:true}).click();await page.getByText('等待流量采样',{exact:true}).waitFor();await page.getByText('暂无订单',{exact:true}).waitFor();await page.getByText('暂无待处理工单',{exact:true}).waitFor();empty=false;
  await page.goto(base+'/admin/nodes?status=offline');await page.getByText('仅显示已启用的离线节点',{exact:false}).waitFor();assert.equal(await page.locator('.el-table__body-wrapper').getByText('在线节点',{exact:true}).count(),0);await page.getByRole('button',{name:'显示全部节点'}).click();await page.locator('.el-table__body-wrapper').getByText('在线节点',{exact:true}).waitFor();
  for(const target of ['nodes','users','announcements']){await page.goto(base+'/admin/'+target+'?create=1');const dialog=page.getByRole('dialog');await dialog.waitFor();assert.equal(new URL(page.url()).searchParams.has('create'),false,'create shortcut was not consumed');await page.getByRole('button',{name:'取消',exact:true}).count().then(async n=>{if(n)await page.getByRole('button',{name:'取消',exact:true}).last().click()})}
  await page.goto(base+'/admin/tickets?status=waiting_staff&priority=high');await page.getByText('暂无工单',{exact:true}).waitFor();assert.ok(requests.some(p=>p.includes('/admin/tickets?page=1&status=waiting_staff&priority=high')));
  function assertDarkNeutral(color) {
   const channels = color.match(/^rgb\((\d+), (\d+), (\d+)\)$/);
   assert.ok(channels, 'expected an opaque fill: ' + color);
   const rgb = channels.slice(1).map(Number);
   assert.ok(Math.max(...rgb) < 128 && Math.max(...rgb) - Math.min(...rgb) <= 12, color);
   return rgb;
  }
  let releaseOrders;
  const gate = new Promise(resolve => { releaseOrders = resolve; });
  await page.route('**/api/v1/admin/orders?*', async route => { await gate; await route.fallback(); }, {times:1});
  try {
   await page.goto(base+'/admin/orders');
   const item = page.locator('.el-skeleton.is-animated .el-skeleton__item').first();
   const gradient = await item.evaluate(el => getComputedStyle(el).backgroundImage);
   const stops = new Set(gradient.match(/rgb\([^)]+\)/g));
   assert.ok(stops.size >= 2, 'skeleton shimmer must have distinct shades');
   for (const stop of stops) assertDarkNeutral(stop);
  } finally { releaseOrders(); }
  await page.getByText('没有符合条件的订单',{exact:true}).waitFor();
  const footer = page.getByRole('contentinfo', {name: '系统版权'});
  assert.equal(await footer.innerText(), '© ' + new Date().getFullYear() + ' Nekopass');
  assert.ok(await footer.evaluate(el => el.getBoundingClientRect().height) >= 48, 'footer keeps a readable height');
  for (const selector of ['.admin-area-badge', '.el-table th', '.el-pager li.is-active', '.account-button']) {
   const control = page.locator(selector).first();
   const fill = await control.evaluate(el => {
    const style = getComputedStyle(el);
    return [style.backgroundColor, style.backgroundImage];
   });
   const fillChannels = fill[0].match(/^rgba?\((\d+), (\d+), (\d+)(?:, [\d.]+)?\)$/);
   assert.ok(fillChannels, selector + ' has a fill: ' + fill[0]);
   const fillRGB = fillChannels.slice(1).map(Number);
   assert.ok(Math.max(...fillRGB) < 128 && Math.max(...fillRGB) - Math.min(...fillRGB) <= 12, selector + ' dark fill: ' + fill[0]);
   assert.equal(fill[1], 'none', selector + ' has no background image');
  }
  await page.getByRole('button',{name:'筛选',exact:true}).click();
  const filters = page.getByRole('dialog',{name:'筛选订单'});
  assertDarkNeutral(await filters.locator('.el-dialog').evaluate(el => getComputedStyle(el).backgroundColor));
  for (const selector of ['.el-input .el-input__wrapper', '.el-select__wrapper', '.el-range-editor']) {
   const color = await filters.locator(selector).first().evaluate(el => getComputedStyle(el).backgroundColor);
   assertDarkNeutral(color);
  }
  await filters.getByRole('button',{name:'取消',exact:true}).click();
  const activeLink = page.locator('.sidebar a[aria-current="page"]');
  const background = el => getComputedStyle(el).backgroundColor;
  const activeColor = assertDarkNeutral(await activeLink.evaluate(background));
  const sidebarColor = assertDarkNeutral(await page.locator('.sidebar').evaluate(background));
  assert.ok(activeColor.every((channel, i) => channel > sidebarColor[i]), 'selected menu item stands out from its sidebar');
  // Lock the sidebar metrics: taller rows and a rounder selected pill.
  const linkStyle = el => {
   const s = getComputedStyle(el);
   return [s.borderRadius, s.fontWeight, s.boxShadow, s.height, s.fontSize];
  };
  assert.deepEqual(await activeLink.evaluate(linkStyle), ['8px','550','none','40px','14px']);
  await page.getByRole('button',{name:'切换浅色模式',exact:true}).click();
  assert.deepEqual(await activeLink.evaluate(linkStyle), ['8px','550','none','40px','14px']);
  assert.deepEqual(errors,[]);console.log('PASS dashboard native ECharts palette, tooltip, legend, adaptive units, idle without polling, manual refresh, ranges, responsive layout, empty states and shortcuts');
 }finally{if(browser)await browser.close();await new Promise(r=>server.close(r))}
})().catch(e=>{console.error(e);process.exitCode=1});
