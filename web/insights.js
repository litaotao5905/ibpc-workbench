/* iBPC AI dashboard: no stored conversation history. Only authorized data
   is fetched; AI text is rendered as textContent, never as HTML. */
const INS = {access:null,loaded:false,busy:false,bootstrapped:false,projectId:'',overview:null,answer:null,question:'',panelOpen:false,generation:0};
function insEl(tag,cls,text){
  const e=document.createElement(tag);
  if(cls)e.className=cls;
  if(text!==undefined&&text!==null)e.textContent=String(text);
  return e;
}
function insNode(id){return document.getElementById(id);}
function insError(msg){const e=insNode('insStatus');if(e)e.textContent=msg||'';}
function insDate(t){
  if(!t)return '暂无同步时间';
  const d=new Date(t);
  return Number.isNaN(d.getTime())?'暂无同步时间':d.toLocaleString('zh-CN',{month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit'});
}
async function insightUpdateAccess(){
  INS.access=null;
  document.body.classList.remove('has-insights');
  try{
    const {json}=await apiFetch('/api/insights/access',{timeout:12000});
    if(json.code===0&&json.data?.allowed){
      INS.access=json.data;
      document.body.classList.add('has-insights');
    }
  }catch(_){/* login/project may still be loading */}
  if(!INS.access&&state.currentView==='insights')switchView('tasks');
}
function insightInit(){
  if(INS.loaded||!insNode('insChatForm'))return;
  INS.loaded=true;
  insNode('insChatForm').addEventListener('submit',e=>{e.preventDefault();void insAsk();});
  insNode('insRefresh')?.addEventListener('click',()=>void insightOpen(true));
  insNode('insExport')?.addEventListener('click',()=>insExportPDF());
  insNode('insCardsExpand')?.addEventListener('click',()=>{
    const grid=insNode('insAICards'),button=insNode('insCardsExpand');
    const showMore=grid.classList.contains('ins-extra-collapsed');
    grid.classList.toggle('ins-extra-collapsed',!showMore);
    button.setAttribute('aria-expanded',String(showMore));
    button.textContent=showMore?'收起补充分析':'展开其余分析卡片';
  });
  insNode('insFab')?.addEventListener('click',()=>insTogglePanel(true));
  insNode('insPanelClose')?.addEventListener('click',()=>insTogglePanel(false));
  insNode('insPanelMask')?.addEventListener('click',()=>insTogglePanel(false));
  insNode('insAssistant')?.addEventListener('click',e=>{
    const suggestion=e.target.closest('button[data-ins-suggestion]');
    if(suggestion){
      insNode('insQuestion').value=suggestion.dataset.insSuggestion||'';
      void insAsk();
    }
    const evidence=e.target.closest('button[data-evidence-list]');
    if(evidence)switchView('list:'+evidence.dataset.evidenceList);
  });
  insNode('insQuestion')?.addEventListener('keydown',e=>{
    if(e.key==='Enter'&&!e.shiftKey){e.preventDefault();void insAsk();}
  });
  document.addEventListener('keydown',e=>{
    if(e.key==='Escape'&&INS.panelOpen)insTogglePanel(false);
  });
  insNode('insManage')?.addEventListener('click',()=>void insPermissions());
  insNode('insGrantSave')?.addEventListener('click',()=>void insSaveGrants());
  insNode('insGrantClose')?.addEventListener('click',()=>{insNode('insGrantDialog').hidden=true;});
}
function insTogglePanel(open){
  INS.panelOpen=!!open;
  insNode('insAssistant').hidden=!open;
  insNode('insPanelMask').hidden=!open;
  insNode('insFab').setAttribute('aria-expanded',String(!!open));
  if(open)insNode('insQuestion').focus();
}
function insReportReset(){
  INS.overview=null;INS.answer=null;INS.question='';
  insNode('insReportTitle').textContent='项目概览与关键风险';
  insNode('insReportLead').textContent='从项目清单与可访问资料生成动态看板，AI 按实际数据识别进度、风险及值得关注的问题。';
  insNode('insOverviewMetrics').replaceChildren();
  insNode('insOverviewCharts').replaceChildren();
  insNode('insAICards').replaceChildren();
  insNode('insAICards').classList.remove('ins-extra-collapsed');
  const more=insNode('insCardsExpand');if(more){more.hidden=true;more.setAttribute('aria-expanded','false');}
  insNode('insAISummary').replaceChildren();
  insNode('insAISummary').hidden=true;
  insNode('insDashboard').hidden=true;
  insNode('insDashboardError').hidden=true;
  insNode('insDashboardLoading').hidden=false;
  insNode('insAIProgress').hidden=false;
  insNode('insExport').disabled=true;
  insError('');
}
async function insightOpen(force=false){
  insightInit();
  if(!INS.access)await insightUpdateAccess();
  if(!INS.access){insError('当前账号没有此项目的 AI 洞察权限');return;}
  const project=INS.access.project_id||'default';
  if(INS.busy&&!force&&INS.projectId===project)return;
  if(!force&&INS.bootstrapped&&INS.projectId===project)return;
  if(force)INS.busy=false; // any older AI call is discarded by generation guard
  const newGeneration=++INS.generation;
  if(INS.projectId && INS.projectId!==project){
    INS.busy=false;
    // Never leave another project's temporary analysis visible after a switch.
    const panel=insNode('insPanelMessages');
    panel.replaceChildren();
    panel.append(insEl('div','ins-assistant-greeting','这是当前项目的临时 AI 分析，分析记录不会保存。'));
    insTogglePanel(false);
  }
  INS.projectId=project;
  INS.bootstrapped=false;
  insNode('insProjectName').textContent=INS.access.project_name||'当前项目';
  insNode('insManage').hidden=!INS.access.can_manage;
  insReportReset();
  try{
    const {json}=await apiFetch('/api/insights/dashboard',{timeout:90000});
    if(newGeneration!==INS.generation)return;
    if(json.code!==0)throw new Error(json.msg||'无法加载当前项目数据');
    INS.overview=json.data||{};
    insRenderOverview(INS.overview);
    INS.bootstrapped=true;
    insNode('insDashboardLoading').hidden=true;
    insNode('insDashboard').hidden=false;
    insNode('insExport').disabled=false;
    insNode('insUpdatedAt').textContent='数据快照 '+insDate(INS.overview.generated_at);
    insNode('insReportTime').textContent='数据更新 '+insDate(INS.overview.generated_at);
    if(INS.overview.lists?.length){
      // Enrich baseline metrics with AI-generated cards; the dashboard does
      // not depend on AI provider uptime to show the authorized overview.
      void insAnalyze('综合分析当前项目的数据，识别最重要的进展、关键风险、异常与下一步行动。使用多个指标、图表和风险卡片构建 Dashboard，不要输出单纯聊天式回答。',true);
    }else{
      insNode('insAIProgress').textContent='当前账号可见的项目清单暂无数据，无法生成可靠的 AI 洞察。';
    }
  }catch(err){
    if(newGeneration!==INS.generation)return;
    insNode('insDashboardLoading').hidden=true;
    const el=insNode('insDashboardError');
    el.textContent='无法读取有权限的项目数据：'+err.message+'。请检查飞书授权或重试。';
    el.hidden=false;
    insNode('insUpdatedAt').textContent='数据未加载';
  }
}
function insMetric(title,value,sub,type){
  const el=insEl('article','ins-kpi ins-kpi-'+(type||'normal'));
  el.append(insEl('span','ins-kpi-label',title),insEl('strong','ins-kpi-value',value));
  if(sub)el.append(insEl('span','ins-kpi-sub',sub));
  return el;
}
function insRenderOverview(data){
  const list=Array.isArray(data.lists)?data.lists:[];
  const total=list.reduce((a,l)=>a+(Number(l.total)||0),0);
  const withStatus=list.filter(l=>l.status_field);
  const tracked=withStatus.reduce((a,l)=>a+(Number(l.total)||0),0);
  const completed=withStatus.reduce((a,l)=>a+(Number(l.completed)||0),0);
  const overdue=withStatus.reduce((a,l)=>a+(Number(l.overdue)||0),0);
  const metrics=insNode('insOverviewMetrics');metrics.replaceChildren();
  metrics.append(insMetric('可见清单',list.length+' 项','以当前登录用户的飞书权限为准'));
  metrics.append(insMetric('可见记录',total.toLocaleString('zh-CN')+' 条','各授权清单合计'));
  if(tracked>0){
    metrics.append(insMetric('已识别完成率',(completed/tracked*100).toFixed(1)+'%','仅统计识别到状态字段的 '+tracked+' 条'));
    metrics.append(insMetric('已确认延期',overdue+' 条','仅统计具备可识别截止日期和状态的记录',overdue>0?'risk':'normal'));
  }else{
    metrics.append(insMetric('状态分析','数据不足','缺少可识别的状态字段'));
  }
  const root=insNode('insOverviewCharts');root.replaceChildren();
  if(!list.length){
    root.append(insEl('div','ins-empty-state','当前账号没有可用于展示的清单数据。'));
    return;
  }
  const scale=Math.max(...list.map(x=>Number(x.total)||0),1);
  const panel=insEl('article','ins-overview-panel');
  panel.append(insEl('h4','ins-panel-title','各清单记录规模'));
  list.forEach(x=>{
    const row=insEl('div','ins-list-bar-row');
    row.append(insEl('span','ins-list-bar-label',x.name));
    const track=insEl('div','ins-list-bar-track');
    const fill=insEl('span','ins-list-bar-fill');
    fill.style.width=Math.max(2,Number(x.total||0)/scale*100)+'%';
    track.append(fill);
    row.append(track,insEl('strong','ins-list-bar-value',x.total));
    panel.append(row);
  });
  root.append(panel);
  const second=insEl('article','ins-overview-panel');
  second.append(insEl('h4','ins-panel-title','清单状态与异常'));
  let actionable=false;
  list.forEach(x=>{
    if(!x.status_field&&!Number(x.overdue)&&!x.warning)return;
    actionable=true;
    const row=insEl('div','ins-list-state');
    const title=insEl('div','ins-list-state-head');
    title.append(insEl('strong','',x.name));
    title.append(insEl('small','',x.status_field?'完成 '+Number(x.rate||0).toFixed(1)+'%':'状态未识别'));
    row.append(title);
    if(x.status_field){
      const track=insEl('div','ins-state-progress');
      const fill=insEl('div','ins-state-progress-fill');
      fill.style.width=Math.max(0,Math.min(100,Number(x.rate||0)))+'%';
      track.append(fill);row.append(track);
    }
    if(Number(x.overdue)>0)row.append(insEl('p','ins-state-alert','已确认逾期 '+x.overdue+' 条'));
    if(x.warning)row.append(insEl('p','ins-state-alert','数据同步存在异常，请复核'));
    second.append(row);
  });
  if(!actionable)second.append(insEl('p','ins-panel-empty','暂无足够状态数据，可通过右下角 AI 指定更合适的分析维度。'));
  root.append(second);
  if(Array.isArray(data.warnings)&&data.warnings.length){
    insNode('insDataNote').textContent='数据注意：'+data.warnings.slice(0,2).join('；');
  }else{insNode('insDataNote').textContent='本页分析不会保存历史记录';}
}
function insSVGCard(card){
  const labels=Array.isArray(card.labels)?card.labels:[];
  const nums=(Array.isArray(card.values)?card.values:[]).map(Number);
  if(labels.length<2||labels.length!==nums.length||nums.some(v=>!Number.isFinite(v)))return null;
  const NS='http://www.w3.org/2000/svg';
  const svg=document.createElementNS(NS,'svg');
  svg.setAttribute('viewBox','0 0 420 166');svg.setAttribute('role','img');
  svg.setAttribute('aria-label','趋势：'+labels.map((l,i)=>l+' '+nums[i]).join('，'));
  svg.classList.add('ins-line-chart');
  const lo=Math.min(...nums),hi=Math.max(...nums),denom=hi===lo?1:hi-lo;
  const pts=nums.map((v,i)=>[24+i*372/(nums.length-1),127-(v-lo)/denom*99]);
  const path=document.createElementNS(NS,'polyline');
  path.setAttribute('points',pts.map(p=>p.join(',')).join(' '));
  path.setAttribute('stroke','#b77780');path.setAttribute('stroke-width','3');
  path.setAttribute('stroke-linejoin','round');path.setAttribute('fill','none');svg.append(path);
  pts.forEach(([x,y])=>{
    const dot=document.createElementNS(NS,'circle');
    dot.setAttribute('cx',x);dot.setAttribute('cy',y);dot.setAttribute('r','3.5');dot.setAttribute('fill','#b77780');
    svg.append(dot);
  });
  const row=insEl('div','ins-line-labels');
  row.append(insEl('span','',labels[0]),insEl('span','',labels[labels.length-1]));
  const wrap=insEl('div','ins-line-wrap');wrap.append(svg,row);return wrap;
}
function insEvidence(card,answer){
  const known=new Map((answer.evidence||[]).map(x=>[x.id,x]));
  const ids=Array.isArray(card.evidence_ids)?card.evidence_ids:[];
  if(!ids.length)return null;
  const wrap=insEl('div','ins-evidence');
  ids.slice(0,4).forEach(id=>{
    const e=known.get(id);if(!e)return;
    const b=insEl('button','ins-source',e.title||e.kind);
    b.type='button';b.title='查看来源：'+(e.title||'');
    if((e.kind==='record'||e.kind==='list')&&/^[\w-]{1,80}$/.test(e.list_id||''))b.dataset.evidenceList=e.list_id;
    else if(e.kind==='conversation')b.dataset.evidenceConv=e.conversation_id||'1';
    else if(e.kind!=='background')return;
    wrap.append(b);
  });
  return wrap.childNodes.length?wrap:null;
}
function insRenderAICard(card,answer){
  const kind=['metric','bar','line','list','note'].includes(card.kind)?card.kind:'note';
  const el=insEl('article','ins-card ins-card-'+kind);
  el.append(insEl('h4','ins-card-title',card.title||'分析发现'));
  if(kind==='metric'&&card.value)el.append(insEl('div','ins-card-value',card.value));
  if(card.text)el.append(insEl('p','ins-card-text',card.text));
  if(kind==='line'){const chart=insSVGCard(card);if(chart)el.append(chart);}
  if(kind==='bar'&&Array.isArray(card.labels)&&Array.isArray(card.values)){
    const nums=card.values.map(Number),max=Math.max(...nums.filter(Number.isFinite),1);
    nums.slice(0,10).forEach((v,i)=>{
      if(!Number.isFinite(v)||v<0)return;
      const row=insEl('div','ins-chart-row');
      row.append(insEl('span','ins-chart-label',card.labels[i]||''));
      const track=insEl('div','ins-chart-track');
      const fill=insEl('div','ins-chart-fill');fill.style.width=v/max*100+'%';track.append(fill);
      row.append(track,insEl('strong','ins-chart-value',v));el.append(row);
    });
  }
  if(kind==='list'&&Array.isArray(card.items)){
    const ul=insEl('ul','ins-card-list');
    card.items.slice(0,12).forEach(x=>ul.append(insEl('li','',x)));el.append(ul);
  }
  const evidence=insEvidence(card,answer);if(evidence)el.append(evidence);
  return el;
}
function insRenderAI(answer,question){
  INS.answer=answer;INS.question=question;
  const cards=(Array.isArray(answer.cards)?answer.cards:[]).slice(0,8);
  insNode('insReportTitle').textContent=answer.title||'项目深度洞察';
  insNode('insReportLead').textContent='AI 基于当前账号可见项目数据生成分析，可使用右下角入口改变分析焦点。';
  insNode('insAnalysisHint').textContent='当前关注：'+(question.length>64?question.slice(0,64)+'…':question);
  const summary=insNode('insAISummary');summary.replaceChildren();
  summary.classList.remove('ins-summary-collapsed');
  const summaryText=String(answer.summary||'');
  summary.append(insEl('span','ins-summary-label','✦  AI 分析摘要'),insEl('p','',summaryText));
  if([...summaryText].length>130){
    summary.classList.add('ins-summary-collapsed');
    const reveal=insEl('button','ins-summary-toggle','查看完整分析');
    reveal.type='button';reveal.setAttribute('aria-expanded','false');
    reveal.addEventListener('click',()=>{
      const expanded=summary.classList.toggle('ins-summary-collapsed')===false;
      reveal.textContent=expanded?'收起摘要':'查看完整分析';
      reveal.setAttribute('aria-expanded',String(expanded));
    });
    summary.append(reveal);
  }
  summary.hidden=false;
  const host=insNode('insAICards');host.replaceChildren();
  if(cards.length===0){
    host.append(insEl('p','ins-cards-empty','AI 仅返回了分析摘要。可点击「刷新洞察」重试，或通过右下角「问 AI」提出具体问题。'));
  }
  cards.forEach((card,i)=>{
    const tile=insRenderAICard(card,answer);
    if(i>=4)tile.classList.add('ins-card-extra');
    host.append(tile);
  });
  const more=insNode('insCardsExpand');
  const hasMore=cards.length>4;
  host.classList.toggle('ins-extra-collapsed',hasMore);
  more.hidden=!hasMore;
  more.setAttribute('aria-expanded','false');
  more.textContent=hasMore?'展开其余 '+(cards.length-4)+' 张分析卡片':'';
  insNode('insReportTime').textContent='报告更新 '+insDate(answer.generated_at);
  insNode('insExport').disabled=false;
}
function insPanelMessage(role,text,followUps){
  const host=insNode('insPanelMessages');
  const row=insEl('div','ins-panel-message ins-panel-'+role,text);
  host.append(row);
  if(role==='ai'&&Array.isArray(followUps)&&followUps.length){
    const chips=insEl('div','ins-assistant-suggestions');
    followUps.slice(0,3).forEach(q=>{
      const b=insEl('button','',q);b.type='button';b.dataset.insSuggestion=q;chips.append(b);
    });
    host.append(chips);
  }
  host.scrollTop=host.scrollHeight;
}
async function insAnalyze(question,automatic=false){
  if(INS.busy||!INS.access)return;
  const generation=INS.generation;
  INS.busy=true;
  const btn=insNode('insSend');btn.disabled=true;
  const refresh=insNode('insRefresh');refresh.disabled=true;
  insNode('insAIProgress').hidden=false;
  insNode('insAIProgress').textContent=automatic?'✦ AI 正在结合项目数据识别重要指标与风险…':'✦ AI 正在根据指定维度更新 Dashboard…';
  if(!automatic){insPanelMessage('user',question);insError('AI 正在分析…');}
  try{
    const context=INS.answer?String(INS.answer.summary||'').slice(0,900):'';
    const {json}=await apiFetch('/api/insights/chat',{
      method:'POST',timeout:175000,
      body:JSON.stringify({text:question,context})
    });
    if(generation!==INS.generation)return;
    if(json.code!==0||!json.data?.answer)throw new Error(json.msg||'AI 分析失败');
    insRenderAI(json.data.answer,question);
    insNode('insAIProgress').hidden=true;
    if(!automatic){
      insPanelMessage('ai','已根据你的关注点更新看板。'+String(json.data.answer.summary||'').slice(0,300),json.data.answer.follow_ups);
      insNode('insQuestion').value='';
    }
    insError('');
  }catch(e){
    if(generation!==INS.generation)return;
    insNode('insAIProgress').textContent='AI 分析暂时不可用：'+e.message+'。你仍可查看上方已授权的数据概览。';
    if(!automatic){insPanelMessage('ai','本次分析未完成：'+e.message);insError(e.message);}
  }finally{
    if(generation===INS.generation){
      INS.busy=false;btn.disabled=false;refresh.disabled=false;
    }
  }
}
async function insAsk(){
  const question=(insNode('insQuestion')?.value||'').trim();
  if(!question||INS.busy||!INS.access)return;
  if([...question].length>1800){insError('最多输入 1800 字');return;}
  if(!INS.overview){insError('项目数据尚未加载，请先刷新看板');return;}
  await insAnalyze(question,false);
}
function insExportPDF(){
  if(!INS.overview)return;
  // Browser print-to-PDF ensures Chinese and live SVG charts are preserved.
  // No document or print payload is uploaded to the server.
  insTogglePanel(false);
  insError('请在浏览器打印对话框选择“保存为 PDF”；报告仅保存在你的设备上。');
  window.print();
}
async function insPermissions(){
  try{
    const {json}=await apiFetch('/api/insights/permissions');
    if(json.code!==0)throw new Error(json.msg||'加载授权失败');
    const host=insNode('insGrantMembers');host.replaceChildren();
    (json.data||[]).forEach(m=>{
      const label=insEl('label','ins-grant-member');
      const cb=insEl('input');cb.type='checkbox';cb.value=m.open_id;
      cb.checked=!!m.allowed;cb.disabled=!!m.automatic;
      label.append(cb,insEl('span','',m.name||m.open_id));
      if(m.automatic)label.append(insEl('small','','项目管理员自动授权'));
      host.append(label);
    });
    insNode('insGrantDialog').hidden=false;
  }catch(e){insError(e.message);}
}
async function insSaveGrants(){
  const ids=[...insNode('insGrantMembers').querySelectorAll('input:checked:not(:disabled)')].map(c=>c.value);
  try{
    const {json}=await apiFetch('/api/insights/permissions',{method:'PUT',body:JSON.stringify({member_ids:ids})});
    if(json.code!==0)throw new Error(json.msg||'保存失败');
    insNode('insGrantDialog').hidden=true;insError('洞察权限已更新');
  }catch(e){insError(e.message);}
}
