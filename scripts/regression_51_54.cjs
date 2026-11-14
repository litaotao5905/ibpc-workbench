// Run against a local workbench with synthetic API responses. No production writes.
const assert = require('node:assert/strict');
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAACklEQVR4nGMAAQAABQABDQottAAAAABJRU5ErkJggg==','base64');
(async()=>{
 const browser=await chromium.launch({executablePath:process.env.CHROMIUM_PATH,args:['--no-sandbox','--disable-dev-shm-usage','--no-zygote','--single-process']});
 try {
  const page=await browser.newPage({viewport:{width:1440,height:900}});
  const errors=[];page.on('pageerror',e=>errors.push(e.message));
  const base=process.env.IBPC_URL || 'http://127.0.0.1:18154';
  if(process.env.IBPC_SESSION) await page.context().addCookies([{name:'ibpc_session',value:process.env.IBPC_SESSION,url:base}]);
  const fields=[{name:'问题描述',type:1},{name:'处理意见',type:1},{name:'优先级',type:3,options:['P1','P2']},{name:'附件',type:17},{name:'开始处理',type:3001,ui_type:'Button'},{name:'打开文档',type:3001,ui_type:'Button'}];
  const def={id:'regression',name:'回归问题清单',editable:true,allow_dispatch:true,app_token:'baseTest',table_id:'tblTest'};
  const img={name:'image.png',url:'https://open.feishu.cn/open-apis/drive/v1/medias/testimage/download'};
  let records=Array.from({length:50},(_,i)=>({record_id:'rec'+i,fields:{'问题描述':'已有记录'+i,'开始处理':'BUTTON_SEARCH_ONLY'},links:{'打开文档':'https://example.com/docs'},images:{'附件':[img]}}));
  let syncs=0,assists=0,saves=0,summaries=0;
  const data=()=>({list:def,fields,records,last_synced_at:new Date().toISOString(),last_error:'',syncing:false});
  await page.route('**/api/**',async route=>{
   const req=route.request(),url=new URL(req.url()),p=url.pathname;
   const json=(d)=>route.fulfill({contentType:'application/json',body:JSON.stringify({code:0,data:d})});
   if(p==='/api/auth/me')return json({open_id:'test',name:'验收',role:'admin'});
   if(p==='/api/projects')return json([{id:'default',name:'百胜 iBPC',can_manage:true},{id:'second',name:'第二项目',can_manage:true}]);
   if(p==='/api/lists')return json({lists:[def]});
   if(p==='/api/lists/regression/data')return json(data());
   if(p==='/api/lists/regression/sync'){
    if (url.searchParams.get('wait') !== '1') return json(data());
    syncs++;
    await new Promise(r=>setTimeout(r,250));
    records.push({record_id:'rec_new',fields:{'问题描述':'飞书新增验收记录'},images:{'附件':[img]}});return json(data());
   }
   if(p==='/api/lists/regression/ai-assist'){
    assists++;const body=req.postDataBuffer().toString('latin1');
    assert.match(body,/filename="browser.png"/);
    if(assists===2) assert.match(body,/assistant/);
    return json({fields:{'问题描述':assists===1?'截图中的项目名称为空白':'刷新后项目名称仍为空白','优先级':'P1'}});
   }
   if(p==='/api/lists/regression/records'){
    saves++;const body=req.postDataBuffer().toString('utf8');
    assert.match(body,/name="attachment_field"\r\n\r\n附件/);
    assert.match(body,/filename="browser.png"/);
    assert.match(body,/刷新后项目名称仍为空白/);
    return json({record:{record_id:'rec_saved',fields:{'问题描述':'刷新后项目名称仍为空白'},images:{'附件':[img]}}});
   }
   if(p==='/api/media-proxy') {assert.equal(url.searchParams.get('url'),img.url);return route.fulfill({contentType:'image/png',body:png});}
   if(p==='/api/conversations/c1/summary'){
    summaries++;const b=req.postDataJSON();
    await new Promise(resolve => setTimeout(resolve, 250));
    if(summaries===2)assert.match(b.instructions,/只保留结论/);
    assert.equal(b.action,'generate');return json({summary:summaries===1?'原因已定位，修复已验证。':'修复已验证。'});
   }
   if(p==='/api/conversations')return json([]);
   if(p==='/api/list-items')return json({items:[]});
   if(p==='/api/config')return json({server:{mock:true},developer:{},bitable:{enabled:false},feishu:{}});
   return json({});
  });
  await page.goto(base);
  await page.getByRole('button',{name:'回归问题清单',exact:true}).click();
  const sel=page.locator('#sbProjectSelect');
  assert.equal(await sel.locator('option:checked').textContent(),'百胜 iBPC');
  const color=await sel.evaluate(e=>getComputedStyle(e).color);
  assert.notEqual(color,'rgb(255, 255, 255)');
  await sel.selectOption('second');await page.waitForLoadState('domcontentloaded');
  await page.waitForFunction(()=>document.querySelector('#sbProjectSelect')?.value==='second');
  assert.equal(await sel.locator('option:checked').textContent(),'第二项目');
  await page.getByRole('button',{name:'回归问题清单',exact:true}).click();
  // Button columns are opt-in, narrow, and excluded from text search and sorting.
  assert.equal(await page.locator('#glHead th.gl-button-column').count(), 0);
  await page.locator('#glBtnCols').click();
  await page.locator('#glColPick [data-gl-col="开始处理"]').check();
  await page.locator('#glColPick [data-gl-col="打开文档"]').check();
  await page.locator('#glBtnCols').click();
  const buttonHeaders = page.locator('#glHead th.gl-button-column');
  assert.equal(await buttonHeaders.count(), 2);
  assert.equal(await buttonHeaders.first().getAttribute('data-gl-sort'), null);
  assert((await buttonHeaders.first().boundingBox()).width < 150);
  const openRecord = page.locator('#glBody tr[data-rec="rec0"] a[aria-label="开始处理（前往飞书）"]');
  assert.match(await openRecord.getAttribute('href'), /record-link\/rec0\?project_id=second$/);
  assert.equal(await page.locator('#glBody tr[data-rec="rec0"] a[title="打开按钮链接"]').getAttribute('href'), 'https://example.com/docs');
  await page.locator('#glSearch').fill('BUTTON_SEARCH_ONLY');
  await page.getByText('没有匹配的记录', {exact:true}).waitFor();
  await page.locator('#glSearch').fill('');
  const thumb=page.locator('#glBody .cell-thumb').first();
  await thumb.waitFor();await page.waitForFunction(()=>document.querySelector('#glBody .cell-thumb')?.naturalWidth>0);
  assert.match(await thumb.getAttribute('src'),/^\/api\/media-proxy\?/);
  await thumb.click();await page.waitForFunction(()=>document.querySelector('.img-viewer:not([hidden]) .img-viewer-img')?.naturalWidth>0);
  await page.keyboard.press('Escape');
  await page.locator('#glBtnCreate').click();
  const modal=page.locator('#glEditDrawer');await modal.waitFor({state:'visible'});
  const left=await modal.locator('.ai-form-conversation').boundingBox(),right=await modal.locator('.ai-form-fields').boundingBox();
  assert(left.x+left.width<=right.x+2);
  await page.locator('#glAssistFiles').setInputFiles({name:'browser.png',mimeType:'image/png',buffer:png});
  assert.equal(await modal.locator('#glAssistPendingPreviews img').count(),1);
  await modal.locator('#glAssistPendingPreviews img').click();await page.waitForFunction(()=>document.querySelector('.img-viewer:not([hidden]) .img-viewer-img')?.naturalWidth>0);await page.keyboard.press('Escape');
  await page.locator('#glAssistText').fill('截图红框里标题为空白');await page.locator('#glAssistRun').click();
  await page.waitForFunction(()=>document.querySelector('[data-gledit-name="问题描述"]')?.value==='截图中的项目名称为空白');
  assert.equal(await modal.locator('[data-gledit-name="处理意见"]').inputValue(),'');
  assert.equal(await modal.locator('.ai-form-fields #glAssistPreviews img').count(),1);
  await page.locator('#glAssistText').fill('刷新后仍然如此');await page.locator('#glAssistRun').click();
  await page.waitForFunction(()=>document.querySelector('[data-gledit-name="问题描述"]')?.value==='刷新后项目名称仍为空白');
  await page.screenshot({path:process.env.IBPC_SCREENSHOT || '/tmp/ibpc-51-form.png'});
  await page.locator('#glEditSave').click();await page.waitForFunction(()=>document.querySelector('#glEditDrawer').getAttribute('aria-hidden')==='true');
  assert.equal(saves,1);assert.equal(assists,2);
  // Begin manual sync on page one with a non-matching search; new row is on page two.
  await page.locator('#glSearch').fill('已有记录');
  await page.locator('#glBtnSync').click();await page.getByText('飞书新增验收记录',{exact:true}).waitFor();
  assert.equal(syncs,1);assert.equal(await page.locator('#glSearch').inputValue(),'');
  assert.match(await page.locator('#glSyncMeta').textContent(),/上次同步/);
  // Exercise the same summary UI using a synthetic selected conversation.
  await page.evaluate(()=>{state.allConversations=[{id:'c1',source_items:[{list_id:'regression',record_id:'rec1',title:'已有记录1'}],title:'总结验收'}];state.selectedConvId='c1';renderTopicBinding();document.querySelector('#btnConversationSummary').click();});
  const summary=page.locator('#conversationSummaryDialog');await summary.waitFor({state:'visible'});
  const editor = summary.locator('.summary-editor');
  await editor.getByRole('status').filter({hasText:'正在读取话题消息并生成总结'}).waitFor();
  assert.equal(await editor.locator('#conversationSummaryText').getAttribute('aria-busy'), 'true');
  await page.waitForFunction(()=>document.querySelector('#conversationSummaryText').value==='原因已定位，修复已验证。');
  assert.equal(await editor.locator('#conversationSummaryCount').textContent(), `${Array.from('原因已定位，修复已验证。').length} / 150 字`);
  assert.equal(await editor.getByRole('status').textContent(), '');
  await page.locator('#conversationSummaryInstructions').fill('只保留结论');await page.locator('#conversationSummaryRefine').click();
  await page.waitForFunction(()=>document.querySelector('#conversationSummaryText').value==='修复已验证。');
  assert.equal(await page.locator('#conversationSummaryField option').count(),3); // default + two writable text fields
  await page.locator('#conversationSummaryClose').click();
  await page.setViewportSize({width:390,height:844});await page.locator('#glBtnCreate').click();
  const small=await modal.boundingBox();assert(small.x>=0 && small.x+small.width<=391);
  assert.deepEqual(errors,[]);
  console.log('PASS: project names/switch; authenticated thumbnails/enlarge; two-panel desktop/mobile; image AI followup; attachment save; 50+ record sync/page navigation; summary refinement and inline progress; Feishu button column display and navigation');
 } finally {await browser.close();}
})().catch(e=>{console.error(e);process.exitCode=1;});
