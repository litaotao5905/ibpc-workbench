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
  assert.match(html, /\/style\.css\?v=20261120r7/);
  assert.match(html, /\/app\.js\?v=20261121v2/);
  for (const id of ['glStatusTabs', 'glBtnFilter', 'glFilterBadge', 'glFilterPop', 'glActiveFilters', 'glAssistWelcome']) {
    assert.ok(html.includes(`id="${id}"`), `missing #${id} in web/index.html`);
  }
  assert.match(css, /\.gl-filter-pop\s*\{/);
  assert.match(css, /@media\s*\(max-width:\s*768px\)[\s\S]*\.gl-filter-pop\s*\{/);
  // 20261120111: Enter shortcut & 提单助手 branding/collapsed thinking/attachments wiring
  assert.match(app, /who\.textContent = role === 'user' \? .* : '提单助手'/);
  assert.match(app, /sum\.textContent = '提单助手思考过程'/);
  assert.match(app, /details\.open = false/);
  assert.match(app, /if \(event\.key === 'Enter' && !event\.shiftKey && !event\.isComposing\)/);
  assert.equal(html.includes('data-empty-hint='), false);
});
