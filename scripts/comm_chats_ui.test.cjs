'use strict';

const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const app = readFileSync(join(__dirname, '../web/app.js'), 'utf8');
const html = readFileSync(join(__dirname, '../web/index.html'), 'utf8');
function slice(start, end) {
  const from = app.indexOf(start);
  const to = app.indexOf(end, from);
  assert.ok(from >= 0 && to > from);
  return app.slice(from, to);
}
function node(props) {
  const listeners = {};
  const attrs = {};
  return {
    dataset: {}, value: '', scrollTop: 0, classList: { add() {}, remove() {}, toggle() {} },
    addEventListener(type, fn) { (listeners[type] ||= []).push(fn); },
    fire(type, event) { for (const fn of listeners[type] || []) fn(event); },
    getAttribute(name) { return attrs[name]; },
    setAttribute(name, value) { attrs[name] = value; },
    focus() {}, contains() { return false; }, ...props,
  };
}
const tick = () => new Promise(resolve => setImmediate(resolve));
const escapeHTML = text => String(text).replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('"', '&quot;');

test('沟通群 tab isolates delayed group requests, toggles file filtering, previews and adds attachments', async () => {
  assert.match(html, /data-dtab="comm" id="detailTabComm">沟通群/);
  const panel = node();
  const form = node();
  const nodes = { commPanel: panel, btnAttach: node(), attachInput: node(), attachChips: node() };
  const link = { kind: 'link', type: 'docx', name: '交付纪要', url: 'https://demo.feishu.cn/docx/DeliveryNotes' };
  const file = { kind: 'file', type: 'pdf', name: '记录.pdf', url: '/api/comm-chats/oc_b/messages/om_b/resources/file_key?type=file' };
  const queries = [];
  const downloads = [];
  const notices = [];
  const previews = [];
  const local = {};
  const eventListeners = {};
  class FakeEventSource {
    addEventListener(type, cb) { eventListeners[type] = data => cb({ data: JSON.stringify(data) }); }
  }
  let resolveA;
  const ctx = vm.createContext({
    WS: { tab: 'detail' },
    state: { currentProject: { id: 'p' }, currentView: 'conversations', sessionUser: { open_id: 'ou_me' }, selectedConvId: 'conv' },
    renderWorkspace() {}, renderConvFiles() {},
    el: { detailPanelBody: node(), chatInput: node({ disabled: false, closest: () => form }) },
    document: { getElementById: id => nodes[id], querySelectorAll: () => [] },
    localStorage: { getItem: key => local[key], setItem: (key, value) => { local[key] = value; } },
    currentEventProjectID: () => 'p', filterAndRenderConversations() {},
    WS_DRAG_MIME: 'test/drag', URLSearchParams, URL, File, Blob, EventSource: FakeEventSource,
    renderMarkdown: text => '<p>' + text + '</p>',
    isSafeUrl: () => true, escapeHTML, cfIcon: () => ['📎'], formatTime: () => '10:20',
    filePreviewKind: item => item.type === 'pdf' ? 'pdf' : '',
    feishuOpenURL: url => url,
    openFilePreview: (...args) => previews.push(args),
    showToast: msg => notices.push(msg),
    async apiFetch(url, opts) {
      if (url !== '/api/conversations') assert.equal(opts.projectId, 'p');
      queries.push(url);
      const ok = data => ({ status: 200, json: { code: 0, data } });
      if (url === '/api/conversations') return ok([]);
      if (url.split('?')[0] === '/api/comm-chats') return ok([{ chat_id: 'oc_a', name: '第一群' }, { chat_id: 'oc_b', name: '第二群' }]);
      if (url.includes('/oc_a/')) return new Promise(resolve => {
        resolveA = () => resolve(ok({ messages: [{ sender_name: '旧群', content: '不能串群' }] }));
      });
      return ok({ messages: [{
        sender_name: '第二群发送者', created_at: '2026-11-26T10:20:00Z', content: '第二群 Markdown', files: [file, link],
      }], has_more: true, next_cursor: 'page_2' });
    },
    async fetch(url) {
      downloads.push(url);
      return { ok: true, blob: async () => new Blob(['pdf'], { type: 'application/pdf' }) };
    },
  });
  vm.runInContext(slice('const DETAIL_TAB_KEY', '// ================= 文件页签') +
    slice('const ATTACH_MAX_IMAGE', '// 发送失败：内容回填') +
    slice('function connectWorkbenchEvents', '// 只轮询当前打开的会话') +
    app.match(/let convListPollBusy[\s\S]*?^}/m)[0], ctx);
  ctx.installCommChatHandlers();
  ctx.initAttachments();
  ctx.applyDetailTab('comm');
  await tick();
  assert.equal(panel.hidden, false);
  assert.equal(ctx.el.detailPanelBody.hidden, true);
  assert.match(panel.innerHTML, /第一群/);
  assert.ok(resolveA, 'opening the tab loads the first group automatically');
  assert.doesNotMatch(panel.innerHTML, /btn-bubble-copy/);
  const pick = id => ({ closest: sel => sel === '[data-comm-pick]' ? { dataset: { commPick: id } } : null });
  panel.fire('click', { target: pick('oc_b') });
  await tick();
  resolveA();
  await tick();
  assert.match(panel.innerHTML, /第二群 Markdown/);
  assert.match(panel.innerHTML, /第二群/);
  assert.doesNotMatch(panel.innerHTML, /不能串群/);
  assert.match(panel.innerHTML, /draggable="true"/);

  panel.fire('click', { target: { closest: sel => sel === '[data-comm-files]' ? {} : null } });
  await tick();
  assert.equal(local.ibpc_comm_files_only, '1');
  assert.match(queries.at(-1), /files_only=1/);
  assert.doesNotMatch(panel.innerHTML, /第二群 Markdown/);
  assert.match(panel.innerHTML, /记录\.pdf/);

  const target = (index, attrs) => ({ closest: selector => selector === '[data-comm-file]' ? { dataset: { commFile: index } } : attrs[selector] });
  panel.fire('click', { target: target(0, { '[data-comm-preview]': { dataset: { commPreview: 'pdf' } } }), preventDefault() {} });
  assert.equal(previews[0][1], 'pdf');
  panel.fire('click', { target: target(0, { '[data-comm-add]': true }) });
  await tick();
  assert.match(downloads[0], /project_id=p/);
  assert.equal(vm.runInContext('pendingFiles[0].name', ctx), '记录.pdf');

  const dt = { setData(type, v) { this[type] = v; }, getData(type) { return this[type]; } };
  panel.fire('dragstart', { target: target(1, {}), dataTransfer: dt });
  form.fire('drop', { dataTransfer: dt, preventDefault() {} });
  form.fire('drop', { dataTransfer: dt, preventDefault() {} });
  assert.equal(vm.runInContext('pendingRefs.length', ctx), 1);
  assert.equal(vm.runInContext('pendingRefs[0].name', ctx), '交付纪要');
  assert.match(nodes.attachChips.innerHTML, /交付纪要|记录\.pdf/);

  panel.fire('click', { target: target(-1, { '[data-comm-more]': true }) });
  await tick();
  assert.match(queries.at(-1), /cursor=page_2/);
  ctx.connectWorkbenchEvents();
  eventListeners.status({ ready: true });
  const before = queries.length;
  eventListeners.comm_message({ project_id: 'other', chat_id: 'oc_b' });
  assert.equal(queries.length, before);
  eventListeners.comm_message({ project_id: 'p', chat_id: 'oc_a' });
  await tick();
  assert.deepEqual(queries.slice(before).map(url => url.split('&')[0]), ['/api/comm-chats?sync=stale', '/api/comm-chats/oc_b/messages?files_only=1']);
  eventListeners.comm_message({ project_id: 'p', chat_id: 'oc_b' });
  await tick();
  assert.equal(queries.length, before + 3);
  assert.match(queries.at(-1), /refresh=1/);
  await ctx.pollConversationList();
  await tick();
  assert.deepEqual(queries.slice(-3).map(url => url.split('&')[0]), [
    '/api/comm-chats?sync=stale', '/api/conversations', '/api/comm-chats/oc_b/messages?files_only=1',
  ]);

  ctx.el.chatInput.disabled = true;
  panel.fire('click', { target: target(0, { '[data-comm-add]': true }) });
  assert.match(notices.at(-1), /请先打开/);
  assert.equal(downloads.length, 1);
  for (const tab of ['detail', 'workspace', 'files']) {
    ctx.applyDetailTab(tab);
    assert.equal(panel.hidden, true);
  }
});

test('沟通群按时间倒序显示独立头像与时间、系统消息和提及，未读不跟文件过滤走', () => {
  assert.doesNotMatch(app, /btn-bubble-copy/);
  assert.match(app, /btn-copy-code/);
  const panel = node();
  const ctx = vm.createContext({
    WS: { tab: 'comm' },
    state: { currentProject: { id: 'p' }, sessionUser: { open_id: 'ou_me' } },
    el: {},
    document: { getElementById: id => id === 'commPanel' ? panel : undefined, querySelectorAll: () => [] },
    localStorage: { getItem: () => null, setItem() {} },
    currentEventProjectID: () => 'p',
    URLSearchParams, URL, Set,
    renderMarkdown: text => '<p>' + text + '</p>',
    isSafeUrl: () => true, escapeHTML, cfIcon: () => ['📄'], formatTime: () => '10:20',
    filePreviewKind: () => '', feishuOpenURL: url => url, showToast() {},
  });
  vm.runInContext(slice('const DETAIL_TAB_KEY', '// ================= 文件页签'), ctx);
  assert.equal(ctx.commUnreadLabel(0), '');
  assert.equal(ctx.commUnreadLabel(14), '14');
  assert.equal(ctx.commUnreadLabel(120), '99+');
  vm.runInContext(`
    commChat.projectId = 'p';
    commChat.menu = 'switch';
    commChat.chats = [
      { chat_id: 'oc', name: '【内】百胜IBPC交付', in_chat: true, unread: 0 },
      { chat_id: 'gone', name: '旧群', in_chat: false, unread: 9 },
      { chat_id: 'other', name: '别的群', in_chat: true, unread: 14 },
    ];
    commChat.chatId = 'oc';
    commChat.messages = [
      { message_id: 'm2', reply_to: 'm1', sender_id: 'u', sender_name: '李', sender_type: 'user', created_at: '2026-11-26T10:21:00Z', content: '后一条 @所有人' },
      { message_id: 'm1', sender_id: 'u', sender_name: '李', sender_type: 'user', created_at: '2026-11-26T10:20:00Z', content: '先一条' },
      { message_id: 'm0', sender_type: 'system', msg_type: 'system', created_at: '2026-11-26T10:19:00Z', content: '李涛涛 邀请 BOOGOO 加入了群聊。新成员可查看全部历史消息。' },
      { message_id: 'm3', reply_to: 'unknown', sender_id: 'w', sender_name: '客户王工', sender_avatar: 'https://example.test/customer.png', msg_type: 'post', created_at: '2026-11-26T10:23:00Z', content: '<p>1</p>', files: [{ kind: 'file', type: 'pdf', name: 'a.pdf', url: 'https://demo.feishu.cn/file/a.pdf' }] },
    ];
    renderCommChats();
  `, ctx);
  assert.match(panel.innerHTML, /class="comm-avatar" src="https:\/\/example.test\/customer.png"/);
  assert.match(panel.innerHTML, /class="comm-name">客户王工/);
  const decorated = ctx.decorateCommMentions('<p>@高飞，请看下 @李&#39; @王！ test@example.com <code>@代码</code></p><pre><span>@预排版</span></pre>');
  assert.equal((decorated.match(/comm-at/g) || []).length, 3);
  assert.match(decorated, /@高飞<\/span>，请看下/);
  assert.match(decorated, /@李<\/span>&#39;/);
  assert.equal(ctx.commDisplayText({ content: '<p>泛型 <T><br>HTML <div></p>' }), '泛型 <T>\nHTML <div>');
  assert.equal(ctx.commTextWithoutFiles('见 [说明](https://example.com)', []), '见 [说明](https://example.com)');
  const html = panel.innerHTML;
  assert.deepEqual([...html.matchAll(/data-comm-message-id="([^"]+)"/g)].map(([, id]) => id),
    ['m3', 'm2', 'm1', 'm0']);
  assert.match(html, /comm-system/);
  assert.match(html, /comm-at">@所有人</);
  assert.match(html, /comm-other-unread">14</);
  assert.match(html, /你已不在该群/);
  assert.match(html, /comm-check/);
  assert.doesNotMatch(html, />9</);
  assert.match(html, /a\.pdf/);
  assert.doesNotMatch(html, /<p>1<\/p>/);
  assert.equal((html.match(/class="comm-name"/g) || []).length, 3);
  assert.equal((html.match(/comm-avatar-fallback/g) || []).length, 2);
  assert.equal((html.match(/<time /g) || []).length, 3);
  assert.doesNotMatch(html, /comm-follow-gap/);
  assert.match(html, /comm-quote">李: 先一条/);
  assert.match(html, /comm-quote">回复了一条消息/);
});

test('项目沟通群搜索、手动添加、移除及保存', async () => {
  assert.match(html, /关联沟通群/);
  const wrap = node();
  const nodes = Object.fromEntries([
    'projCommSearch', 'projCommCandidates', 'projCommID', 'projCommName', 'projCommAdd',
    'projCommChats', 'projFName', 'projFDesc', 'projGroupPicker', 'projFSave', 'projBackgroundUpload',
  ].map(id => [id, node()]));
  const search = nodes.projCommSearch;
  search.closest = () => wrap;
  search.setAttribute('aria-controls', 'projCommCandidates');
  nodes.projGroupPicker.hidden = true;
  nodes.projFName.value = '交付';
  const saves = [];
  const ctx = vm.createContext({
    PM: { creating: false, backgroundRemovals: new Set() },
    document: { getElementById: id => nodes[id] }, escapeHTML, showToast() {},
    async apiFetch(url) {
      assert.equal(url, '/api/feishu/bot-chats');
      return { json: { code: 0, data: [{ chat_id: 'oc_found', name: '搜索群' }, { chat_id: 'oc_other', name: '其余群' }] } };
    },
    pmSaveProject: patch => saves.push(JSON.parse(JSON.stringify(patch))),
  });
  vm.runInContext(slice('function pmResetCommChats', 'function pmRenderBasic') +
    slice('function projectLookupBox', 'function pmRenderChatOptions') +
    slice('async function pmSubmitBasic', 'async function pmLoadUsers'), ctx);
  ctx.pmResetCommChats({ comm_chats: [{ chat_id: 'oc_old', name: '旧群' }] });
  ctx.bindPMCommChats();
  search.value = '搜索';
  search.fire('focus', {});
  await tick();
  assert.match(nodes.projCommCandidates.innerHTML, /搜索群/);
  assert.doesNotMatch(nodes.projCommCandidates.innerHTML, /其余群/);
  nodes.projCommCandidates.fire('click', { target: { closest: () => ({ dataset: { lookupId: 'oc_found', lookupLabel: '搜索群' } }) } });
  nodes.projCommID.value = ' oc_manual ';
  nodes.projCommName.value = ' 手输群 ';
  nodes.projCommAdd.fire('click', {});
  assert.match(nodes.projCommChats.innerHTML, /搜索群/);
  assert.match(nodes.projCommChats.innerHTML, /手输群/);
  nodes.projCommChats.fire('click', { target: { closest: () => ({ dataset: { pmCommRemove: 'oc_old' } }) } });
  await ctx.pmSubmitBasic({ preventDefault() {} });
  assert.deepEqual(saves[0].comm_chats, [
    { chat_id: 'oc_found', name: '搜索群' }, { chat_id: 'oc_manual', name: '手输群' },
  ]);
});

test('个人中心与右侧管理保存同一项目清单，可排序、清空和添加首群', async () => {
  assert.match(html, /data-pc-tab="comm">我的沟通群/);
  const css = readFileSync(join(__dirname, '../web/style.css'), 'utf8');
  assert.match(css, /\.detail-panel-body\.comm-panel:not\(\[hidden\]\)\s*\{\s*display:\s*flex/);
  const pane = node();
  const panel = node();
  const defaults = [{ chat_id: 'a', name: '项目默认群' }];
  const candidates = [...defaults, { chat_id: 'b', name: '另一群' }];
  let saved = defaults;
  let project = 'p';
  let denied = false;
  const calls = [];
  const navigation = [];
  let debounce;
  const searchInput = value => ({
    target: { value, closest: selector => selector === '[data-comm-search]' ? { value } : null },
  });
  const candidateCalls = () => calls.filter(([url]) => url.startsWith('/api/comm-chats/candidates'));
  const assertEmptySearch = node => {
    assert.match(node.innerHTML, /输入群名关键词搜索你参与的飞书群/);
    assert.doesNotMatch(node.innerHTML, /data-comm-edit="add"/);
  };
  const ctx = vm.createContext({
    WS: { tab: 'comm' },
    state: { currentProject: { id: 'p' }, currentView: 'conversations', sessionUser: {} },
    pc: {}, pcProjectId: () => project, currentEventProjectID: () => 'p',
    el: {}, escapeHTML, URLSearchParams, setTimeout: callback => { debounce = callback; }, showToast(msg) { assert.fail(msg); },
    ccGoSettings: tab => navigation.push(tab),
    document: { getElementById: id => ({ pcSubComm: pane, commPanel: panel })[id] },
    localStorage: { getItem() {} },
    async apiFetch(url, opts) {
      calls.push([url, opts.projectId]);
      const ok = data => ({ json: { code: 0, data, defaults } });
      if (url.startsWith('/api/comm-chats/candidates')) return denied ? { json: { code: -1, msg: '授权已失效' } } : ok(candidates);
      if (opts.method === 'PUT') return ok(saved = JSON.parse(opts.body).chats);
      if (url === '/api/comm-chats') return ok(saved);
      return ok({ messages: [] });
    },
  });
  vm.runInContext(slice('const DETAIL_TAB_KEY', '// ================= 文件页签') +
    slice('async function pcLoadComm', 'async function pcLoadWorkspace'), ctx);
  ctx.installCommChatHandlers();
  await ctx.pcLoadComm();
  assert.match(pane.innerHTML, /项目默认参考群[\s\S]*项目默认群/);
  assertEmptySearch(pane);
  assert.deepEqual(candidateCalls(), []);
  pane.oninput(searchInput('另一'));
  await debounce();
  assert.deepEqual(candidateCalls(), [['/api/comm-chats/candidates?q=' + encodeURIComponent('另一'), 'p']]);
  const target = (action, chatId) => ({
    closest: selector => selector === '[data-comm-edit]' ? { dataset: { commEdit: action, chatId } } : null,
  });
  await pane.onclick({ target: target('add', 'b') });
  assert.equal(vm.runInContext('commChat.chatId', ctx), 'a');
  await pane.onclick({ target: target('up', 'b') });
  assert.deepEqual(saved.map(c => c.chat_id), ['b', 'a']);
  await pane.onclick({ target: target('remove', 'a') });
  assert.equal(vm.runInContext('commChat.chatId', ctx), 'b');
  await ctx.openCommManage();
  assertEmptySearch(panel);
  assert.equal(candidateCalls().length, 1);
  assert.match(panel.innerHTML, /data-comm-edit="remove"/);
  assert.match(panel.innerHTML, /data-comm-done>完成/);
  panel.fire('click', { target: target('remove', 'b') });
  await tick();
  assert.deepEqual(saved, []);
  panel.fire('click', { target: { closest: sel => sel === '[data-comm-done]' ? {} : null } });
  assert.doesNotMatch(panel.innerHTML, /role="dialog"/);
  await ctx.openCommManage();
  assertEmptySearch(panel);
  assert.equal(candidateCalls().length, 1);
  panel.fire('input', searchInput('另一'));
  await debounce();
  panel.fire('click', { target: target('add', 'b') });
  await tick();
  assert.equal(vm.runInContext('commChat.chatId', ctx), 'b');

  project = 'other';
  denied = true;
  await ctx.pcLoadComm();
  assertEmptySearch(pane);
  assert.equal(candidateCalls().length, 2);
  pane.oninput(searchInput('另一'));
  await debounce();
  assert.deepEqual(calls.at(-1), ['/api/comm-chats/candidates?q=' + encodeURIComponent('另一'), 'other']);
  assert.match(pane.innerHTML, /授权已失效[\s\S]*飞书个人授权/);
  await pane.onclick({ target: { closest: sel => sel === '[data-comm-auth]' ? {} : null } });
  assert.deepEqual(navigation, ['personal:feishuAuth']);
});

test('仅当前可见沟通群置顶后推进已读，数量取服务端结果', async () => {
  const stream = node({ scrollHeight: 300, clientHeight: 100, scrollTop: 150 });
  const panel = node();
  const calls = [];
  const ctx = vm.createContext({
    WS: { tab: 'comm' }, state: { currentView: 'conversations' }, el: {},
    document: { hidden: false, getElementById: () => panel },
    localStorage: { getItem() {} }, escapeHTML,
    async apiFetch(url, opts) {
      calls.push([url, JSON.parse(opts.body)]);
      return { json: { code: 0, data: { unread: 2 } } };
    },
  });
  vm.runInContext(slice('const DETAIL_TAB_KEY', '// ================= 文件页签') + String.raw`
    Object.assign(commChat, { projectId: 'p', chatId: 'oc', chats: [{ chat_id: 'oc', unread: 8 }],
      messages: [{ message_id: 'om_latest' }] });
    renderCommChats = () => {};
  `, ctx);
  ctx.onCommScroll({ currentTarget: stream });
  stream.scrollTop = 2;
  panel.hidden = true;
  ctx.onCommScroll({ currentTarget: stream });
  panel.hidden = false;
  vm.runInContext('commChat.filesOnly = true', ctx);
  ctx.onCommScroll({ currentTarget: stream });
  assert.deepEqual(calls, []);
  vm.runInContext('commChat.filesOnly = false', ctx);
  ctx.onCommScroll({ currentTarget: stream });
  await tick();
  assert.deepEqual(calls, [['/api/comm-chats/oc/read', { message_id: 'om_latest' }]]);
  assert.equal(vm.runInContext('commChat.chats[0].unread', ctx), 2);
});

test('沟通群搜索防抖并忽略过期响应，个人中心保留输入框和光标', async () => {
  const input = node({ selectionStart: 0, selectionEnd: 0 });
  const results = node();
  const pins = node();
  const pane = node({
    querySelector(selector) {
      if (!this.innerHTML?.includes('data-comm-search')) return null;
      return { '[data-comm-results]': results, '[data-comm-pins]': pins, '[data-comm-search]': input }[selector];
    },
  });
  const document = { activeElement: input, getElementById: id => id === 'pcSubComm' ? pane : null };
  const timers = new Map();
  let timerId = 0;
  const runDebounce = () => {
    assert.equal(timers.size, 1);
    const [id, callback] = timers.entries().next().value;
    timers.delete(id);
    return callback();
  };
  const queries = [];
  const replies = new Map();
  const ok = (data) => ({ json: { code: 0, data } });
  const ctx = vm.createContext({
    document, pc: {}, state: {}, pcProjectId: () => 'child', escapeHTML,
    setTimeout(callback, delay) {
      assert.equal(delay, 300);
      timers.set(++timerId, callback);
      return timerId;
    },
    clearTimeout: id => timers.delete(id),
    apiFetch(url, opts) {
      assert.equal(opts.projectId, 'child');
      if (url === '/api/comm-chats') return ok([]);
      queries.push(url);
      return new Promise(resolve => replies.set(url, resolve));
    },
  });
  vm.runInContext(slice('const DETAIL_TAB_KEY', '// ================= 文件页签') +
    slice('async function pcLoadComm', 'async function pcLoadWorkspace'), ctx);
  await ctx.pcLoadComm();
  assert.match(pane.innerHTML, /type="search"[^>]*搜索我参与的飞书群/);
  assert.match(pane.innerHTML, /输入群名关键词搜索你参与的飞书群/);
  assert.deepEqual(queries, []);
  assert.equal(timers.size, 0);
  const original = pane.innerHTML;
  input.closest = selector => pane.querySelector(selector);
  const type = (value, caret = value.length) => {
    Object.assign(input, { value, selectionStart: caret, selectionEnd: caret });
    pane.oninput({ target: input });
  };
  type('初');
  type('初次');
  const first = runDebounce();
  assert.match(results.innerHTML, /加载中/);
  type(' 新 & 群 ', 4);
  const latest = runDebounce();
  const firstURL = '/api/comm-chats/candidates?q=' + encodeURIComponent('初次');
  const latestURL = '/api/comm-chats/candidates?q=' + encodeURIComponent('新 & 群');
  assert.deepEqual(queries, [firstURL, latestURL]);
  replies.get(latestURL)(ok([{ chat_id: 'oc_new', name: '最新结果' }]));
  await latest;
  replies.get(firstURL)(ok([{ chat_id: 'oc_old', name: '过期结果' }]));
  await first;
  assert.match(results.innerHTML, /最新结果/);
  assert.doesNotMatch(results.innerHTML, /过期结果/);
  assert.equal(pane.innerHTML, original);
  assert.equal(document.activeElement, pane.querySelector('[data-comm-search]'));
  assert.equal(input.value, ' 新 & 群 ');
  assert.equal(input.selectionStart, 4);

  type('');
  assert.match(results.innerHTML, /输入群名关键词搜索你参与的飞书群/);
  assert.doesNotMatch(results.innerHTML, /最新结果|data-comm-edit="add"/);
  type('待取消');
  assert.equal(timers.size, 1);
  type('   ');
  assert.equal(timers.size, 0);
  assert.deepEqual(queries, [firstURL, latestURL]);

  type('初次');
  const cleared = runDebounce();
  type('');
  const emptyResults = results.innerHTML;
  assert.match(emptyResults, /输入群名关键词搜索你参与的飞书群/);
  replies.get(firstURL)({ json: { code: -1, msg: '过期错误' } });
  await cleared;
  assert.equal(results.innerHTML, emptyResults);
  assert.deepEqual(queries, [firstURL, latestURL, firstURL]);
});

test('沟通群新消息保持阅读位置，回顶已读，底部追加更早消息', async () => {
  let stream;
  let notice;
  let markup;
  const panel = node({
    querySelector(selector) {
      return { '.comm-stream': stream, '[data-comm-new]': notice }[selector];
    },
  });
  Object.defineProperty(panel, 'innerHTML', {
    get: () => markup,
    set(html) {
      markup = html;
      notice = { hidden: /data-comm-new hidden/.test(html) };
      const rows = [...html.matchAll(/data-comm-message-id="([^"]+)"/g)].map(([, id], i) => ({
        dataset: { commMessageId: id }, offsetTop: i * 50, offsetHeight: 50,
      }));
      stream = node({ scrollHeight: rows.length * 50 + 30, clientHeight: 100, querySelectorAll: () => rows });
    },
  });
  const msg = n => ({
    message_id: 'm' + n, content: '消息' + n,
    created_at: new Date(Date.UTC(2026, 10, 27, 10, n)).toISOString(),
    files: n % 2 ? [] : [{ kind: 'file', name: '附件' + n, url: 'https://example.test/' + n }],
  });
  let messages = [1, 2, 3, 4, 5, 6].map(msg);
  let cursor = 'older';
  const reads = [];
  const requests = [];
  const ctx = vm.createContext({
    WS: { tab: 'comm' },
    state: { currentView: 'conversations', currentProject: {}, sessionUser: {} },
    el: {}, document: { getElementById: id => id === 'commPanel' ? panel : null },
    localStorage: { getItem() {}, setItem() {} },
    currentEventProjectID: () => 'p',
    escapeHTML, URLSearchParams, renderMarkdown: escapeHTML, formatTime: () => '',
    isSafeUrl: () => true, cfIcon: () => [''], filePreviewKind: () => '', feishuOpenURL: url => url,
    async apiFetch(url, opts) {
      const ok = data => ({ status: 200, json: { code: 0, data } });
      if (url.endsWith('/read')) {
        reads.push(JSON.parse(opts.body).message_id);
        return ok({ unread: 0 });
      }
      requests.push(url);
      if (url.startsWith('/api/comm-chats?')) return ok([{ chat_id: 'oc' }]);
      return ok({ messages, has_more: !!cursor, next_cursor: cursor });
    },
  });
  vm.runInContext(slice('const DETAIL_TAB_KEY', '// ================= 文件页签') + `
    commChat.projectId = 'p';
    commChat.chats = [{ chat_id: 'oc' }];
    installCommChatHandlers();
    selectCommChat('oc');
  `, ctx);

  const scroll = top => {
    stream.scrollTop = top;
    stream.fire('scroll', { currentTarget: stream });
  };
  const click = attr => panel.fire('click', { target: { closest: sel => sel === attr ? {} : null } });
  const renderedIDs = () => stream.querySelectorAll().map(row => row.dataset.commMessageId);
  await ctx.loadCommChatMessages();
  assert.equal(stream.scrollTop, 0);
  assert.deepEqual(renderedIDs(), ['m6', 'm5', 'm4', 'm3', 'm2', 'm1']);
  assert.deepEqual(reads, ['m6']);

  scroll(2);
  messages = [...messages, msg(7)];
  await ctx.loadCommChatMessages({ refresh: true });
  assert.equal(stream.scrollTop, 0);
  assert.equal(notice.hidden, true);
  assert.deepEqual(reads, ['m6', 'm7']);

  scroll(110);
  await ctx.loadCommChatMessages({ refresh: true });
  assert.equal(stream.scrollTop, 110);
  assert.equal(notice.hidden, true);
  messages = [...messages, msg(8)];
  await ctx.loadCommChatMessages({ refresh: true });
  assert.equal(stream.scrollTop, 160);
  assert.equal(notice.hidden, false);
  assert.match(markup, /有新消息 · 回到顶部/);
  assert.deepEqual(reads, ['m6', 'm7']);
  click('[data-comm-new]');
  await tick();
  assert.equal(stream.scrollTop, 0);
  assert.equal(notice.hidden, true);
  assert.deepEqual(reads, ['m6', 'm7', 'm8']);

  const original = renderedIDs();
  messages = [msg(0), ...messages];
  cursor = 'last';
  const bottom = stream.scrollHeight - stream.clientHeight - 30;
  scroll(bottom);
  await tick();
  assert.match(requests.at(-1), /cursor=older/);
  assert.equal(stream.scrollTop, bottom);
  assert.deepEqual(renderedIDs(), [...original, 'm0']);
  assert.ok(markup.indexOf('data-comm-more') > markup.indexOf('data-comm-message-id="m0"'));
  assert.deepEqual(reads, ['m6', 'm7', 'm8']);
  click('[data-comm-more]');
  await tick();
  assert.match(requests.at(-1), /cursor=last/);
  assert.equal(stream.scrollTop, bottom);

  click('[data-comm-files]');
  await tick();
  assert.equal(stream.scrollTop, 0);
  assert.deepEqual(renderedIDs(), ['m8', 'm6', 'm4', 'm2', 'm0']);
  assert.deepEqual(reads, ['m6', 'm7', 'm8']);
  scroll(80);
  click('[data-comm-refresh]');
  await tick();
  assert.equal(stream.scrollTop, 0);
  assert.match(requests.at(-2), /sync=force/);

  scroll(60);
  vm.runInContext("commChat.chats.push({ chat_id: 'other' })", ctx);
  panel.fire('click', { target: { closest: sel => sel === '[data-comm-pick]' ? { dataset: { commPick: 'other' } } : null } });
  await tick();
  assert.equal(stream.scrollTop, 0);
});
