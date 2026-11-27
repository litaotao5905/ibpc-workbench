'use strict';

const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const app = readFileSync(join(__dirname, '../web/app.js'), 'utf8');
const pickerCode = app.slice(app.indexOf('function closeWsPicker()'), app.indexOf('async function wsLinksChanged('));
const sharedURL = 'https://external.feishu.cn/drive/folder/fldShared01';
const folder = {
  source: 'drive', kind: 'folder', token: 'fldShared01', obj_type: 'folder',
  name: '共享目录', url: sharedURL, expandable: true,
};
const { expandable, ...savedLink } = folder;
savedLink.space_id = '';

function setup(scope, resolve) {
  const calls = [];
  const refresh = [];
  const picker = { scope, projectId: 'p1', src: 'drive', saving: false };
  const document = { getElementById: id => id === 'wsPicker' ? box : null };
  const box = {
    set innerHTML(html) {
      this.html = html;
      const input = {
        value: /data-ws-link-url[\s\S]*? value="([^"]*)"/.exec(html)[1],
        focus() { document.activeElement = this; },
        setSelectionRange(start, end, direction) {
          Object.assign(this, { selectionStart: start, selectionEnd: end, selectionDirection: direction });
        },
      };
      this.form = { elements: { url: input }, querySelector: () => null };
    },
    querySelector(selector) {
      if (selector === '[data-ws-link-form]') return this.form;
      if (selector === '[data-ws-link-url]') return this.form?.elements.url;
      return null;
    },
  };
  const ctx = vm.createContext({
    WS: { picker, kids: {}, nodes: {} }, document,
    wsNodeKey: () => 'root',
    escapeHTML: value => value.replaceAll('&', '&amp;').replaceAll('"', '&quot;').replaceAll('<', '&lt;'),
    showToast() {},
    async loadProjects() { refresh.push('projects'); },
    async wsLinksChanged(scope, projectId) { refresh.push([scope, projectId]); },
    async apiFetch(url, opts) {
      calls.push({ url, method: opts.method, projectId: opts.projectId, body: JSON.parse(opts.body) });
      if (url === '/api/workspace/resolve' && resolve) return resolve();
      return { json: { code: 0, data: folder } };
    },
  });
  vm.runInContext(pickerCode, ctx);
  ctx.renderWsPicker();
  return {
    box, calls, refresh, ctx, picker, document,
    input() { return box.form.elements.url; },
    type(value) {
      const input = this.input();
      input.value = value;
      input.oninput();
    },
    submit() {
      let prevented = false;
      const promise = box.form.onsubmit({ preventDefault() { prevented = true; } });
      assert.equal(prevented, true);
      return promise;
    },
  };
}

for (const [scope, endpoint, target, refresh, staysOpen] of [
  ['conv:c1', '/api/workspace/links', { scope: 'conv:c1' }, [['conv:c1', 'p1']], false],
  ['project:p1', '/api/projects/global-links', { project_id: 'p1' }, ['projects'], false],
  ['pc-project:p1', '/api/workspace/links', { scope: 'project' }, [['project', 'p1']], true],
]) {
  test(`workspace picker resolves and associates in ${scope}`, async () => {
    const ui = setup(scope);
    assert.match(ui.box.html, /粘贴飞书云盘 \/ 外部文件夹 \/ 知识库链接/);
    assert.match(ui.box.html, /<button type="submit"[^>]*>关联/);
    ui.type(' ' + sharedURL + ' ');
    await ui.submit();
    assert.deepEqual(ui.calls, [
      { url: '/api/workspace/resolve', method: 'POST', projectId: 'p1', body: { url: sharedURL } },
      { url: endpoint, method: 'POST', projectId: 'p1', body: { ...target, link: savedLink } },
    ]);
    assert.deepEqual(ui.refresh, refresh);
    assert.equal(Boolean(ui.ctx.WS.picker), staysOpen);
    if (staysOpen) assert.equal(ui.input().value, '');
  });
}

test('workspace picker retains the draft, focus and inline access errors', async () => {
  let finish;
  const ui = setup('conv:c1', () => new Promise(resolve => { finish = resolve; }));
  ui.type(sharedURL);
  ui.input().setSelectionRange(4, 7, 'forward');
  ui.input().focus();
  ui.picker.src = 'wiki';
  ui.ctx.renderWsPicker();
  assert.equal(ui.input().value, sharedURL);
  assert.equal(ui.document.activeElement, ui.input());
  assert.equal(ui.input().selectionStart, 4);
  assert.equal(ui.input().selectionEnd, 7);

  const pending = ui.submit();
  assert.match(ui.box.html, /正在解析并关联/);
  assert.match(ui.box.html, /type="submit"[^>]* disabled/);
  await ui.submit();
  finish({ json: { code: 1, msg: '外部共享文件夹无权访问' } });
  await pending;
  assert.equal(ui.calls.length, 1);
  assert.match(ui.box.html, /外部共享文件夹无权访问/);
  assert.equal(ui.input().value, sharedURL);
  assert.equal(ui.ctx.WS.picker, ui.picker);
});
