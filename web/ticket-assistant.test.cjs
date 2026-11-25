// Run with node --test web/ticket-assistant.test.cjs. All requests are mocked.
const assert = require('node:assert/strict');
const {webcrypto} = require('node:crypto');
const {readFileSync} = require('node:fs');
const {test} = require('node:test');
const vm = require('node:vm');

const app = readFileSync(require.resolve('./app.js'), 'utf8');
const assistant = readFileSync(require.resolve('./ticket-assistant.js'), 'utf8');
const drawer = app.slice(app.indexOf('function glOpenEdit('), app.indexOf('// 该清单每条记录关联的会话'));
const avatarHelpers = app.slice(app.indexOf('function avatarFallbackContent('), app.indexOf('// 异步拉取后台团队人员头像字典'));

class Element {
  constructor(tag = 'div') {
    this.tag = tag;
    this.value = '';
    this.children = [];
    this.dataset = {};
    this.classList = {toggle() {}, add() {}, remove() {}};
    this.style = {};
    this.validity = {valid: true};
    this.options = [];
  }
  set textContent(value) { this.text = value; this.children = []; }
  get textContent() { return (this.text || '') + this.children.map(child => child.textContent ?? child).join(''); }
  setAttribute(name, value) { this[name] = value; }
  focus() {}
  showModal() { this.open = true; }
  close() { this.open = false; }
  append(...nodes) {
    for (const node of nodes) if (node instanceof Element) node.parentElement = this;
    this.children.push(...nodes);
  }
  replaceChildren(...nodes) { this.text = ''; this.children = []; this.append(...nodes); }
  remove() {
    this.parentElement.children = this.parentElement.children.filter(child => child !== this);
  }
  addEventListener(_, handler) { this.click = handler; }
  querySelector() { return this.meta; }
  closest() { return this; }
  cloneNode() { return Object.assign(new this.constructor(), {options: this.options}); }
  descendants() {
    return this.children.flatMap(child => child instanceof Element ? [child, ...child.descendants()] : []);
  }
}

class Select extends Element {
  set value(value) { this.selected = this.options?.some(option => option.value === value) ? value : ''; }
  get value() { return this.selected || ''; }
}

const id = '8eebaf47-43c2-41d4-85fe-3a68743d1f40';
const metadata = {
  code: 0,
  data: {
    draft_id: id, draft_revision: 2,
    reply: '已整理问题描述。',
    field_changes: {产品: 'HR2.0', 问题描述: '登录提示系统异常'},
    fields: {产品: {value: 'HR2.0', source: 'ai', confirmed: false, modified_revision: 2}},
    questions: [{field: '环境', message: '问题发生在生产还是测试环境？'}],
    warnings: [{code: 'similar_search_partial', message: '只有部分历史已同步。'}],
    evidence: [{
      source_id: 'demo', record_id: 'recExample', title: '历史登录问题',
      url: 'https://example.test/record', reason: '错误提示相同', uncertain: true,
    }],
    ready_to_submit: false,
  },
};
const response = (revision, extras = {}) => ({
  status: 200, json: {code: 0, data: {...metadata.data, draft_revision: revision, ...extras}},
});
const first = () => response(2);
const tick = () => new Promise(resolve => setImmediate(resolve));

function harness() {
  const requests = [];
  const replies = [];
  const notices = [];
  const storage = new Map();
  const nodes = new Map();
  const node = name => {
    if (!nodes.has(name)) nodes.set(name, new Element());
    return nodes.get(name);
  };
  const fields = new Map();
  for (const [name, field] of [
    ['产品', new Element('textarea')],
    ['问题描述', new Element('textarea')],
    ['环境', new Select('select')],
  ]) {
    field.dataset.gleditName = name;
    field.meta = new Element();
    fields.set(name, field);
  }
  fields.get('环境').options = ['', '生产', '测试'].map(value => ({value, textContent: value}));
  node('glAttachmentField').options = [{value: '截图', index: 0}];
  node('glAttachmentField').value = '截图';
  const state = {currentProject: {id: 'p1'}, sessionUser: {open_id: 'u1'}};
  const glEditState = {listId: 'demo-list', initial: {}, clientToken: '', saving: false, pendingFiles: [], files: []};
  const document = {
    createElement: tag => new Element(tag),
    getElementById: node,
    querySelector: node,
    querySelectorAll: selector => selector.includes('candidate')
      ? node('glAssistChat').descendants().filter(el => Object.hasOwn(el.dataset, 'ticketCandidate'))
      : [...fields.values()],
  };
  const apiFetch = async (path, options) => {
    requests.push({path, ...options});
    assert.ok(replies.length, 'Unexpected request: ' + path);
    return replies.shift()();
  };
  const context = vm.createContext({
    crypto: webcrypto, URL, FormData, HTMLSelectElement: Select, document, apiFetch, state, glEditState,
    sessionStorage: {getItem: key => storage.get(key), setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key)},
    gl: {id: 'other-list'}, glSyncFieldInputValue(input, value) { input.value = value; },
    imageViewer: {list: []}, FIELD_KIND_LABEL: {}, Option: class { constructor(_, value) { this.value = value; } },
    requestAnimationFrame(callback) { callback(); },
    glEditableFields: () => [...fields.keys()].map(name => ({name})),
    glAttachmentFields: () => [{name: '截图'}],
    glEditFieldKind: () => 'text', glInitialFieldValue: () => '', glFieldInputHTML: () => '', escapeHTML: value => value,
    handleNeedAuth() { return false; }, isSafeUrl() { return true; },
    syncAfterRecordSave() {}, renderTaskDetailSidebar() {},
    showToast(message) { notices.push(message); },
  });
  // Evaluate the production drawer functions with a small DOM substitute. Browser
  // layout and native dialogs are covered by the separate browser repro steps.
  vm.runInContext(assistant + '\n' + avatarHelpers + '\n' + drawer + '\n' + `
    this.create = (listId = 'demo-list') => {
      for (const input of glTicketFields()) {
        input.value = '';
        input.meta.replaceChildren();
      }
      glOpenEdit('', {id: listId, editable: true, name: '测试清单'}, {});
    };
    this.send = (opts) => glAssistEdit(opts);
    this.manual = (input, value) => { input.value = value; glConfirmTicketField(input); };
    this.save = () => glSaveEdit();
    this.addFiles = (files) => glAddAttachments(files);
    this.coverage = data => ticketAssistant.coverage(data);
    this.close = opts => glCloseEdit(opts);
    this.preview = file => glPreviewTicketText(file);
  `, context);
  context.create();
  return {
    ...context, fields, state, glEditState, node, requests, replies, notices, storage,
    click(label, root = 'glAssistChat') {
      const button = node(root).descendants().find(el => el.textContent === label && el.click);
      assert.ok(button, 'Missing button: ' + label);
      return button.click();
    },
    body(index = requests.length - 1) {
      const body = requests[index].body;
      return JSON.parse(body instanceof FormData ? body.get('payload') : body);
    },
  };
}

test('three V2 turns, selectable candidate, version handoff and evidence', async () => {
  const h = harness();
  h.replies.push(first, () => response(4, {
    reply: '已确认发生在测试环境。', field_changes: {环境: '测试'}, questions: [], warnings: [], evidence: [],
  }), () => response(6, {
    reply: '已更正产品。', field_changes: {产品: 'HR 门户'}, questions: [], warnings: [], evidence: [], ready_to_submit: true,
  }));
  await h.send({message: 'HR2.0 登录异常'});
  assert.equal(h.requests[0].projectId, 'p1');
  assert.match(h.requests[0].path, /\/ticket-agent$/);
  const firstTurn = h.body();
  assert.match(firstTurn.client_turn_id, /^[0-9a-f-]{36}$/i);
  assert.deepEqual({...firstTurn, client_turn_id: undefined}, {
    list_id: 'demo-list', message: 'HR2.0 登录异常', draft_revision: 0,
    current_fields: {}, client_turn_id: undefined,
  });
  assert.match(h.fields.get('产品').meta.textContent, /AI 生成/);
  assert.match(h.node('glTicketEvidence').textContent, /历史登录问题待核实错误提示相同/);
  assert.match(h.node('glTicketValidation').textContent, /部分历史/);
  h.node('glAssistChat').descendants().find(el => el.textContent === '测试' && el.click).click();
  await tick();
  const secondTurn = h.body();
  assert.match(secondTurn.client_turn_id, /^[0-9a-f-]{36}$/i);
  assert.notEqual(secondTurn.client_turn_id, firstTurn.client_turn_id, 'each new turn has its own ID');
  assert.deepEqual({...secondTurn, client_turn_id: undefined}, {
    draft_id: id, list_id: 'demo-list', message: '环境：测试',
    draft_revision: 2, current_fields: {环境: '测试'}, client_turn_id: undefined,
  });
  assert.match(h.fields.get('环境').meta.textContent, /已确认/);
  await h.send({message: '不是 HR2.0，是 HR 门户'});
  assert.equal(h.body().draft_revision, 4);
  assert.deepEqual(h.body().current_fields, {});
  assert.equal(h.fields.get('产品').value, 'HR 门户');
  assert.equal(h.fields.get('问题描述').value, '登录提示系统异常');
  assert.match(h.fields.get('产品').meta.textContent, /已更新/);
  assert.equal(h.node('glAssistChat').children.length, 6);
  assert.equal(h.requests.length, 3, 'assistant never submits a record');
});

test('late response cannot overwrite a field edited then cleared, or replace typed text', async () => {
  const h = harness();
  let deliver;
  h.replies.push(() => new Promise(resolve => { deliver = resolve; }), () => response(4, {field_changes: {}, questions: []}));
  h.node('glAssistText').value = '第一轮';
  const waiting = h.send();
  const product = h.fields.get('产品');
  h.manual(product, '人工产品');
  h.manual(product, '');
  h.node('glAssistText').value = '下一轮在等待时已经输入';
  deliver(first());
  await waiting;
  assert.equal(product.value, '');
  assert.match(product.meta.textContent, /已确认/);
  assert.equal(h.fields.get('问题描述').value, '登录提示系统异常');
  assert.equal(h.node('glAssistText').value, '下一轮在等待时已经输入');
  await h.send();
  assert.deepEqual(h.body().current_fields, {产品: ''});
});

for (const scope of ['user', 'project', 'list']) {
  test('switching ' + scope + ' clears visible evidence and discards the late reply', async () => {
    const h = harness();
    let deliver;
    h.replies.push(first, () => new Promise(resolve => { deliver = resolve; }));
    await h.send({message: '旧范围第一轮'});
    assert.match(h.node('glTicketEvidence').textContent, /历史登录问题/);
    const waiting = h.send({message: '旧范围第二轮'});
    h.glEditState.saving = true;
    h.close({scopeChanged: true});
    assert.equal(h.node('glTicketEvidence').hidden, true);
    assert.doesNotMatch(h.node('glTicketEvidence').textContent, /历史登录问题/);
    assert.equal(h.node('glAssistChat').children.length, 0);
    h.glEditState.saving = false;
    if (scope === 'project') h.state.currentProject = {id: 'p2'};
    if (scope === 'user') h.state.sessionUser = {open_id: 'u2'};
    h.create(scope === 'list' ? 'other-list' : 'demo-list');
    h.manual(h.fields.get('产品'), '当前手填');
    deliver(response(4));
    await waiting;
    assert.equal(h.fields.get('产品').value, '当前手填');
    assert.equal(h.node('glTicketEvidence').hidden, true);
    assert.equal(h.node('glAssistChat').children.length, 0);
    assert.equal(h.glEditState.draft.serverRevision, 0);
    assert.equal(h.requests.length, 2, 'the old scope ID must not trigger a GET');
  });
}

test('reopening restores a validated GET snapshot without overwriting a concurrent local clear', async () => {
  const h = harness();
  h.replies.push(first);
  await h.send({message: '携带私人描述'});
  assert.deepEqual([...h.storage.values()], [id]);
  h.close();
  let deliver;
  h.replies.push(() => new Promise(resolve => { deliver = resolve; }));
  h.create();
  assert.equal(h.node('glAssistRun').disabled, true);
  assert.equal(h.node('glEditSave').disabled, true);
  assert.equal(h.requests[1].method, 'GET');
  assert.equal(h.requests[1].projectId, 'p1');
  assert.equal(h.requests[1].cache, 'no-store');
  assert.equal(h.requests[1].path, '/api/lists/demo-list/ticket-agent?draft_id=' + id);
  const product = h.fields.get('产品');
  h.manual(product, '手工输入');
  h.manual(product, '');
  deliver(response(3, {
    field_changes: {},
    fields: {
      产品: {value: '不能覆盖人工清空', confirmed: true},
      问题描述: {value: '服务端草稿里的描述', confirmed: false},
      环境: {value: '测试', confirmed: true},
      不可编辑的字段: {value: '不得恢复', confirmed: false},
    },
    ready_to_submit: true,
  }));
  await tick();
  assert.equal(product.value, '');
  assert.equal(h.fields.get('问题描述').value, '服务端草稿里的描述');
  assert.match(h.fields.get('问题描述').meta.textContent, /AI 生成/);
  assert.match(h.fields.get('环境').meta.textContent, /已确认/);
  assert.equal(h.node('glTicketEvidence').hidden, true, 'GET does not restore evidence');
  assert.equal(h.node('glTicketValidation').textContent.includes('已通过'), false);
  assert.equal(h.node('glEditSave').disabled, false);
  assert.match(h.node('glAssistStatus').textContent, /已恢复服务端草稿/);
  h.replies.push(() => response(5, {field_changes: {}, evidence: []}));
  await h.send({message: '继续'});
  assert.deepEqual(h.body().current_fields, {产品: ''});
  assert.equal(h.body().draft_revision, 3);
  h.close({discard: true});
  assert.equal(h.storage.size, 0);
});

test('reopening can retry a failed GET, with an expired draft returning to a blank form', async () => {
  const h = harness();
  h.replies.push(first, () => ({status: 403, json: {code: 403, msg: '无权恢复'}}),
    () => ({status: 404, json: {code: 404, msg: '草稿不存在'}}));
  await h.send({message: '首轮'});
  h.close();
  h.create();
  await tick();
  assert.equal(h.node('glEditSave').disabled, true);
  assert.equal(h.node('glTicketEvidence').hidden, true);
  assert.match(h.node('glAssistStatus').textContent, /无权恢复/);
  h.click('重试恢复', 'glAssistStatus');
  await tick();
  assert.equal(h.requests.length, 3);
  assert.equal(h.requests[2].method, 'GET');
  assert.equal(h.fields.get('产品').value, '');
  assert.equal(h.storage.size, 0);
  assert.equal(h.node('glEditSave').disabled, false);
});

test('unknown delivery checks GET before an explicit retry and keeps local edits', async () => {
  const h = harness();
  h.replies.push(first, () => { throw Error('网络连接失败'); }, () => response(4, {
    client_turn_id: h.body(1).client_turn_id, turn_status: 'applied',
    field_changes: {}, reply: '失联期间服务端完成了回复', fields: {
      产品: {value: '旧值', confirmed: true},
      问题描述: {value: '服务端已处理', confirmed: false},
    },
    evidence: [],
  }));
  await h.send({message: '首轮'});
  h.manual(h.fields.get('产品'), '');
  await h.send({message: '卡住的一轮'});
  assert.match(h.node('glAssistChat').textContent, /可能重复处理/);
  h.click('检查服务端草稿');
  await tick();
  assert.equal(h.requests[2].method, 'GET');
  assert.equal(h.requests.length, 3, 'GET never automatically replays a POST');
  assert.equal(h.fields.get('产品').value, '');
  assert.equal(h.fields.get('问题描述').value, '服务端已处理');
  assert.match(h.node('glAssistChat').textContent, /失联期间服务端完成了回复/);
  assert.match(h.requests[2].path, /client_turn_id=/);
  assert.equal(h.requests.length, 3, 'confirmed applied turn must not replay POST');
  assert.equal(h.node('glAssistChat').children.filter(row => row.className.endsWith(' user')).length, 2);
});

test('HTTP 409 reconciles the snapshot and model timeout preserves the same retry row', async () => {
  const h = harness();
  h.replies.push(first, () => ({
    status: 409, json: {code: 409, data: {...metadata.data, draft_revision: 5, field_changes: {},
      fields: {产品: {value: '服务端值', confirmed: true}, 环境: {value: '生产', confirmed: true}},
    }},
  }), () => response(6, {
    warnings: [{code: 'agent_timeout', message: '模型超时'}], field_changes: {},
  }), () => response(8, {field_changes: {}, questions: [], warnings: []}));
  await h.send({message: '首轮'});
  h.manual(h.fields.get('产品'), '我手填的产品');
  await h.send({message: '冲突的一轮'});
  assert.match(h.node('glAssistChat').textContent, /草稿版本已更新/);
  assert.equal(h.fields.get('产品').value, '我手填的产品');
  assert.equal(h.fields.get('环境').value, '生产');
  assert.equal(h.fields.get('问题描述').value, '', 'removed server field is cleared');
  assert.equal(h.node('glTicketEvidence').hidden, true);
  h.click('重试本轮');
  await tick();
  assert.equal(h.body().draft_revision, 5);
  assert.deepEqual(h.body().current_fields, {产品: '我手填的产品'});
  assert.match(h.node('glAssistChat').textContent, /模型超时/);
  h.click('重试本轮');
  await tick();
  assert.equal(h.body().draft_revision, 6);
  assert.deepEqual(h.body().current_fields, {});
  assert.equal(h.node('glAssistChat').children.length, 4);
});

test('mismatched draft ID and stale GET version cannot replace a visible draft', async () => {
  const h = harness();
  h.replies.push(first, () => { throw Error('连接中断'); }, () => response(4, {
    draft_id: 'other-draft', fields: {产品: {value: '其他草稿的值', confirmed: true}},
  }), () => response(1, {fields: {产品: {value: '过期值', confirmed: true}}}));
  await h.send({message: '首轮'});
  await h.send({message: '连接中断的一轮'});
  for (let i = 0; i < 2; i++) {
    h.click('检查服务端草稿');
    await tick();
    assert.match(h.node('glAssistStatus').textContent, /无法确认服务端草稿/);
    assert.equal(h.fields.get('产品').value, 'HR2.0');
    assert.equal(h.glEditState.draft.serverRevision, 2);
    assert.equal(h.node('glTicketEvidence').hidden, true);
    assert.deepEqual([...h.storage.values()], [id]);
  }
});

test('first-turn connection loss recovers by client_turn_id without duplicate Pi execution', async () => {
  const h = harness();
  h.replies.push(() => { throw Error('连接中断'); }, () => response(2, {
    client_turn_id: h.body(0).client_turn_id, turn_status: 'applied',
    reply: '首轮在服务器上已经完成', evidence: [],
  }));
  await h.send({message: '首轮'});
  assert.match(h.node('glAssistChat').textContent, /可能重复处理/);
  h.click('检查服务端草稿');
  await tick();
  assert.equal(h.requests.length, 2);
  assert.equal(h.requests[0].method, 'POST');
  assert.equal(h.requests[1].method, 'GET');
  assert.match(h.requests[1].path, /client_turn_id=/);
  assert.ok(h.requests[1].path.includes(h.body(0).client_turn_id));
  assert.equal(h.glEditState.draft.id, id);
  assert.deepEqual([...h.storage.values()], [id]);
  assert.equal(h.fields.get('产品').value, 'HR2.0');
  assert.equal(h.node('glAssistChat').children.filter(row => row.className.endsWith(' user')).length, 1);
});

test('multipart preserves files for manual save and reuses client_token after failure', async () => {
  const h = harness();
  const file = new File(['stack trace'], 'log.txt', {type: 'text/plain'});
  h.addFiles([file]);
  h.addFiles(Array(5).fill(file));
  assert.match(h.node('glAssistStatus').textContent, /最多添加 5/);
  h.addFiles([new File([new Uint8Array(20 * 1024 * 1024)], 'too-big.bin')]);
  assert.match(h.node('glAssistStatus').textContent, /20 MB/);
  h.replies.push(first, () => { throw Error('保存响应丢失'); }, () => {
    throw Error('再次模拟保存响应丢失');
  });
  await h.send({message: '查看日志'});
  const v2 = h.requests[0].body;
  assert.equal(h.body(0).message, '查看日志');
  assert.equal(v2.getAll('attachments').length, 1);
  assert.equal(v2.get('attachments').name, file.name);
  assert.equal(h.glEditState.files[0].file, file);
  await h.save();
  await h.save();
  assert.equal(h.requests[1].path, '/api/lists/demo-list/records');
  const firstSave = h.requests[1].body;
  const secondSave = h.requests[2].body;
  assert.match(firstSave.get('client_token'), /^[0-9a-f-]{36}$/);
  assert.equal(firstSave.get('client_token'), secondSave.get('client_token'));
  assert.equal(firstSave.get('attachments').name, file.name);
  assert.equal(firstSave.get('attachment_field'), '截图');
});

test('a double-click sends one save and a successful save forgets its draft pointer', async () => {
  const h = harness();
  let deliver;
  h.replies.push(first, () => new Promise(resolve => { deliver = resolve; }));
  await h.send({message: '首轮'});
  const saving = h.save();
  await h.save();
  assert.equal(h.requests.length, 2);
  assert.equal(h.requests[1].path, '/api/lists/demo-list/records');
  assert.match(h.body().client_token, /^[0-9a-f-]{36}$/);
  deliver({status: 200, json: {code: 0, data: {record: {record_id: 'record-1'}}}});
  await saving;
  assert.equal(h.storage.size, 0);
  assert.equal(h.glEditState.draft, null);
});

test('only the baseline unsupported-action response falls back to ai-assist', async () => {
  const h = harness();
  h.replies.push(() => ({status: 403, json: {code: 403, msg: '无权访问'}}));
  await h.send({message: '拒绝时不要回退'});
  assert.equal(h.requests.length, 1);
  h.replies.push(
    () => ({status: 404, json: {code: 404, msg: 'Not found'}}),
    () => ({status: 200, json: {code: 0, data: {fields: {产品: '旧接口回填'}, reply: '完成'}}}),
  );
  await h.send({message: '兼容旧版本'});
  assert.match(h.requests[2].path, /\/ai-assist$/);
  assert.equal(h.fields.get('产品').value, '旧接口回填');
  assert.deepEqual(h.body(), {text: '兼容旧版本', history: []});
});

test('text attachment preview is scoped and renders file markup as plain text', async () => {
  const h = harness();
  await h.preview(new File(['<b>日志</b>'], 'log.txt', {type: 'text/plain'}));
  assert.equal(h.node('glTicketFilePreview').open, true);
  assert.equal(h.node('glTicketFileText').textContent, '<b>日志</b>');
  let deliver;
  const delayed = {name: 'late.txt', size: 5, slice: () => ({text: () => new Promise(resolve => { deliver = resolve; })})};
  const opening = h.preview(delayed);
  h.close({scopeChanged: true});
  deliver('上一用户的日志');
  await opening;
  assert.equal(h.node('glTicketFilePreview').open, false);
  assert.equal(h.node('glTicketFileText').textContent, '');
});

test('coverage only describes a verified current list and leaves exactly 200 uncertain', () => {
  const h = harness();
  const synced = {partial: false, last_synced_at: '2026-11-19T04:00:00Z', syncing: false};
  assert.match(h.coverage({partial: true, records: Array(200)}), /仅同步前 200 条/);
  assert.match(h.coverage({cached_preview: true, ...synced, records: Array(4)}), /待核实/);
  assert.match(h.coverage({...synced, records: Array(200)}), /待核实/);
  assert.match(h.coverage({...synced, last_synced_at: null, records: Array(4)}), /待核实/);
  assert.match(h.coverage({...synced, last_synced_at: '0001-01-01T00:00:00Z', records: Array(4)}), /待核实/);
  assert.match(h.coverage({...synced, records: Array(4), last_error: 'sync failed'}), /待核实/);
  assert.match(h.coverage({...synced, records: Array(4)}), /当前清单的可见记录已同步完成.*项目知识覆盖范围待核实/);
});
