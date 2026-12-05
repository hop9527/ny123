// Build web first. All API data is supplied by fixtures.
const {chromium}=require('playwright');
const assert=require('node:assert/strict');
const http=require('node:http'),fs=require('node:fs'),path=require('node:path');
const root=path.resolve(__dirname,'../web/dist');
const server=http.createServer((req,res)=>{
 let name=new URL(req.url,'http://localhost').pathname;if(name==='/node_status')name='/index.html';
 const file=path.resolve(root,'.'+name);if(!file.startsWith(root+path.sep)||!fs.existsSync(file)){res.writeHead(404);res.end();return}
 res.setHeader('Content-Type',({'.html':'text/html; charset=utf-8','.js':'text/javascript; charset=utf-8','.css':'text/css','.svg':'image/svg+xml'})[path.extname(file)]||'application/octet-stream');fs.createReadStream(file).pipe(res);
});
(async()=>{
 await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));let browser;
 try{
  browser=await chromium.launch({headless:true,...(process.env.NEKOPASS_BROWSER?{executablePath:process.env.NEKOPASS_BROWSER}:{})});
  const page=await browser.newPage({viewport:{width:1440,height:1050}}),errors=[];page.on('pageerror',e=>errors.push(e.message));
  let cpu=25,historyRequests=0,activeHistory=0,maxHistory=0;
  const sampledServers=[];
  const makeNode=()=>({id:6,name:'探针测试节点',group_id:1,group_name:'测试节点组',enabled:true,online:true,updated_at:new Date().toISOString(),last_report_at:new Date().toISOString(),first_connected_at:'2026-10-01T00:00:00Z',uptime_seconds:90061,uptime_ready:true,traffic_ready:true,traffic_today_rx_bytes:2*1024**3,traffic_today_tx_bytes:3*1024**3,traffic_30d_rx_bytes:20*1024**3,traffic_30d_tx_bytes:30*1024**3,metrics:{sampled_at:Math.floor(Date.now()/1000),cpu_ready:true,cpu_percent:cpu,memory_ready:true,memory_total:4*1024**3,memory_used:2*1024**3,disk_ready:true,disk_total:50*1024**3,disk_used:25*1024**3,network_ready:true,rx_mbps:70,tx_mbps:90,forwarded_ready:true,forwarded_download_mbps:12.5,forwarded_upload_mbps:18.75,disk_io_ready:true,disk_read_bytes_per_second:2e6,disk_write_bytes_per_second:3e9,disk_device:'vda',connections_ready:true,tcp_connections:100,udp_sockets:10,load_ready:true,load1:0.5,load5:0.25,load15:0.1}});
  await page.route('**/api/v1/**',async route=>{
   const endpoint=new URL(route.request().url()).pathname;
   if(endpoint.endsWith('/me'))return route.fulfill({json:{id:2,username:'fixture',is_admin:false}});
   if(/\/node-status\/\d+\/history$/.test(endpoint)){
    historyRequests++;activeHistory++;maxHistory=Math.max(maxHistory,activeHistory);
    await new Promise(resolve=>setTimeout(resolve,100));activeHistory--;
    const id=Number(endpoint.split('/').at(-2));
    sampledServers.push(id);
    return route.fulfill({json:id===13?[]:Array.from({length:20},(_,i)=>({at:Math.floor(Date.now()/1000)-100+i*5,cpu:10+i,memory:35+i/2,disk:50,disk_read:1e6+i*1e5,disk_write:2e6+i*2e5}))});
   }
   if(endpoint.endsWith('/node-status')){
    const node=makeNode();
    if(cpu===72){node.metrics.disk_read_bytes_per_second=8e6;node.metrics.disk_write_bytes_per_second=1e9}
    const others=Array.from({length:7},(_,i)=>({...node,id:7+i,name:'其他节点'+i,...(i===6?{online:false,metrics:null,traffic_ready:false}:{})}));
    const groupNode={...node,probe_server_id:cpu===25?41:6,server_number:cpu===25?2:1,server_count:2};
    return route.fulfill({json:[groupNode,{...groupNode,group_id:2,group_name:'第二个节点组'},...others]});
   }
   return route.fulfill({json:{site_name:'Nekopass'}});
  });
  await page.goto('http://127.0.0.1:'+server.address().port+'/node_status');
  const card=page.locator('[data-node-id="6"]').first();await card.waitFor();
  await card.getByText('资源采样来自服务器 2 / 2',{exact:true}).waitFor();
  for(const text of ['今日','近 30 天','3.00 GiB','2.00 GiB','30.00 GiB','20.00 GiB','2.00 MB/s','3.00 GB/s','最后上报','首次上线','已运行'])assert.equal(await card.getByText(text,{exact:true}).isVisible(),true,text);
  // Rates are what the node forwards, not its network interfaces.
  const cardRates=card.locator('.probe-network');
  assert.deepEqual((await cardRates.locator('strong').allTextContents()).map(t=>t.trim()),['12.50 Mbps','18.75 Mbps']);
  assert.ok(!/(70|90)\.00/.test(await cardRates.innerText()),'interface rates are not shown');
  for(const [kind,label] of Object.entries({cpu:'CPU使用率趋势',memory:'内存使用率趋势',disk:'硬盘使用率趋势',io:'主磁盘读写速率趋势'})){
   await card.getByTestId('probe-chart-'+kind).getByRole('img',{name:label,exact:true}).waitFor();
  }
  assert.equal(await card.locator('.el-progress').count(),0,'progress bars should be replaced');
  const chart=card.getByTestId('probe-chart-cpu');
  const pathFor=color=>`[_echarts_instance_] svg path[fill="none"][stroke="${color}"]`;
  const cpuPath=pathFor('var(--probe-cpu)');
  const cpuLine=chart.locator(cpuPath).first();
  await page.waitForFunction(selector=>document.querySelector(selector)?.getAttribute('d')?.includes('L'),`[data-node-id="6"] [data-testid="probe-chart-cpu"] ${cpuPath}`);
  const original=await cpuLine.getAttribute('d');
  const io=card.getByTestId('probe-chart-io');
  const readLine=io.locator(cpuPath).first(),writeLine=io.locator(pathFor('var(--probe-io-write)')).first();
  await readLine.waitFor({state:'attached'});await writeLine.waitFor({state:'attached'});
  const originalRead=await readLine.getAttribute('d');
  assert.ok(maxHistory<=4,'history requests exceeded concurrency limit');
  assert.ok(sampledServers.includes(41)&&!sampledServers.includes(6),'history must come from the secondary machine while it is displaying the probe');
  cpu=72;
  await page.waitForFunction(()=>document.querySelector('[data-node-id="6"] .probe-meter-heading strong').textContent.includes('72.00%'));
  assert.notEqual(await cpuLine.getAttribute('d'),original,'ECharts CPU trend did not update');
  assert.notEqual(await readLine.getAttribute('d'),originalRead,'ECharts I/O trend did not update');
  await card.getByText('资源采样来自服务器 1 / 2',{exact:true}).waitFor();
  await page.waitForFunction(selector=>document.querySelector(selector)?.getAttribute('d')?.includes('L'),`[data-node-id="6"] [data-testid="probe-chart-cpu"] ${cpuPath}`);
  assert.ok(sampledServers.includes(6),'restored primary server must load its own history');
  assert.equal(historyRequests,9,'charts and duplicate group cards must share one request per sampled machine');
  assert.ok(maxHistory<=4,'history requests exceeded concurrency limit');
  const ioPlot=io.getByRole('img',{name:'主磁盘读写速率趋势'});
  const ioBounds=await ioPlot.boundingBox();
  await ioPlot.hover({position:{x:Math.floor(ioBounds.width)-7,y:Math.floor(ioBounds.height/2)}});
  await ioPlot.locator('span').filter({hasText:/^8 MB\/s$/}).waitFor();
  await ioPlot.locator('span').filter({hasText:/^1 GB\/s$/}).waitFor();
  await page.mouse.move(0,0);
  assert.equal(await page.locator('[data-node-id="13"] .probe-trend-empty').count(),4,'missing samples should show a waiting state for each chart');
  assert.equal(await page.locator('[data-node-id="13"] [_echarts_instance_]').count(),0,'missing samples should not be plotted as zero');
  fs.mkdirSync(path.resolve(__dirname,'../.local/probe-ui'),{recursive:true});
  await page.setViewportSize({width:1440,height:1600});
  await page.evaluate(()=>window.scrollTo(0,0));
  await card.screenshot({path:path.resolve(__dirname,'../.local/probe-ui/desktop.png')});
  const stroke=element=>getComputedStyle(element).stroke;
  const cpuToken = await page.locator('html').evaluate(el => getComputedStyle(el).getPropertyValue('--probe-cpu').trim());
  const tokenColor = await page.evaluate(color => {
   const sample = document.createElement('span');
   sample.style.color = color;
   document.body.appendChild(sample);
   const value = getComputedStyle(sample).color;
   sample.remove();
   return value;
  }, cpuToken);
  assert.equal(await cpuLine.evaluate(stroke),tokenColor,'dark CPU trend color follows --probe-cpu');
  await page.getByRole('button',{name:'切换浅色模式'}).click();
  for(const [line,label] of [[cpuLine,'.probe-meter-heading strong'],[readLine,'.probe-io-read'],[writeLine,'.probe-io-write']]){
   const color=await line.evaluate(stroke);
   assert.equal(color,await card.locator(label).first().evaluate(element=>getComputedStyle(element).color),'legend and series must match');
   const linear=color.match(/\d+/g).map(c=>Number(c)/255).map(c=>c<=.04045?c/12.92:((c+.055)/1.055)**2.4);
   const luminance=.2126*linear[0]+.7152*linear[1]+.0722*linear[2];
   assert.ok(1.05/(luminance+.05)>=4.5,'light-theme chart labels must be readable on the white card');
  }
  await card.screenshot({path:path.resolve(__dirname,'../.local/probe-ui/desktop-light.png')});
  await page.mouse.move(0,0);await page.setViewportSize({width:390,height:1600});
  await page.waitForFunction(()=>document.querySelector('.sidebar').getBoundingClientRect().right<=1);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true,'mobile overflow');
  await card.screenshot({path:path.resolve(__dirname,'../.local/probe-ui/mobile.png')});

  const layouts=page.getByRole('radiogroup',{name:'显示方式'});
  const requestedBeforeSwitch=historyRequests;
  await layouts.getByText('表格',{exact:true}).click();
  const tables=page.locator('.probe-group .probe-table.el-table');
  assert.equal(await tables.count(),2,'one table per node group');
  const table=tables.first();
  const rows=table.locator('.el-table__body-wrapper tr.el-table__row');
  assert.equal(await rows.count(),8);
  assert.equal(await tables.nth(1).locator('.el-table__body-wrapper tr.el-table__row').count(),1,'same node in two groups');
  const online=rows.filter({hasText:'探针测试节点'}),offline=rows.filter({hasText:'其他节点6'});
  assert.equal(await online.getByRole('meter',{name:'CPU',exact:true}).getAttribute('aria-valuenow'),'72');
  for(const value of ['18.75','12.5','3.00 GiB','2.00 GiB']) assert.ok((await online.innerText()).includes(value),value);
  await online.getByText('↑ 18.75 Mbps',{exact:true}).waitFor();
  await online.getByText('↓ 12.50 Mbps',{exact:true}).waitFor();
  assert.ok(!/(70|90)\.00 Mbps/.test(await online.innerText()),'interface rates are not shown');
  const columns=await table.locator('.el-table__header-wrapper th:not(.gutter)').allTextContents();
  assert.equal((await offline.locator('td').nth(columns.indexOf('CPU')).innerText()).trim(),'—','offline CPU');
  cpu=86;
  await online.locator('[role="meter"][aria-label="CPU"][aria-valuenow="86"]').waitFor();
  const details=online.getByRole('button',{name:'查看 探针测试节点 详情'});
  await details.click();
  const dialog=page.getByRole('dialog',{name:'节点详情',exact:true});
  await dialog.getByText('86.00%',{exact:true}).waitFor();
  for(const kind of ['cpu','memory','disk','io']) await dialog.getByTestId('probe-chart-'+kind).locator('[_echarts_instance_] svg').waitFor();
  assert.equal(historyRequests,requestedBeforeSwitch,'views and details share the same history');
  await page.keyboard.press('Escape');
  await dialog.waitFor({state:'hidden'});
  for(const width of [390,320]){
   await page.setViewportSize({width,height:900});
   await page.waitForFunction(()=>document.documentElement.scrollWidth<=innerWidth);
   const pinned=await table.evaluate(async t=>{
    const w=t.querySelector('.el-table__body-wrapper .el-scrollbar__wrap'),cell=w.querySelector('tbody .el-table-fixed-column--right');
    const frame=()=>new Promise(done=>requestAnimationFrame(()=>requestAnimationFrame(done)));
    w.scrollLeft=0;await frame();const start=cell.getBoundingClientRect().right;
    w.scrollLeft=240;await frame();
    return w.scrollLeft>0&&Math.abs(cell.getBoundingClientRect().right-start)<2&&Math.abs(start-w.getBoundingClientRect().right)<3;
   });
   assert.ok(pinned,'mobile detail action stays pinned at '+width);
  }
  await page.reload();await tables.first().waitFor();
  await layouts.getByText('卡片',{exact:true}).click();await card.waitFor();
  await page.reload();await card.waitFor();
  assert.equal(await tables.count(),0,'card preference survives reload');
  assert.deepEqual(errors,[]);
  console.log('PASS card and table live updates, group rows, chart details, shared history, view persistence and mobile fixed actions');
 }finally{if(browser)await browser.close();await new Promise(resolve=>server.close(resolve))}
})().catch(e=>{console.error(e);process.exitCode=1});
