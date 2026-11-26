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
    el: { detailPanelBody: node(), chatInput: node({ disabled: false, closest: () => form }) },
    document: { getElementById: id => nodes[id], querySelectorAll: () => [] },
    localStorage: { getItem: key => local[key], setItem: (key, value) => { local[key] = value; } },
    currentEventProjectID: () => 'p',
    WS_DRAG_MIME: 'test/drag', URLSearchParams, URL, File, Blob, EventSource: FakeEventSource,
    renderMarkdown: text => '<p>' + text + '</p>',
    isSafeUrl: () => true, escapeHTML, cfIcon: () => ['📎'], formatTime: () => '10:20',
    filePreviewKind: item => item.type === 'pdf' ? 'pdf' : '',
    feishuOpenURL: url => url,
    openFilePreview: (...args) => previews.push(args),
    showToast: msg => notices.push(msg),
    async apiFetch(url, opts) {
      assert.equal(opts.projectId, 'p');
      queries.push(url);
      const ok = data => ({ status: 200, json: { code: 0, data } });
      if (url === '/api/comm-chats') return ok([{ chat_id: 'oc_a', name: '第一群' }, { chat_id: 'oc_b', name: '第二群' }]);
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
    slice('function connectWorkbenchEvents', '// 只轮询当前打开的会话'), ctx);
  ctx.installCommChatHandlers();
  ctx.initAttachments();
  ctx.applyDetailTab('comm');
  await tick();
  assert.equal(panel.hidden, false);
  assert.equal(ctx.el.detailPanelBody.hidden, true);
  assert.match(panel.innerHTML, /选择沟通群/);
  assert.doesNotMatch(panel.innerHTML, /btn-bubble-copy/);
  const pick = id => ({ closest: sel => sel === '[data-comm-pick]' ? { dataset: { commPick: id } } : null });
  panel.fire('click', { target: pick('oc_a') });
  await tick();
  assert.ok(resolveA);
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
  const before = queries.length;
  eventListeners.comm_message({ project_id: 'other', chat_id: 'oc_b' });
  eventListeners.comm_message({ project_id: 'p', chat_id: 'oc_a' });
  assert.equal(queries.length, before);
  eventListeners.comm_message({ project_id: 'p', chat_id: 'oc_b' });
  await tick();
  assert.equal(queries.length, before + 1);

  ctx.el.chatInput.disabled = true;
  panel.fire('click', { target: target(0, { '[data-comm-add]': true }) });
  assert.match(notices.at(-1), /请先打开/);
  assert.equal(downloads.length, 1);
});

test('沟通群按时间升序显示头像、系统消息和提及，未读不跟文件过滤走', () => {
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
      { message_id: 'm2', sender_id: 'u', sender_name: '李', sender_type: 'user', created_at: '2026-11-26T10:21:00Z', content: '后一条 @所有人' },
      { message_id: 'm1', sender_id: 'u', sender_name: '李', sender_type: 'user', created_at: '2026-11-26T10:20:00Z', content: '先一条' },
      { message_id: 'm0', sender_type: 'system', msg_type: 'system', created_at: '2026-11-26T10:19:00Z', content: '李涛涛 邀请 BOOGOO 加入了群聊。新成员可查看全部历史消息。' },
      { message_id: 'm3', sender_id: 'w', sender_name: '王', msg_type: 'post', created_at: '2026-11-26T10:23:00Z', content: '<p>1</p>', files: [{ kind: 'file', type: 'pdf', name: 'a.pdf', url: 'https://demo.feishu.cn/file/a.pdf' }] },
    ];
    renderCommChats();
  `, ctx);
  const html = panel.innerHTML;
  assert.ok(html.indexOf('先一条') < html.indexOf('后一条'));
  assert.ok(html.indexOf('加入了群聊') < html.indexOf('先一条'));
  assert.match(html, /comm-system/);
  assert.match(html, /comm-at">@所有人</);
  assert.match(html, /comm-other-unread">14</);
  assert.match(html, /你已不在该群/);
  assert.match(html, /comm-check/);
  assert.doesNotMatch(html, />9</);
  assert.match(html, /a\.pdf/);
  assert.doesNotMatch(html, /<p>1<\/p>/);
  assert.equal((html.match(/class="comm-name"/g) || []).length, 2);
  assert.equal((html.match(/comm-avatar-fallback/g) || []).length, 2);
  assert.match(html, /comm-follow-gap/);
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
