'use strict';
const fs=require('node:fs');
const assert=require('node:assert/strict');
const vm=require('node:vm');
const html=fs.readFileSync('web/index.html','utf8');
const css=fs.readFileSync('web/insights.css','utf8');
const js=fs.readFileSync('web/insights.js','utf8');
const nav=html.match(/<nav class="sidebar-menu">([\s\S]*?)<\/nav>/)?.[1];
assert.ok(nav,'sidebar menu exists');
const names=[...nav.matchAll(/data-view="([^"]+)"/g)].map(x=>x[1]);
assert.equal(names.filter(n=>n==='insights').length,1,'AI entry occurs once');
assert.equal(names.at(-1),'insights','AI insights must be last workspace menu item');
assert.match(nav,/data-view="insights"[^>]*>\s*<span class="nav-icon"[^>]*>\s*<svg width="20" height="20"[^>]*stroke="currentColor" stroke-width="1\.9"/);
for(const id of ['insLensSwitcher','insReviewBadge','insManage','insChatStage','insDailyBrief','insBriefMetrics','insBriefStatus','insAIProgress','insAISummary','insReportTime','insRefresh','insChatMessages','insChatThread','insChatComposer','insReportContext','insAttachBtn','insFileInput','insPendingFiles','insQuestion','insSuggestions','insDashboard','insOverviewMetrics','insOverviewCharts','insAICards','insActions','insDynamicTabs','insTemplateMenu','insTemplateStage','insTemplateFrame','insTplRefreshBtn','insTplRefineBtn','insTplSaveBtn','insTplExport','insStudioDialog','insReviewDialog','insExport']) {
 assert.ok(html.includes('id="'+id+'"'),'required dashboard element '+id);
}
const header=html.match(/<header class="page-header ins-stage-header">([\s\S]*?)<\/header>\s*<div class="ins-tab-bar">/)?.[1];
assert.ok(header,'standard page header precedes the tab bar');
assert.match(header,/<div class="header-title-group">\s*<h2>AI 项目洞察<\/h2>\s*<span class="header-desc" id="insProjectName">当前项目<\/span>/);
assert.match(header,/<div class="header-right">\s*<div id="insLensSwitcher" class="scope-tabs ins-lens-switcher"/);
const lenses=[...header.matchAll(/class="scope-btn" data-ins-lens="([^"]+)" aria-pressed="false">([^<]+)<\/button>/g)];
assert.deepEqual(lenses.map(([,id,label])=>[id,label]),[['exec','老板 / 高管'],['pm','项目经理'],['dev','研发成员']]);
assert.match(css,/\.ins-lens-switcher \.scope-btn\[aria-pressed="true"\]\{background:var\(--accent-bg\);color:var\(--accent\);font-weight:600\}/);
assert.match(css,/\.ins-review-badge\{[^}]*background:var\(--accent\)/);
for(const id of ['insBtnReviewTemplates','insManage']) {
 assert.match(header,new RegExp(`id="${id}" class="btn btn-secondary btn-sm" hidden>\\s*<svg[^>]*stroke="currentColor" stroke-width="1\\.8"`));
}
assert.deepEqual([...html.matchAll(/data-ins-tab="([^"]+)"/g)].map(x=>x[1]),['chat','dashboard']);
assert.match(html,/data-ins-tab="chat"[^>]*aria-controls="insChatStage" aria-selected="true">\s*<svg[^>]*stroke="currentColor" stroke-width="1\.8"/,'chat is active on entry');
assert.match(html,/data-ins-tab="dashboard"[^>]*aria-controls="insDashboard" aria-selected="false"[^>]*>\s*<svg[^>]*stroke="currentColor" stroke-width="1\.8"/);
assert.match(html,/id="insTemplateMenu"[^>]*>\s*<summary class="btn btn-secondary btn-sm">\s*<svg/);
assert.match(css,/\.ins-tab-bar\{[^}]*padding:0 24px;background:var\(--surface\);border-bottom:1px solid var\(--border\)/);
assert.match(css,/\.ins-report-tab:has\(\[aria-selected="true"\]\)::after\{[^}]*height:2px;background:var\(--accent\)/);
assert.match(js,/tab\.append\(insIcon\('document'\), tabLabel\)/,'dynamic report tabs include a document icon');
assert.match(js,/report\.tabLabel\.textContent = report\.title/,'report title updates preserve the icon');
assert.match(html,/id="insSend" class="btn btn-primary ins-send"[^>]*><span>发送<\/span><svg[^>]*stroke="currentColor"/);
assert.match(html,/id="insReportContext"[\s\S]*?id="insPendingFiles"[^>]*hidden[\s\S]*?id="insAttachBtn"[^>]*title="上传临时附件（支持图片 \/ PDF \/ Word \/ Excel \/ 文本）"[^>]*><svg width="16" height="16"[^>]*stroke="currentColor"/);
assert.match(html,/id="insFileInput" type="file" multiple accept="[^"]*\.pdf[^"]*\.docx[^"]*\.xlsx[^"]*\.txt[^"]*\.md[^"]*\.csv[^"]*" hidden/);
assert.match(html,/id="insAttachmentHint"[^>]*>附件仅在当前对话临时使用，不在系统保存；长期共用资料请上传至「项目管理 → 项目背景」/);
assert.match(css,/\.ins-attachment-chip\{[^}]*background:var\(--surface\);color:var\(--text-2\)/);
for(const [kind,ids] of Object.entries({
 primary:['insExport','insTplExport','insTplSaveBtn','insTplSubmitBtn','insGrantSave','insReviewApproveBtn'],
 secondary:['insTplRefreshBtn','insTplRefineBtn','insTplEditBtn','insGrantClose'],
 'danger-outline':['insTplDeleteBtn','insReviewRejectBtn'],
})) {
 for(const id of ids) {
  assert.match(html,new RegExp(`<button(?=[^>]*\\bid="${id}")(?=[^>]*\\bclass="btn btn-${kind} btn-sm")`),'platform button '+id);
 }
}
assert.match(html,/id="insChatMessages"[^>]*role="log"[^>]*>\s*<div id="insChatThread"[^>]*>\s*<article id="insDailyBrief"[^>]*>[\s\S]*?id="insAIProgress"[\s\S]*?id="insAISummary"[\s\S]*?id="insRefresh"[\s\S]*?<\/article>/,'the daily brief, its trace and refresh action are inside the conversation');
assert.match(html,/<article id="insDailyBrief"[^>]*>\s*<img class="ins-agent-avatar" src="\/brand-workbench\.png\?v=20261123brand" alt="项目洞察 Agent"/,'the daily brief uses the workbench logo');
assert.match(css,/\.ins-agent-avatar\{[^}]*width:32px;height:32px;border-radius:50%;object-fit:cover;border:1px solid var\(--border\);background:var\(--surface\)/);
assert.match(css,/\.ins-chat-user\{[^}]*grid-template-columns:minmax\(0,1fr\) 32px;[^}]*align-items:start/,'the user avatar is in the right column at the top of the message');
assert.match(css,/\.ins-user-avatar\{[^}]*width:32px;height:32px;border-radius:50%;[^}]*display:grid;place-items:center;font-size:13px;font-weight:600;background:var\(--primary-bg\);color:var\(--primary\)/);
assert.doesNotMatch(html + js + css,/insBrief(?:Strip|Headline|Detail|Toggle)|ins-brief-(?:strip|headline|detail)/,'the old duplicate headline and nested brief panel are gone');
assert.ok(html.indexOf('id="insChatMessages"') < html.indexOf('id="insChatComposer"'));
assert.match(css,/\.ins-insights-main\.ins-chat-active\{[^}]*overflow:clip;[^}]*background:var\(--bg\)/,'the chat workspace uses the platform canvas and scrolls only in the message viewport');
assert.match(css,/\.ins-chat-messages\{[^}]*overflow:auto/,'the message viewport is the conversation scroll container');
assert.match(css,/\.ins-chat-column\{width:min\(860px,/,'messages and composer use a shared reading width');
assert.match(css,/\.ins-composer-card\{[^}]*border:1px solid var\(--border-strong\);border-radius:14px;background:var\(--surface\)/,'the composer uses the platform input card');
assert.match(css,/\.ins-composer-card:focus-within\{border-color:var\(--action-blue\)/);
assert.doesNotMatch(css,/(?:[:(,]\s*)#[a-f0-9]{3,8}\b/i,'insights CSS colors use platform tokens');
assert.match(css,/\.ins-brief-metric\{[^}]*background:var\(--ins-tint\);color:var\(--ins-accent\)/);
for(const [tone,color,tint] of [
 ['info','info','info-bg'],['risk','danger-text','danger-bg'],
 ['warn','warning','warning-bg'],['good','success','success-bg'],
]) {
 assert.ok(css.includes(`.ins-tone-${tone}{--ins-accent:var(--${color});--ins-tint:var(--${tint})}`),'platform metric palette '+tone);
}
assert.match(css,/\.ins-chat-report-icon\{[^}]*background:var\(--accent-bg\);color:var\(--accent\)/);
assert.match(js,/insEl\('button', 'btn btn-primary btn-sm', '在页签中查看'\)/);
assert.match(js,/insEl\('button', 'btn btn-secondary btn-sm', '存为模板'\)/);
assert.match(css,/\.ins-stage-header \.header-right \.btn\{width:auto;height:40px\}/,'mobile header buttons retain their hit area without filling the row');
assert.match(css,/\.ins-chat-content \.ins-md pre\{[^}]*overflow:visible/,'code blocks wrap within the conversation');
assert.match(css,/\.ins-chat-content \.ins-md-table-wrap\{[^}]*overflow:visible/,'tables do not introduce a nested scrollbar');
assert.match(css,/\.ins-trace-thinking\{white-space:pre-wrap;overflow-wrap:anywhere\}/,'conversation analysis text flows with the message');
assert.match(html,/\/insights\.css\?v=20261125v6"/);
assert.match(html,/\/insights\.js\?v=20261125v6"/);
assert.match(html,/<button id="insClearChat" class="ins-quiet-button" type="button"[^>]*>清空对话<\/button>/);
assert.match(html,/<dialog id="insMemoryDialog" class="modal modal-card"[^>]*>[\s\S]*?id="insMemoryForm"[\s\S]*?id="insMemoryTarget"[\s\S]*?id="insMemoryKind"[\s\S]*?id="insMemoryText"[\s\S]*?id="insMemorySave"[\s\S]*?<\/dialog>/);
assert.match(js,/insEl\('button', 'btn btn-secondary btn-sm', '沉淀为记忆'\)/);
assert.match(js,/const INS_WORKING_SESSION_PATH = '\/api\/insights\/working-session'/);
assert.match(js,/await insRestoreWorkingSession\(generation, project\)/);
assert.match(js,/await insSaveWorkingSession\(projectId, active\)/);
assert.match(js,/apiFetch\(INS_WORKING_SESSION_PATH, \{ projectId, method: 'DELETE' \}\)/);
assert.match(js,/JSON\.stringify\(\{ mode: 'preview', question, answer:/);
assert.match(js,/JSON\.stringify\(\{ mode: 'commit', target: selectedTarget, kind: kind\.value, text:/);
assert.match(js,/window\.ibpcHost\s*=/,'sandbox exposes ibpcHost bridge');
assert.match(js,/IBPC_HOST_ACTION/,'host handles sandbox IBPC_HOST_ACTION messages');
assert.match(js,/insConvertToInteractiveView/,'chat offers convert-to-interactive action');
assert.match(js,/转为交互视图/,'convert-to-interactive button label');
assert.match(css,/\.ins-convert-view-wrap\{[^}]*margin-top:12px\}/,'convert button spacing uses platform layout');
assert.deepEqual([...html.matchAll(/data-ins-lens="([^"]+)"/g)].map(x=>x[1]),['exec','pm','dev']);
assert.match(html,/id="insTemplateFrame"[^>]*sandbox="allow-scripts"[^>]*referrerpolicy="no-referrer"/,'template iframe isolates scripts and sends no referrer');
assert.doesNotMatch(html,/id="insTemplateFrame"[^>]*allow-same-origin/,'template iframe must stay cross-origin sandboxed');
assert.match(js,/connect-src 'none'/,'sandbox blocks external connections');
assert.match(css,/\.ins-metrics\{[^}]*grid-template-columns:repeat\(4,minmax\(0,1fr\)\)/,'four desktop metrics');
assert.match(css,/\.ins-bento\{[^}]*grid-template-columns:minmax\(0,8fr\) minmax\(0,4fr\)/,'desktop bento uses an 8:4 split');
assert.match(css,/\.ins-cards\{[^}]*grid-template-columns:repeat\(2,minmax\(0,1fr\)\)/,'two AI card columns');
for(const rule of css.matchAll(/[^{}]*(?:\.ins-card-text|\.ins-card-list)[^{}]*\{([^}]*)\}/g)){
 assert.doesNotMatch(rule[1],/max-height|overflow\s*:\s*(auto|scroll|hidden)/,'card text and lists print and display in full');
}
assert.match(css,/@media print[\s\S]*#viewInsights \.ins-insights-main\{overflow:visible!important;height:auto!important/,'PDF uses full report height');
assert.match(css,/@media print[\s\S]*#viewInsights \.ins-action\b[^}]*break-inside:avoid/,'PDF keeps each action together');
assert.match(css,/@media print[\s\S]*\.ins-action-button[^{]*\{display:none!important\}/,'PDF hides interactive controls');
assert.match(css,/@media print[\s\S]*\.ins-template-frame:not\(\[hidden\]\)[^{]*\{[^}]*height:var\(--ins-print-height/,'PDF fits the selected report iframe');
const lensSwitch = js.slice(js.indexOf('function insSwitchLens('), js.indexOf('async function insRefreshTemplateList('));
assert.match(lensSwitch,/insResetBrief\(\)[\s\S]*insStartDailyBrief\(false\)/,'lens switch reloads the daily brief');
assert.doesNotMatch(lensSwitch,/insightLeave|chatRun|INS\.history|insChatMessages/,'lens switch keeps the conversation');
const tabSwitch = js.slice(js.indexOf('function insShowTab('), js.indexOf('function insNewReport('));
assert.doesNotMatch(tabSwitch,/apiFetch|insLoadReport|insMountSandbox|insChatMessages/,'switching tabs reuses the report frame and conversation');
assert.match(js,/const request = \{ text: question, context, lens, history: INS\.history\.slice\(-8\) \}/,'chat sends lens and recent history');
assert.match(js,/request\.active_report = \{ id: reportContext\.id, title: reportContext\.title, code: reportContext\.html \}/);
assert.match(js,/requestBody = new FormData\(\);\s*requestBody\.append\('request', JSON\.stringify\(request\)\);\s*for \(const file of files\) requestBody\.append\('attachments', file\);/);
assert.match(js,/\(!question && !files\.length\)/,'attachment-only turns are accepted');
assert.match(js,/turn\.attachment_context = result\.attachment_context/,'upload reference is attached to the user turn');
assert.match(js,/function insightLeave\(\)[\s\S]*?INS\.history = \[\][\s\S]*?insClearPendingFiles\(\)/,'leaving destroys chat history and pending files');
assert.match(js,/content\.append\([^\n]+traceHost, body\)/,'each turn has its trace above the answer');
assert.match(js,/insAppendReportCard\(content, report\)[\s\S]*?insOpenReport\(report, activate\)/,'a returned report appears in the chat and the tab bar');
assert.match(html,/class="ins-studio-gen-row"[\s\S]*?<\/div>\s*<div id="insStudioTrace"/,'template trace is below the generate controls');
assert.match(css,/@media print[\s\S]*\.ins-trace-host,\.ins-trace-card,\.ins-trace-done\{display:none!important\}/,'PDF hides live and completed traces');
const app=fs.readFileSync('web/app.js','utf8');
const boot=app.slice(app.indexOf('const restored = restoreUIPlace();'),app.indexOf('const tasksPromise = loadTasks();'));
assert.match(boot,/currentView === 'insights'[^\n]*void insightOpen\(\)/,'reload boots the restored insights view');
assert.match(boot,/currentView === 'config-center'[^\n]*ccOpen\(\)/,'reload boots the restored config center');
assert.match(js,/window\.print\(\)/,'PDF export uses the browser print layout');

async function checkChatAvatars() {
 const createElement = tag => ({
  tag, children: [], dataset: {}, textContent: '', listeners: {},
  append(...children) { this.children.push(...children); },
  prepend(...children) { this.children.unshift(...children); },
  replaceChildren(...children) { this.children = children; },
  setAttribute(name, value) { this[name] = value; },
  removeAttribute(name) { delete this[name]; },
  addEventListener(name, listener) { this.listeners[name] = listener; },
  removeEventListener() {},
  focus() {},
  showModal() { this.open = true; },
  close() { this.open = false; },
 });
 const nodes = new Map();
 const document = {
  createElement,
  createElementNS: (_namespace, tag) => createElement(tag),
  getElementById(id) {
   if (!nodes.has(id)) nodes.set(id, createElement('div'));
   return nodes.get(id);
  },
 };
 const state = { userAuth: { name: '超级管理员', avatar_url: '/admin.png' } };
 const saves = [];
 const apiFetch = async (url, opts) => {
  assert.equal(url, '/api/insights/working-session');
  assert.equal(opts.method, 'PUT');
  assert.equal(opts.projectId, 'default');
  saves.push(JSON.parse(opts.body));
  return { json: { code: 0 } };
 };
 const context = vm.createContext({ document, state, AbortController, FormData, TextEncoder, apiFetch });
 const runTurn = vm.runInContext(js + `
  Object.assign(INS, { access: {}, projectId: 'default', lens: 'pm', overview: {} });
  insCreateTraceController = () => ({ finish() {} });
  insCreateLiveMarkdown = () => ({ stop() {} });
  insRenderMarkdown = (body, answer) => { body.textContent = answer; };
  insFetchSSE = async () => ({ answer: { summary: '分析已完成' } });
  (viewerName, files) => {
   INS.overview.viewer_name = viewerName;
   INS.pendingFiles = files;
   return insAsk();
  };
 `, context);

 const lookups = [];
 context.getMyName = () => '配置用户';
 context.getUserAvatar = name => {
  lookups.push(name);
  return name === '观察者' ? '/viewer.png' : '';
 };
 const cases = [
  { sessionUser: { name: '登录人', avatar_url: '/session.png' }, viewerName: '观察者', name: '登录人', url: '/session.png', attachment: true },
  { viewerName: '观察者', name: '观察者', url: '/viewer.png' },
  { sessionUser: { name: '普通<', avatar_url: '' }, viewerName: '观察者', name: '普通<' },
  { name: '配置用户' },
  { viewerName: '未设置', name: '未设置' },
  { viewerName: ' 我 ', name: '我' },
  { name: '我' },
 ];
 for (const { sessionUser, viewerName, name, url, attachment } of cases) {
  state.sessionUser = sessionUser;
  if (!viewerName && name === '我') delete context.getMyName;
  const files = attachment ? [Object.assign(new Blob(['台账']), { name: '台账.csv' })] : [];
  const thread = document.getElementById('insChatThread');
  thread.replaceChildren();
  document.getElementById('insQuestion').value = '分析项目进度';
  await runTurn(viewerName, files);
  const [user, assistant] = thread.children;
  const [userContent, avatar] = user.children;
  assert.equal(user.className, 'ins-chat-message ins-chat-user');
  assert.equal(userContent.className, 'ins-chat-user-content');
  assert.equal(userContent.children[0].textContent, `${name} · 项目经理`);
  assert.equal(userContent.children[1].textContent, '分析项目进度');
  if (attachment) {
   assert.equal(userContent.children[2].className, 'ins-chat-attachments');
   assert.equal(userContent.children[2].children[0].children[1].textContent, '台账.csv');
  }
  assert.equal(avatar.className, 'ins-user-avatar');
  if (url) {
   assert.equal(avatar.tag, 'img');
   assert.equal(avatar.src, url);
   assert.equal(avatar.alt, name);
   assert.deepEqual(avatar.dataset, { fallbackClass: 'ins-user-avatar', fallbackTag: 'span', fallbackText: name.slice(-1) });
  } else {
   assert.equal(avatar.tag, 'span');
   assert.equal(avatar.textContent, name.slice(-1));
  }
  const [agentAvatar] = assistant.children;
  assert.equal(agentAvatar.tag, 'img');
  assert.equal(agentAvatar.className, 'ins-agent-avatar');
  assert.equal(agentAvatar.src, '/brand-workbench.png?v=20261123brand');
  assert.equal(agentAvatar.alt, '项目洞察 Agent');
 }
 assert.deepEqual(lookups, ['观察者', '普通<', '配置用户'], 'only named users without a session avatar are looked up');
 assert.equal(saves.length, cases.length, 'each successful turn saves the conversation');
 assert.deepEqual(saves.at(-1).turns.slice(-2), [
  { role: 'user', content: '分析项目进度' }, { role: 'assistant', content: '分析已完成' },
 ]);

 const turns = [
  { role: 'user', content: '上一次的提问', attachment_context: '台账摘要' },
  { role: 'assistant', content: '## 上一次的回答' },
  { role: 'user', content: '可以做成交互报告吗？' },
  { role: 'assistant', content: '报告已经生成', report_title: '上次的报告', report_summary: '上次的摘要',
    report_html: '<html><script>window.renderTemplate = () => IBPC_DATA;</script></html>', report_temporary: true },
 ];
 const thread = document.getElementById('insChatThread');
 const brief = document.getElementById('insDailyBrief');
 thread.replaceChildren(brief);
 const calls = [];
 const opened = [];
 const toasts = [];
 context.opened = opened;
 context.showToast = text => toasts.push(text);
 context.apiFetch = async (url, opts) => {
  calls.push({ url, method: opts.method || 'GET', project: opts.projectId, body: opts.body && JSON.parse(opts.body) });
  if (url.endsWith('/working-session') && !opts.method) return { json: { code: 0, data: { turns } } };
  if (calls.at(-1).body?.mode === 'preview') {
   return { json: { code: 0, data: { target: 'personal', kind: 'output_format', text: '先给摘要' } } };
  }
  return { json: { code: 0 } };
 };
 const session = vm.runInContext(`({
  restore: () => {
    INS.selectedTab = 'dashboard';
    INS.bootstrapped = true;
    insOpenReport = report => opened.push(report);
    insFocusTab = () => {};
    return insRestoreWorkingSession(INS.generation, INS.projectId);
  },
  clear: insClearChat,
  history: () => INS.history,
  selected: () => INS.selectedTab,
  preview: insPreviewMemory,
  commit: insCommitMemory,
  pack: insWorkingSessionBody,
 })`, context);
 await session.restore();
 assert.equal(session.selected(), 'dashboard', 'restoring chat never changes the active tab');
 assert.equal(opened.length, 0, 'report preview stays closed until opened');
 assert.equal(thread.children[0], brief, 'restore leaves the daily brief in place');
 assert.equal(thread.children[1].children[0].children[1].textContent, '上一次的提问');
 const [convert, distill] = thread.children[2].children[1].children[2].children;
 assert.deepEqual([convert.textContent, distill.textContent], ['转为交互视图', '沉淀为记忆']);
 const [openReport] = thread.children[4].children[1].children[3].children[1].children;
 assert.equal(openReport.textContent, '在页签中查看');
 openReport.listeners.click();
 assert.equal(opened[0].html, turns[3].report_html, 'restored report card opens the original sandboxed report');
 assert.equal(opened[0].temporary, true, 'restored report preserves its temporary flag');

 await session.preview(turns[0].content, turns[1].content);
 assert.equal(document.getElementById('insMemoryKind').value, 'output_format');
 const editor = document.getElementById('insMemoryText');
 assert.equal(editor.value, '先给摘要');
 editor.value = '先给摘要和行动项';
 await session.commit();
 assert.equal(document.getElementById('insMemoryDialog').open, false);
 assert.deepEqual(calls.slice(1).map(call => call.body), [
  { mode: 'preview', question: turns[0].content, answer: turns[1].content },
  { mode: 'commit', target: 'personal', kind: 'output_format', text: editor.value },
 ]);
 assert.deepEqual(toasts, ['已写入「知识记忆 → 个人记忆」']);

 await session.clear();
 assert.equal(calls.at(-1).method, 'DELETE');
 assert.equal(calls.at(-1).project, 'default');
 assert.equal(session.history().length, 0);
 assert.deepEqual(thread.children, [brief], 'clearing the conversation keeps the daily brief');
 const older = [{ role: 'user', content: '旧回合' }, { role: 'assistant', content: '旧回合', report_html: '<'.repeat(90000) }];
 assert.deepEqual(JSON.parse(session.pack([...older, ...turns.slice(-2)])).turns, turns.slice(-2), 'the newest report fits after evicting older turns');
}

async function checkStream(separateReportEvent, multipart = false) {
 const report = {
  title: '负责人负荷',
  summary: '汇总未完成事项',
  html: '<!DOCTYPE html><html><script>window.renderTemplate = () => {};</script></html>',
 };
 const payload = Buffer.from([
  ': comment\r\n\r\n',
  'event: step\r\ndata: {"text":"核查数据"}\r\n\r\n',
  'event: thinking\ndata: {"delta":"正在分析"}\n\n',
  'event: answer_delta\r\ndata: {"delta":"## 交付进展"}\r\n\r\n',
  separateReportEvent ? `event: report\ndata: ${JSON.stringify(report)}\n\n` : '',
  `event: result\ndata: {\ndata: "answer":{"markdown":"## 交付进展"}${multipart ? ',"attachment_context":"台账用途"' : ''}${separateReportEvent ? '' : ',"report":' + JSON.stringify(report)}}\n\n`,
 ].join(''));
 const received = [];
 const run = vm.runInNewContext(js + '\ninsFetchSSE', {
  AbortController, TextDecoder, FormData, setTimeout, clearTimeout,
  fetch: async (url, opts) => {
   assert.equal(url, '/api/insights/chat');
   assert.equal(opts.headers.Accept, 'text/event-stream');
   assert.equal(opts.headers['X-Workbench-Project'], 'proj_test');
   if (multipart) {
    assert.equal(opts.headers['Content-Type'], undefined, 'fetch supplies the multipart boundary');
    assert.ok(opts.body instanceof FormData);
    assert.equal(JSON.parse(opts.body.get('request')).lens, 'pm');
    assert.equal(opts.body.get('attachments').name, '台账.csv');
    assert.equal(await opts.body.get('attachments').text(), '待跟进,1');
   } else {
    assert.equal(opts.headers['Content-Type'], 'application/json');
    assert.equal(JSON.parse(opts.body).lens, 'pm');
   }
   return new Response(new ReadableStream({
    start(controller) {
     for (let i = 0; i < payload.length; i += 2) controller.enqueue(payload.subarray(i, i + 2));
     controller.close();
    },
   }), { headers: { 'Content-Type': 'text/event-stream' } });
  },
 });
 let body = { lens: 'pm' };
 if (multipart) {
  body = new FormData();
  body.append('request', JSON.stringify({ lens: 'pm' }));
  body.append('attachments', new Blob(['待跟进,1']), '台账.csv');
 }
 const result = await run('/api/insights/chat', {
  projectId: 'proj_test',
  body,
  onStep: text => received.push(text),
  onThinking: text => received.push(text),
  onAnswerDelta: text => received.push(text),
 });
 assert.deepEqual(received, ['核查数据', '正在分析', '## 交付进展']);
 assert.equal(result.answer.markdown, '## 交付进展');
 assert.equal(result.report.title, report.title);
 assert.equal(result.report.summary, report.summary);
 assert.equal(result.report.html, report.html, 'SSE keeps report HTML intact and out of answer deltas');
 if (multipart) assert.equal(result.attachment_context, '台账用途');
}

Promise.all([checkChatAvatars(), checkStream(false), checkStream(true), checkStream(false, true)]).then(() => {
 console.log('Insights layout checks passed: chat avatars, working session restore and clear, memory preview and commit, tabs, reload, streaming Markdown and reports, sandboxed templates, temporary attachments, PDF detail.');
}).catch(err => {
 console.error(err);
 process.exitCode = 1;
});
