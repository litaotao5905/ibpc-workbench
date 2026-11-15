/* iBPC AI insights: separate, read-only, project/actor-scoped UI.
   Never render model-origin HTML. All AI text goes through textContent. */
const INS = { access: null, sessionId: "", busy: false, history: [], loaded: false };
function insEl(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined && text !== null) e.textContent = String(text);
  return e;
}
function insNode(id) { return document.getElementById(id); }
function insError(text) {
  const e = insNode('insStatus');
  if (e) e.textContent = text || '';
}
async function insightUpdateAccess() {
  INS.access = null;
  document.body.classList.remove('has-insights');
  try {
    const {json} = await apiFetch('/api/insights/access', {timeout: 12000});
    if (json.code === 0 && json.data?.allowed) {
      INS.access = json.data;
      document.body.classList.add('has-insights');
    }
  } catch (_) { /* no dashboard grants or project not yet loaded */ }
  if (!INS.access && state.currentView === 'insights') switchView('tasks');
}
function insightInit() {
  const form = insNode('insChatForm');
  if (!form || INS.loaded) return;
  INS.loaded = true;
  form.addEventListener('submit', e => { e.preventDefault(); void insightAsk(); });
  insNode('insNew')?.addEventListener('click', () => {insNew();});
  insNode('insMobileNew')?.addEventListener('click', () => {insNew();});
  insNode('insMobileHistory')?.addEventListener('click', () => {
    insNode('viewInsights').classList.toggle('ins-show-history');
  });
  insNode('viewInsights')?.querySelectorAll('[data-ins-suggestion]').forEach(b => {
    b.addEventListener('click', () => {
      insNode('insQuestion').value = b.dataset.insSuggestion || '';
      void insightAsk();
    });
  });
  insNode('insManage')?.addEventListener('click', () => void insPermissions());
  insNode('insHistory')?.addEventListener('click', e => {
    const item = e.target.closest('button[data-session]');
    if (item) void insLoadSession(item.dataset.session);
    const rm = e.target.closest('button[data-delete]');
    if (rm) {e.stopPropagation();void insDeleteSession(rm.dataset.delete);}
  });
  insNode('insMessages')?.addEventListener('click', e => {
    const btn = e.target.closest('button[data-followup]');
    if (btn) {
      insNode('insQuestion').value = btn.dataset.followup;
      void insightAsk();
    }
    const evidence = e.target.closest('button[data-evidence-list]');
    if (evidence) switchView('list:' + evidence.dataset.evidenceList);
    const conv = e.target.closest('button[data-evidence-conv]');
    if (conv) switchView('conversations');
  });
  insNode('insGrantSave')?.addEventListener('click', () => void insSaveGrants());
  insNode('insGrantClose')?.addEventListener('click', () => { insNode('insGrantDialog').hidden = true; });
  insNode('insQuestion')?.addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey) {e.preventDefault();void insightAsk();}
  });
}
function insNew() {
  INS.sessionId = '';
  insNode('insMessages').replaceChildren();
  insNode('insWelcome').hidden = false;
  insNode('insQuestion').value = '';
  insError('');
  insHighlight();
}
function insHighlight() {
  insNode('insHistory')?.querySelectorAll('button[data-session]').forEach(b => {
    b.classList.toggle('active', b.dataset.session === INS.sessionId);
  });
}
async function insightOpen() {
  insightInit();
  if (!INS.access) await insightUpdateAccess();
  if (!INS.access) {
    insError('当前账号没有此项目的 AI 洞察权限');
    return;
  }
  insNode('insProjectName').textContent = INS.access.project_name || '当前项目';
  insNode('insManage').hidden = !INS.access.can_manage;
  await insListSessions();
}
async function insListSessions() {
  if (!INS.access) return;
  try {
    const {json} = await apiFetch('/api/insights/sessions');
    if (json.code !== 0) throw new Error(json.msg || '无法加载历史');
    INS.history = Array.isArray(json.data) ? json.data : [];
    const host = insNode('insHistory');
    host.replaceChildren();
    if (!INS.history.length) host.append(insEl('p','ins-empty','尚无分析历史'));
    INS.history.forEach(h => {
      const row = insEl('div','ins-history-row');
      const select = insEl('button','ins-history-choice',h.title || '新分析');
      select.type='button'; select.dataset.session = h.id;
      const del = insEl('button','ins-history-remove','×');
      del.type='button'; del.dataset.delete = h.id; del.title='删除分析';
      row.append(select,del);host.append(row);
    });
    insHighlight();
  } catch (e) { insError(e.message); }
}
async function insLoadSession(id) {
  if (INS.busy) return;
  try {
    const {json} = await apiFetch('/api/insights/sessions/' + encodeURIComponent(id));
    if (json.code !== 0) throw new Error(json.msg || '会话加载失败');
    INS.sessionId = id;
    insNode('insWelcome').hidden = true;
    const host = insNode('insMessages');
    host.replaceChildren();
    (json.data?.messages || []).forEach(m => {
      if (m.role === 'user') insRenderUser(m.text);
      else if (m.role === 'assistant') insRenderAnswer(m.answer || {summary:m.text,cards:[]});
    });
    insHighlight();
    insNode('viewInsights').classList.remove('ins-show-history');
  } catch(e) {insError(e.message);}
}
async function insDeleteSession(id) {
  if (INS.busy || !confirm('删除这条 AI 分析历史？')) return;
  try {
    const {json} = await apiFetch('/api/insights/sessions/' + encodeURIComponent(id), {method:'DELETE'});
    if (json.code !== 0) throw new Error(json.msg || '删除失败');
    if (INS.sessionId === id) insNew();
    await insListSessions();
  } catch(e) { insError(e.message); }
}
function insRenderUser(text) {
  const row=insEl('div','ins-user');
  row.append(insEl('div','ins-user-body',text));
  insNode('insMessages').append(row);
}
function insEvidence(card, answer) {
  const ids = Array.isArray(card.evidence_ids) ? card.evidence_ids : [];
  const known = new Map((answer.evidence || []).map(x => [x.id,x]));
  if (!ids.length) return null;
  const row = insEl('div','ins-evidence');
  ids.slice(0,5).forEach(id => {
    const e = known.get(id);
    if (!e) return;
    const b=insEl('button','ins-source',e.title || e.kind);
    b.type='button';b.title='查看来源：'+(e.title||'');
    if ((e.kind === 'record' || e.kind === 'list') && /^[\w-]{1,80}$/.test(e.list_id||'')) b.dataset.evidenceList=e.list_id;
    else if (e.kind==='conversation') b.dataset.evidenceConv=e.conversation_id || '1';
    else if (e.kind==='background') {row.append(insEl('span','ins-source',e.title));return;}
    else return;
    row.append(b);
  });
  return row.childNodes.length ? row : null;
}
function insLineChart(card) {
  const labels=Array.isArray(card.labels)?card.labels:[];
  const values=Array.isArray(card.values)?card.values:[];
  if (labels.length<2||labels.length!==values.length) return null;
  const nums=values.map(Number);
  if (nums.some(v=>!Number.isFinite(v))) return null;
  const svg=document.createElementNS('http://www.w3.org/2000/svg','svg');
  svg.setAttribute('viewBox','0 0 400 170');
  svg.setAttribute('role','img');
  svg.setAttribute('aria-label','趋势图：'+labels.map((l,i)=>String(l)+' '+String(nums[i])).join('，'));
  svg.classList.add('ins-line-chart');
  const lo=Math.min(...nums),hi=Math.max(...nums);
  const scale=hi===lo?1:hi-lo;
  const pts=nums.map((v,i)=>[20+i*360/(nums.length-1),130-(v-lo)/scale*100]);
  const axis=document.createElementNS('http://www.w3.org/2000/svg','line');
  axis.setAttribute('x1','20');axis.setAttribute('y1','133');
  axis.setAttribute('x2','380');axis.setAttribute('y2','133');
  axis.setAttribute('stroke','#e5e7eb');svg.append(axis);
  const poly=document.createElementNS('http://www.w3.org/2000/svg','polyline');
  poly.setAttribute('points',pts.map(p=>p.join(',')).join(' '));
  poly.setAttribute('fill','none');poly.setAttribute('stroke','#bc6169');
  poly.setAttribute('stroke-width','3');poly.setAttribute('stroke-linejoin','round');
  svg.append(poly);
  pts.forEach(([x,y])=>{
    const dot=document.createElementNS('http://www.w3.org/2000/svg','circle');
    dot.setAttribute('cx',x);dot.setAttribute('cy',y);dot.setAttribute('r','4');
    dot.setAttribute('fill','#bc6169');svg.append(dot);
  });
  return svg;
}
function insRenderCard(card, answer) {
  const kind=['metric','bar','line','list','note'].includes(card.kind)?card.kind:'note';
  const box=insEl('article','ins-card ins-card-'+kind);
  box.append(insEl('h4','ins-card-title',card.title||'分析发现'));
  if (kind==='metric'&&card.value) box.append(insEl('div','ins-metric-value',card.value));
  if (card.text) box.append(insEl('p','ins-card-text',card.text));
  if (kind==='line') {
    const chart=insLineChart(card);
    if (chart) box.append(chart);
  }
  if (kind==='bar' && Array.isArray(card.labels)&&Array.isArray(card.values)&&card.labels.length===card.values.length) {
    const vals=card.values.map(Number).filter(v=>Number.isFinite(v)&&v>=0);
    const max=Math.max(...vals,1);
    vals.slice(0,10).forEach((value,i)=>{
      const row=insEl('div','ins-chart-row');
      row.append(insEl('span','ins-chart-label',card.labels[i]));
      const track=insEl('div','ins-chart-track');
      const fill=insEl('div','ins-chart-fill');
      fill.style.width=(value/max*100)+'%';
      track.append(fill);
      row.append(track,insEl('span','ins-chart-value',value));
      box.append(row);
    });
  }
  if (kind==='list'&&Array.isArray(card.items)) {
    const ul=insEl('ul','ins-card-list');
    card.items.slice(0,12).forEach(item=>ul.append(insEl('li','',item)));
    box.append(ul);
  }
  const evidence=insEvidence(card,answer);
  if (evidence) box.append(evidence);
  return box;
}
function insRenderAnswer(answer) {
  const area=insNode('insMessages');
  const wrap=insEl('section','ins-answer');
  const head=insEl('div','ins-answer-head');
  head.append(insEl('span','ins-ai-mark','AI 洞察'));
  if (answer.title) head.append(insEl('strong','',answer.title));
  wrap.append(head);
  wrap.append(insEl('div','ins-summary',answer.summary||'没有可显示的分析内容'));
  if (Array.isArray(answer.cards)&&answer.cards.length) {
    const cards=insEl('div','ins-cards');
    answer.cards.slice(0,8).forEach(c=>cards.append(insRenderCard(c,answer)));
    wrap.append(cards);
  }
  wrap.append(insEl('div','ins-disclaimer','分析基于已授权的项目缓存与有限会话样本。AI 推测需要人工复核；清单同步可能存在延迟。'));
  if (Array.isArray(answer.follow_ups) && answer.follow_ups.length) {
    const row=insEl('div','ins-followups');
    answer.follow_ups.slice(0,4).forEach(q=>{
      const btn=insEl('button','ins-followup',q);btn.type='button';btn.dataset.followup=q;row.append(btn);
    });
    wrap.append(row);
  }
  area.append(wrap);
  area.scrollTop=area.scrollHeight;
}
async function insightAsk() {
  if (INS.busy || !INS.access) return;
  const input=insNode('insQuestion');
  const question=(input.value||'').trim();
  if (!question) return;
  if ([...question].length>1800) { insError('最多输入 1800 字');return; }
  INS.busy=true;insNode('insSend').disabled=true;
  insNode('insWelcome').hidden=true;
  insError('AI 正在读取获授权的项目数据并分析…');
  try {
    const {json}=await apiFetch('/api/insights/chat',{method:'POST',timeout:175000,
      body:JSON.stringify({text:question,session_id:INS.sessionId})});
    if (json.code !== 0) throw new Error(json.msg || '分析失败');
    INS.sessionId=json.data.session_id;
    insRenderUser(question);insRenderAnswer(json.data.answer);
    input.value='';insError('');
    void insListSessions();
  } catch (e) {insError(e.message);}
  finally {INS.busy=false;insNode('insSend').disabled=false;}
}
async function insPermissions() {
  try {
    const {json}=await apiFetch('/api/insights/permissions');
    if (json.code!==0) throw new Error(json.msg||'加载授权失败');
    const host=insNode('insGrantMembers');host.replaceChildren();
    (json.data||[]).forEach(m=>{
      const label=insEl('label','ins-grant-member');
      const cb=insEl('input');cb.type='checkbox';cb.value=m.open_id;
      cb.checked=!!m.allowed;cb.disabled=!!m.automatic;
      label.append(cb,insEl('span','',m.name||m.open_id));
      if (m.automatic) label.append(insEl('small','','项目管理员自动授权'));
      host.append(label);
    });
    insNode('insGrantDialog').hidden=false;
  }catch(e){insError(e.message);}
}
async function insSaveGrants() {
  const ids=[...insNode('insGrantMembers').querySelectorAll('input:checked:not(:disabled)')].map(c=>c.value);
  try {
    const {json}=await apiFetch('/api/insights/permissions',{method:'PUT',body:JSON.stringify({member_ids:ids})});
    if (json.code!==0)throw new Error(json.msg||'保存失败');
    insNode('insGrantDialog').hidden=true;insError('洞察权限已更新');
  }catch(e){insError(e.message);}
}
