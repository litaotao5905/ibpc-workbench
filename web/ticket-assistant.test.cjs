// Run with node --test web/ticket-assistant.test.cjs. All requests are mocked.
const assert = require('node:assert/strict');
const {webcrypto} = require('node:crypto');
const {readFileSync} = require('node:fs');
const {test} = require('node:test');
const vm = require('node:vm');

const app = readFileSync(require.resolve('./app.js'), 'utf8');
const assistant = readFileSync(require.resolve('./ticket-assistant.js'), 'utf8');
const drawer = app.slice(app.indexOf('function glOpenEdit('), app.indexOf('// 该清单每条记录关联的会话'));

class Element {
  constructor(tag = 'div') {
    this.tag = tag;
    this.value = '';
    this.children = [];
    this.dataset = {};
    this.classList = {toggle() {}};
    this.validity = {valid: true};
    this.options = [];
  }
  set textContent(value) { this.text = value; this.children = []; }
  get textContent() { return (this.text || '') + this.children.map(child => child.textContent ?? child).join(''); }
  setAttribute() {}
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
  const glEditState = {listId: 'demo-list', initial: {}, clientToken: '', pendingFiles: [], files: []};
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
    gl: {id: 'other-list'}, glSyncFieldInputValue(input, value) { input.value = value; },
    glCloseEdit() { glEditState.draft = null; },
    handleNeedAuth() { return false; }, isSafeUrl() { return true; },
    showToast(message) { notices.push(message); },
  });
  // Evaluate the production drawer functions with a small DOM substitute. Browser
  // layout and native dialogs are covered by the separate browser repro steps.
  vm.runInContext(assistant + '\n' + drawer + '\n' + `
    this.create = () => {
      glEditState.draft = ticketAssistant.createDraft('demo-list', state.currentProject.id, 'u1', false);
      for (const input of glTicketFields()) {
        glEditState.initial[input.dataset.gleditName] = input.value;
        glEditState.draft.fields.set(input.dataset.gleditName, {value: input.value, revision: 0});
      }
    };
    this.send = (opts) => glAssistEdit(opts);
    this.manual = (input, value) => { input.value = value; glConfirmTicketField(input); };
    this.save = () => glSaveEdit();
    this.addFiles = (files) => glAddAttachments(files);
    this.coverage = data => ticketAssistant.coverage(data);
    this.glCloseEdit = () => { glEditState.draft = null; };
  `, context);
  context.create();
  return {
    ...context, fields, state, glEditState, node, requests, replies, notices,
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
  assert.deepEqual(h.body(), {list_id: 'demo-list', message: 'HR2.0 登录异常', draft_revision: 0, current_fields: {}});
  assert.match(h.fields.get('产品').meta.textContent, /待确认/);
  assert.match(h.node('glTicketEvidence').textContent, /历史登录问题待核实错误提示相同/);
  assert.match(h.node('glTicketValidation').textContent, /部分历史/);
  h.node('glAssistChat').descendants().find(el => el.textContent === '测试' && el.click).click();
  await tick();
  assert.deepEqual(h.body(), {draft_id: id, list_id: 'demo-list', message: '环境：测试', draft_revision: 2, current_fields: {环境: '测试'}});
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

test('a reply from a previous project cannot touch the new drawer', async () => {
  const h = harness();
  let deliver;
  h.replies.push(() => new Promise(resolve => { deliver = resolve; }));
  const waiting = h.send({message: '旧项目需求'});
  h.state.currentProject = {id: 'p2'};
  h.create();
  h.node('glAssistChat').replaceChildren();
  h.manual(h.fields.get('产品'), '新项目手填');
  deliver(first());
  await waiting;
  assert.equal(h.fields.get('产品').value, '新项目手填');
  assert.equal(h.node('glAssistChat').children.length, 0);
  assert.equal(h.glEditState.draft.serverRevision, 0);
});

test('network failure, HTTP 409, and model timeout retry without duplicate chat rows', async () => {
  const h = harness();
  h.replies.push(first, () => { throw Error('网络连接失败'); }, () => ({
    status: 409, json: {code: 409, data: {...metadata.data, draft_revision: 5, field_changes: {}}},
  }), () => response(6, {
    warnings: [{code: 'agent_timeout', message: '模型超时'}], field_changes: {},
  }), () => response(8, {field_changes: {}, questions: [], warnings: []}));
  await h.send({message: '首轮'});
  h.manual(h.fields.get('产品'), '我手填的产品');
  h.node('glAssistText').value = '卡住的一轮';
  await h.send();
  assert.match(h.node('glAssistChat').textContent, /草稿已保留/);
  const retry = () => h.node('glAssistChat').descendants().find(el => el.textContent === '重试本轮' && el.click).click();
  retry();
  await tick();
  assert.match(h.node('glAssistChat').textContent, /草稿版本已更新/);
  assert.deepEqual(h.body().current_fields, {产品: '我手填的产品'});
  retry();
  await tick();
  assert.equal(h.body().draft_revision, 5);
  assert.match(h.node('glAssistChat').textContent, /模型超时/);
  retry();
  await tick();
  assert.equal(h.body().draft_revision, 6);
  assert.deepEqual(h.body().current_fields, {});
  assert.equal(h.fields.get('产品').value, '我手填的产品');
  assert.equal(h.node('glAssistChat').children.length, 4);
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

test('coverage distinguishes exact 200 partial, browser cache, and complete data', () => {
  const h = harness();
  assert.match(h.coverage({partial: true, records: Array(200)}), /仅同步前 200 条/);
  assert.match(h.coverage({cached_preview: true, partial: false}), /待核实/);
  assert.match(h.coverage({partial: false, syncing: false}), /完整同步/);
  assert.match(h.coverage({}), /待核实/);
});
