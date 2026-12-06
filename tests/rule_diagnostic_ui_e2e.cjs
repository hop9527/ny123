// Build web first. Requires Playwright on NODE_PATH; NEKOPASS_BROWSER optionally selects a system Chromium.
// Uses a local-only static server and test fixtures; no running panel or real accounts are accessed.
const assert=require('node:assert/strict');
const http=require('node:http');
const fs=require('node:fs');
const path=require('node:path');
const {chromium}=require('playwright');
const root=path.resolve(__dirname,'../web/dist');
const artifacts=path.resolve(process.env.NEKOPASS_E2E_ARTIFACT_DIR||'.local');
fs.mkdirSync(artifacts,{recursive:true});
const server=http.createServer((req,res)=>{
 let name=new URL(req.url,'http://localhost').pathname;
 if(name==='/forward_rules'||/^\/admin\/users\/\d+\/forward_rules$/.test(name))name='/index.html';
 const file=path.resolve(root,'.'+name);
 if(!file.startsWith(root+path.sep)||!fs.existsSync(file)||!fs.statSync(file).isFile()){res.writeHead(404);res.end();return}
 const types={'.html':'text/html; charset=utf-8','.js':'text/javascript; charset=utf-8','.css':'text/css','.svg':'image/svg+xml'};
 res.setHeader('Content-Type',types[path.extname(file)]||'application/octet-stream');fs.createReadStream(file).pipe(res);
});
const profile={id:2,username:'fixture@example.test',plan_id:1,plan_name:'fixture',plan_enabled:true,node_ids:[10,20],quota_bytes:-1,traffic_bytes:10,max_rules:0,max_connections:0,rule_speed_mbps:0,rule_ip_limit:0,rule_connection_limit:0,rule_count:2,expires_at:null};
const nodes=[{id:10,name:'入口一',deny_udp_ingress_creation:false,ingress_enabled:true,allow_direct:true,tunnel_exit_enabled:false,tunnel_protocol:'plain_tcp',allowed_ingress_ids:[],public_address:'entry.example.test',port_min:1024,port_max:65535},{id:20,name:'出口',server_count:1,server_strategy:'round_robin',ingress_enabled:false,allow_direct:false,tunnel_exit_enabled:true,tunnel_protocol:'plain_tcp',allowed_ingress_ids:[10],public_address:'exit.example.test'}];
const rule=(id,egress,name)=>({id,user_id:2,node_id:10,node_name:'入口一',egress_node_id:egress,egress_node_name:egress?'出口':'',protocol:'tcp',name,listen_port:20000+id,targets:['target.example.test:443'],group_id:0,group_name:'',balance:'random',proxy_accept:'off',proxy_send:'v2',proxy_trusted_cidrs:[],enabled:true,public_address:'entry.example.test',traffic_bytes:100,status:'active',tls_inbound_id:0,sni_names:[],tls_alpn:[],origin_tls:{enabled:false},sync_error:'',speed_mbps:0,ip_limit:0,connection_limit:0});
const rules=[rule(1,0,'direct-rule'),rule(2,20,'tunnel-rule')];
const transcript='正在 Ping **.**.**.** 具有 32 字节的数据:\n\n来自 **.**.**.** 的回复: 字节=32 时间<1ms TTL=51\n来自 **.**.**.** 的回复: 字节=32 时间=12ms TTL=51\n\n请求超时。\n来自 **.**.**.** 的回复: 字节=32 时间<1ms TTL=51';

(async()=>{
 await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));
 const base='http://127.0.0.1:'+server.address().port;
 const browser=await chromium.launch({headless:true,...(process.env.NEKOPASS_BROWSER?{executablePath:process.env.NEKOPASS_BROWSER}:{})});
 try{
  for(const managed of [false,true]){
   const context=await browser.newContext({viewport:{width:1440,height:1000}});const page=await context.newPage();const calls=[],errors=[];
   page.setDefaultTimeout(15000);page.on('pageerror',e=>errors.push(e.message));
   await page.route('**/api/v1/**',async route=>{
    const url=new URL(route.request().url());const api=url.pathname.slice('/api/v1/'.length);
    if(route.request().method()==='POST'&&/^(admin\/users\/2\/)?rules\/1\/diagnose$/.test(api)){calls.push(api);return route.fulfill({json:{output:transcript}})}
    if(route.request().method()==='POST'&&/^(admin\/users\/2\/)?rules\/2\/diagnose$/.test(api)){calls.push(api);return route.fulfill({status:429,json:{error:'请间隔 30 秒再诊断'}})}
    let data={};if(api==='me')data={id:managed?1:2,username:managed?'admin':'fixture@example.test',is_admin:managed};
    else if(api==='profile'||api==='admin/users/2')data=[profile];
    else if(api==='rules'||api==='admin/users/2/rules')data=rules;
    else if(api==='rule-nodes'||api==='admin/users/2/rule-nodes')data=nodes;
    else if(api.endsWith('rule-egress-groups')||api.endsWith('rule-groups')||api.endsWith('tls-inbounds'))data=[];
    else if(api==='site')data={name:'Nekopass',site_name:'Nekopass'};
    await route.fulfill({json:data});
   });
   await page.goto(base+(managed?'/admin/users/2/forward_rules':'/forward_rules'));
   const rows=page.locator('.rules-table .el-table__body-wrapper tbody tr');
   await rows.first().waitFor();
   const dialog=page.getByRole('dialog',{name:'规则诊断',exact:true});
   const output=dialog.locator('pre.diagnostic-output');
   async function diagnose(index){
    await rows.nth(index).getByRole('button',{name:'更多规则操作'}).click();
    await page.getByRole('menuitem',{name:'规则诊断',exact:true}).click();
    await dialog.waitFor();
   }
   await diagnose(0);
   await page.getByText('来自 **.**.**.** 的回复',{exact:false}).first().waitFor();
   const text=await output.innerText();
   assert.ok(text.includes('正在 Ping **.**.**.** 具有 32 字节的数据:'),'the transcript must open like ping');
   assert.ok(text.includes('请求超时。'),'a lost reply must read as a timeout');
   assert.ok(!/203\.0\.113\.9|192\.168\.|target\.example\.test/.test(text),'no address or hostname may leak: '+text);
   await dialog.screenshot({path:path.join(artifacts,managed?'rule-diagnostic-dialog-admin.png':'rule-diagnostic-dialog.png')});
   await page.screenshot({path:path.join(artifacts,managed?'rule-diagnostic-page-admin.png':'rule-diagnostic-page.png')});
   await page.keyboard.press('Escape');await dialog.waitFor({state:'hidden'});
   await diagnose(1);
   await page.getByText('请间隔 30 秒再诊断',{exact:true}).waitFor();
   assert.deepEqual(calls,managed?['admin/users/2/rules/1/diagnose','admin/users/2/rules/2/diagnose']:['rules/1/diagnose','rules/2/diagnose']);
   await page.keyboard.press('Escape');await dialog.waitFor({state:'hidden'});
   assert.deepEqual(errors,[]);console.log('PASS browser rule diagnostic transcript, masking, cooldown message; managed='+managed);
   await context.close();
  }
 }finally{await browser.close();await new Promise(resolve=>server.close(resolve))}
})().catch(err=>{console.error(err);server.close();process.exitCode=1});
