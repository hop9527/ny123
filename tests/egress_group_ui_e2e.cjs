// Fixture APIs only; no live accounts or authentication material.
const {chromium}=require('playwright');
const assert=require('node:assert/strict');
const http=require('node:http'),fs=require('node:fs'),path=require('node:path');
const root=path.resolve(__dirname,'../web/dist');
const server=http.createServer((req,res)=>{
 let name=new URL(req.url,'http://localhost').pathname;
 if(name==='/forward_rules'||name==='/admin/node_groups'||name==='/admin/nodes')name='/index.html';
 const file=path.resolve(root,'.'+name);
 if(!file.startsWith(root+path.sep)||!fs.existsSync(file)||!fs.statSync(file).isFile()){res.writeHead(404);res.end();return}
 res.setHeader('Content-Type',({'.html':'text/html; charset=utf-8','.js':'text/javascript; charset=utf-8','.css':'text/css'})[path.extname(file)]||'application/octet-stream');fs.createReadStream(file).pipe(res);
});
const nodes=[
 {id:10,ingress_multiplier:'1.25',egress_multiplier:'0',name:'入口节点',ingress_enabled:true,allow_direct:true,tunnel_exit_enabled:false,tunnel_protocol:'plain_tcp',allowed_ingress_ids:[],public_address:'entry.example.test',port_min:1024,port_max:65535,group_ids:[20]},
 {id:20,ingress_multiplier:'1',egress_multiplier:'0.75',name:'多机出口',server_count:2,online_server_count:1,server_strategy:'round_robin',ingress_enabled:false,allow_direct:false,tunnel_exit_enabled:true,tunnel_protocol:'plain_tcp',allowed_ingress_ids:[10],public_address:'exit.example.test',group_ids:[20]},
 {id:30,ingress_multiplier:'1',egress_multiplier:'0',name:'备用出口',ingress_enabled:false,allow_direct:false,tunnel_exit_enabled:true,tunnel_protocol:'tls_h2',allowed_ingress_ids:[10],public_address:'backup.example.test',group_ids:[20]},
];
const group={id:20,name:'多出口节点组',description:'',enabled:true,sort_order:0,strategy:'least_connections',node_ids:[10,20,30],plan_count:1,health_interval_seconds:5,health_failures:3,health_successes:2,members:[{node_id:10,role:'disabled',weight:1},{node_id:20,role:'active',weight:2},{node_id:30,role:'standby',weight:1}]};
const members = [
 {id:20,primary:true,name:'主出口机',enabled:true,online:true,bound:true,weight:3,public_address:'',tunnel_public_host:'primary.example.test'},
 {id:40,primary:false,name:'分流服务器',enabled:true,online:false,bound:true,weight:1,public_address:'',tunnel_public_host:'second.example.test'}
];
const oldRule={id:3,user_id:2,name:'旧组规则',node_id:10,node_name:'入口节点',egress_node_id:0,egress_group_id:20,egress_group_name:group.name,group_id:0,protocol:'tcp',targets:['target.example.test:443'],enabled:true,balance:'random',proxy_accept:'off',proxy_send:'off',proxy_trusted_cidrs:[],traffic_bytes:0,status:'active',listen_port:20443,public_address:'entry.example.test'};
(async()=>{
 await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));
 const browser=await chromium.launch({headless:true,...(process.env.NEKOPASS_BROWSER?{executablePath:process.env.NEKOPASS_BROWSER}:{})});
 try {
  const page=await browser.newPage({viewport:{width:1440,height:1100}});page.setDefaultTimeout(15000);
  let admin=false;const writes=[],errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  await page.route('**/api/v1/**',async route=>{
   const req=route.request(),api=new URL(req.url()).pathname.slice('/api/v1/'.length);
   if(req.method()!=='GET'){
    writes.push({api,body:req.postDataJSON()});
    if(api==='admin/nodes/20/servers'){
     const member={...req.postDataJSON(),id:41,primary:false,enabled:true,online:false,bound:false};members.push(member);
     return route.fulfill({json:{id:member.id}});
    }
    if(api==='admin/nodes/20/servers/40' && req.method()==='PUT')Object.assign(members.find(m=>m.id===40),req.postDataJSON());
    if(api==='admin/nodes/40' && req.method()==='DELETE')members.splice(members.findIndex(m=>m.id===40),1);
    if(api==='admin/nodes/20/servers/strategy')nodes[1].server_strategy=req.postDataJSON().strategy;
    if(api.endsWith('/install-command'))return route.fulfill({json:{command:'fixture-install-for-server-'+api.split('/')[2],existing_node:false}});
    return route.fulfill({json:{id:1}});
   }
   let data=[];
   if(api==='me')data={id:2,username:'fixture@example.test',is_admin:admin};
   else if(api==='site')data={name:'Nekopass'};
   else if(api==='profile')data=[{id:2,node_ids:[10,20,30],quota_bytes:-1,max_rules:0,traffic_bytes:0,rule_count:0,plan_id:1,plan_enabled:true}];
   else if(api==='rule-nodes'||api==='admin/nodes')data=nodes;
   else if(api==='rules')data=[oldRule];
   else if(api==='admin/nodes/20/servers')data={id:20,name:nodes[1].name,strategy:nodes[1].server_strategy,servers:members};
   else if(api==='admin/node-groups')data=[group];
   return route.fulfill({json:data});
  });
  const base='http://127.0.0.1:'+server.address().port;
  const field=(dlg,label)=>dlg.getByText(label,{exact:true}).locator('..');
  async function select(dlg,label,value){await field(dlg,label).locator('.el-select').click();await page.getByRole('option',{name:value,exact:true}).click()}
  await page.goto(base+'/forward_rules');
  await page.getByRole('button',{name:'添加规则',exact:true}).click();
  let dlg=page.getByRole('dialog',{name:'添加规则',exact:true});
  await select(dlg,'入口','入口节点');
  await field(dlg,'出口').locator('.el-select').click();
  const exit=page.getByRole('option',{name:'多机出口',exact:true});
  assert.equal(await page.getByRole('option',{name:group.name,exact:true}).count(),0);
  assert.equal(await exit.locator('.is-node .ui-icon').evaluate(e=>getComputedStyle(e).color),'rgb(71, 200, 138)');
  assert.match(await exit.innerText(),/2 倍/);assert.match(await exit.innerText(),/2 台服务器/);
  await exit.click();assert.match(await field(dlg,'出口').innerText(),/2 台.*加权轮询/);
  await field(dlg,'目标地址').locator('textarea').fill('target.example.test:443');
  await dlg.getByText('高级选项',{exact:true}).click();await select(dlg,'负载均衡策略','源 IP 哈希（ip_hash）');
  await dlg.getByRole('button',{name:'确定',exact:true}).click();await dlg.waitFor({state:'hidden'});
  assert.equal(writes.at(-1).api,'rules');assert.equal(writes.at(-1).body.egress_node_id,20);assert.equal(writes.at(-1).body.egress_group_id,0);assert.equal(writes.at(-1).body.balance,'ip_hash');
  await page.getByRole('row').filter({hasText:oldRule.name}).getByRole('button',{name:'编辑规则'}).click();
  dlg=page.getByRole('dialog',{name:'编辑规则',exact:true});
  assert.match(await field(dlg,'出口').innerText(),/多出口节点组/);
  await dlg.getByRole('button',{name:'确定',exact:true}).click();await dlg.waitFor({state:'hidden'});
  assert.equal(writes.at(-1).body.egress_group_id,20);assert.equal(writes.at(-1).body.egress_node_id,0);
  admin=true;await page.goto(base+'/admin/node_groups');
  await page.getByRole('row').filter({hasText:'多出口节点组'}).getByRole('button',{name:'编辑',exact:true}).click();
  dlg=page.getByRole('dialog',{name:'编辑节点组',exact:true});
  await select(dlg,'出口负载策略','加权轮询');
  const backupRow=dlg.locator('.group-members-table .el-table__body-wrapper tbody tr').filter({hasText:'备用出口'});
  assert.match(await backupRow.innerText(),/容灾备用/);
  await backupRow.locator('.el-select').click();await page.getByRole('option',{name:'正常出口',exact:true}).click();
  await backupRow.locator('.el-input-number input').fill('3');
  await field(dlg,'连续失败次数').locator('input').fill('4');
  await field(dlg,'节点组名称').locator('input').click();await page.waitForTimeout(250);
  if(process.env.NEKOPASS_UI_SCREENSHOT_DIR)await page.screenshot({path:path.join(process.env.NEKOPASS_UI_SCREENSHOT_DIR,'group-member-settings.png')});
  await dlg.getByRole('button',{name:'保存节点组',exact:true}).click();await dlg.waitFor({state:'hidden'});
  const saved=writes.at(-1);assert.equal(saved.api,'admin/node-groups/20');assert.equal(saved.body.strategy,'round_robin');assert.equal(saved.body.health_failures,4);assert.deepEqual(saved.body.members.find(m=>m.node_id===30),{node_id:30,role:'active',weight:3});
  await page.goto(base+'/admin/nodes');
  assert.equal(await page.getByText('逻辑出口',{exact:true}).count(),0);
  const nodeRow=page.getByRole('row').filter({hasText:'多机出口'});
  assert.match(await nodeRow.innerText(),/1 \/ 2/);
  await nodeRow.getByRole('button',{name:'对接服务器'}).click();
  dlg=page.getByRole('dialog',{name:'多机出口 · 对接服务器'});
  await dlg.getByRole('row').filter({hasText:'分流服务器'}).waitFor();
  assert.equal(await dlg.getByRole('row').filter({hasText:'分流服务器'}).getByRole('link',{name:'终端设置'}).getAttribute('href'),'/admin/nodes/20/servers/40/terminal?settings=1');
  await dlg.locator('label').filter({hasText:'出口负载策略'}).locator('.el-select').click();
  await page.getByRole('option',{name:'源 IP 哈希（ip_hash）',exact:true}).click();
  await page.getByText('出口负载策略已保存',{exact:true}).waitFor();
  assert.deepEqual(writes.at(-1),{api:'admin/nodes/20/servers/strategy',body:{strategy:'ip_hash'}});
  await dlg.getByRole('row').filter({hasText:'主出口机'}).getByRole('button',{name:'编辑',exact:true}).click();
  await field(dlg,'权重').locator('input').fill('7');await dlg.getByRole('button',{name:'保存',exact:true}).click();
  await dlg.getByRole('button',{name:'添加服务器',exact:true}).waitFor();
  assert.deepEqual(writes.at(-1),{api:'admin/nodes/20/servers/20/weight',body:{weight:7}});
  const secondary=dlg.getByRole('row').filter({hasText:'分流服务器'});
  assert.equal(await secondary.getByRole('button',{name:'移除',exact:true}).count(),0);
  await secondary.getByRole('button',{name:'编辑',exact:true}).click();
  const member=members.find(server=>server.id===40);
  const initialWeight=member.weight;
  member.weight=9;
  await field(dlg,'权重').locator('input').fill('4');
  await field(dlg,'权重').locator('input').fill(String(initialWeight));
  await field(dlg,'启用服务器').locator('.el-switch').click();
  await dlg.getByRole('button',{name:'保存',exact:true}).click();
  await secondary.getByRole('button',{name:'移除',exact:true}).waitFor();
  assert.equal(Object.hasOwn(writes.at(-1).body,'weight'),false);
  assert.equal(member.weight,9);
  await secondary.getByRole('button',{name:'编辑',exact:true}).click();
  await field(dlg,'权重').locator('input').fill('6');
  await dlg.getByRole('button',{name:'保存',exact:true}).click();
  await secondary.getByRole('button',{name:'移除',exact:true}).waitFor();
  assert.equal(writes.at(-1).body.weight,6);
  await secondary.getByRole('button',{name:'移除',exact:true}).click();
  await page.getByRole('button',{name:'删除',exact:true}).last().click();
  await secondary.waitFor({state:'detached'});
  assert.equal(writes.at(-1).api,'admin/nodes/40');
  await dlg.getByRole('button',{name:'添加服务器',exact:true}).click();
  await field(dlg,'服务器名称').locator('input').fill('新增服务器');
  await field(dlg,'隧道对外地址').locator('input').fill('third.example.test');
  await field(dlg,'权重').locator('input').fill('4');
  await dlg.getByRole('button',{name:'添加并获取安装命令'}).click();
  const install=page.getByRole('dialog',{name:'节点一键安装命令',exact:true});await install.waitFor();
  assert.equal(await install.locator('textarea').inputValue(),'fixture-install-for-server-41');
  assert.deepEqual(writes.at(-2),{api:'admin/nodes/20/servers',body:{name:'新增服务器',public_address:'',tunnel_public_host:'third.example.test',weight:4}});
  assert.equal(writes.at(-1).api,'admin/nodes/41/install-command');
  await install.getByRole('button',{name:'关闭',exact:true}).last().click();
  await dlg.getByRole('row').filter({hasText:'主出口机'}).getByRole('button',{name:'安装命令'}).click();
  await install.waitFor();assert.equal(await install.locator('textarea').inputValue(),'fixture-install-for-server-20');
  assert.deepEqual(errors,[]);console.log('PASS node-scoped server enrollment, weights, balancing, install commands, direct parent choice and legacy rule editing');
 } finally {await browser.close();await new Promise(resolve=>server.close(resolve))}
})().catch(err=>{console.error(err);server.close();process.exitCode=1});
