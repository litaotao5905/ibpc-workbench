/* iBPC AI dashboard: no stored conversation history. Only authorized data
   is fetched; AI text is rendered as textContent, never as HTML. */
const INS = {access:null,loaded:false,busy:false,bootstrapped:false,projectId:'',overview:null,answer:null,panelOpen:false,generation:0,lens:'dev'};
const INS_LENSES = {
  exec:{label:'老板 / 高管',headline:'交付信心与关键决策',rail:'优先决策',
    prompt:'评估交付信心、里程碑风险与跨团队阻塞，按优先级列出需要高管介入的决策。'},
  pm:{label:'项目经理',headline:'进度风险与站会跟进',rail:'优先行动',
    prompt:'分析逾期、至少 3 天未更新的事项、负责人工作量与测试积压，给出站会可跟进的行动。'},
  dev:{label:'研发成员',headline:'我的任务与待解除阻塞',rail:'下一步行动',
    prompt:'梳理与我相关的未完成事项、待验证项和上游阻塞，按优先级给出下一步。'}
};
function insDefaultLens(value){
  return Object.hasOwn(INS_LENSES,value)?value:'dev';
}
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
  const projectId=state.currentProject?.id||'default';
  INS.access=null;
  document.body.classList.remove('has-insights');
  try{
    const {json}=await apiFetch('/api/insights/access',{timeout:12000,projectId});
    if(projectId!==(state.currentProject?.id||'default'))return;
    if(json.code===0&&json.data?.allowed){
      INS.access=json.data;
      document.body.classList.add('has-insights');
    }
  }catch(_){/* login/project may still be loading */}
  if(projectId===(state.currentProject?.id||'default')&&!INS.access&&state.currentView==='insights')switchView('tasks');
}
function insightInit(){
  if(INS.loaded||!insNode('insChatForm'))return;
  INS.loaded=true;
  insNode('insChatForm').addEventListener('submit',e=>{e.preventDefault();void insAsk();});
  insNode('insRefresh')?.addEventListener('click',()=>void insightOpen(true));
  insNode('insExport')?.addEventListener('click',()=>insExportPDF());
  insNode('insLensSwitcher').addEventListener('click',e=>{
    const button=e.target.closest('button[data-ins-lens]');
    if(button)insSwitchLens(button.dataset.insLens);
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
function insSetLens(lens,enabled){
  INS.lens=lens;
  insNode('insLensSwitcher').querySelectorAll('button[data-ins-lens]').forEach(button=>{
    button.setAttribute('aria-pressed',String(button.dataset.insLens===lens));
    button.disabled=!enabled;
  });
  insNode('insReportLens').textContent=INS_LENSES[lens].label;
  insNode('insActionTitle').textContent=INS_LENSES[lens].rail;
}
function insResetAnalysis(){
  INS.answer=null;
  INS.busy=false;
  insNode('insSend').disabled=false;
  insNode('insReportTitle').textContent=INS_LENSES[INS.lens].headline;
  for(const id of ['insAISummary','insReportHealth','insAICards']){
    insNode(id).replaceChildren();
  }
  for(const id of ['insAISummary','insReportHealth','insAnalysisHeading','insAIProgress']){
    insNode(id).hidden=true;
  }
  insNode('insActions').replaceChildren(insEl('p','ins-panel-empty','行动建议将在分析完成后显示。'));
  insError('');
}
function insResetAssistant(){
  insNode('insPanelMessages').replaceChildren(
    insEl('div','ins-assistant-greeting','可以针对当前视角提问，或从看板选择一项行动深入分析。')
  );
  insNode('insQuestion').value='';
  insTogglePanel(false);
}
function insightLeave(){
  ++INS.generation;
  INS.bootstrapped=false;
  INS.busy=false;
  INS.overview=null;
  if(INS.loaded){
    insNode('insDashboard').hidden=true;
    insResetAssistant();
    insNode('insGrantDialog').hidden=true;
  }
}
function insSwitchLens(lens){
  if(!INS.overview||!Object.hasOwn(INS_LENSES,lens)||lens===INS.lens)return;
  ++INS.generation;
  insSetLens(lens,true);
  insResetAnalysis();
  insResetAssistant();
  insRenderOverview(INS.overview);
  insNode('insPrintable').scrollTop=0;
  insStartBrief();
}
function insStartBrief(){
  if(INS.overview.lists?.some(list=>Number(list.total)>0)){
    void insAnalyze(INS_LENSES[INS.lens].prompt,true);
  }else{
    insNode('insAIProgress').hidden=false;
    insNode('insAIProgress').textContent='当前可见清单暂无记录。';
    insNode('insActions').replaceChildren(insEl('p','ins-panel-empty','暂无行动建议。'));
  }
}
async function insightOpen(force=false){
  insightInit();
  const project=state.currentProject?.id||'default';
  if(!force&&INS.bootstrapped&&INS.projectId===project)return;
  const generation=++INS.generation;
  if(INS.access?.project_id!==project)await insightUpdateAccess();
  if(generation!==INS.generation)return;
  if(INS.access?.project_id!==project){insError('当前账号没有此项目的 AI 洞察权限');return;}
  const keepLens=force&&INS.projectId===project&&INS.bootstrapped;
  INS.projectId=project;
  INS.bootstrapped=false;
  INS.overview=null;
  insSetLens(keepLens?INS.lens:insDefaultLens(INS.access.default_lens),false);
  insResetAnalysis();
  insNode('insProjectName').textContent=INS.access.project_name||'当前项目';
  insNode('insManage').hidden=!INS.access.can_manage;
  insNode('insDashboard').hidden=true;
  insNode('insDashboardError').hidden=true;
  insNode('insDashboardLoading').hidden=false;
  insNode('insPrintable').scrollTop=0;
  insNode('insExport').disabled=true;
  insNode('insUpdatedAt').textContent='';
  try{
    const {json}=await apiFetch('/api/insights/dashboard',{timeout:90000,projectId:project});
    if(generation!==INS.generation)return;
    if(json.code!==0)throw new Error(json.msg||'无法加载当前项目数据');
    INS.overview=json.data||{};
    insSetLens(keepLens?INS.lens:insDefaultLens(INS.overview.default_lens||INS.access.default_lens),true);
    insNode('insReportTitle').textContent=INS_LENSES[INS.lens].headline;
    insRenderOverview(INS.overview);
    INS.bootstrapped=true;
    insNode('insDashboardLoading').hidden=true;
    insNode('insDashboard').hidden=false;
    insNode('insExport').disabled=false;
    insNode('insUpdatedAt').textContent='数据更新 '+insDate(INS.overview.generated_at);
    insStartBrief();
  }catch(err){
    if(generation!==INS.generation)return;
    insNode('insDashboardLoading').hidden=true;
    const el=insNode('insDashboardError');
    el.textContent='无法读取有权限的项目数据：'+err.message+'。请检查飞书授权或重试。';
    el.hidden=false;
    insNode('insUpdatedAt').textContent='数据未加载';
  }
}
function insMetric(title,value,sub,tone){
  const el=insEl('article','ins-kpi ins-tone-'+tone);
  el.append(insEl('span','ins-kpi-label',title),insEl('strong','ins-kpi-value',value),insEl('span','ins-kpi-sub',sub));
  return el;
}
function insBar(label,value,scale,suffix='',tone='info',detail=''){
  const row=insEl('div','ins-list-bar-row ins-tone-'+tone);
  const name=insEl('span','ins-list-bar-label',label);
  name.title=label;
  const track=insEl('div','ins-list-bar-track');
  track.setAttribute('aria-hidden','true');
  const fill=insEl('span','ins-list-bar-fill');
  fill.style.width=(scale?Math.min(100,value/scale*100):0)+'%';
  track.append(fill);
  row.append(name,track,insEl('strong','ins-list-bar-value',value+suffix));
  if(detail)row.append(insEl('small','ins-list-bar-detail',detail));
  return row;
}
function insRenderOverview(data){
  const lists=Array.isArray(data.lists)?data.lists:[];
  const sum=(rows,key)=>rows.reduce((total,row)=>total+(Number(row[key])||0),0);
  const trackedLists=lists.filter(list=>list.status_field);
  const tracked=sum(trackedLists,'total');
  const completed=sum(trackedLists,'completed');
  const overdue=sum(lists,'overdue');
  const stale=sum(lists,'stale_count');
  const myTotal=sum(lists,'my_total_count');
  const myTracked=sum(trackedLists,'my_total_count');
  const myOpen=sum(trackedLists,'my_open_count');
  const personal=lists.filter(list=>Number(list.my_total_count)>0);
  const openByAssignee=new Map();
  for(const list of lists){
    for(const [name,count] of Object.entries(list.assignee_counts||{})){
      openByAssignee.set(name,(openByAssignee.get(name)||0)+Number(count));
    }
  }
  const rows=[];
  let kpis;
  const title=insEl('h4','ins-panel-title');
  if(INS.lens==='exec'){
    kpis=[
      ['清单完成率',tracked?(completed/tracked*100).toFixed(1)+'%':'—','按已识别状态的记录统计','good'],
      ['已完成事项',tracked?completed:'—','状态已识别的记录 '+tracked+' 条','info'],
      ['已确认逾期',overdue,'有可识别的状态和截止日期','risk'],
      ['未完成事项',tracked?tracked-completed:'—','来自 '+trackedLists.length+' 个状态可识别的清单','warn']
    ];
    title.textContent='各清单交付进度';
    for(const list of lists){
      if(!list.status_field){
        rows.push(insEl('p','ins-panel-empty',list.name+' · 缺少可识别的状态字段'));
        continue;
      }
      const rate=Number(list.completion_rate_pct)||0;
      rows.push(insBar(list.name,rate,100,'%',list.overdue?'warn':'good',list.completed+' / '+list.total+' 已完成'));
    }
  }else if(INS.lens==='pm'){
    kpis=[
      ['未完成事项',tracked?tracked-completed:'—','来自有可识别状态的清单','info'],
      ['已确认逾期',overdue,'有可识别的状态和截止日期','risk'],
      ['至少 3 天未更新',stale,'未完成且更新时间可解析','warn'],
      ['有待办的负责人',openByAssignee.size,'按清单中的负责人姓名统计','good']
    ];
    title.textContent='负责人工作量与清单瓶颈';
    const busiest=[...openByAssignee].sort((a,b)=>b[1]-a[1]||a[0].localeCompare(b[0],'zh-CN')).slice(0,8);
    if(busiest.length){
      rows.push(insEl('h5','ins-panel-subtitle',openByAssignee.size>8?'未完成事项最多的 8 位负责人':'按负责人统计的未完成事项'));
      for(const [name,count] of busiest)rows.push(insBar(name,count,busiest[0][1]));
    }else{
      rows.push(insEl('p','ins-panel-empty','暂无同时识别到负责人和状态的未完成事项。'));
    }
    const bottlenecks=lists.filter(list=>list.overdue||list.stale_count);
    if(bottlenecks.length){
      rows.push(insEl('h5','ins-panel-subtitle','逾期或长时间未更新的清单'));
      for(const list of bottlenecks){
        rows.push(insEl('p','ins-bottleneck',list.name+' · 逾期 '+list.overdue+' 条 · 至少 3 天未更新 '+list.stale_count+' 条'));
      }
    }
  }else{
    kpis=[
      ['我的未完成',myTracked?myOpen:'—','有可识别状态的本人事项','warn'],
      ['我的已完成',myTracked?myTracked-myOpen:'—','有可识别状态的本人事项','good'],
      ['分配给我的事项',myTotal,'按负责人姓名匹配','info'],
      ['状态未识别',myTotal-myTracked,'来自未识别状态字段的清单','risk']
    ];
    title.textContent=data.viewer_name?'个人任务分布 · '+data.viewer_name:'个人任务分布';
    for(const list of personal){
      const open=Number(list.my_open_count)||0;
      const total=Number(list.my_total_count)||0;
      if(list.status_field)rows.push(insBar(list.name,open,total,'','warn',open+' 未完成 · '+(total-open)+' 已完成'));
      else rows.push(insBar(list.name,total,total,'','info',total+' 项 · 状态未识别'));
    }
  }
  insNode('insOverviewMetrics').replaceChildren(...kpis.map(args=>insMetric(...args)));
  if(!rows.length)rows.push(insEl('p','ins-panel-empty',INS.lens==='dev'?'当前可见清单中暂无匹配到本人姓名的负责人记录。':'当前可见范围内暂无清单数据。'));
  insNode('insOverviewCharts').replaceChildren(title,...rows);
  insNode('insReportTime').textContent='数据更新 '+insDate(data.generated_at);
  if(Array.isArray(data.warnings)&&data.warnings.length){
    insNode('insDataNote').textContent='数据注意：'+data.warnings.slice(0,2).join('；');
  }else{
    insNode('insDataNote').textContent='本页分析不保存历史记录';
  }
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
    const label=e.title||e.kind;
    if(e.kind==='background'){
      wrap.append(insEl('span','ins-source',label));
      return;
    }
    const button=insEl('button','ins-source',label);
    button.type='button';
    if((e.kind==='record'||e.kind==='list')&&/^[\w-]{1,80}$/.test(e.list_id||'')){
      button.title='查看来源清单：'+label;
      button.addEventListener('click',()=>switchView('list:'+e.list_id));
    }else if(e.kind==='conversation'&&e.conversation_id){
      button.title='查看来源会话：'+label;
      button.addEventListener('click',()=>{
        switchView('conversations');
        void selectConversation(e.conversation_id);
      });
    }else{return;}
    wrap.append(button);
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
function insDrillButton(label,question,cls){
  const button=insEl('button',cls,label);
  button.type='button';
  button.dataset.insDrill='';
  button.addEventListener('click',()=>{
    if(INS.busy||!INS.access)return;
    insTogglePanel(true);
    void insAnalyze(question);
  });
  return button;
}
function insRenderAI(answer){
  INS.answer=answer;
  insNode('insReportTitle').textContent=answer.headline||answer.title||INS_LENSES[INS.lens].headline;
  const health=insNode('insReportHealth');
  health.replaceChildren();
  const levels={good:'进展健康',warn:'需要关注',risk:'存在风险'};
  if(Object.hasOwn(levels,answer.health_level)){
    health.append(insEl('span','ins-health-pill ins-tone-'+answer.health_level,levels[answer.health_level]));
  }
  if(Number.isInteger(answer.health_score)){
    const score=insEl('span','ins-health-score',answer.health_score);
    score.append(insEl('small','',' / 100'));
    score.setAttribute('aria-label','AI 健康评分 '+answer.health_score+' 分，满分 100 分');
    health.append(score);
  }
  health.hidden=!health.childNodes.length;
  const summary=insNode('insAISummary');
  summary.replaceChildren(insEl('p','',answer.summary));
  if(answer.follow_ups?.length){
    const chips=insEl('div','ins-hero-chips');
    for(const question of answer.follow_ups.slice(0,4)){
      if(question.trim())chips.append(insDrillButton(question,question,'ins-follow-up'));
    }
    summary.append(chips);
  }
  summary.hidden=false;
  const cards=(Array.isArray(answer.cards)?answer.cards:[]).slice(0,8);
  insNode('insAnalysisHeading').hidden=!cards.length;
  insNode('insAICards').replaceChildren(...cards.map(card=>insRenderAICard(card,answer)));
  const actions=(Array.isArray(answer.actions)?answer.actions:[]).slice(0,4);
  const rail=insNode('insActions');
  rail.replaceChildren();
  for(const action of actions){
    const tone=['good','warn','risk','info'].includes(action.tone)?action.tone:'info';
    const item=insEl('article','ins-action ins-tone-'+tone);
    if(action.tag)item.append(insEl('span','ins-action-tag',action.tag));
    item.append(insEl('h4','',action.title));
    if(action.desc)item.append(insEl('p','',action.desc));
    const evidence=insEvidence(action,answer);
    if(evidence)item.append(evidence);
    const question=action.prompt?('围绕「'+action.title+'」深入分析。'+action.prompt):('深入分析「'+action.title+'」的证据、阻塞与下一步。');
    item.append(insDrillButton('深入分析 ↗',question,'ins-action-button'));
    rail.append(item);
  }
  if(!actions.length)rail.append(insEl('p','ins-panel-empty','本次分析没有提出可跟进的行动。'));
  insNode('insReportTime').textContent='报告更新 '+insDate(answer.generated_at);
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
  const drillButtons=[...insNode('insDashboard').querySelectorAll('[data-ins-drill]')];
  drillButtons.forEach(button=>{button.disabled=true;});
  insNode('insAIProgress').hidden=false;
  insNode('insAIProgress').textContent=automatic?'✦ AI 正在结合项目数据识别重要指标与风险…':'✦ AI 正在根据指定维度更新 Dashboard…';
  if(!automatic){insPanelMessage('user',question);insError('AI 正在分析…');}
  try{
    const context=INS.answer?String(INS.answer.summary||'').slice(0,900):'';
    const {json}=await apiFetch('/api/insights/chat',{
      method:'POST',timeout:175000,projectId:INS.projectId,
      body:JSON.stringify({text:question,context,lens:INS.lens})
    });
    if(generation!==INS.generation)return;
    if(json.code!==0||!json.data?.answer)throw new Error(json.msg||'AI 分析失败');
    insRenderAI(json.data.answer);
    insNode('insAIProgress').hidden=true;
    if(!automatic){
      insPanelMessage('ai','已根据你的关注点更新看板。'+String(json.data.answer.summary||'').slice(0,300),json.data.answer.follow_ups);
      insNode('insQuestion').value='';
    }
    insError('');
  }catch(e){
    if(generation!==INS.generation)return;
    insNode('insAIProgress').textContent='AI 分析暂时不可用：'+e.message+'。下方仍可查看已授权的数据。';
    if(!INS.answer)insNode('insActions').replaceChildren(insEl('p','ins-panel-empty','分析未完成，暂无行动建议。'));
    if(!automatic){insPanelMessage('ai','本次分析未完成：'+e.message);insError(e.message);}
  }finally{
    if(generation===INS.generation){
      INS.busy=false;btn.disabled=false;
      drillButtons.forEach(button=>{button.disabled=false;});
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
