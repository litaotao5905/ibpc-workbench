'use strict';

const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {join} = require('node:path');
const {test} = require('node:test');
const memory = require('../web/project-memory.js');

const escapeHTML = text => String(text).replace(/[&<>"']/g, c => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'}[c]));
const ref = {kind: 'list', source_id: 'lst_demo', record_id: 'rec_demo'};
const candidate = {
  id: 'memory-1', kind: 'resolution', status: 'candidate', version: 1, text: '<script>来源摘录</script>',
  dependencies: [{...ref, version: 'digest-1'}], updated_at: '2026-11-19T12:00:00Z',
};
const personal = {
  id: 'personal-1', kind: 'draft', version: 1, text: '个人草稿', disabled: false,
  expires_at: '2099-01-01T00:00:00Z',
};
const ok = data => ({ok: true, status: 200, json: {code: 0, data}});
const denied = status => ({ok: false, status, json: {code: status, msg: 'private error detail'}});
const tick = () => new Promise(resolve => setImmediate(resolve));
function deferred() {
  let resolve, reject;
  const promise = new Promise((success, fail) => { resolve = success; reject = fail; });
  return {promise, resolve, reject};
}

function element(dataset = {}) {
  const listeners = {};
  return {
    dataset, listeners, innerHTML: '', disabled: false,
    set textContent(value) { this.text = value; this.innerHTML = ''; },
    get textContent() { return this.text || ''; },
    classList: {toggle() {}},
    parentElement: {}, setAttribute(name, value) { this[name] = value; },
    replaceChildren() { this.innerHTML = ''; this.textContent = ''; },
    addEventListener(name, callback) { listeners[name] = callback; },
    querySelectorAll() { return []; },
  };
}

// Exercises the mounted controller via its delegated events and the actual
// request/response path. It models DOM mutation, not browser layout.
function harness(overrides = {}) {
  const requests = [], responses = [];
  let scope = {userId: 'author', projectId: 'default', projectName: '默认项目', canManage: true, ...overrides};
  const root = element();
  const nodes = new Map();
  root.querySelector = selector => {
    if (!nodes.has(selector)) nodes.set(selector, element());
    return nodes.get(selector);
  };
  const node = name => root.querySelector('[data-memory-' + name + ']');
  const button = name => root.querySelector('[data-memory-action="' + name + '"]');
  const dialog = root.querySelector('dialog');
  const tabs = ['project', 'personal'].map(memoryMode => element({memoryMode}));
  root.querySelectorAll = () => tabs;
  dialog.open = false;
  dialog.showModal = () => { dialog.open = true; };
  dialog.close = () => { dialog.open = false; };
  dialog.querySelector = root.querySelector;
  node('panel').querySelector = root.querySelector;
  const work = memory.mount(root, {
    getScope: () => scope, escapeHTML, confirm: () => true,
    async request(url, opts) {
      requests.push({url, ...opts, body: opts.body === undefined ? undefined : JSON.parse(opts.body)});
      assert.ok(responses.length, 'unexpected request ' + url);
      return responses.shift();
    },
  });
  const click = async dataset => {
    const target = element(dataset);
    target.closest = () => target;
    root.listeners.click({target});
    await tick();
  };
  return {
    requests, responses, node, button, dialog,
    async enter() { work.enter(); await tick(); },
    leave: work.leave,
    action: name => click({memoryAction: name}),
    tab: name => click({memoryMode: name}),
    detail: id => click({memoryId: id}),
    switchScope(next) { scope = {...scope, ...next}; work.scopeChanged(); },
    async submit(values, sources = []) {
      const field = name => ({value: values[name], checked: !!values[name]});
      const rows = sources.map(source => ({querySelector(sel) {
        const key = {'[name="source-kind"]': 'kind', '[name="source-id"]': 'source_id', '[name="record-id"]': 'record_id'}[sel];
        return {value: source[key] || ''};
      }}));
      const target = {elements: {namedItem: field}, querySelectorAll: () => rows};
      dialog.listeners.submit({target, preventDefault() {}});
      await tick();
    },
  };
}

test('project members can propose; only project managers can review or revise', () => {
  assert.equal(memory.canAct({canManage: false}, 'project', 'create', null), true);
  assert.equal(memory.canAct({canManage: false}, 'project', 'confirm', candidate), false);
  assert.equal(memory.canAct({canManage: false}, 'project', 'edit', candidate), false);
  assert.equal(memory.canAct({canManage: false}, 'project', 'delete', candidate), false);
  assert.equal(memory.canAct({canManage: true}, 'project', 'confirm', {...candidate, status: 'trusted'}), false);
  assert.equal(memory.canAct({canManage: true}, 'project', 'edit', {...candidate, status: 'trusted'}), true);
});

test('proposal and revision send only the documented sources and revision version', () => {
  const form = {kind: 'resolution', text: '', sources: [{...ref, url: 'javascript:bad', version: 'digest'}]};
  assert.deepEqual(memory.projectPayload(form), {kind: 'resolution', text: '', sources: [ref]});
  assert.deepEqual(memory.projectPayload({...form, text: ' 授权来源摘录 '}, candidate), {
    kind: 'resolution', text: '授权来源摘录', sources: [ref], version: 1,
  });
  assert.throws(() => memory.projectPayload({...form, sources: [ref, ref]}), /不同的来源/);
  assert.throws(() => memory.projectPayload({...form, sources: [{...ref, source_id: '..'}]}), /来源 ID/);
  assert.throws(() => memory.projectPayload({...form, sources: [{kind: 'conversation', source_id: 'conv_1'}]}), /消息 ID/);
  assert.throws(() => memory.projectPayload({...form, text: '字'.repeat(11000)}), /32 KB/);
});

test('source links use verified identifiers and fixed targets, never a payload URL', () => {
  assert.equal(memory.sourceURL({...ref, url: 'javascript:bad'}, 'project:one'),
    '/api/lists/lst_demo/record-link/rec_demo?project_id=project%3Aone');
  assert.equal(memory.sourceURL({kind: 'docx', source_id: 'example'}, 'default'), 'https://www.feishu.cn/docx/example');
  assert.equal(memory.sourceURL({kind: 'wiki', source_id: 'example'}, 'default'), 'https://www.feishu.cn/wiki/example');
  assert.equal(memory.sourceURL({kind: 'project_background', source_id: 'file-1'}, 'p1'),
    '/api/project-background/file-1?project_id=p1&preview=1');
  assert.equal(memory.sourceURL({kind: 'conversation', source_id: 'conv_1', record_id: 'om_1'}, 'default'), '');
  assert.throws(() => memory.sourceURL({kind: 'wiki', source_id: '//invalid'}, 'default'));
});

test('default project lifecycle creates, rechecks sources, approves, revises and withdraws', async () => {
  const h = harness();
  h.responses.push(ok([]), ok(candidate));
  await h.enter();
  await h.action('new');
  await h.submit({kind: 'resolution', text: ''}, [ref]);
  assert.deepEqual(h.requests[1].body, {kind: 'resolution', text: '', sources: [ref]});
  assert.equal(h.requests[1].projectId, 'default');
  assert.equal(h.requests[1].cache, 'no-store');
  assert.doesNotMatch(h.node('list').innerHTML, /<script>/);

  const trusted = {...candidate, version: 2, status: 'trusted'};
  h.responses.push(ok(candidate), ok(trusted), ok(trusted), ok({...candidate, version: 3, text: '新摘录'}));
  await h.detail(candidate.id);
  assert.equal(h.requests[2].method, 'GET');
  assert.match(h.node('panel').innerHTML, /经核实的来源.*digest-1/);
  assert.match(h.node('panel').innerHTML, /\/api\/lists\/lst_demo\/record-link\/rec_demo\?project_id=default/);
  await h.action('approve');
  assert.deepEqual(h.requests[3].body, {version: 1});
  assert.equal(h.requests[3].url, '/api/memory/project/memory-1/confirm');
  assert.match(h.node('list').innerHTML, /已确认/);
  await h.detail(candidate.id);
  assert.doesNotMatch(h.node('panel').innerHTML, /确认候选/);
  await h.action('edit');
  await h.submit({kind: 'resolution', text: '新摘录'});
  assert.equal(h.requests[5].method, 'PUT');
  assert.deepEqual(h.requests[5].body, {kind: 'resolution', text: '新摘录', sources: [ref], version: 2});
  assert.match(h.node('list').innerHTML, /待审核/);
  const revision = {...candidate, version: 3, text: '新摘录'};
  h.responses.push(ok(revision), ok(null));
  await h.detail(candidate.id);
  await h.action('remove');
  assert.equal(h.requests[7].method, 'DELETE');
  assert.deepEqual(h.requests[7].body, {version: 3});
  assert.doesNotMatch(h.node('list').innerHTML, /新摘录/);
  assert.match(h.node('status').textContent, /已撤销/);
});

test('reported default-project slow POST remains bounded in the UI and is never auto-replayed', async () => {
  const h = harness();
  const busy = deferred();
  h.responses.push(ok([candidate]), busy.promise);
  await h.enter();
  await h.action('new');
  await h.submit({kind: 'resolution', text: ''}, [ref]);
  assert.equal(h.requests[1].timeout, 30000);
  assert.equal(h.requests[1].projectId, 'default');
  assert.match(h.node('dialog-status').textContent, /正在提交/);
  await h.submit({kind: 'resolution', text: ''}, [ref]);
  await h.tab('personal');
  assert.equal(h.requests.length, 2, 'no double-submit or background fetch while writing');
  busy.reject(new Error('RemoteDisconnected after backend scan'));
  await tick();
  assert.match(h.node('status').textContent, /提交结果未确认/);
  assert.equal(h.dialog.open, false);
  assert.equal(h.node('list').innerHTML, '');
  assert.equal(h.button('new').disabled, true);
  assert.equal(h.button('refresh').disabled, false);
  h.responses.push(ok([]));
  await h.action('refresh');
  assert.deepEqual(h.requests.map(r => r.method), ['GET', 'POST', 'GET']);
  assert.ok(h.requests.every(r => r.url === '/api/memory/project'));
});

test('reported 409 source denial clears visible candidates and requires a manual refresh', async () => {
  const h = harness();
  h.responses.push(ok([candidate]), denied(409), ok([]));
  await h.enter();
  await h.action('new');
  await h.submit({kind: 'resolution', text: ''}, [ref]);
  assert.match(h.node('status').textContent, /来源权限无法核实/);
  assert.doesNotMatch(h.node('status').textContent, /private error detail/);
  assert.equal(h.node('list').innerHTML, '');
  assert.equal(h.node('panel').innerHTML, '');
  assert.equal(h.button('new').disabled, true);
  assert.equal(h.requests.length, 2);
  await h.action('refresh');
  assert.equal(h.requests[2].method, 'GET');
});

test('stale review versions are not automatically resent', async () => {
  const h = harness();
  h.responses.push(ok([candidate]), ok(candidate), denied(409));
  await h.enter();
  await h.detail(candidate.id);
  await h.action('approve');
  assert.deepEqual(h.requests[2].body, {version: 1});
  assert.match(h.node('status').textContent, /版本.*无法核实/);
  await h.action('approve');
  assert.equal(h.requests.length, 3);
  assert.equal(h.dialog.open, false);
});

for (const status of [401, 403, 404, 503]) {
  test('detail access failure ' + status + ' hides previous text and source links', async () => {
    const h = harness({projectId: 'authorized-project'});
    h.responses.push(ok([candidate]), denied(status));
    await h.enter();
    await h.detail(candidate.id);
    assert.equal(h.requests[1].projectId, 'authorized-project');
    assert.equal(h.requests.length, 2);
    assert.equal(h.node('list').innerHTML, '');
    assert.equal(h.node('panel').innerHTML, '');
    assert.equal(h.dialog.open, false);
    assert.match(h.node('status').textContent, /当前内容已隐藏/);
  });
}

test('viewers see approved source metadata but have no review controls', async () => {
  const h = harness({canManage: false});
  h.responses.push(ok([candidate]), ok(candidate));
  await h.enter();
  await h.detail(candidate.id);
  assert.match(h.node('panel').innerHTML, /经核实的来源/);
  assert.doesNotMatch(h.node('panel').innerHTML, /确认候选|撤销记忆/);
  await h.action('approve');
  await h.action('remove');
  assert.equal(h.requests.length, 2);
});

test('scope switches discard late project details and previous authenticated rows', async () => {
  const h = harness();
  const late = deferred();
  h.responses.push(ok([candidate]), late.promise);
  await h.enter();
  await h.detail(candidate.id);
  assert.equal(h.dialog.open, true);
  h.switchScope({userId: 'other-user', projectId: 'other-project', canManage: false});
  late.resolve(ok(candidate));
  await tick();
  assert.equal(h.dialog.open, false);
  assert.equal(h.node('list').innerHTML, '');
  assert.equal(h.node('panel').innerHTML, '');
  h.responses.push(ok([]));
  await h.enter();
  assert.equal(h.requests[2].projectId, 'other-project');
});

test('switching to personal memory during a slow project list ignores the earlier list', async t => {
  const h = harness();
  t.after(h.leave);
  const late = deferred();
  h.responses.push(late.promise, ok([personal]));
  await h.enter();
  await h.tab('personal');
  assert.match(h.node('list').innerHTML, /个人草稿/);
  late.resolve(ok([candidate]));
  await tick();
  assert.match(h.node('list').innerHTML, /个人草稿/);
  assert.doesNotMatch(h.node('list').innerHTML, /来源摘录/);
});

test('personal memory creates, updates, disables and deletes through owner-scoped API', async () => {
  const h = harness({canManage: false});
  const created = {...personal, expires_at: undefined};
  h.responses.push(ok([]), ok([]), ok(created), ok({...created, version: 2, disabled: true}), ok(null));
  await h.enter();
  await h.tab('personal');
  await h.action('new');
  await h.submit({kind: 'draft', text: '个人草稿', duration: '0'});
  assert.deepEqual(h.requests[2].body, {kind: 'draft', text: '个人草稿', disabled: false, ttl_seconds: 0});
  assert.equal(h.requests[2].url, '/api/memory/personal');
  await h.detail(personal.id);
  await h.submit({kind: 'terminology', text: '个人草稿', disabled: true, duration: '86400'});
  assert.equal(h.requests[3].method, 'PUT');
  assert.deepEqual(h.requests[3].body, {kind: 'terminology', text: '个人草稿', disabled: true, ttl_seconds: 86400, version: 1});
  assert.match(h.node('list').innerHTML, /已禁用/);
  await h.detail(personal.id);
  await h.action('remove');
  assert.equal(h.requests[4].method, 'DELETE');
  assert.deepEqual(h.requests[4].body, {version: 2});
  assert.doesNotMatch(h.node('list').innerHTML, /个人草稿/);
});

test('expired personal memory disappears from the screen and open editor without an API retry', async t => {
  const now = Date.parse('2026-11-19T12:00:00Z');
  t.mock.timers.enable({apis: ['Date', 'setTimeout'], now});
  const h = harness();
  t.after(h.leave);
  h.responses.push(ok([]), ok([{...personal, expires_at: new Date(now + 2000).toISOString()}]));
  await h.enter();
  await h.tab('personal');
  await h.detail(personal.id);
  assert.equal(h.dialog.open, true);
  t.mock.timers.tick(2000);
  assert.equal(h.dialog.open, false);
  assert.match(h.node('list').textContent, /没有个人记忆/);
  assert.equal(h.requests.length, 2);
});

test('personal TTL preserves remaining validity, refuses expiry and validates server response', () => {
  const timestamp = Date.parse('2026-11-19T12:00:00Z');
  const item = {...personal, expires_at: '2026-11-19T12:01:00Z'};
  const form = {kind: 'draft', text: '正文', disabled: true, duration: 'keep'};
  assert.deepEqual(memory.personalPayload(form, item, timestamp), {
    kind: 'draft', text: '正文', disabled: true, ttl_seconds: 60, version: 1,
  });
  assert.throws(() => memory.personalPayload(form, item, timestamp + 60000), /已到期/);
  assert.equal(memory.validItem('personal', {...personal, expires_at: 'invalid'}), false);
});

test('workbench has reachable isolated navigation and a mobile single-column layout', () => {
  const read = name => readFileSync(join(__dirname, '../web', name), 'utf8');
  const html = read('index.html');
  const app = read('app.js');
  const css = read('project-memory.css');
  assert.match(html, /data-view="project-memory"[^>]*aria-label="项目知识与记忆"/);
  assert.match(html, /\/project-memory\.js\?v=\d+"[^\n]*\n\s*<script src="\/app\.js/);
  assert.match(app, /else if \(viewName === 'project-memory'\) \{\s*openMemoryWorkspace\(\)/);
  assert.match(css, /@media \(max-width: 760px\)[\s\S]*\.memory-list,[\s\S]*grid-template-columns: minmax\(0, 1fr\)/);
});
