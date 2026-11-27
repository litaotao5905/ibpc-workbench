const assert = require('node:assert/strict');
const { File } = require('node:buffer');
const { webcrypto } = require('node:crypto');
const fs = require('node:fs');
const vm = require('node:vm');
const test = require('node:test');

const workspaceSource = fs.readFileSync('web/local-workspace.js', 'utf8');
const previewSource = fs.readFileSync('web/file-preview.js', 'utf8');
const appSource = fs.readFileSync('web/app.js', 'utf8');
const source = path => fs.readFileSync('extensions/ibpc-workspace-bridge/' + path, 'utf8');
const origin = 'http://localhost:18080';
const channel = 'ibpc-local-bridge';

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
    this.children.push(...children);
    if (this.tagName === 'select' && !this.value) this.value = children[0].value;
  }

  replaceChildren(...children) { this.children = children; }
  setAttribute(key, value) { this.attributes[key] = value; }
  removeAttribute(key) { delete this.attributes[key]; this[key] = ''; }
  addEventListener(name, fn) { this.events[name] = fn; }
  getClientRects() { return [1]; }
  showModal() { this.open = true; }
  close() { this.open = false; this.events.close?.(); }
  find(text) {
    if (this.textContent === text) return this;
    for (const child of this.children) {
      const match = child.find?.(text);
      if (match) return match;
    }
  }
}

function harness() {
  const browser = { extension: false, host: false, roots: [] };
  const calls = [];
  const attached = [];
  const previews = [];
  const notifications = [];
  const box = new Element('div');
  const session = new Element('div');
  const empty = {};
  function mount(node, mode) {
    workspace.mount(node, 'project', { mode, onStateChange: value => { empty[mode] = value; } });
  }
  const body = new Element('body');
  body.append(box, session);
  const handlers = new Map();
  const state = { selectedConvId: 'conversation' };
  const window = {
    addEventListener(name, fn) { handlers.set(name, fn); },
    postMessage(data) {
      const { request } = data;
      calls.push(request);
      if (!browser.extension) return;
      queueMicrotask(() => handlers.get('message')({
        source: window, origin, data: { channel, type: 'response', requestId: data.requestId, result: reply(request) },
      }));
    },
  };
  function reply(req) {
    if (req.op === 'probe') return { ok: true };
    if (!browser.host) return { ok: false, code: 'HOST_NOT_INSTALLED' };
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
          ? [{ kind: 'file', name: 'info.txt', size: 5 }, { kind: 'file', name: 'large.txt', size: 21 * 1024 ** 2 }]
          : [{ kind: 'folder', name: '子目录' }] };
      case 'read_file': {
        const data = req.offset ? 'llo' : 'he';
        return { ok: true, name: 'info.txt', mime: 'text/plain', size: 5, mtime: 'stable',
          chunk_b64: Buffer.from(data).toString('base64'), eof: !!req.offset };
      }
      default: throw new Error(req.op);
    }
  }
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
    window, document, Option, location: { origin }, navigator: { userAgent: 'Linux' },
    crypto: webcrypto, File, atob, state, el: { chatInput: {} },
    setTimeout: (fn, ms) => setTimeout(fn, Math.min(ms, 25)), clearTimeout,
    showToast: (...args) => notifications.push(args),
    WS_DRAG_MIME: 'application/x-ibpc-drag', wsCurrentProjectId: () => 'project',
    openLocalFilePreview: file => previews.push(file), addPendingFiles: files => attached.push(...files),
  });
  const workspace = vm.runInContext(workspaceSource + '\nlocalWorkspace', context);
  return { workspace, mount, empty, browser, calls, box, session, body, handlers, attached, previews, notifications };
}

async function until(predicate) {
  for (let i = 0; i < 75; i++) {
    if (predicate()) return;
    await new Promise(resolve => setTimeout(resolve, 5));
  }
  assert.fail('Expected workspace state did not render');
}

test('on-demand guide distinguishes extension and host and rechecks on focus', async () => {
  const h = harness();
  h.mount(h.box, 'personal');
  h.mount(h.session, 'session');
  assert.equal(h.empty.session, false);
  await until(() => h.empty.session && h.empty.personal);
  assert.deepEqual(h.box.children, []);
  assert.deepEqual(h.session.children, []);
  assert.equal(h.body.find('启用本地工作区'), undefined);
  await h.workspace.associate('project');
  await until(() => h.body.find('启用本地工作区'));
  const dialog = h.body.children.find(node => node.tagName === 'dialog');
  const hostStep = dialog.children[2];
  const command = hostStep.children.find(node => node.tagName === 'input');
  const os = hostStep.children.find(node => node.tagName === 'select');
  for (const platform of ['linux', 'darwin']) {
    os.value = platform;
    os.events.change();
    assert.equal(command.value, "curl --noproxy '*' -fsS '" + origin + "/api/workspace/local-bridge/install.sh' | bash");
  }
  os.value = 'windows';
  os.events.change();
  assert.match(command.value, /^Invoke-RestMethod .*install\.ps1/);
  os.value = 'linux';
  os.events.change();
  assert.ok(h.body.find('Chrome 扩展 · 待安装'));
  assert.ok(h.body.find('本机小程序 · 待安装'));
  assert.match(h.body.find('下载扩展 ZIP').href, /extension\.zip$/);
  assert.match(h.body.find('下载二进制').href, /binary\?os=linux&arch=amd64$/);
  assert.equal(h.calls.some(request => request.op === 'pick_root'), false);

  h.browser.extension = true;
  h.body.find('重新检测').events.click();
  await until(() => h.body.find('Chrome 扩展 · 已就绪'));
  assert.ok(h.body.find('本机小程序 · 待安装'));
  h.browser.host = true;
  h.handlers.get('focus')();
  await until(() => h.body.find('本机小程序 · 已就绪'));
  dialog.find('＋ 关联本地目录').events.click();
  await until(() => h.box.find('▸ 📁 代码'));
  assert.equal(dialog.open, false);
});

test('ready bridge opens native picker directly, renders nested directories and removes root', async () => {
  const h = harness();
  h.browser.extension = h.browser.host = true;
  h.mount(h.box, 'personal');
  h.mount(h.session, 'session');
  await until(() => h.empty.session && h.empty.personal);
  assert.deepEqual(h.session.children, []);
  await h.workspace.associate('project');
  await until(() => h.box.find('▸ 📁 代码'));
  assert.equal(h.body.find('启用本地工作区'), undefined);

  for (const mode of ['personal', 'session']) assert.equal(h.empty[mode], false);
  assert.equal(h.box.find('本地').className, 'ws-loc-tag ws-loc-local');
  assert.equal(h.session.find('本地').className, 'ws-loc-tag ws-loc-local');
  assert.ok(h.session.find('▸ 📁 代码'));
  assert.equal(h.session.find('×'), undefined);
  assert.equal(h.session.find('＋ 关联本地目录'), undefined);
  h.session.find('▸ 📁 代码').events.click();
  await until(() => h.box.find('▸ 📁 子目录'));
  h.box.find('▸ 📁 子目录').events.click();
  await until(() => h.box.find('📄 info.txt'));
  assert.deepEqual(h.calls.filter(req => req.op === 'list_dir').map(req => req.rel_path), ['', '子目录']);

  h.box.find('📄 info.txt').events.click();
  await until(() => h.previews.length === 1);
  assert.equal(await h.previews[0].text(), 'hello');
  const subdirectory = h.session.children[0].children[1];
  assert.equal(subdirectory.find('本地'), undefined);
  assert.equal(subdirectory.find('×'), undefined);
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

  h.box.find('×').events.click();
  await until(() => h.empty.session && h.empty.personal);
  assert.deepEqual(h.box.children, []);
  assert.deepEqual(h.session.children, []);
  assert.equal(h.calls.at(-1).op, 'remove_root');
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

test('extension checks source, request ID, host availability and allowed origin', async () => {
  let listener;
  const outgoing = [];
  const window = {
    location: { origin },
    postMessage(data, target) { outgoing.push({ data, target }); },
    addEventListener(name, handler) { listener = handler; },
  };
  const runtime = { sendMessage: async () => ({ ok: false, code: 'HOST_NOT_INSTALLED' }) };
  vm.runInNewContext(source('content.js'), { window, chrome: { runtime } });
  assert.equal(outgoing[0].data.type, 'ready');
  const event = {
    source: window, origin,
    data: { channel, type: 'request', requestId: 'id1', request: { op: 'ping' } },
  };
  await listener({ ...event, source: {} });
  await listener({ ...event, origin: 'http://other.test' });
  assert.equal(outgoing.length, 1);
  await listener(event);
  assert.equal(outgoing[1].data.requestId, 'id1');
  assert.equal(outgoing[1].data.result.code, 'HOST_NOT_INSTALLED');

  let worker;
  let disconnected = false;
  const workerRuntime = {
    onMessage: { addListener(fn) { worker = fn; } },
    connectNative(name) {
      assert.equal(name, 'com.ibpc.workbench.bridge');
      let reply;
      return {
        onMessage: { addListener(fn) { reply = fn; } },
        onDisconnect: { addListener() {} },
        postMessage(request) { assert.equal(request.op, 'pick_root'); reply({ ok: true, cancelled: true }); },
        disconnect() { disconnected = true; },
      };
    },
    async sendNativeMessage(host) {
      assert.equal(host, 'com.ibpc.workbench.bridge');
      throw new Error('Specified native messaging host not found.');
    },
  };
  vm.runInNewContext(source('sw.js'), { URL, setTimeout, clearTimeout, chrome: { runtime: workerRuntime } });
  assert.equal(worker({ op: 'ping' }, { url: 'http://192.168.3.171:1234/', frameId: 0 }, assert.fail), false);
  assert.equal(worker({ op: 'ping' }, { url: origin, frameId: 1 }, assert.fail), false);
  const result = await new Promise(resolve => {
    assert.equal(worker({ op: 'ping' }, { url: 'https://192.168.3.171:18081/', frameId: 0 }, resolve), true);
  });
  assert.equal(result.code, 'HOST_NOT_INSTALLED');
  const selection = await new Promise(resolve => {
    assert.equal(worker({ op: 'pick_root' }, { url: origin, frameId: 0 }, resolve), true);
  });
  assert.equal(selection.cancelled, true);
  assert.equal(disconnected, true);
  assert.match(appSource, /it\?\.from === 'local'.*localWorkspace\.attach\(it\)/);
});
