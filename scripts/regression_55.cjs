// Synthetic configuration chat responses; never reads or changes production data.
const assert = require('node:assert/strict');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const root = path.resolve(__dirname, '../web');
let mode = 'success', applies = 0;
const proposal = {id:'p55',action:'update',item_name:'测试配置',summary:'待确认的测试修改',risk:'high',diff:[{path:'name',before:'原值',after:'新值'}]};
const server = http.createServer((req,res)=>{
 if(req.url.startsWith('/api/config-center/chat')) {
  assert.equal(new URL(req.url,'http://test').searchParams.get('stream'),'1');
  req.resume();
  if(mode==='gateway') {res.writeHead(502,{'Content-Type':'text/html'});res.end('<html>Bad Gateway</html>');return;}
  if(mode==='json') {res.writeHead(400,{'Content-Type':'application/json'});res.end(JSON.stringify({code:1,msg:'请输入配置问题'}));return;}
  res.writeHead(200,{'Content-Type':'application/x-ndjson'});
  res.write(JSON.stringify({type:'progress',message:'正在读取配置并整理回复…'})+'\n');
  setTimeout(()=>{
   if(mode==='broken') {res.end();return;}
   res.write('{"type":"heartbeat"}\n');
   const response=mode==='model-error'?{code:1,msg:'模型暂不可用',data:{proposals:[proposal]}}:{code:0,data:{reply:'中文配置已读取，修改仍需确认。',proposals:[proposal]}};
   const bytes=Buffer.from(JSON.stringify({type:'result',status:mode==='model-error'?502:200,response})+'\n');
   // Split in the middle of a multi-byte Chinese character, not just between lines.
   const cut=bytes.indexOf(Buffer.from(mode==='model-error'?'模型':'中文'))+1;
   res.write(bytes.subarray(0,cut));setTimeout(()=>res.end(bytes.subarray(cut)),20);
  },350);
  return;
 }
 const file=path.resolve(root,'.'+decodeURIComponent(req.url.split('?')[0]==='/'?'/index.html':req.url.split('?')[0]));
 if(!file.startsWith(root+path.sep)||!fs.existsSync(file)){res.writeHead(404);res.end();return;}
 res.setHeader('Content-Type',file.endsWith('.js')?'text/javascript':file.endsWith('.css')?'text/css':file.endsWith('.html')?'text/html':'application/octet-stream');
 fs.createReadStream(file).pipe(res);
});
(async()=>{
 await new Promise(r=>server.listen(0,'127.0.0.1',r));
 const browser=await chromium.launch({executablePath:process.env.CHROMIUM_PATH,args:['--no-sandbox','--disable-dev-shm-usage','--no-zygote','--single-process']});
 try {
  const page=await browser.newPage({viewport:{width:1440,height:900}}),errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  await page.route('**/api/**',route=>{
   const p=new URL(route.request().url()).pathname;
   if(p==='/api/config-center/chat')return route.continue();
   if(p.endsWith('/apply'))applies++;
   let data={};
   if(p==='/api/auth/me')data={open_id:'test',name:'验收',role:'admin'};
   if(p==='/api/projects')data=[{id:'default',name:'测试项目',can_manage:true}];
   if(p==='/api/lists')data={lists:[]};
   if(p==='/api/conversations')data=[];
   if(p==='/api/list-items')data={items:[]};
   if(p==='/api/config')data={server:{mock:true},developer:{},bitable:{enabled:false},feishu:{}};
   if(p==='/api/config-center/catalog')data={items:[],ai_ready:true};
   return route.fulfill({contentType:'application/json',body:JSON.stringify({code:0,data})});
  });
  await page.goto('http://127.0.0.1:'+server.address().port);
  await page.locator('[data-view="config-center"]').click();
  const send=async(m)=>{mode=m;await page.locator('#ccText').fill('查看配置 '+m);await page.locator('#ccForm').evaluate(e=>e.requestSubmit());};
  await send('success');
  await page.getByRole('status').filter({hasText:'正在读取配置'}).waitFor();
  await page.getByText('中文配置已读取，修改仍需确认。',{exact:true}).waitFor();
  assert(await page.locator('[data-cc-apply]').isDisabled());assert.equal(applies,0);
  await page.locator('[data-cc-confirm2]').check();assert(await page.locator('[data-cc-apply]').isEnabled());assert.equal(applies,0);
  await send('gateway');await page.locator('#ccMsgs .cc-err').last().filter({hasText:'网关暂时无法完成请求'}).waitFor();
  assert(!await page.locator('#ccMsgs').textContent().then(t=>t.includes('<html>')));
  await send('broken');await page.locator('#ccMsgs .cc-err').last().filter({hasText:'连接中断'}).waitFor();
  await send('json');await page.locator('#ccMsgs .cc-err').last().filter({hasText:'请输入配置问题'}).waitFor();
  await send('model-error');await page.locator('#ccMsgs .cc-err').last().filter({hasText:'模型暂不可用'}).waitFor();
  assert.equal(await page.locator('[data-cc-prop]').count(),2);assert.equal(applies,0);
  await send('success');await page.waitForFunction(()=>document.querySelectorAll('#ccMsgs .cc-msg-ai .md-body').length===6 && !document.querySelector('.cc-typing'));
  assert.equal(await page.getByText('中文配置已读取，修改仍需确认。',{exact:true}).count(),2);
  assert.deepEqual(errors,[]);
  await page.screenshot({path:process.env.IBPC_SCREENSHOT || '/tmp/ibpc-55-config.png'});
  console.log('PASS: streamed progress; UTF-8 chunks; confirmation retained; no automatic writes; gateway/truncated/JSON/model errors; retry');
 } finally {await browser.close();await new Promise(r=>server.close(r));}
})().catch(e=>{console.error(e);server.close();process.exitCode=1;});
