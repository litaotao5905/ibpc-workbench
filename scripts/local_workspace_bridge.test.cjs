const assert = require('node:assert/strict');
const { File } = require('node:buffer');
const { webcrypto } = require('node:crypto');
const fs = require('node:fs');
const vm = require('node:vm');
const test = require('node:test');

const workspaceSource = fs.readFileSync('web/local-workspace.js', 'utf8');
const previewSource = fs.readFileSync('web/file-preview.js', 'utf8');
const appSource = fs.readFileSync('web/app.js', 'utf8');
const origin = 'http://localhost:18080';
const daemon = 'http://127.0.0.1:18099';

class Element {
  constructor(tag, text = '') {
    this.tagName = tag;
    this.textContent = text;
    this.children = [];
    this.dataset = {};
    this.style = {};
    this.attributes = {};
    this.events = {};
    this.classList = { add() {}, remove() {} };
  }

  append(...children) {
    for (const child of children) if (child && typeof child === 'object') child.parent = this;
    this.children.push(...children);
    if (this.children.length) this.textContent = this.children.map(c => c.textContent ?? '').join('');
    if (this.tagName === 'select' && !this.value) this.value = children[0].value;
  }

  replaceChildren(...children) {
    for (const child of children) if (child && typeof child === 'object') child.parent = this;
    this.children = children;
    this.textContent = children.map(c => c.textContent ?? '').join('');
  }
  setAttribute(key, value) { this.attributes[key] = value; }
  removeAttribute(key) { delete this.attributes[key]; this[key] = ''; }
  addEventListener(name, fn) { this.events[name] = fn; }
  getClientRects() { return [1]; }
  showModal() { this.open = true; }
  close() { this.open = false; this.events.close?.(); }
  find(text) {
    for (const child of this.children) {
      const match = child.find?.(text);
      if (match) return match;
    }
    if (this.textContent === text) return this;
  }
}

function jsonResponse(status, body, headers = {}) {
  return {
    ok: status >= 200 && status < 300,
    status,
    async json() { return body; },
    headers: { get(name) { return headers[name.toLowerCase()] || null; } },
  };
}

function harness(navigator = { userAgent: 'Linux' }) {
  const browser = { running: false, authorized: false, roots: [], token: 'aa'.repeat(32) };
  const calls = [];
  const fetches = [];
  const attached = [];
  const previews = [];
  const notifications = [];
  const box = new Element('div');
  const session = new Element('div');
  const statusBox = new Element('div');
  const empty = {};
  function mount(node, mode) {
    workspace.mount(node, 'project', {
      mode,
      statusBox: mode === 'personal' ? statusBox : undefined,
      onStateChange: value => { empty[mode] = value; },
    });
  }
  const body = new Element('body');
  body.append(box, session, statusBox);
  const handlers = new Map();
  const timers = new Set();
  const state = { selectedConvId: 'conversation' };
  const storage = new Map();
  const window = {
    addEventListener(name, fn) { handlers.set(name, fn); },
  };
  async function reply(req) {
    calls.push(req);
    if (!browser.authorized) return { ok: false, code: 'UNAUTHORIZED' };
    switch (req.op) {
      case 'ping': return { ok: true };
      case 'list_roots': return { ok: true, roots: browser.roots.slice() };
      case 'pick_root':
        browser.roots = [{ id: 'root', name: '代码', path_hint: '~/代码' }];
        return { ok: true, root: browser.roots[0] };
      case 'remove_root':
        browser.roots = browser.roots.filter(root => root.id !== req.root_id);
        return { ok: true };
      case 'list_dir':
        return { ok: true, entries: req.rel_path
          ? [
            { kind: 'file', name: 'info.txt', size: 5 },
            { kind: 'file', name: 'deck.pptx', size: 10 },
            { kind: 'file', name: 'large.txt', size: 21 * 1024 ** 2 },
          ]
          : [{ kind: 'folder', name: '子目录' }] };
      case 'read_file': {
        const data = req.offset ? 'llo' : 'he';
        return { ok: true, name: 'info.txt', mime: 'text/plain', size: 5, mtime: 'stable',
          chunk_b64: Buffer.from(data).toString('base64'), eof: !!req.offset };
      }
      case 'open_file':
        if (browser.openFileIgnored) return undefined;
        if (browser.openFileUnsupported) return { ok: false, code: 'UNKNOWN_OPERATION' };
        return { ok: true };
      default: throw new Error(req.op);
    }
  }
  const fetchImpl = async (url, options = {}) => {
    fetches.push({ url, options });
    if (url === daemon + '/health') {
      if (!browser.running) throw new Error('ECONNREFUSED');
      return jsonResponse(200, { ok: true, version: '1.0.0', os: 'linux', arch: 'amd64' });
    }
    if (url === daemon + '/pair') {
      if (!browser.running) throw new Error('ECONNREFUSED');
      if (browser.pairDenied) return jsonResponse(403, { ok: false, code: 'PAIR_DENIED', message: '已取消浏览器授权' });
      browser.authorized = true;
      browser.token = 'bb'.repeat(32);
      return jsonResponse(200, { ok: true, token: browser.token });
    }
    if (url === daemon + '/rpc') {
      if (!browser.running) throw new Error('ECONNREFUSED');
      const headerToken = options.headers?.['X-IBPC-Bridge-Token'] || options.headers?.['x-ibpc-bridge-token'];
      if (!browser.authorized || headerToken !== browser.token) {
        return jsonResponse(401, { ok: false, code: 'UNAUTHORIZED', message: '本机小程序未授权当前浏览器，请点击一键授权' });
      }
      const req = JSON.parse(options.body || '{}');
      const body = await reply(req);
      if (body === undefined) return jsonResponse(200, null);
      return jsonResponse(200, body);
    }
    throw new Error('unexpected fetch ' + url);
  };
  const document = {
    body, createElement: tag => new Element(tag),
    addEventListener() {},
    querySelectorAll: () => [box, session].filter(node => node.dataset.localWorkspace),
  };
  const Option = function (name, value) {
    const element = new Element('option', name);
    element.value = value;
    return element;
  };
  const context = vm.createContext({
    window, document, Option, location: { origin }, navigator, fetch: fetchImpl,
    crypto: webcrypto, File, atob, state, el: { chatInput: {} },
    localStorage: {
      getItem(key) { return storage.has(key) ? storage.get(key) : null; },
      setItem(key, value) { storage.set(key, String(value)); },
      removeItem(key) { storage.delete(key); },
    },
    setTimeout: (fn, ms) => {
      const id = setTimeout(fn, Math.min(ms, 25));
      timers.add(id);
      return id;
    },
    clearTimeout: id => { timers.delete(id); clearTimeout(id); },
    setInterval: (fn, ms) => {
      const id = setInterval(fn, Math.min(ms, 25));
      timers.add(id);
      return id;
    },
    clearInterval: id => { timers.delete(id); clearInterval(id); },
    showToast: (...args) => notifications.push(args),
    URLSearchParams, AbortController,
    WS_DRAG_MIME: 'application/x-ibpc-drag', wsCurrentProjectId: () => 'project',
    addPendingFiles: files => attached.push(...files),
  });
  vm.runInContext(previewSource, context);
  context.openLocalFilePreview = file => previews.push(file);
  const workspace = vm.runInContext(workspaceSource + '\nlocalWorkspace', context);
  return {
    workspace, mount, empty, browser, calls, fetches, box, session, statusBox, body, handlers,
    attached, previews, notifications, context, storage, timers,
  };
}

async function until(predicate) {
  for (let i = 0; i < 75; i++) {
    if (predicate()) return;
    await new Promise(resolve => setTimeout(resolve, 5));
  }
  assert.fail('Expected workspace state did not render');
}

test('Personal Center and install guide track daemon readiness and recheck on focus', async () => {
  const h = harness({ userAgent: 'Macintosh', platform: 'MacIntel', userAgentData: { getHighEntropyValues: async () => ({ architecture: 'arm' }) } });
  const badges = container => container.children.find(node => node.className === 'local-ws-summary')
    .children.map(row => row.children.map(node => node.textContent));
  const statusItems = () => h.statusBox.children.filter(node => node.className === 'local-ws-inline-item')
    .map(({ children: [dot, label] }) => [dot.className, label.textContent]);
  const actions = () => h.statusBox.children.filter(node => node.tagName === 'button')
    .map(node => [node.className, node.textContent]);
  h.mount(h.box, 'personal');
  h.mount(h.session, 'session');
  assert.deepEqual(statusItems(), [['local-ws-dot is-checking', '正在检测本地工作区环境…']]);
  assert.equal(h.empty.session, false);
  await until(() => h.empty.session && h.empty.personal);
  assert.deepEqual(statusItems(), [
    ['local-ws-dot is-pending', '本机小程序：待安装'],
  ]);
  assert.deepEqual(actions(), [['local-ws-link local-ws-link-primary', '一键安装'], ['local-ws-link', '重新检测']]);
  assert.equal(h.statusBox.children.some(node => node.className === 'local-ws-summary'), false);
  assert.deepEqual(h.box.children, []);
  assert.deepEqual(h.session.children, []);
  assert.equal(h.body.find('启用本地工作区'), undefined);
  h.statusBox.find('一键安装').events.click();
  const dialog = h.body.children.find(node => node.tagName === 'dialog');
  const primary = () => dialog.children.find(node => node.className === 'local-ws-primary');
  const command = () => primary().children.find(node => node.tagName === 'input');
  const [os, arch] = primary().children.find(node => node.className === 'local-ws-controls').children;
  assert.equal(os.value, 'darwin');
  await until(() => arch.value === 'arm64');
  assert.equal(dialog.children[0].children[0].children[0].src, '/api/workspace/local-bridge/icon.png');
  assert.equal(command().readOnly, true);
  const token = h.storage.get('ibpc_local_bridge_token');
  assert.match(token, /^[0-9a-f]{64}$/);
  for (const platform of ['linux', 'darwin']) {
    os.value = platform;
    os.events.change();
    assert.match(command().value, new RegExp(`curl --noproxy '\\*' -fsS '${origin}/api/workspace/local-bridge/install\\.sh\\?origin=${encodeURIComponent(origin)}&token=${token}' \\| bash`));
  }
  os.value = 'windows';
  os.events.change();
  assert.match(command().value, /Invoke-RestMethod .*install\.ps1\?origin=.*&token=/);
  assert.deepEqual(badges(dialog), [['本机小程序', '待安装']]);
  const manual = dialog.children.find(node => node.tagName === 'details');
  assert.ok(manual.find('手动安装 / 离线下载'));
  assert.equal(manual.find('下载扩展 ZIP'), undefined);
  assert.match(manual.find('下载二进制').href, /binary\?os=windows&arch=arm64$/);
  assert.equal(h.calls.some(request => request.op === 'pick_root'), false);
  assert.ok(dialog.textContent.includes('本机小程序') && !dialog.textContent.includes('Chrome 扩展'));

  h.browser.running = true;
  h.browser.authorized = false;
  dialog.find('重新检测').events.click();
  await until(() => h.statusBox.find('本机小程序：未授权'));
  assert.deepEqual(statusItems(), [
    ['local-ws-dot is-warn', '本机小程序：未授权'],
  ]);
  assert.deepEqual(badges(dialog), [['本机小程序', '未授权']]);
  assert.ok(dialog.find('一键授权'));
  assert.deepEqual(actions()[0], ['local-ws-link local-ws-link-primary', '一键授权']);

  h.statusBox.find('一键授权').events.click();
  await until(() => h.statusBox.find('本机小程序：已就绪'));
  assert.equal(h.storage.get('ibpc_local_bridge_token'), h.browser.token);
  assert.deepEqual(statusItems(), [
    ['local-ws-dot is-ready', '本机小程序：已就绪'],
  ]);
  assert.deepEqual(actions(), [['local-ws-link', '重新检测'], ['local-ws-link', '安装说明']]);
  assert.deepEqual(badges(dialog), [['本机小程序', '已就绪']]);
  assert.equal(h.statusBox.find('一键安装'), undefined);
  dialog.close();
  h.statusBox.find('安装说明').events.click();
  assert.equal(dialog.open, true);
  dialog.find('＋ 关联本地目录').events.click();
  await until(() => h.box.find('▸📁代码'));
  assert.equal(dialog.open, false);
  h.workspace.mount(h.box, '', { mode: 'personal', statusBox: h.statusBox });
  assert.deepEqual(h.statusBox.children, []);
  for (const id of h.timers) clearInterval(id);
});

test('install dialog polls detect until closed', async () => {
  const h = harness();
  h.mount(h.box, 'personal');
  await until(() => h.statusBox.find('一键安装'));
  const before = h.fetches.filter(item => item.url === daemon + '/health').length;
  h.statusBox.find('一键安装').events.click();
  const dialog = h.body.children.find(node => node.tagName === 'dialog');
  await until(() => h.fetches.filter(item => item.url === daemon + '/health').length > before + 1);
  dialog.close();
  const afterClose = h.fetches.filter(item => item.url === daemon + '/health').length;
  await new Promise(resolve => setTimeout(resolve, 40));
  assert.equal(h.fetches.filter(item => item.url === daemon + '/health').length, afterClose);
  for (const id of h.timers) clearInterval(id);
});

test('ready bridge opens native picker directly, renders nested directories and removes root', async () => {
  const h = harness();
  h.browser.running = h.browser.authorized = true;
  h.storage.set('ibpc_local_bridge_token', h.browser.token);
  h.mount(h.box, 'personal');
  h.mount(h.session, 'session');
  await until(() => h.empty.session && h.empty.personal);
  assert.deepEqual(h.session.children, []);
  assert.equal(h.box.find('暂无本地目录关联。点击「＋ 关联本地目录」添加。').className, 'ws-hint');
  await h.workspace.associate('project');
  await until(() => h.box.find('▸📁代码'));
  assert.equal(h.body.find('启用本地工作区'), undefined);

  for (const mode of ['personal', 'session']) assert.equal(h.empty[mode], false);
  assert.equal(h.box.find('本地'), undefined);
  assert.equal(h.box.find('移除').className, 'btn btn-sm btn-secondary');
  assert.equal(h.session.find('本地').className, 'ws-loc-tag ws-loc-local');
  assert.ok(h.session.find('▸📁代码'));
  assert.equal(h.session.find('移除'), undefined);
  assert.equal(h.session.find('＋ 关联本地目录'), undefined);
  h.session.find('▸📁代码').events.click();
  await until(() => h.box.find('▸📁子目录'));
  h.box.find('▸📁子目录').events.click();
  await until(() => h.box.find('📄info.txt'));
  assert.deepEqual(h.calls.filter(req => req.op === 'list_dir').map(req => req.rel_path), ['', '子目录']);

  h.box.find('📄info.txt').events.click();
  await until(() => h.previews.length === 1);
  assert.equal(await h.previews[0].text(), 'hello');
  const subdirectory = h.session.children[0].children[1];
  assert.equal(subdirectory.find('本地'), undefined);
  assert.equal(subdirectory.find('移除'), undefined);
  const group = subdirectory.children[1];
  const row = group.children[0];
  assert.equal(row.draggable, true);
  let payload;
  row.events.dragstart({ dataTransfer: {
    setData(key, raw) { assert.equal(key, 'application/x-ibpc-drag'); payload = JSON.parse(raw); },
  } });
  assert.equal(payload.from, 'local');
  await h.workspace.attach(payload);
  assert.ok(h.attached[0] instanceof File);
  assert.equal(h.attached[0].name, 'info.txt');
  assert.equal(await h.attached[0].text(), 'hello');
  await h.workspace.attach({ ...payload, size: 21 * 1024 ** 2 });
  assert.equal(h.attached.length, 1);
  assert.match(h.notifications.at(-1)[0], /20 MB/);
  assert.deepEqual(h.calls.filter(req => req.op === 'read_file').map(req => req.offset), [0, 2, 0, 2]);

  h.box.find('移除').events.click();
  await until(() => h.empty.session && h.empty.personal);
  assert.equal(h.box.find('暂无本地目录关联。点击「＋ 关联本地目录」添加。').className, 'ws-hint');
  assert.deepEqual(h.session.children, []);
  assert.equal(h.calls.at(-1).op, 'remove_root');
});

test('local workspace rows align indent and arrow/icon structure with cloud ws-rows', async () => {
  const h = harness();
  h.browser.running = h.browser.authorized = true;
  h.storage.set('ibpc_local_bridge_token', h.browser.token);
  h.mount(h.box, 'personal');
  h.mount(h.session, 'session');
  await h.workspace.associate('project');
  await until(() => h.session.find('▸📁代码'));

  const parts = label => label.children.map(node => [node.className, node.textContent]);
  const rootRow = () => h.session.children[0].children[0];
  const rootLabel = () => rootRow().children[0];
  assert.equal(rootRow().className, 'ws-row local-ws-row');
  assert.equal(rootRow().style.paddingLeft, '6px');
  assert.equal(rootLabel().className, 'local-ws-label');
  assert.deepEqual(parts(rootLabel()), [['ws-arrow', '▸'], ['ws-ico', '📁'], ['ws-name', '代码']]);
  assert.equal(h.box.children[0].children[0].style.paddingLeft, '6px');
  assert.deepEqual(parts(h.box.children[0].children[0].children[0]), [
    ['ws-arrow', '▸'], ['ws-ico', '📁'], ['ws-name', '代码'],
  ]);

  rootLabel().events.click();
  await until(() => h.session.find('▸📁子目录') && h.session.find('▾📁代码'));
  assert.deepEqual(parts(h.session.find('▾📁代码')), [['ws-arrow', '▾'], ['ws-ico', '📁'], ['ws-name', '代码']]);
  const childRow = () => h.session.children[0].children[1].children[0];
  const childLabel = () => childRow().children[0];
  assert.equal(childRow().style.paddingLeft, '20px');
  assert.deepEqual(parts(childLabel()), [['ws-arrow', '▸'], ['ws-ico', '📁'], ['ws-name', '子目录']]);

  childLabel().events.click();
  await until(() => h.session.find('📄info.txt'));
  const fileRow = h.session.children[0].children[1].children[1].children[0];
  const fileLabel = fileRow.children[0];
  assert.equal(fileRow.style.paddingLeft, '34px');
  assert.equal(fileRow.draggable, true);
  assert.deepEqual(parts(fileLabel), [
    ['ws-arrow ws-arrow-empty', ''], ['ws-ico', '📄'], ['ws-name', 'info.txt'],
  ]);
  assert.equal(h.box.children[0].children[1].children[1].children[0].style.paddingLeft, '34px');
});

test('file preview consumes local blobs and revokes image and dialog URLs', async () => {
  const elements = new Map();
  const urls = new Map();
  const revoked = [];
  let image;
  const context = vm.createContext({
    location: { origin }, AbortController, Response, TextDecoder, File, setTimeout, clearTimeout,
    openImageViewerItems: items => { image = items[0]; },
    document: {
      createElement: tag => new Element(tag),
      getElementById: id => {
        if (!elements.has(id)) elements.set(id, new Element(id));
        return elements.get(id);
      },
    },
    URL: {
      createObjectURL(blob) {
        const url = 'blob:local-' + urls.size;
        urls.set(url, blob);
        return url;
      },
      revokeObjectURL(url) { revoked.push(url); },
    },
    fetch() { assert.fail('local contents must stay in the browser'); },
  });
  vm.runInContext(previewSource + '\ninitFilePreview()', context);
  const preview = vm.runInContext('openLocalFilePreview', context);
  await preview(new File(['image'], 'test.png'));
  assert.equal(urls.get(image.src).type, 'image/png');
  image.dispose();
  assert.deepEqual(revoked, [image.src]);

  await preview(new File(['hello'], 'info.txt'));
  assert.ok(elements.get('filePreviewBody').find('hello'));
  const url = elements.get('filePreviewDownload').href;
  assert.equal(await urls.get(url).text(), 'hello');
  elements.get('filePreviewModal').close();
  assert.deepEqual(revoked, [image.src, url]);

  await preview(new File(['%PDF-1.7'], 'report.pdf'));
  assert.equal(urls.get(elements.get('filePreviewBody').children[0].src).type, 'application/pdf');
  await assert.rejects(preview(new File(['<html>'], 'invalid.pdf')), /不是 PDF/);

  const rendered = [];
  context.rendered = rendered;
  vm.runInContext(`
    renderPreviewWord = async (body, buffer) => rendered.push(['docx', new Uint8Array(buffer)[0]]);
    loadPreviewLibrary = async path => rendered.push(path);
    renderPreviewSheet = (body, toolbar, status, buffer) => rendered.push(['xlsx', new Uint8Array(buffer)[0]]);
  `, context);
  await preview(new File([Uint8Array.of(42)], 'notes.docx'));
  await preview(new File([Uint8Array.of(25)], 'ledger.xlsx'));
  assert.equal(JSON.stringify(rendered), JSON.stringify([['docx', 42], '/vendor/xlsx.full.min.js', ['xlsx', 25]]));
});

test('previewable local files keep read_file preview; non-previewable use open_file and ↗', async () => {
  const h = harness();
  h.browser.running = h.browser.authorized = true;
  h.storage.set('ibpc_local_bridge_token', h.browser.token);
  h.mount(h.box, 'personal');
  h.mount(h.session, 'session');
  await h.workspace.associate('project');
  await until(() => h.session.find('▸📁代码'));
  h.session.find('▸📁代码').events.click();
  await until(() => h.session.find('▸📁子目录'));
  h.session.find('▸📁子目录').events.click();
  await until(() => h.session.find('📄info.txt') && h.session.find('📄deck.pptx'));

  const txtRow = h.session.find('📄info.txt');
  assert.equal(txtRow.parent.children.some(node => node.textContent === '↗'), false);
  const openBefore = h.calls.filter(req => req.op === 'open_file').length;
  txtRow.events.click();
  await until(() => h.previews.length === 1);
  assert.equal(h.calls.filter(req => req.op === 'open_file').length, openBefore);
  assert.ok(h.calls.some(req => req.op === 'read_file' && req.rel_path === '子目录/info.txt'));

  const pptxLabel = h.session.find('📄deck.pptx');
  const pptxRow = pptxLabel.parent;
  const ext = pptxRow.children.find(node => node.textContent === '↗');
  assert.equal(ext.className, 'ws-act ws-ext ws-ext-always');
  assert.equal(ext.title, '使用本机默认应用打开');
  assert.equal(ext.attributes['aria-label'], '使用本机默认应用打开 deck.pptx');
  pptxLabel.events.click();
  await until(() => h.calls.some(req => req.op === 'open_file' && req.rel_path === '子目录/deck.pptx'));
  const afterLabel = h.calls.filter(req => req.op === 'open_file').length;
  ext.events.click();
  await until(() => h.calls.filter(req => req.op === 'open_file').length === afterLabel + 1);
  assert.equal(h.previews.length, 1);

  const personalExt = h.box.find('📄deck.pptx').parent.children.find(node => node.textContent === '↗');
  assert.equal(personalExt.className, 'ws-act ws-ext ws-ext-always');
  personalExt.events.click();
  await until(() => h.calls.filter(req => req.op === 'open_file').length === afterLabel + 2);

  h.browser.openFileUnsupported = true;
  h.session.find('📄deck.pptx').events.click();
  await until(() => h.notifications.some(args => /重新安装升级/.test(args[0])));

  h.notifications.length = 0;
  h.browser.openFileUnsupported = false;
  h.browser.openFileIgnored = true;
  h.session.find('📄deck.pptx').events.click();
  await until(() => h.notifications.some(args => /重新安装升级/.test(args[0])));
  assert.ok(h.fetches.every(item => String(item.url).startsWith(daemon)));
  assert.match(appSource, /it\?\.from === 'local'.*localWorkspace\.attach\(it\)/);
});

test('cloud workspace Plan A expands via name toggle and keeps leaf links', () => {
  const escapeHTML = value => String(value ?? '').replace(/[&<>"']/g, c => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));
  const start = appSource.indexOf('function wsLinkLabel(n)');
  const end = appSource.indexOf('function workspaceSyncLabel(value)');
  assert.ok(start > 0 && end > start);
  const ctx = vm.createContext({
    WS: { kids: {}, open: {}, nodes: {}, busy: {} },
    escapeHTML,
    isSafeUrl: url => /^https:\/\//.test(url),
    wsIcon: n => (n.kind === 'folder' || n.kind === 'space' ? '📁' : '📄'),
    wsNodeKey: (prefix, n) => [prefix, n.source, n.token || n.space_id || ''].join('|'),
    wsRetryHTML: () => '',
  });
  vm.runInContext(appSource.slice(start, end), ctx);
  const folder = {
    name: '资料夹', kind: 'folder', source: 'drive', token: 'fld', expandable: true,
    url: 'https://feishu.cn/drive/folder/fld',
  };
  const leaf = {
    name: '说明文档', kind: 'file', source: 'drive', token: 'doc',
    url: 'https://feishu.cn/file/doc',
  };
  const html = vm.runInContext('wsRowsHTML', ctx)('project#1', [folder, leaf], 0, { scope: 'project' });
  assert.match(html, /class="ws-arrow" data-ws-toggle="[^"]+"/);
  assert.match(html, /class="ws-ico" data-ws-toggle="[^"]+"/);
  assert.match(html, /class="ws-name ws-name-toggle" role="button" tabindex="0" data-ws-toggle="/);
  assert.match(html, /class="ws-act ws-ext" href="https:\/\/feishu\.cn\/drive\/folder\/fld"[^>]*>↗<\/a>/);
  assert.match(html, /<a class="ws-name" href="https:\/\/feishu\.cn\/file\/doc"[^>]*>说明文档<\/a>/);
  assert.doesNotMatch(html, /ws-name-toggle[^>]*>说明文档/);
  assert.ok(html.indexOf('<span class="ws-arrow" data-ws-toggle="') < html.indexOf('ws-name-toggle'));
});
