// Round 3 mock additions: dispatch title boundaries, API error, read-only list.
// One loopback browser context. Does not call :18080 or :18081.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');

const webRoot = path.resolve(__dirname, '../../web');
const outDir = process.env.ROUND3_DIR || '/opt/cursor/artifacts/round3';
const shotDir = path.join(outDir, 'screenshots');
const logDir = path.join(outDir, 'logs');
fs.mkdirSync(shotDir, { recursive: true });
fs.mkdirSync(logDir, { recursive: true });
fs.writeFileSync(path.join(logDir, 'round3-mock.jsonl'), '');

const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAACklEQVR4nGMAAQAABQABDQottAAAAABJRU5ErkJggg==', 'base64');
const NOW = new Date().toISOString();
const mime = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.png': 'image/png', '.svg': 'image/svg+xml', '.json': 'application/json', '.webmanifest': 'application/manifest+json' };

const db = {
  role: 'admin',
  allow: new Set(),
  writes: [],
  violations: [],
  dispatchMode: 'ok',
  base: '',
};

const lists = [
  { id: 'dev', kind: 'development', name: '开发清单', title_field: '任务标题', assignee_field: '负责人', editable: true, allow_dispatch: true, order: 1, app_token: 'bascnTEST', table_id: 'tblDev' },
  { id: 'list_readonly', kind: 'custom', name: '只读清单', title_field: '标题', editable: false, allow_dispatch: false, order: 2, app_token: 'bascnTEST', table_id: 'tblRo' },
];
const listData = {
  dev: {
    fields: [
      { name: '任务标题', type: 1 },
      { name: '备注', type: 1 },
      { name: '公式序号', type: 20, read_only: true },
    ],
    records: [{ record_id: 'dev_1', fields: { 任务标题: '首页权限', 备注: 'ONLYFIELD99', 公式序号: 'DEV-001' } }],
  },
  list_readonly: {
    fields: [
      { name: '标题', type: 1 },
      { name: '备注', type: 1, read_only: true },
    ],
    records: [{ record_id: 'ro_1', fields: { 标题: '只读规格项', 备注: '不可直接改写' } }],
  },
};

function listPayload(id) {
  const def = lists.find(item => item.id === id);
  const data = listData[id] || { fields: [], records: [] };
  return { list: def, fields: data.fields, records: data.records, last_synced_at: new Date().toISOString(), last_error: '', syncing: false };
}

function startServer() {
  const server = http.createServer((req, res) => {
    const urlPath = decodeURIComponent((req.url || '/').split('?')[0]);
    const rel = urlPath === '/' ? '/index.html' : (urlPath === '/login' ? '/login.html' : urlPath);
    const target = path.resolve(webRoot, '.' + rel);
    if (!target.startsWith(webRoot + path.sep) || !fs.existsSync(target) || fs.statSync(target).isDirectory()) {
      res.writeHead(404); res.end('Not Found'); return;
    }
    res.writeHead(200, { 'Content-Type': mime[path.extname(target)] || 'application/octet-stream' });
    fs.createReadStream(target).pipe(res);
  });
  return new Promise(resolve => server.listen(0, '127.0.0.1', () => resolve(server)));
}

function fulfillJson(route, status, body) {
  return route.fulfill({ status, contentType: 'application/json; charset=utf-8', body: JSON.stringify(body) });
}

function installRoute(page) {
  return page.route('**/*', async route => {
    const req = route.request();
    const url = new URL(req.url());
    const method = req.method().toUpperCase();
    if (url.hostname !== '127.0.0.1') {
      if (method === 'GET' && url.hostname.endsWith('feishucdn.com')) {
        return route.fulfill({ status: 200, contentType: 'image/png', body: png });
      }
      db.violations.push({ type: 'external', method, url: req.url() });
      return route.abort('blockedbyclient');
    }
    if (!url.pathname.startsWith('/api/')) return route.continue();
    const write = !['GET', 'HEAD', 'OPTIONS'].includes(method);
    if (write) {
      db.writes.push({ method, path: url.pathname + url.search, body: req.postData() || '' });
      const ok = [...db.allow].some(rule => (rule instanceof RegExp ? rule.test(url.pathname) : url.pathname === rule));
      if (!ok) {
        db.violations.push({ type: 'write', method, path: url.pathname });
        return fulfillJson(route, 403, { code: 403, msg: 'test blocked unregistered write' });
      }
    }
    const p = url.pathname;
    if (p === '/api/auth/me') return fulfillJson(route, 200, { code: 0, data: { open_id: 'ou_admin', name: '测试开发', role: 'admin' } });
    if (p === '/api/projects') return fulfillJson(route, 200, { code: 0, data: [{ id: 'default', name: '百胜 iBPC', description: '默认', can_manage: true, global_links: [] }] });
    if (p === '/api/config') return fulfillJson(route, 200, { code: 0, data: { server: { mock: true }, developer: { developer_name: '测试开发' }, bitable: { enabled: true }, feishu: {} } });
    if (p === '/api/lists') return fulfillJson(route, 200, { code: 0, data: { lists } });
    const dataMatch = p.match(/^\/api\/lists\/([^/]+)\/data$/);
    if (dataMatch) return fulfillJson(route, 200, { code: 0, data: listPayload(decodeURIComponent(dataMatch[1])) });
    if (p === '/api/list-items') return fulfillJson(route, 200, { code: 0, data: { items: [] } });
    if (p === '/api/conversations') return fulfillJson(route, 200, { code: 0, data: [] });
    if (p === '/api/conversation-pins' || p === '/api/conversations/pins') return fulfillJson(route, 200, { code: 0, data: { pins: [] } });
    if (p === '/api/feishu/auth/status') return fulfillJson(route, 200, { code: 0, data: { is_authorized: true, need_reauth: false, user_name: '测试开发' } });
    if (p === '/api/user-avatars') return fulfillJson(route, 200, { code: 0, data: {} });
    if (p === '/api/bitable/fields') return fulfillJson(route, 200, { code: 0, data: { fields: [] } });
    if (p === '/api/bitable/status-options') return fulfillJson(route, 200, { code: 0, data: { field: '开发状态', options: ['待开发'] } });
    if (p === '/api/dev-doc') return fulfillJson(route, 200, { code: 0, data: { exists: false } });
    if (p === '/api/my/prompts') return fulfillJson(route, 200, { code: 0, data: { menus: [], skills: [] } });
    if (p === '/api/my/skills') return fulfillJson(route, 200, { code: 0, data: { skills: [] } });
    if (p === '/api/media-proxy') return route.fulfill({ status: 200, contentType: 'image/png', body: png });
    if (p === '/api/tasks-dispatch' && method === 'POST') {
      if (db.dispatchMode === 'error') return fulfillJson(route, 200, { code: 1, msg: '模拟创建失败' });
      const body = req.postDataJSON();
      return fulfillJson(route, 200, { code: 0, data: { conversation: { id: 'conv_new_' + (body.conversation_title || '').length, title: body.conversation_title, source_items: [] } } });
    }
    if (p === '/api/lists/dev/sync' && method === 'POST') return fulfillJson(route, 200, { code: 0, data: listPayload('dev') });
    const save = p.match(/^\/api\/lists\/dev\/records\/([^/]+)$/);
    if (save && method === 'POST') {
      const body = req.postDataJSON();
      const rec = listData.dev.records.find(item => item.record_id === decodeURIComponent(save[1]));
      if (rec && body.fields) Object.assign(rec.fields, body.fields);
      return fulfillJson(route, 200, { code: 0, data: { record: rec }, msg: '已保存并同步飞书' });
    }
    if (write) return fulfillJson(route, 200, { code: 0, data: {} });
    return fulfillJson(route, 200, { code: 0, data: {} });
  });
}

async function boot(page) {
  await page.goto(db.base, { waitUntil: 'domcontentloaded' });
  await page.waitForFunction(() => document.body.classList.contains('is-admin'));
}

async function openDispatch(page) {
  await page.locator('.nav-item[data-view="conversations"]').click();
  await page.click('#btnNewConvThread');
  await page.locator('#dispatchModal').waitFor({ state: 'visible' });
  await page.evaluate(() => document.getElementById('toastContainer')?.replaceChildren());
}

async function closeDispatch(page) {
  await page.evaluate(() => {
    const modal = document.getElementById('dispatchModal');
    if (modal) modal.style.display = 'none';
    document.getElementById('toastContainer')?.replaceChildren();
  });
}

function arm(page) {
  const bucket = { pageerror: [], console: [] };
  const onPage = err => bucket.pageerror.push(String(err.message || err));
  const onConsole = msg => { if (msg.type() === 'error') bucket.console.push(msg.text()); };
  page.on('pageerror', onPage);
  page.on('console', onConsole);
  return () => {
    page.off('pageerror', onPage);
    page.off('console', onConsole);
    return bucket;
  };
}

async function runCase(page, spec, fn) {
  const stop = arm(page);
  const violAt = db.violations.length;
  const writeAt = db.writes.length;
  db.allow = new Set(spec.allow || []);
  let status = 'pass';
  let actual = '';
  let classification = spec.classification || '';
  try {
    actual = await Promise.race([
      fn(page),
      new Promise((_, reject) => setTimeout(() => reject(new Error('用例超时 40s')), 40000)),
    ]);
  } catch (err) {
    status = 'fail';
    actual = err.actual || err.message;
    classification = err.classification || classification || '断言失败';
    await page.screenshot({ path: path.join(shotDir, spec.id + '-fail.png') }).catch(() => {});
  }
  const errs = stop();
  const violations = db.violations.slice(violAt);
  if ((errs.pageerror.length || errs.console.length || violations.length) && status === 'pass') {
    status = 'fail';
    actual += ` | console=${errs.console.length} pageerror=${errs.pageerror.length} violations=${violations.length}`;
  }
  if (status === 'pass') await page.screenshot({ path: path.join(shotDir, spec.id + '.png') }).catch(() => {});
  await closeDispatch(page);
  const row = {
    case_id: spec.id,
    name: spec.name,
    status,
    expected: spec.expected,
    actual,
    classification,
    writes: db.writes.slice(writeAt).map(item => item.method + ' ' + item.path),
    console_error: errs.console,
    pageerror: errs.pageerror,
    violations,
  };
  fs.appendFileSync(path.join(logDir, 'round3-mock.jsonl'), JSON.stringify(row) + '\n');
  console.log(JSON.stringify({ id: spec.id, status, actual: String(actual).slice(0, 300) }));
  return row;
}

async function attemptTitle(page, raw, opts = {}) {
  await openDispatch(page);
  await page.locator('#dispAttachProfile').uncheck();
  if (opts.fillJs) await page.locator('#dispConvTitle').evaluate((el, value) => { el.value = value; el.dispatchEvent(new Event('input', { bubbles: true })); }, raw);
  else if (raw) await page.fill('#dispConvTitle', raw);
  else await page.fill('#dispConvTitle', '');
  const value = await page.inputValue('#dispConvTitle');
  const before = db.writes.filter(item => item.path === '/api/tasks-dispatch').length;
  if (!opts.noSubmit) {
    await page.click('#btnConfirmDispatch');
    await page.waitForTimeout(350);
  }

  const posted = db.writes.filter(item => item.path === '/api/tasks-dispatch').slice(before);
  const toasts = await page.locator('.toast-msg').allTextContents();
  const modalOpen = await page.locator('#dispatchModal').isVisible();
  return { value, length: [...value].length, posted, toasts, modalOpen };
}

async function main() {
  const server = await startServer();
  db.base = `http://127.0.0.1:${server.address().port}`;
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_PATH || '/usr/local/bin/google-chrome',
    args: ['--no-sandbox', '--disable-dev-shm-usage', '--disable-gpu', '--use-gl=swiftshader'],
  });
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const page = await context.newPage();
  page.setDefaultTimeout(8000);
  await installRoute(page);
  await boot(page);
  const results = [];

  results.push(await runCase(page, {
    id: 'L2-SUP-DISP-0',
    name: '空主题不提交',
    expected: '0 字不发 POST，提示请输入会话主题，弹窗仍开着。',
  }, async () => {
    const got = await attemptTitle(page, '');
    assert.equal(got.posted.length, 0);
    assert.ok(got.toasts.some(text => text.includes('请输入会话主题')));
    assert.equal(got.modalOpen, true);
    return `长度=${got.length}，未提交`;
  }));

  results.push(await runCase(page, {
    id: 'L2-SUP-DISP-20',
    name: '20 字主题可以提交',
    allow: ['/api/tasks-dispatch'],
    expected: '20 字且取消附带开关时 POST 成功，conversation_title 等于输入，attach_dev_profile 为 false。',
  }, async () => {
    db.dispatchMode = 'ok';
    const title = '测'.repeat(20);
    const got = await attemptTitle(page, title);
    assert.equal(got.posted.length, 1, got.toasts.join('|'));
    const body = JSON.parse(got.posted[0].body);
    assert.equal(body.conversation_title, title);
    assert.equal(body.attach_dev_profile, false);
    return '20 字已提交且未附带私密文档';
  }));

  for (const [id, count] of [['L2-SUP-DISP-21', 21], ['L2-SUP-DISP-40', 40], ['L2-SUP-DISP-80', 80]]) {
    results.push(await runCase(page, {
      id,
      name: `${count} 字主题应按 80 字上限提交`,
      allow: ['/api/tasks-dispatch'],
      expected: `输入框上限是 80，${count} 字应提交。若被「不能超过 80 个字」拦住且没有 POST，则是产品缺陷。`,
    }, async () => {
      db.dispatchMode = 'ok';
      const title = '测'.repeat(count);
      const got = await attemptTitle(page, title);
      if (got.posted.length === 0 && got.toasts.some(text => text.includes('不能超过 80'))) {
        const err = new Error(`${count} 字被拦住，提示不能超过 80，实际长度=${got.length}，POST=0`);
        err.classification = '产品缺陷 DEF-R2-01';
        throw err;
      }
      assert.equal(got.posted.length, 1, JSON.stringify(got.toasts));
      return `${count} 字已提交`;
    }));
  }

  results.push(await runCase(page, {
    id: 'L2-SUP-DISP-81',
    name: '81 字不能进入输入框',
    expected: 'maxlength=80，尝试输入 81 字后输入框值长度为 80，第 81 字不会进入提交值。',
  }, async () => {
    const got = await attemptTitle(page, '测'.repeat(81), { noSubmit: true });
    assert.equal(got.length, 80, '输入框接受了超过 80 的值，实际 ' + got.length);
    return `控件把 81 字截成 ${got.length} 字；是否提交由 80 字用例单独判定，本条只看 maxlength`;
  }));

  results.push(await runCase(page, {
    id: 'L2-SUP-DISP-API-ERROR',
    name: '派发接口返回业务错误',
    allow: ['/api/tasks-dispatch'],
    expected: '20 字会发出一次 POST。服务端 code!=0 时提示发起失败，弹窗保持打开，不出现成功会话。',
  }, async () => {
    db.dispatchMode = 'error';
    const got = await attemptTitle(page, '测'.repeat(20));
    assert.equal(got.posted.length, 1);
    assert.ok(got.toasts.some(text => text.includes('发起失败') && text.includes('模拟创建失败')), got.toasts.join('|'));
    assert.equal(got.modalOpen, true);
    const created = await page.locator('[data-conv-id="conv_new_20"]').count();
    assert.equal(created, 0);
    db.dispatchMode = 'ok';
    return '错误响应已展示，弹窗未关，没有成功会话';
  }));

  results.push(await runCase(page, {
    id: 'L2-SUP-READONLY-LIST',
    name: '只读清单不能编辑',
    expected: 'editable=false 的清单没有新建按钮，也没有行内编辑按钮；只读备注不会出现在可提交字段里。',
  }, async () => {
    await page.getByRole('button', { name: '只读清单', exact: true }).click();
    await page.waitForFunction(() => {
      const body = document.getElementById('glBody')?.innerText || '';
      return document.getElementById('glTitle')?.textContent === '只读清单' && body.includes('不可直接改写') && !body.includes('正在加载');
    });
    const createHidden = await page.locator('#glBtnCreate').isHidden();
    const edits = await page.locator('[data-gl-edit]').count();
    const text = await page.locator('#glBody').innerText();
    assert.equal(createHidden, true);
    assert.equal(edits, 0);
    assert.match(text, /不可直接改写/);
    return '新建按钮隐藏，编辑按钮 0 个，只读备注只展示';
  }));

  results.push(await runCase(page, {
    id: 'L2-UI-DRAWER-FORMULA',
    name: '公式列不进入保存（第3轮复测）',
    allow: ['/api/lists/dev/records/dev_1', '/api/lists/dev/sync'],
    expected: '开发清单编辑不含公式序号，保存体只有被修改的备注。',
  }, async () => {
    await page.getByRole('button', { name: '开发清单', exact: true }).click();
    await page.locator('[data-gl-edit="dev_1"]').click();
    const fields = await page.locator('#glEditBody [data-gledit-name]').evaluateAll(nodes => nodes.map(node => node.getAttribute('data-gledit-name')));
    assert.ok(!fields.includes('公式序号'), fields.join(','));
    await page.fill('#glEditBody [data-gledit-name="备注"]', '第三轮备注');
    const before = db.writes.length;
    await page.click('#glEditSave');
    await page.waitForFunction(() => document.getElementById('glEditDrawer')?.getAttribute('aria-hidden') === 'true');
    const write = db.writes.slice(before).find(item => item.path.includes('/records/dev_1'));
    const body = JSON.parse(write.body);
    assert.deepEqual(body.fields, { 备注: '第三轮备注' });
    return '复测保存字段=' + JSON.stringify(body.fields);
  }));

  const bad = results.filter(item => item.status !== 'pass');
  fs.writeFileSync(path.join(logDir, 'round3-mock.json'), JSON.stringify({
    productSha: 'df41f5aefc331f6d58fdae6baefa06e460f522a3',
    results,
  }, null, 2));
  await browser.close();
  server.close();
  console.log('DONE bad=' + (bad.map(item => item.case_id).join(',') || 'none'));
  if (bad.length) process.exitCode = 2;
}

main().catch(err => { console.error(err); process.exit(1); });
