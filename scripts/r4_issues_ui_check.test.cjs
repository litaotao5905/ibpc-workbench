'use strict';

const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const root = join(__dirname, '..');
const app = readFileSync(join(root, 'web/app.js'), 'utf8');
const html = readFileSync(join(root, 'web/index.html'), 'utf8');
const css = readFileSync(join(root, 'web/style.css'), 'utf8');
const insights = readFileSync(join(root, 'web/insights.js'), 'utf8');

function extractSlice(startAnchor, endAnchor) {
  const s = app.indexOf(startAnchor);
  assert.ok(s >= 0, `missing anchor: ${startAnchor}`);
  const e = app.indexOf(endAnchor, s);
  assert.ok(e > s, `missing end anchor: ${endAnchor}`);
  return app.slice(s, e);
}

const escapeHTML = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
}[c]));

test('20261116079 & 20261116080: Config Center skips empty user bubble and aligns left fit-content', () => {
  const ccBlock = extractSlice('function ccBubbleContent(m, i)', 'function ccFindProposal(id)');
  const nodes = {
    ccMsgs: { innerHTML: '', scrollTop: 0, scrollHeight: 120 },
    ccSuggest: { innerHTML: '' },
  };
  const ctx = vm.createContext({
    CC: { msgs: [], busy: false, aiReady: true },
    CC_SUGGESTIONS: ['s1'],
    escapeHTML,
    renderMarkdown: (t) => `<p>${t}</p>`,
    ccProposalHTML: () => '',
    ccMeasureMessages: () => {},
    ccMarkCard: () => {},
    document: { getElementById: (id) => nodes[id] || null, querySelectorAll: () => [] },
  });
  vm.runInContext(ccBlock, ctx);

  // Whitespace-only or empty user messages must not render any empty blue bubble.
  assert.equal(ctx.ccBubbleContent({ role: 'user', content: '   \n\t ' }, 0), '');
  assert.equal(ctx.ccBubbleContent({ role: 'user', content: ' \n你好\n配置 \n' }, 1).includes('>你好\n配置<'), true);

  ctx.CC.msgs = [
    { role: 'user', content: '   \n ' },
    { role: 'user', content: '  我的 Skill 请帮看下  ' },
    { role: 'assistant', content: '收到' },
    { role: 'user', content: '', attachments: ['guide.pdf'] },
  ];
  ctx.ccRenderMsgs();
  const rendered = nodes.ccMsgs.innerHTML;
  assert.equal((rendered.match(/cc-msg-user/g) || []).length, 2, 'empty user message omitted while attachment-only and text messages kept');
  assert.equal(rendered.includes('<div class="cc-bubble"></div>'), false);

  assert.match(css, /\.cc-msg-user\s*\{\s*align-self:\s*flex-start;\s*align-items:\s*flex-start;\s*\}/);
  assert.match(css, /\.cc-msg-user\s+\.cc-bubble\s*\{[^}]*width:\s*fit-content;[^}]*max-width:\s*100%;/);
  assert.match(css, /\.cc-msg-user\s+\.cc-bubble:empty\s*,\s*\.cc-msg-ai\s+\.cc-bubble:empty\s*\{\s*display:\s*none;\s*\}/);
});

test('20261119083 & 20261119085: New list record defaults 负责功能 to current user and status to 待处理', () => {
  const initSlice = extractSlice('function glInitialFieldValue(f, rec)', 'function glPersonAvatarHTML(');
  const saveSlice = extractSlice('async function glSaveEdit()', '// 该清单每条记录关联的会话');
  const toasts = [];
  const calls = [];
  const ctx = vm.createContext({
    state: { sessionUser: { open_id: 'ou_me_1', name: '李涛涛' } },
    glEditFieldKind: (f) => ({ 11: 'user', 3: 'select', 1: 'text' }[f.type] || 'text'),
    glFindPersonMeta: () => null,
    glSerializeUserPicks: (picks) => JSON.stringify(picks.map((p) => ({ id: p.id || '', name: p.name || '' }))),
    glEditState: { listId: 'lst1', recordId: '', saving: false, initial: {}, files: [], clientToken: '', draft: { projectId: 'default' } },
    glTicketInScope: () => true,
    glTicketMoveAttachments: () => {},
    glCloseEdit: () => {},
    glAttachmentBody: (p) => JSON.stringify(p),
    gl: { id: 'lst1', data: {} },
    ticketAssistant: { newId: () => 'tok_1' },
    syncAfterRecordSave: () => {},
    renderTaskDetailSidebar: () => {},
    setStatusMessage: () => {},
    handleNeedAuth: () => false,
    showToast(msg) { toasts.push(msg); },
    async apiFetch(url, opts) {
      calls.push({ url, payload: JSON.parse(opts.body) });
      return { status: 200, json: { code: 0, data: { record: { record_id: 'rec_new', fields: {} } } } };
    },
    inputs: [],
    document: {
      querySelector: () => ({ inert: false }),
      querySelectorAll: () => ctx.inputs,
      getElementById: () => ({ value: '', disabled: false, textContent: '' }),
    },
  });
  vm.runInContext(initSlice + '\n' + saveSlice, ctx);

  const userField = { name: '负责功能', type: 11 };
  const techStatusField = { name: '技术处理状态', type: 3, options: ['待功能确认', '待处理', 'DEV已处理'] };
  const statusField = { name: '状态', type: 3, options: ['待处理', '待测试', '已关闭'] };
  const otherStatusField = { name: '状态', type: 3, options: ['进行中', '已完成'] };

  assert.equal(ctx.glInitialFieldValue(userField, null), JSON.stringify([{ id: 'ou_me_1', name: '李涛涛' }]));
  assert.equal(ctx.glInitialFieldValue(techStatusField, null), '待处理');
  assert.equal(ctx.glInitialFieldValue(statusField, null), '待处理');
  assert.equal(ctx.glInitialFieldValue(otherStatusField, null), '');

  // Edit mode preserves existing record values cleanly.
  assert.equal(ctx.glInitialFieldValue(userField, { fields: { 负责功能: '张测试' }, user_ids: { 负责功能: ['ou_other'] } }),
    JSON.stringify([{ id: 'ou_other', name: '张测试' }]));
  assert.equal(ctx.glInitialFieldValue(techStatusField, { fields: { 技术处理状态: 'DEV已处理' } }), 'DEV已处理');

  // Empty untouched new form with only defaults should ask user to fill at least one field.
  ctx.glEditState.initial = { 负责功能: JSON.stringify([{ id: 'ou_me_1', name: '李涛涛' }]), 技术处理状态: '待处理', 问题简述: '' };
  ctx.inputs = [
    { dataset: { gleditName: '负责功能' }, value: JSON.stringify([{ id: 'ou_me_1', name: '李涛涛' }]) },
    { dataset: { gleditName: '技术处理状态' }, value: '待处理' },
    { dataset: { gleditName: '问题简述' }, value: '' },
  ];
  return ctx.glSaveEdit().then(async () => {
    assert.equal(calls.length, 0);
    assert.equal(toasts.at(-1), '请填写至少一个字段');

    // Once user fills 问题简述, defaults (负责功能 & 技术处理状态) are included in POST payload!
    ctx.inputs[2].value = '列表筛选无法并集查询';
    await ctx.glSaveEdit();
    assert.equal(calls.length, 1);
    assert.deepEqual(calls[0].payload.fields, {
      负责功能: JSON.stringify([{ id: 'ou_me_1', name: '李涛涛' }]),
      技术处理状态: '待处理',
      问题简述: '列表筛选无法并集查询',
    });
  });
});

test('20261119084, 20261119087, 20261119090: Status tabs + multi-field AND/OR filtering', () => {
  const helperSlice = extractSlice('const GL_EMPTY_FILTER_VALUE =', 'function glRenderStatusTabs(');
  const ctx = vm.createContext({
    gl: { filters: {}, filterLogic: 'and' },
    glIsButtonField: (f) => f.type === 3001 || f.ui_type === 'Button',
  });
  vm.runInContext(helperSlice, ctx);

  // Dual status columns (问题清单).
  const dualSchema = ctx.glDetectStatusSchema([
    { name: '技术处理状态', type: 3 },
    { name: '功能验证状态', type: 3 },
  ]);
  assert.deepEqual(structuredClone(dualSchema), { kind: 'dual', techField: '技术处理状态', verifyField: '功能验证状态' });
  assert.equal(ctx.glClassifyRecordStatus({ fields: { 技术处理状态: '待处理', 功能验证状态: '' } }, dualSchema), 'pending');
  assert.equal(ctx.glClassifyRecordStatus({ fields: { 技术处理状态: 'DEV已处理', 功能验证状态: 'DEV待验证' } }, dualSchema), 'handled');
  assert.equal(ctx.glClassifyRecordStatus({ fields: { 技术处理状态: 'DEV已处理', 功能验证状态: 'DEV已验证' } }, dualSchema), 'verified');
  assert.equal(ctx.glClassifyRecordStatus({ fields: { 技术处理状态: 'DEV已处理', 功能验证状态: '不通过' } }, dualSchema), 'pending');
  assert.equal(ctx.glClassifyRecordStatus({ fields: { 技术处理状态: '已发版', 功能验证状态: '已发版' } }, dualSchema), 'verified');

  // Single status column (工作台问题).
  const singleSchema = ctx.glDetectStatusSchema([{ name: '优先级', type: 3 }, { name: '状态', type: 3 }]);
  assert.deepEqual(structuredClone(singleSchema), { kind: 'single', field: '状态' });
  assert.equal(ctx.glClassifyRecordStatus({ fields: { 状态: '待处理' } }, singleSchema), 'pending');
  assert.equal(ctx.glClassifyRecordStatus({ fields: { 状态: '待测试' } }, singleSchema), 'handled');
  assert.equal(ctx.glClassifyRecordStatus({ fields: { 状态: '已部署' } }, singleSchema), 'verified');
  assert.equal(ctx.glClassifyRecordStatus({ fields: { 状态: '已关闭' } }, singleSchema), 'verified');

  // Filterable fields across Ninebot-style categorical text columns + Bitables selects & users.
  const d = {
    fields: [
      { name: '序号', type: 1005 },
      { name: '详细信息', type: 20 },
      { name: '版本号', type: 1 },
      { name: '模块', type: 3, options: ['A9 预入职', 'A12 离职管理'] },
      { name: '所属产品', type: 1 },
      { name: '担当人', type: 11 },
      { name: '发起话题', type: 3001 },
    ],
    records: [
      { record_id: 'r1', fields: { 序号: '1', 详细信息: '长详情1', 版本号: 'V2.7.0', 模块: 'A9 预入职', 所属产品: 'HR2.0', 担当人: '李涛涛、张三' } },
      { record_id: 'r2', fields: { 序号: '2', 详细信息: '长详情2', 版本号: 'V2.7.0', 模块: 'A12 离职管理', 所属产品: 'HR门户', 担当人: '李四' } },
      { record_id: 'r3', fields: { 序号: '3', 详细信息: '长详情3', 版本号: 'H2026', 模块: 'A12 离职管理', 所属产品: 'HR门户', 担当人: '李涛涛' } },
    ],
  };
  const filterFields = structuredClone(ctx.glFilterableFields(d).map((f) => f.name));
  assert.deepEqual(filterFields, ['版本号', '模块', '所属产品', '担当人']);

  const fieldMap = new Map(d.fields.map((f) => [f.name, f]));
  const andMatched = d.records.filter((r) => ctx.glRecordMatchesFilters(r, { 版本号: ['V2.7.0'], 担当人: ['李涛涛'] }, 'and', fieldMap));
  assert.deepEqual(andMatched.map((r) => r.record_id), ['r1']);

  const orMatched = d.records.filter((r) => ctx.glRecordMatchesFilters(r, { 版本号: ['H2026'], 担当人: ['李涛涛'] }, 'or', fieldMap));
  assert.deepEqual(orMatched.map((r) => r.record_id), ['r1', 'r3']);

  const multiValueMatched = d.records.filter((r) => ctx.glRecordMatchesFilters(r, { 担当人: ['李涛涛', '李四'] }, 'and', fieldMap));
  assert.deepEqual(multiValueMatched.map((r) => r.record_id), ['r1', 'r2', 'r3']);
});

test('20261119089: New conversation dispatch activates waiting card across 0-message and 1-message states', async () => {
  const renderSlice = extractSlice('function renderMessages(opts)', 'function renderEmptyConversation()');
  const dispatchSlice = extractSlice('async function handleConfirmDispatch()', '// ---------- 多仓库（个人配置 · Git 代码仓） ----------');

  let waitBox = { innerHTML: '' };
  let waitCalls = [];
  let rendered = 0;
  const ctx = vm.createContext({
    state: {
      selectedConvId: 'conv_new',
      messages: [],
      messageCache: { conv_new: [] },
      sendQueue: [],
      msgObserver: null,
      renderedConvId: '',
      renderedStart: 0,
      renderedEnd: 0,
      renderedIds: [],
      renderedContent: [],
      historyArmed: false,
      dispItems: [{ list_id: 'lst1', record_id: 'rec1', title: '问题1' }],
    },
    el: {
      messageStream: { innerHTML: '', scrollTop: 0, scrollHeight: 100 },
      dispConvTitle: { value: '测试会话' },
      dispPrompt: { value: '请处理' },
      dispAttachProfile: { checked: true },
      btnConfirmDispatch: { disabled: false, innerHTML: '' },
    },
    MESSAGE_FIRST_PAGE: 50,
    SPINNER: '<i></i>',
    messagesSignature: () => 'sig',
    renderWaitCard() { rendered++; },
    ensureMessageShell: () => ({ stream: ctx.el.messageStream, list: { childElementCount: 0, insertAdjacentHTML() {} }, queue: {} }),
    renderQueue: () => {},
    paintWindow: () => {},
    renderedRangeStable: () => true,
    rowsHTML: () => '',
    snapshotRendered: () => {},
    document: { getElementById: (id) => (id === 'msgWait' ? waitBox : null) },
    selectedDispatchSkillIds: () => [],
    selectedDispatchRepoIds: () => [],
    apiFetch: async () => ({
      status: 200,
      json: { code: 0, data: { conversation: { id: 'conv_new', title: '测试会话', created_at: '2026-11-20T00:00:00Z' } } },
    }),
    closeDispatchModal: () => {},
    clearDevSel: () => {},
    gl: { sel: new Set() },
    loadDevDoc: () => {},
    loadTasks: async () => {},
    loadAllConversations: async () => {},
    switchView: () => {},
    selectConversation: async (id) => {
      ctx.state.selectedConvId = id;
      ctx.state.messages = [{ id: 'm1', sender_type: 'user', created_at: '2026-11-20T00:00:01Z' }];
      ctx.state.messageCache[id] = ctx.state.messages;
    },
    markWaitReply(convId, since) { waitCalls.push({ convId, since }); },
    handleNeedAuth: () => false,
    showToast: () => {},
  });
  vm.runInContext(renderSlice + '\n' + dispatchSlice, ctx);

  // Empty 0-message state keeps #msgWait and triggers renderWaitCard.
  ctx.renderMessages();
  assert.match(ctx.el.messageStream.innerHTML, /<div id="msgWait"><\/div>/);
  assert.equal(rendered, 1);

  // Creating a new conversation triggers markWaitReply automatically.
  await ctx.handleConfirmDispatch();
  assert.deepEqual(waitCalls, [{ convId: 'conv_new', since: '2026-11-20T00:00:01Z' }]);
});

test('HTML & CSS wiring and cache-bust version tags', () => {
  assert.match(html, /\/style\.css\?v=20261127ws7/);
  assert.match(html, /\/app\.js\?v=20261127ws8/);
  assert.match(html, /\/local-workspace\.js\?v=20261127ws8/);
  assert.match(html, /\/file-preview\.js\?v=20261127ws5/);
  assert.match(html, /\/insights\.js\?v=20261125v7/);
  for (const id of ['glStatusTabs', 'glBtnFilter', 'glFilterBadge', 'glFilterPop', 'glActiveFilters', 'glAssistWelcome']) {
    assert.ok(html.includes(`id="${id}"`), `missing #${id} in web/index.html`);
  }
  assert.match(css, /\.gl-filter-pop\s*\{/);
  assert.match(css, /@media\s*\(max-width:\s*768px\)[\s\S]*\.gl-filter-pop\s*\{/);
  // 20261120111: Enter shortcut & 提单助手 branding/collapsed thinking/attachments wiring
  assert.match(app, /who\.textContent = role === 'user' \? .* : '提单助手'/);
  assert.match(app, /sum\.textContent = '提单助手思考过程'/);
  assert.match(app, /details\.open = false/);
  assert.match(app, /bindSendOnEnter\(document\.getElementById\('glAssistText'\), glAssistEdit\)/);
  assert.equal(html.includes('data-empty-hint='), false);
});

test('20261124114: missing and broken user avatars use the same silhouette', () => {
  const listeners = {};
  const avatarImage = { style: {}, removeAttribute(name) { delete this[name]; } };
  const avatarFallback = { style: {} };
  class TestImage {
    constructor(dataset = {}) {
      this.dataset = dataset;
      this.classList = { contains: () => false };
    }
    replaceWith(node) { this.replacement = node; }
  }
  const ctx = vm.createContext({
    escapeHTML,
    state: {
      sessionUser: { name: '登录用户', avatar_url: 'https://example.test/self.png' },
      userAvatars: { '李涛涛': 'https://example.test/admin.png', 'ou_member': 'https://example.test/member.png' },
    },
    el: { sbUserAvatar: {}, authAvatarImg: avatarImage, authAvatarFallback: avatarFallback },
    window: {},
    glFindPersonMeta: () => null,
    HTMLImageElement: TestImage,
    document: {
      addEventListener(type, fn) { listeners[type] = fn; },
      createElement(tag) { return tag === 'img' ? new TestImage() : { tag }; },
    },
  });
  vm.runInContext([
    extractSlice('function isSafeUrl(', '// 异步拉取后台团队人员头像字典'),
    extractSlice('function updateSidebarProfile(', '// 动态拉取飞书多维表格字段列定义'),
    extractSlice('function glPersonAvatarHTML(', 'function glPersonPlaceholder('),
    extractSlice('function renderAuthAvatar(', 'function renderFeishuAuthStatus('),
    insights.slice(insights.indexOf('function insEl('), insights.indexOf('function insIcon(')),
  ].join('\n'), ctx);
  ctx.installImageFallback();

  const defaultSVG = ctx.avatarFallbackContent();
  assert.match(defaultSVG, /<svg class="default-avatar-svg"[^>]*aria-hidden="true"/);
  assert.ok(ctx.avatarImgHTML('', '未知', 'img', 'fallback').includes(defaultSVG));
  assert.ok(ctx.glPersonAvatarHTML('没有头像').includes(defaultSVG));
  assert.match(ctx.avatarImgHTML('', '呆呆鸟', 'img', 'fallback', 'div', '呆'), />呆<\/div>/);
  assert.equal(ctx.getUserAvatar('李'), '');
  assert.equal(ctx.getUserAvatar('李涛涛的同事'), '');
  assert.equal(ctx.getUserAvatar('ou_mem'), '');
  assert.equal(ctx.getUserAvatar('ou_member'), 'https://example.test/member.png');
  assert.equal(ctx.getUserAvatar('我'), 'https://example.test/self.png');
  assert.equal(ctx.getUserAvatar('未配置人员'), '');

  const broken = new TestImage({ fallbackClass: 'msg-avatar avatar-user', fallbackTag: 'div' });
  listeners.error({ target: broken });
  assert.deepEqual(broken.replacement, { tag: 'div', className: 'msg-avatar avatar-user', innerHTML: defaultSVG });
  const bot = new TestImage({ fallbackClass: 'msg-avatar avatar-bot', fallbackText: '呆' });
  listeners.error({ target: bot });
  assert.equal(bot.replacement.innerHTML, '呆');
  const person = new TestImage({ fallbackClass: 'person-chip-avatar' });
  listeners.error({ target: person });
  assert.equal(person.replacement.innerHTML, defaultSVG);

  const insightUnknown = ctx.insUserAvatar('其他成员');
  assert.equal(insightUnknown.innerHTML, defaultSVG);
  const insightSelf = ctx.insUserAvatar('我');
  assert.equal(insightSelf.src, 'https://example.test/self.png');
  assert.equal(ctx.insUserAvatar('登录用户').src, insightSelf.src);
  listeners.error({ target: insightSelf });
  assert.equal(insightSelf.replacement.className, 'ins-user-avatar');
  assert.equal(insightSelf.replacement.innerHTML, defaultSVG);

  ctx.state.sessionUser.avatar_url = '';
  ctx.updateSidebarProfile({});
  assert.ok(ctx.el.sbUserAvatar.innerHTML.includes(defaultSVG));
  ctx.state.sessionUser = { open_id: 'ou_without_avatar' };
  ctx.updateSidebarProfile({ feishu: { my_user_name: '李涛涛' } });
  assert.ok(ctx.el.sbUserAvatar.innerHTML.includes(defaultSVG));
  for (const user of [null, { name: '已授权' }]) {
    ctx.renderAuthAvatar(user);
    assert.equal(avatarImage.style.display, 'none');
    assert.equal(avatarFallback.style.display, 'flex');
  }
  ctx.renderAuthAvatar({ avatar_url: 'https://example.test/broken.png' });
  assert.equal(avatarFallback.style.display, 'none');
  avatarImage.onerror();
  assert.equal(avatarFallback.style.display, 'flex');
  assert.match(html, /id="authAvatarFallback"[^>]*><svg class="default-avatar-svg"/);
});

test('20261124114: conversation list keeps unknown owners and their default avatar', () => {
  const list = { innerHTML: '' };
  const state = {
    userAuth: { avatar_url: 'https://example.test/admin.png' },
    tasks: [{ id: 'task1', assignee: '张三', assignee_users: [{ name: '李涛涛', avatar_url: 'https://example.test/admin.png' }] }],
    conversations: [
      { id: 'unknown', title: '发起人未知' },
      { id: 'assigned', title: '责任人优先', task_ids: ['task1'], creator_name: '李涛涛', creator_avatar: 'https://example.test/admin.png' },
    ],
  };
  const ctx = vm.createContext({
    state,
    el: { convThreadsList: list },
    getMyName: () => '李涛涛',
    escapeHTML,
    convTaskIds: c => c.task_ids || [],
    convSearchTokens: () => [],
    convBindSig: () => '',
    convSourceItems: () => [],
    srcItemText: () => '',
    convTitleOf: c => c.title,
    convIsBound: () => false,
    formatTime: () => '',
  });
  vm.runInContext([
    extractSlice('function isSafeUrl(', '// 异步拉取后台团队人员头像字典'),
    extractSlice('function conversationOwner(', '// 选中某个会话'),
  ].join('\n'), ctx);
  ctx.renderConversationsList(true);
  assert.match(list.innerHTML, /class="thread-sender-name">未知<\/span>/);
  assert.match(list.innerHTML, /class="thread-sender-name">张三<\/span>/);
  assert.equal((list.innerHTML.match(/default-avatar-svg/g) || []).length, 2);
  assert.doesNotMatch(list.innerHTML, /admin\.png|李涛涛/);
  state.conversations[0].creator_name = '李涛涛';
  ctx.renderConversationsList(true);
  assert.match(list.innerHTML, /src="https:\/\/example\.test\/admin\.png" alt="李涛涛"/);
});

test('20261124115: personal project workspace shares changes across both entry points', async () => {
  assert.match(html, /data-pc-tab="workspace">我的工作区<\/button>/);
  const workspaceSections = html.slice(html.indexOf('id="pcSubWorkspace"'), html.indexOf('id="pcSubComm"'))
    .match(/<section class="ws-section">[\s\S]*?<\/section>/g);
  assert.equal(workspaceSections.length, 3);
  assert.match(workspaceSections[0], /项目默认工作区<\/h4>[\s\S]*id="pcWorkspaceGlobal"/);
  assert.match(workspaceSections[1], /我的项目工作区<\/h4>[\s\S]*id="pcWorkspaceAdd">＋ 关联工作区<\/button>[\s\S]*本项目所有会话共享[\s\S]*id="pcWorkspacePersonal"/);
  assert.doesNotMatch(workspaceSections[1], /pcLocalWorkspace|pcLocalBridgeStatus|pcWorkspaceEmpty/);
  assert.match(workspaceSections[2], /我的本地工作区（仅当前电脑）<\/h4>\s*<button[^>]*id="pcLocalWorkspaceAdd">＋ 关联本地目录<\/button>\s*<\/div>\s*<div id="pcLocalBridgeStatus" class="local-ws-status-line" aria-live="polite"><\/div>\s*<div id="pcLocalWorkspace"><\/div>/);
  const folder = { name: '我的目录', source: 'drive', kind: 'folder', token: 'folder_personal', url: 'https://example.feishu.cn/drive/folder/folder_personal' };
  const file = { name: '我的文档', source: 'drive', kind: 'file', token: 'file_personal', url: 'https://example.feishu.cn/docx/file_personal' };
  const defaults = { ...folder, id: 'global1', name: '项目共享目录', token: 'folder_shared', is_global: true };
  const projects = [{ id: 'a', global_links: [defaults] }, { id: 'b', global_links: [] }];
  const personal = { a: [{ ...folder, id: 'personal1' }], b: [] };
  const state = { currentProject: projects[0], projects, selectedConvId: 'c1', selectedTask: { id: 'r1', title: '开发项' } };
  const calls = [];
  const listeners = {};
  const toasts = [];
  const node = () => ({ innerHTML: '', classList: { toggle() {} }, querySelector: () => null });
  const nodes = Object.fromEntries(['workspacePanel', 'wsPicker', 'pcSubWorkspace', 'pcWorkspaceGlobal', 'pcWorkspacePersonal', 'pcLocalBridgeStatus', 'pcWorkspaceAdd', 'pcLocalWorkspaceAdd', 'pcLocalWorkspace', 'projectLocalWorkspace', 'projectWorkspaceEmpty'].map(id => [id, node()]));
  const linkForm = { elements: { url: { value: '' } }, querySelector: () => null };
  nodes.wsPicker.querySelector = selector => selector === '[data-ws-link-form]' ? linkForm : null;
  nodes.pcWorkspaceAdd.addEventListener = (type, fn) => { listeners.addWorkspace = fn; };
  nodes.pcLocalWorkspaceAdd.addEventListener = (type, fn) => { listeners.addLocal = fn; };
  const mounts = new Map();
  const localEmpty = { a: true, b: true };
  const associations = [];
  let failProjectLoad = false;
  const ctx = vm.createContext({
    state,
    localWorkspace: {
      mount(box, pid, options) {
        mounts.set(box, { pid, ...options });
        options.onStateChange?.(localEmpty[pid]);
      },
      associate(pid) { associations.push(pid); },
    },
    escapeHTML,
    URLSearchParams,
    DEV_LIST_ID: 'dev',
    currentConv: () => ({ source_items: [{ list_id: 'lst1', record_id: 'r2', title: '关联条目' }] }),
    convSourceItems: c => c?.source_items || [],
    devItemOf: t => ({ list_id: 'dev', record_id: t.id, title: t.title }),
    el: { viewSettings: { querySelector: () => ({ dataset: { tab: 'projectCfg' } }) }, btnSaveAllSettings: {} },
    bindProjectCredentials() {},
    resetCommChats() {},
    pcCopyDevProfile() {},
    persistUIState() {},
    showToast(message, type) { if (type === 'error') toasts.push(message); },
    document: {
      addEventListener(type, fn) { listeners[type] = fn; },
      getElementById: id => nodes[id],
      querySelectorAll: () => [],
    },
    async apiFetch(url, opts) {
      const query = new URLSearchParams(url.split('?')[1]);
      const { projectId, method } = opts;
      const body = opts.body && JSON.parse(opts.body);
      calls.push({ url, projectId, body });
      if (url.startsWith('/api/workspace/browse?')) {
        return { json: { code: 0, data: query.get('parent') ? [] : [folder, file], updated_at: new Date().toISOString() } };
      }
      if (url === '/api/workspace/copy') return { json: { code: 0, data: {} } };
      if (url === '/api/workspace/links/remove') {
        personal[projectId] = personal[projectId].filter(link => link.id !== body.id);
      } else if (method === 'POST') {
        personal[projectId].push({ ...body.link, id: body.link.token });
      } else {
        const scope = query.get('scope');
        if (scope === 'project' && failProjectLoad) return { json: { code: 1 } };
        const list = scope === 'project' ? personal[projectId] : projectId === 'a'
          ? [{ ...folder, id: scope.startsWith('conv:') ? 'conversationLink' : 'itemLink' }]
          : [];
        const global = query.get('include_global') === '0' ? [] : projects.find(p => p.id === projectId).global_links;
        return { json: { code: 0, data: [...global, ...list] } };
      }
      return { json: { code: 0 } };
    },
  });
  vm.runInContext([
    extractSlice('function isSafeUrl(', 'function avatarFallbackContent('),
    extractSlice('const WS =', 'const DETAIL_TAB_KEY'),
    extractSlice('async function wsLoadLinks(', '// ---- 会话标题自定义'),
    extractSlice('const pc =', '// ---------- 开发机与 Git ----------'),
    extractSlice('function pcBind()', '\npcBind();'),
    "WS.tab = 'workspace'; pcBind(); installWorkspaceHandlers(); installWorkspaceDrag();",
  ].join('\n'), ctx);
  const ws = vm.runInContext('WS', ctx);
  const pc = vm.runInContext('pc', ctx);
  const flush = () => new Promise(resolve => setImmediate(resolve));
  const panel = nodes.workspacePanel;

  ctx.renderWorkspace();
  await flush();
  assert.match(panel.innerHTML, /项目默认工作区[\s\S]*我的项目工作区[\s\S]*本项目所有会话共享[\s\S]*本会话/);
  assert.equal((panel.innerHTML.match(/ws-name-toggle"[^>]*>项目共享目录<\/span>/g) || []).length, 1);
  assert.match(panel.innerHTML, /class="ws-act ws-ext"[^>]*aria-label="在飞书打开 项目共享目录"/);
  assert.match(panel.innerHTML, /data-ws-add="item:dev:r1"/);
  assert.match(panel.innerHTML, /data-ws-add="item:lst1:r2"/);
  assert.match(panel.innerHTML, /data-ws-add="conv:c1"/);
  assert.doesNotMatch(panel.innerHTML, /data-ws-add="(?:task:|global|project)|conversationLocalWorkspace|我的本地工作区|关联本地目录|去启用本地工作区/);
  assert.deepEqual([...panel.innerHTML.matchAll(/data-ws-del="([^"]+)" data-ws-del-scope="([^"]+)"/g)].map(m => m.slice(1)), [['conversationLink', 'conv:c1']]);
  assert.match(panel.innerHTML, /class="ws-global-tag"/);
  assert.match(panel.innerHTML, /我的项目工作区[\s\S]*class="ws-loc-tag ws-loc-cloud">云端<\/span><\/div><div id="projectLocalWorkspace"><\/div><\/div>/);
  assert.equal(mounts.get(nodes.projectLocalWorkspace).mode, 'session');
  assert.doesNotMatch(panel.innerHTML, /id="projectWorkspaceEmpty"/);
  const folderKey = ctx.wsNodeKey('project#personal1', folder);
  ws.open[folderKey] = true;
  ws.kids[folderKey] = { items: [{ ...file, name: '子文件', token: 'child', url: '' }] };
  ctx.renderWorkspace();
  assert.match(panel.innerHTML, /子文件/);
  assert.equal((panel.innerHTML.match(/ws-loc-cloud/g) || []).length, 1);
  assert.equal(calls.filter(call => call.url.includes('include_global=0')).length, 4);

  pc.projectId = 'b';
  ctx.pcSwitchSub('workspace');
  await flush();
  assert.equal(ctx.el.btnSaveAllSettings.hidden, true);
  assert.match(nodes.pcWorkspaceGlobal.innerHTML, /暂无项目默认工作区/);
  const personalMount = mounts.get(nodes.pcLocalWorkspace);
  assert.equal(personalMount.mode, 'personal');
  assert.equal(personalMount.statusBox, nodes.pcLocalBridgeStatus);
  assert.equal(personalMount.pid, 'b');
  assert.match(nodes.pcWorkspacePersonal.innerHTML, /暂无个人关联。点击「＋ 关联工作区」添加。/);
  assert.equal(nodes.pcLocalWorkspaceAdd.disabled, false);
  listeners.addLocal();
  assert.deepEqual(associations, ['b']);
  listeners.addWorkspace();
  await flush();
  assert.equal(ws.picker.scope, 'pc-project:b');
  assert.ok(calls.some(call => call.url.startsWith('/api/workspace/browse?') && call.projectId === 'b'));
  for (const link of [folder, file]) {
    await ctx.wsPick(ctx.wsNodeKey('picker:b', link));
  }
  assert.equal(ws.picker.scope, 'pc-project:b', 'picker remains open for consecutive selections');
  assert.match(nodes.pcWorkspacePersonal.innerHTML, /href="https:\/\/example\.feishu\.cn\/docx\/file_personal"/);
  assert.match(nodes.pcWorkspacePersonal.innerHTML, /<button[^>]*data-ws-del-scope="project"[^>]*>移除<\/button>/);
  assert.doesNotMatch(nodes.pcWorkspacePersonal.innerHTML, /ws-loc-cloud|云端|暂无个人关联/);
  assert.equal(personal.b.length, 2);
  assert.doesNotMatch(panel.innerHTML, /file_personal/);

  const click = (selector, dataset = {}) => listeners.click({
    target: { closest: s => s === selector ? { dataset } : null, classList: { contains: () => false } },
  });
  await click('[data-ws-del]', { wsDelScope: 'project', wsDel: file.token, wsProject: 'b' });
  assert.doesNotMatch(nodes.pcWorkspacePersonal.innerHTML, /file_personal/);
  assert.equal(personal.b.length, 1);
  assert.equal(personal.a.length, 1);

  ctx.closeWsPicker();
  ctx.pcSelectProject('a');
  await flush();
  assert.match(nodes.pcWorkspaceGlobal.innerHTML, /class="ws-global-tag"/);
  assert.doesNotMatch(nodes.pcWorkspaceGlobal.innerHTML, /data-ws-del/);
  listeners.addWorkspace();
  await flush();
  await ctx.wsPick(ctx.wsNodeKey('picker:a', file));
  assert.match(nodes.pcWorkspacePersonal.innerHTML, /file_personal/);
  assert.match(panel.innerHTML, /file_personal/);
  await click('[data-ws-del]', { wsDelScope: 'project', wsDel: file.token, wsProject: 'a' });
  assert.doesNotMatch(nodes.pcWorkspacePersonal.innerHTML, /file_personal/);
  assert.doesNotMatch(panel.innerHTML, /file_personal/);
  ctx.closeWsPicker();

  await click('[data-ws-refresh]');
  assert.ok(calls.some(call => call.url.includes('parent=folder_personal&refresh=true') && call.projectId === 'a'));
  const row = { dataset: { wsNode: ctx.wsNodeKey('project#personal1', folder) }, closest: () => null };
  const target = { closest: selector => selector === '.ws-row[data-ws-node]' ? row : null };
  let payload;
  listeners.dragstart({ target, dataTransfer: { setData(_mime, data) { payload = JSON.parse(data); } } });
  assert.equal(payload.url, folder.url);
  assert.equal(payload.from, 'ws');
  await listeners.drop({
    target,
    preventDefault() {},
    dataTransfer: { getData: () => JSON.stringify({ from: 'chat', kind: 'link', url: file.url }) },
  });
  assert.ok(calls.some(call => call.url === '/api/workspace/copy' && call.body.folder_token === folder.token));
  assert.deepEqual(toasts, []);

  state.currentProject = projects[1];
  ctx.wsResetProject();
  assert.equal(ws.links.project, undefined);
  ctx.renderWorkspace();
  await flush();
  assert.doesNotMatch(panel.innerHTML, /项目共享目录|personal1/);
  assert.match(panel.innerHTML, new RegExp(folder.token));
  personal.b = [];
  ctx.wsResetProject();
  ctx.renderWorkspace();
  assert.doesNotMatch(panel.innerHTML, /id="projectWorkspaceEmpty"/);
  await flush();
  assert.match(panel.innerHTML, /id="projectWorkspaceEmpty"[^>]*>还没有关联。可在「个人中心 → 项目配置 → 我的工作区」添加。/);
  const sessionMount = mounts.get(nodes.projectLocalWorkspace);
  assert.equal(sessionMount.pid, 'b');
  assert.equal(nodes.projectWorkspaceEmpty.hidden, false);
  sessionMount.onStateChange(false);
  assert.equal(nodes.projectWorkspaceEmpty.hidden, true);
  sessionMount.onStateChange(true);
  assert.equal(nodes.projectWorkspaceEmpty.hidden, false);
  failProjectLoad = true;
  ctx.wsResetProject();
  ctx.renderWorkspace();
  await flush();
  assert.match(panel.innerHTML, /读取工作区失败/);
  assert.doesNotMatch(panel.innerHTML, /id="projectWorkspaceEmpty"/);
});

test('会话推送合并在途刷新，断线后恢复快速轮询', async () => {
  const messageLoads = [];
  const listLoads = [];
  const listeners = new Map();
  let now = 100000;
  let finishLoad;
  class FakeEventSource {
    constructor(url) {
      assert.equal(url, '/api/events');
    }
    addEventListener(type, listener) {
      listeners.set(type, data => listener({ type, data: JSON.stringify(data) }));
    }
  }
  const ctx = vm.createContext({
    state: { currentProject: { id: 'project_a' }, currentView: 'conversations', selectedConvId: 'conv_a' },
    EventSource: FakeEventSource,
    WS: { tab: 'detail' },
    document: { hidden: false },
    Date: { now: () => now },
    MSG_POLL_SSE_INTERVAL: 30000,
    MSG_POLL_INTERVAL: 5000,
    MSG_POLL_FAST_INTERVAL: 2000,
    fetchConversationMessages: (...args) => {
      messageLoads.push(args);
      return new Promise(resolve => { finishLoad = resolve; });
    },
    pollConversationList: push => listLoads.push(push),
  });
  vm.runInContext(extractSlice('const activeMessageLoads', 'async function fetchConversationMessages'), ctx);
  vm.runInContext(extractSlice('function sanitizeMessageContent', '// 格式化消息内容'), ctx);
  vm.runInContext(extractSlice('const BOT_CARD_STATUS', 'function botCardHTML'), ctx);
  vm.runInContext(extractSlice('function connectWorkbenchEvents', '// 每 30 秒拉一次会话列表'), ctx);

  ctx.connectWorkbenchEvents();
  ctx.state.eventSource.onopen();
  listeners.get('status')({ ready: true });
  listeners.get('message')({ project_id: 'project_b', conv_id: 'conv_a' });
  listeners.get('message')({ project_id: 'project_a', conv_id: 'conv_a' });
  listeners.get('message')({ project_id: 'project_a', conv_id: 'conv_a' });
  assert.deepEqual(messageLoads, [['conv_a', true, 'project_a', false]]);
  finishLoad();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(messageLoads[1], ['conv_a', true, 'project_a', true]);
  finishLoad();
  await new Promise(resolve => setImmediate(resolve));

  listeners.get('conv_list')({ project_id: 'project_a' });
  listeners.get('message')({ project_id: 'project_a', conv_id: 'conv_b' });
  assert.deepEqual(listLoads, [true, true, true]);

  const firstPoll = ctx.pollActiveConversation();
  finishLoad();
  await firstPoll;
  now += 5000;
  await ctx.pollActiveConversation();
  assert.equal(messageLoads.length, 3);
  ctx.state.eventSource.onerror();
  const fallbackPoll = ctx.pollActiveConversation();
  assert.equal(messageLoads.length, 4);
  finishLoad();
  await fallbackPoll;

  ctx.state.waitReply = { convId: 'conv_a' };
  now += 2000;
  const fastPoll = ctx.pollActiveConversation();
  assert.equal(messageLoads.length, 5);
  finishLoad();
  await fastPoll;
});

test('in-place changes to a non-final status card invalidate the signature and rendered window', () => {
  const card = { feishu_msg_id: 'card', card_template: 'status', content: '**Codex · 运行中**' };
  const reply = { id: 'reply', content: '正在处理任务' };
  const messages = [card, reply];
  const ctx = vm.createContext({
    state: { messages, sendQueue: [], renderedStart: 0, renderedEnd: messages.length },
  });
  vm.runInContext(extractSlice('function messageKey(', '// 机器人「名称 · 状态」卡片'), ctx);
  vm.runInContext(extractSlice('function messagesSignature(', '// 消息区异常'), ctx);
  vm.runInContext(extractSlice('function snapshotRendered()', 'function bindHistoryObserver('), ctx);

  const signature = ctx.messagesSignature('conv_a', messages);
  ctx.snapshotRendered();
  assert.equal(ctx.renderedRangeStable(), true);
  card.content = '**✅ Codex · 运行结束**';
  const completedSignature = ctx.messagesSignature('conv_a', messages);
  assert.notEqual(completedSignature, signature);
  assert.equal(ctx.renderedRangeStable(), false);

  ctx.snapshotRendered();
  card.card_template = 'completed';
  assert.notEqual(ctx.messagesSignature('conv_a', messages), completedSignature);
  assert.equal(ctx.renderedRangeStable(), false);
});

test('bot status cards recognize tool names and only recent pending replies', () => {
  const now = 1800000000000;
  const ctx = vm.createContext({ Date: class extends Date { static now() { return now; } } });
  vm.runInContext(extractSlice('function sanitizeMessageContent', '// 格式化消息内容'), ctx);
  vm.runInContext(extractSlice('const BOT_CARD_STATUS', 'function botCardHTML'), ctx);
  const running = '**🤖 Codex · 运行中**\n\n执行任务';
  const done = '**✅ Codex · 运行结束**';
  assert.equal(ctx.botCardKind(running), 'running');
  assert.equal(ctx.botCardKind(done), 'done');
  assert.equal(ctx.botCardKind('**Claude Code · 运行中**'), 'running');
  assert.equal(ctx.botCardKind('**Codex · 结果摘要**'), '');
  assert.equal(ctx.botCardKind('消息正文\n**Codex · 运行中**'), '');

  const card = { sender_type: 'bot', content: running, created_at: new Date(now - 60_000).toISOString() };
  assert.equal(ctx.hasActiveBotCard([card]), true);
  assert.equal(ctx.hasActiveBotCard([{ ...card, created_at: new Date(now + 60_000).toISOString() }]), true);
  assert.equal(ctx.hasActiveBotCard([{ ...card, created_at: new Date(now + 60_001).toISOString() }]), false);
  assert.equal(ctx.hasActiveBotCard([{ ...card, created_at: new Date(now - 900_001).toISOString() }]), false);
  assert.equal(ctx.hasActiveBotCard([{ ...card, created_at: 'invalid' }]), false);
  assert.equal(ctx.hasActiveBotCard([{ ...card, sender_type: 'user' }]), false);
  for (const content of [done, '**Codex · 运行出错**', '**Codex · 已停止**']) {
    assert.equal(ctx.hasActiveBotCard([{ ...card, content }]), false);
  }
  for (const status of ['排队', '已收到', '启动中', '停止中', '等待后台任务']) {
    assert.equal(ctx.hasActiveBotCard([{ ...card, content: `**Codex · ${status}**` }]), true);
  }
  assert.equal(ctx.hasActiveBotCard([card, ...Array(10).fill({ ...card, content: done })]), false);
});

test('connected conversation polls active cards at 2s and completed cards at 30s', async () => {
  let now = 1800000000000;
  let calls = 0;
  const card = { sender_type: 'bot', content: '**Codex · 运行中**', created_at: new Date(now + 30_000).toISOString() };
  const ctx = vm.createContext({
    state: { currentView: 'conversations', selectedConvId: 'conv_a', eventWSReady: true, messages: [card] },
    document: { hidden: false },
    Date: class extends Date { static now() { return now; } },
    activeMessageLoads: new Map(),
    activeMessageLoadKey: () => 'conv_a',
    currentEventProjectID: () => 'project_a',
    lastMsgPollAt: now,
    MSG_POLL_FAST_INTERVAL: 2000,
    MSG_POLL_SSE_INTERVAL: 30000,
    loadConversationMessages: async () => { calls++; },
  });
  vm.runInContext(extractSlice('function sanitizeMessageContent', '// 格式化消息内容'), ctx);
  vm.runInContext(extractSlice('const BOT_CARD_STATUS', 'function botCardHTML'), ctx);
  vm.runInContext(extractSlice('async function pollActiveConversation()', '// 每 30 秒拉一次会话列表'), ctx);
  now += 1000;
  await ctx.pollActiveConversation();
  assert.equal(calls, 0);
  now += 1000;
  await ctx.pollActiveConversation();
  assert.equal(calls, 1);

  card.content = '**✅ Codex · 运行结束**';
  now += 5000;
  await ctx.pollActiveConversation();
  assert.equal(calls, 1);
  now += 25000;
  await ctx.pollActiveConversation();
  assert.equal(calls, 2);
});
