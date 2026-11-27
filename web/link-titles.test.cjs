const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

const app = fs.readFileSync(require.resolve('./app.js'), 'utf8');
const titleCode = app.slice(app.indexOf('let linkTitleTimer ='), app.indexOf('function setupMarkedRenderer'));
const fileCode = app.slice(app.indexOf('async function loadConvFiles('), app.indexOf('function renderConvFiles()'));

const url = 'https://example.feishu.cn/wiki/test_title_001';
const file = { kind: 'link', url, message_id: 'm1', name: '' };

function setup(apiFetch) {
  let now = 1_000;
  const anchor = { dataset: { flink: url }, textContent: '', classList: { remove() {} } };
  const context = vm.createContext({
    apiFetch,
    Date: { now: () => now },
    state: { selectedConvId: 'conv' },
    el: { messageStream: { querySelectorAll: () => [anchor] } },
    CF: { convId: 'conv', items: [file] },
    WS: { tab: 'files' },
    renders: 0,
    renderConvFiles() { context.renders++; },
    updateFilesTabCount() {},
  });
  vm.runInContext(titleCode + fileCode, context);
  return { context, anchor, advance: ms => { now += ms; } };
}

test('body and file views share overlapping requests and both paint the result', async () => {
  const calls = [];
  let respond;
  const response = new Promise(resolve => { respond = resolve; });
  const { context, anchor } = setup((path, req) => {
    calls.push([path, JSON.parse(req.body).urls]);
    return response;
  });
  const body = context.resolvePendingLinkTitles();
  const files = context.resolveFileLinkTitles();
  await Promise.resolve();
  assert.deepEqual(calls, [['/api/link-titles', [url]]]);
  respond({ json: { code: 0, data: { [url]: '文档标题' } } });
  await Promise.all([body, files]);
  assert.equal(anchor.textContent, '📄 文档标题');
  assert.equal(context.state.linkTitles[url], '文档标题');
  assert.equal(context.renders, 1);
});

test('failed titles retry after the miss cooldown', async () => {
  let requests = 0;
  const { context, advance } = setup(async () => {
    if (++requests === 1) throw new Error('temporary failure');
    return { json: { code: 0, data: { [url]: '恢复后的标题' } } };
  });
  await context.resolvePendingLinkTitles();
  advance(29_999);
  await context.resolveFileLinkTitles();
  assert.equal(requests, 1);
  advance(1);
  await context.resolveFileLinkTitles();
  assert.equal(requests, 2);
  assert.equal(context.state.linkTitles[url], '恢复后的标题');
  assert.equal(context.state.linkTitleMiss[url], undefined);
});

test('refresh retries unresolved titles when the file signature is unchanged', async () => {
  let requests = 0;
  const { context, advance } = setup(async path => {
    if (path !== '/api/link-titles') return { json: { code: 0, data: [file] } };
    const data = ++requests === 1 ? {} : { [url]: '刷新后的标题' };
    return { json: { code: 0, data } };
  });
  await context.loadConvFiles('conv');
  await context.resolveFileLinkTitles();
  const sig = context.CF.sig;
  advance(30_000);
  await context.loadConvFiles('conv');
  await context.resolveFileLinkTitles();
  assert.equal(context.CF.sig, sig);
  assert.equal(requests, 2);
  assert.equal(context.state.linkTitles[url], '刷新后的标题');
});
