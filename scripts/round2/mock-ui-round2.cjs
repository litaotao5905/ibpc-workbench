// Round 2 isolated mock UI run. One browser context, loopback static server,
// unregistered writes and non-loopback requests are blocked. Does not touch :18080/:18081.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');

const webRoot = path.resolve(__dirname, '../../web');
const outDir = process.env.ROUND2_DIR || '/opt/cursor/artifacts/round2';
const shotDir = path.join(outDir, 'screenshots');
const logDir = path.join(outDir, 'logs');
fs.mkdirSync(shotDir, { recursive: true });
fs.mkdirSync(logDir, { recursive: true });

const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAACklEQVR4nGMAAQAABQABDQottAAAAABJRU5ErkJggg==', 'base64');
const FEISHU_IMG = 'https://open.feishu.cn/open-apis/drive/v1/medias/testimage/download';
const LEAK = 'LEAK_APP_SECRET';
const NOW = new Date().toISOString();

const mime = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.png': 'image/png',
  '.svg': 'image/svg+xml',
  '.json': 'application/json',
  '.webmanifest': 'application/manifest+json',
};

function freshData() {
  const devRecords = [
    { record_id: 'dev_code', fields: { 任务标题: '首页权限', 模块: '权限', 负责人: '测试开发', 开发状态: '开发中', 公式序号: 'DEV-001', 备注: '动态列甲' } },
    { record_id: 'dev_title', fields: { 任务标题: '会话标题优化', 模块: '聊天', 负责人: '别人', 开发状态: '待开发', 公式序号: 'DEV-002', 备注: '无' } },
    { record_id: 'dev_mod', fields: { 任务标题: '其他事项', 模块: '搜索模块词', 负责人: '别人', 开发状态: '待开发', 公式序号: 'DEV-003', 备注: '无' } },
    { record_id: 'dev_asg', fields: { 任务标题: '无关标题', 模块: '其他', 负责人: '责任人张三', 开发状态: '待开发', 公式序号: 'DEV-004', 备注: '无' } },
    { record_id: 'dev_field', fields: { 任务标题: '普通标题', 模块: '普通', 负责人: '别人', 开发状态: '待开发', 公式序号: 'DEV-005', 备注: 'ONLYFIELD99' } },
  ];
  const regRecords = Array.from({ length: 50 }, (_, i) => ({
    record_id: 'rec' + i,
    fields: { 问题描述: '已有记录' + i, 处理意见: '', 优先级: 'P2' },
    images: i === 0 ? { 附件: [{ name: 'image.png', url: FEISHU_IMG }] } : {},
  }));
  return {
    role: 'admin',
    projects: [
      { id: 'default', name: '百胜 iBPC', description: '默认项目描述', can_manage: true, global_links: [], repo_url: '', server_host: '' },
      { id: 'second', name: '第二项目', description: '第二项目描述', can_manage: true, global_links: [], repo_url: '', server_host: '' },
    ],
    lists: [
      { id: 'dev', kind: 'development', name: '开发清单', title_field: '任务标题', assignee_field: '负责人', editable: true, allow_dispatch: true, order: 1, app_token: 'bascnTEST', table_id: 'tblDev' },
      { id: 'list_changelog', kind: 'custom', name: '原型Changelog', title_field: '名称', editable: true, allow_dispatch: true, order: 2, app_token: 'bascnTEST', table_id: 'tblCl' },
      { id: 'regression', kind: 'custom', name: '回归问题清单', title_field: '问题描述', editable: true, allow_dispatch: true, order: 3, app_token: 'bascnTEST', table_id: 'tblReg' },
    ],
    listData: {
      dev: {
        fields: [
          { name: '任务标题', type: 1 },
          { name: '模块', type: 1 },
          { name: '负责人', type: 1 },
          { name: '开发状态', type: 3, options: ['待开发', '开发中', '已完成'] },
          { name: '公式序号', type: 20, read_only: true },
          { name: '备注', type: 1 },
        ],
        records: devRecords,
      },
      list_changelog: {
        fields: [
          { name: '名称', type: 1 },
          { name: '说明', type: 1 },
          { name: '状态', type: 3, options: ['待处理', '已完成'] },
        ],
        records: [
          { record_id: 'cl_1', fields: { 名称: '交互规范 V2', 说明: 'UNIQUECOL77', 状态: '待处理' } },
          { record_id: 'cl_2', fields: { 名称: '视觉验收单', 说明: '等待确认', 状态: '已完成' } },
        ],
      },
      regression: {
        fields: [
          { name: '问题描述', type: 1 },
          { name: '处理意见', type: 1 },
          { name: '优先级', type: 3, options: ['P1', 'P2'] },
          { name: '附件', type: 17 },
        ],
        records: regRecords,
      },
    },
    conversations: [
      {
        id: 'conv_bound',
        title: '开发项关联会话：验证来源跳转',
        feishu_chat_id: 'oc_mock',
        feishu_root_msg_id: 'om_1',
        message_count: 1,
        source_items: [{ list_id: 'list_changelog', record_id: 'cl_1', title: '交互规范 V2' }],
        updated_at: NOW,
      },
      {
        id: 'conv_xss',
        title: 'XSS 验收会话',
        feishu_chat_id: 'oc_mock',
        feishu_root_msg_id: 'om_2',
        message_count: 1,
        source_items: [],
        updated_at: NOW,
      },
      {
        id: 'conv_sum',
        title: '总结验收',
        feishu_chat_id: 'oc_mock',
        feishu_root_msg_id: 'om_3',
        message_count: 1,
        source_items: [{ list_id: 'regression', record_id: 'rec1', title: '已有记录1' }],
        updated_at: NOW,
      },
    ],
    messages: {
      conv_bound: [{ id: 'm_bound', sender_name: '测试开发', sender_type: 'user', content: '来源跳转消息', created_at: NOW }],
      conv_xss: [{
        id: 'm_xss',
        sender_name: '呆呆鸟',
        sender_type: 'bot',
        content: [
          '<script>alert(1)</script>',
          '<img src=x onerror=alert(1)>',
          '[点我](javascript:alert(1))',
          '![图](javascript:alert(1))',
          '换行<br>之后',
          '[安全链接](https://example.invalid/doc)',
        ].join('\n\n'),
        created_at: NOW,
      }],
      conv_sum: [{ id: 'm_sum', sender_name: '测试开发', sender_type: 'user', content: '请总结', created_at: NOW }],
    },
    files: {
      conv_xss: [{
        kind: 'file',
        name: 'note.html',
        type: 'html',
        url: '/api/conversations/conv_xss/files/note.html',
        sender_name: '测试开发',
        sender_type: 'user',
        created_at: NOW,
        message_id: 'm_xss',
        occurrences: 1,
      }],
    },
    prompts: [{
      menu_id: 'dev',
      name: '开发清单',
      kind: 'development',
      my_template: '',
      admin_template: '',
      field_vars: ['任务标题'],
      system_vars: ['开发者姓名'],
      skill_ids: [],
    }],
    devDoc: { exists: true, url: 'https://example.invalid/docx/dox_mock', created_at: NOW, from_history: false },
    summaryCalls: 0,
    mockedAssets: [],
    assistCalls: 0,
    allow: new Set(),
    writes: [],
    violations: [],
    seen: [],
  };
}

const db = freshData();

function listPayload(id) {
  const def = db.lists.find(l => l.id === id);
  const data = db.listData[id] || { fields: [], records: [] };
  return { list: def, fields: data.fields, records: data.records, last_synced_at: new Date().toISOString(), last_error: '', syncing: false };
}

function configFor(role) {
  const developer = { developer_name: '测试开发', server: { host: '10.0.0.8', port: 22 }, git: { branch: 'main' }, parent_field: '父记录 6' };
  if (role === 'member') {
    return {
      server: { mock: true },
      developer,
      bitable: { enabled: true, table_id: 'tblDev', field_mapping: { status: '开发状态' } },
      feishu: { group_name: '模拟群', bot_name: '呆呆鸟', app_secret: LEAK, app_id: 'cli_should_not_render' },
    };
  }
  return {
    server: { mock: true, addr: '127.0.0.1:18154', data_dir: '/tmp/not-a-secret' },
    developer,
    bitable: { enabled: true, app_token: 'bascnTEST', table_id: 'tblDev', field_mapping: { status: '开发状态' } },
    feishu: { app_id: 'cli_mock', app_secret: LEAK, group_chat_id: 'oc_mock', oauth_redirect_uri: 'http://127.0.0.1:18154/api/feishu/oauth/callback', group_name: '模拟群', bot_name: '呆呆鸟' },
  };
}

function userFor(role) {
  if (role === 'member') return { open_id: 'ou_member', name: '测试开发', role: 'member' };
  return { open_id: 'ou_admin', name: '测试开发', role: 'admin' };
}

function projectsFor(role) {
  return db.projects.map(p => ({ ...p, can_manage: role === 'admin' }));
}

function startServer() {
  const server = http.createServer((req, res) => {
    const urlPath = decodeURIComponent((req.url || '/').split('?')[0]);
    let rel = urlPath === '/' ? '/index.html' : urlPath;
    if (rel === '/login') rel = '/login.html';
    const target = path.resolve(webRoot, '.' + rel);
    if (!target.startsWith(webRoot + path.sep) || !fs.existsSync(target) || fs.statSync(target).isDirectory()) {
      res.writeHead(404); res.end('Not Found'); return;
    }
    res.writeHead(200, { 'Content-Type': mime[path.extname(target)] || 'application/octet-stream' });
    fs.createReadStream(target).pipe(res);
  });
  return new Promise(resolve => server.listen(0, '127.0.0.1', () => resolve(server)));
}

function methodGuess(req) { return req.method().toUpperCase(); }

function json(route, status, body) {
  return route.fulfill({ status, contentType: 'application/json; charset=utf-8', body: JSON.stringify(body) });
}

function installRoute(page) {
  return page.route('**/*', async route => {
    const req = route.request();
    let url;
    try { url = new URL(req.url()); } catch { db.violations.push({ type: 'bad-url', url: req.url() }); return route.abort('blockedbyclient'); }
    if (url.hostname !== '127.0.0.1') {
      if (methodGuess(req) === 'GET' && url.hostname.endsWith('feishucdn.com')) {
        db.mockedAssets.push(req.url());
        return route.fulfill({ status: 200, contentType: 'image/png', body: png });
      }
      db.violations.push({ type: 'external', method: req.method(), url: req.url() });
      return route.abort('blockedbyclient');
    }
    if (!url.pathname.startsWith('/api/')) return route.continue();
    const method = req.method().toUpperCase();
    const p = url.pathname;
    const write = method !== 'GET' && method !== 'HEAD' && method !== 'OPTIONS';
    const project = req.headers()['x-workbench-project'] || '';
    db.seen.push({ method, path: p, project });
    if (write) {
      db.writes.push({ method, path: p + url.search, body: req.postData() || '', project });
      const ok = [...db.allow].some(rule => (rule instanceof RegExp ? rule.test(p) : p === rule || p.startsWith(rule)));
      if (!ok) {
        db.violations.push({ type: 'write', method, path: p });
        return json(route, 403, { code: 403, msg: 'test blocked unregistered write' });
      }
    }
    if (p === '/api/auth/options') {
      return json(route, 200, { code: 0, data: { mock: false, oauth_redirect_uri: 'http://127.0.0.1:18154/api/feishu/oauth/callback', login_url: '/api/auth/login', app_id: 'cli_mock' } });
    }
    if (p === '/api/auth/me') {
      if (db.role === 'anon') return json(route, 401, { code: 40101, msg: '未登录或登录已过期，请使用飞书账号登录', need_login: true });
      return json(route, 200, { code: 0, data: userFor(db.role) });
    }
    if (p === '/api/projects') return json(route, 200, { code: 0, data: projectsFor(db.role) });
    if (p === '/api/config') return json(route, 200, { code: 0, data: configFor(db.role) });
    if (p === '/api/system-config') {
      const data = db.role === 'admin'
        ? { app_id: 'cli_mock', app_secret: '', oauth_redirect_uri: 'http://127.0.0.1:18154/api/feishu/oauth/callback' }
        : { app_id: '', app_secret: '', oauth_redirect_uri: '' };
      return json(route, 200, { code: 0, data });
    }
    if (p === '/api/project-profile') {
      return json(route, 200, { code: 0, data: { developer_name: '测试开发', parent_field: '父记录 6', server: { host: '10.0.0.8', port: 22, username: 'dev' }, repos: [] } });
    }
    if (p === '/api/lists') return json(route, 200, { code: 0, data: { lists: db.lists } });
    const dataMatch = p.match(/^\/api\/lists\/([^/]+)\/data$/);
    if (dataMatch) return json(route, 200, { code: 0, data: listPayload(decodeURIComponent(dataMatch[1])) });
    if (p === '/api/list-items') {
      const items = [];
      for (const list of db.lists) {
        const recs = db.listData[list.id]?.records || [];
        recs.forEach((r, i) => items.push({ list_id: list.id, list_name: list.name, record_id: r.record_id, title: r.fields[list.title_field] || r.record_id, seq: i + 1 }));
      }
      return json(route, 200, { code: 0, data: { items } });
    }
    if (p === '/api/conversations') return json(route, 200, { code: 0, data: db.conversations });
    if (p === '/api/conversation-pins' || p === '/api/conversations/pins') return json(route, 200, { code: 0, data: { pins: [] } });
    const msg = p.match(/^\/api\/conversations\/([^/]+)\/messages$/);
    if (msg) return json(route, 200, { code: 0, data: db.messages[decodeURIComponent(msg[1])] || [] });
    const files = p.match(/^\/api\/conversations\/([^/]+)\/files$/);
    if (files && method === 'GET') return json(route, 200, { code: 0, data: db.files[decodeURIComponent(files[1])] || [] });
    if (p === '/api/conversations/conv_xss/files/note.html') {
      return route.fulfill({ status: 200, contentType: 'text/html; charset=utf-8', body: '<script>alert(1)</script><b>可见文本</b>' });
    }
    if (p === '/api/feishu/auth/status') return json(route, 200, { code: 0, data: { is_authorized: true, need_reauth: false, user_name: '测试开发' } });
    if (p === '/api/user-avatars') return json(route, 200, { code: 0, data: {} });
    if (p === '/api/bitable/fields') return json(route, 200, { code: 0, data: { fields: [] } });
    if (p === '/api/bitable/status-options') return json(route, 200, { code: 0, data: { field: '开发状态', options: ['待开发', '开发中', '已完成'] } });
    if (p === '/api/dev-doc') return json(route, 200, { code: 0, data: db.devDoc });
    if (p === '/api/my/prompts' && method === 'GET') return json(route, 200, { code: 0, data: { menus: db.prompts, skills: [] } });
    if (p === '/api/my/skills' && method === 'GET') return json(route, 200, { code: 0, data: { skills: [] } });
    if (p === '/api/my/prompts' && method === 'PUT') {
      const body = req.postDataJSON();
      const menu = db.prompts.find(m => m.menu_id === body.menu_id);
      if (menu) menu.my_template = body.template || '';
      return json(route, 200, { code: 0, data: { menus: db.prompts } });
    }
    if (p === '/api/config-center/catalog') return json(route, 200, { code: 0, data: { items: [], ai_ready: true } });
    if (p === '/api/config-center/logs' && method === 'GET') {
      return json(route, 200, { code: 0, data: { changes: [{ id: 'log1', created_at: NOW, actor_name: '测试开发', item_name: '测试项', summary: '模拟变更', action: 'update', diff: [{ path: 'name' }] }] } });
    }
    if (p === '/api/media-proxy') return route.fulfill({ status: 200, contentType: 'image/png', body: png });
    if (p === '/api/link-titles' && method === 'POST') return json(route, 200, { code: 0, data: {} });
    if (p === '/api/workspace/browse') {
      return json(route, 200, { code: 0, data: [{ source: 'drive', kind: 'folder', token: 'fld_mock', name: '隔离测试夹', url: '', expandable: false }], updated_at: NOW });
    }
    if (p === '/api/workspace/links') return json(route, 200, { code: 0, data: [] });
    if (p === '/api/feishu/chats') return json(route, 200, { code: 0, data: [] });
    if (p === '/api/project-users') return json(route, 200, { code: 0, data: [] });
    const assist = p.match(/^\/api\/lists\/([^/]+)\/ai-assist$/);
    if (assist && method === 'POST') {
      db.assistCalls += 1;
      const n = db.assistCalls;
      return json(route, 200, { code: 0, data: { fields: { 问题描述: n === 1 ? '截图中的项目名称为空白' : '刷新后项目名称仍为空白', 优先级: 'P1' } } });
    }
    const createRec = p.match(/^\/api\/lists\/([^/]+)\/records$/);
    if (createRec && method === 'POST') {
      const id = decodeURIComponent(createRec[1]);
      const rec = { record_id: 'rec_saved', fields: { 问题描述: '刷新后项目名称仍为空白', 优先级: 'P1' }, images: { 附件: [{ name: 'image.png', url: FEISHU_IMG }] } };
      db.listData[id].records.push(rec);
      return json(route, 200, { code: 0, data: { record: rec }, msg: '已保存并同步飞书' });
    }
    const saveRec = p.match(/^\/api\/lists\/([^/]+)\/records\/([^/]+)$/);
    if (saveRec && method === 'POST') {
      const body = req.postDataJSON();
      const rec = db.listData[decodeURIComponent(saveRec[1])].records.find(r => r.record_id === decodeURIComponent(saveRec[2]));
      if (rec && body.fields) Object.assign(rec.fields, body.fields);
      return json(route, 200, { code: 0, data: { record: rec }, msg: '已保存并同步飞书' });
    }
    const sync = p.match(/^\/api\/lists\/([^/]+)\/sync$/);
    if (sync && method === 'POST') {
      const id = decodeURIComponent(sync[1]);
      if (id === 'regression' && url.searchParams.get('wait') === '1' && !db.listData.regression.records.some(r => r.record_id === 'rec_new')) {
        db.listData.regression.records.push({ record_id: 'rec_new', fields: { 问题描述: '飞书新增验收记录', 处理意见: '', 优先级: 'P1' } });
      }
      return json(route, 200, { code: 0, data: listPayload(id) });
    }
    const summary = p.match(/^\/api\/conversations\/([^/]+)\/summary$/);
    if (summary && method === 'POST') {
      db.summaryCalls += 1;
      const text = db.summaryCalls === 1 ? '原因已定位，修复已验证。' : '修复已验证。';
      return json(route, 200, { code: 0, data: { summary: text } });
    }
    if (p === '/api/tasks-dispatch' && method === 'POST') {
      const body = req.postDataJSON();
      const conv = { id: 'conv_new', title: body.conversation_title, source_items: body.source_items || [], message_count: 0, updated_at: NOW };
      db.conversations.unshift(conv);
      db.messages[conv.id] = [];
      return json(route, 200, { code: 0, data: { conversation: conv } });
    }
    if (p === '/api/projects/global-links' && method === 'POST') {
      const body = req.postDataJSON();
      const project = db.projects.find(item => item.id === body.project_id) || db.projects[0];
      const link = { id: 'gl_mock', name: body.link.name, source: body.link.source, kind: body.link.kind, token: body.link.token };
      project.global_links = [link];
      return json(route, 200, { code: 0, data: { links: project.global_links } });
    }
    if (p === '/api/projects/global-links/remove' && method === 'POST') {
      const body = req.postDataJSON();
      const project = db.projects.find(item => item.id === body.project_id);
      if (project) project.global_links = (project.global_links || []).filter(l => l.id !== body.link_id);
      return json(route, 200, { code: 0, data: { ok: true } });
    }
    if (write) return json(route, 200, { code: 0, data: {} });
    return json(route, 200, { code: 0, data: {} });
  });
}

function isExpectedConsole(caseId, text) {
  if (caseId === 'L2-UI-AUTH-REDIRECT' && /401/.test(text) && /auth\/me|Failed to load resource/.test(text)) return true;
  if (/favicon/i.test(text)) return true;
  return false;
}

async function shot(page, name) {
  const file = path.join(shotDir, name + '.png');
  await page.screenshot({ path: file, fullPage: false }).catch(() => {});
  return file;
}

async function clearIdentity(page) {
  await page.evaluate(() => {
    try { localStorage.clear(); } catch (e) { /* blank page */ }
    try { sessionStorage.clear(); } catch (e) { /* blank page */ }
  }).catch(() => {});
}

async function boot(page, role) {
  db.role = role;
  await clearIdentity(page);
  await page.goto(db.base, { waitUntil: 'domcontentloaded' });
  if (role === 'anon') return;
  await page.waitForFunction(() => document.body.classList.contains('is-admin') || document.getElementById('sbUserName')?.textContent?.includes('测试开发'), null, { timeout: 8000 });
  await page.waitForTimeout(300);
}

async function recover(page) {
  await page.keyboard.press('Escape').catch(() => {});
  await page.evaluate(() => {
    document.querySelectorAll('dialog[open]').forEach(d => { try { d.close(); } catch (e) { /* ignore */ } });
    const modal = document.getElementById('dispatchModal');
    if (modal) modal.style.display = 'none';
    document.querySelectorAll('.img-viewer').forEach(node => { node.hidden = true; });
    const picker = document.getElementById('wsPicker');
    if (picker) picker.hidden = true;
    const drawer = document.getElementById('glEditDrawer');
    if (drawer) {
      drawer.classList.remove('open');
      drawer.setAttribute('aria-hidden', 'true');
    }
    const mask = document.getElementById('glEditMask');
    if (mask) mask.style.display = 'none';
    const search = document.getElementById('glSearch');
    if (search) search.value = '';
  }).catch(() => {});
  await page.setViewportSize({ width: 1440, height: 900 }).catch(() => {});
}

function arm(page, caseId) {
  const bucket = { pageerror: [], console: [] };
  const onPage = err => bucket.pageerror.push(String(err.message || err));
  const onConsole = msg => { if (msg.type() === 'error') bucket.console.push(msg.text()); };
  page.on('pageerror', onPage);
  page.on('console', onConsole);
  return () => {
    page.off('pageerror', onPage);
    page.off('console', onConsole);
    return {
      pageerror: bucket.pageerror,
      console: bucket.console.filter(text => !isExpectedConsole(caseId, text)),
      ignoredConsole: bucket.console.filter(text => isExpectedConsole(caseId, text)),
    };
  };
}

async function runCase(page, spec, fn) {
  const stop = arm(page, spec.id);
  const violAt = db.violations.length;
  const writeAt = db.writes.length;
  db.allow = new Set(spec.allow || []);
  let status = 'pass';
  let actual = '';
  let note = spec.note || '';
  let classification = '';
  try {
    if (spec.role === 'member') {
      if (db.role !== 'member' || !page.url().startsWith(db.base) || page.url().includes('/login')) await boot(page, 'member');
    } else if (spec.id !== 'L2-UI-AUTH-REDIRECT') {
      if (db.role !== 'admin' || !page.url().startsWith(db.base) || page.url().includes('/login')) await boot(page, 'admin');
    }
    const result = await Promise.race([
      fn(page),
      new Promise((_, reject) => setTimeout(() => reject(Object.assign(new Error('用例超时'), { actual: '超时', expected: spec.expected })), spec.timeout || 45000)),
    ]);
    actual = result?.actual || '断言通过';
    if (result?.note) note = [note, result.note].filter(Boolean).join(' ');
    if (result?.classification) classification = result.classification;
    if (result?.status) status = result.status;
  } catch (err) {
    status = 'fail';
    actual = err.actual || err.message;
    classification = err.classification || classification;
    note = [note, err.note].filter(Boolean).join(' ');
    await shot(page, spec.id + '-fail');
  }
  const errs = stop();
  const violations = db.violations.slice(violAt);
  const unexpectedConsole = errs.console;
  if (unexpectedConsole.length || errs.pageerror.length) {
    if (status === 'pass') status = 'fail';
    actual += ` | console.error=${unexpectedConsole.length} pageerror=${errs.pageerror.length}`;
    if (!classification) classification = '产品缺陷或脚本未消化的页面错误';
  }
  if (violations.length && status === 'pass') {
    status = 'fail';
    actual += ' | 未登记写或外联 ' + JSON.stringify(violations);
    classification = '隔离门禁';
  }
  await recover(page);
  const row = {
    case_id: spec.id,
    name: spec.name,
    module: spec.module,
    status,
    expected: spec.expected,
    actual,
    evidence: `logs/round2-run.jsonl; screenshots/${spec.id}.png`,
    console_error: unexpectedConsole,
    ignored_console: errs.ignoredConsole,
    pageerror: errs.pageerror,
    violations,
    writes: db.writes.slice(writeAt).map(w => w.method + ' ' + w.path),
    note,
    classification,
  };
  if (status !== 'fail') await shot(page, spec.id);
  console.log(JSON.stringify({ id: spec.id, status, actual: actual.slice(0, 400) }));
  fs.appendFileSync(path.join(logDir, 'round2-run.jsonl'), JSON.stringify(row) + '\n');
  return row;
}

async function openList(page, name) {
  await page.getByRole('button', { name, exact: true }).click();
  await page.waitForFunction(n => document.getElementById('glTitle')?.textContent === n, name);
}

async function bodyHas(page, text) {
  return page.locator('#glBody').innerText().then(t => t.includes(text));
}

async function main() {
  fs.writeFileSync(path.join(logDir, 'round2-run.jsonl'), '');
  const server = await startServer();
  const port = server.address().port;
  db.base = `http://127.0.0.1:${port}`;
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_PATH || '/usr/local/bin/google-chrome',
    args: ['--no-sandbox', '--disable-dev-shm-usage', '--disable-gpu', '--use-gl=swiftshader'],
  });
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const page = await context.newPage();
  page.setDefaultTimeout(8000);
  context.on('dialog', d => d.accept());
  await installRoute(page);
  const results = [];
  const cases = [
    {
      id: 'L2-UI-AUTH-REDIRECT',
      name: '未登录跳转登录页',
      module: '登录',
      expected: '本地静态页在 /api/auth/me 返回 40101 后进入 /login。这是前端跳转，不是服务端 302。',
      fn: async pg => {
        db.role = 'anon';
        await clearIdentity(pg);
        await pg.goto(db.base, { waitUntil: 'domcontentloaded' });
        await pg.waitForURL(/\/login$/, { timeout: 8000 });
        const text = await pg.locator('body').innerText();
        assert.match(text, /重定向 URL/);
        return { actual: 'URL=' + pg.url() + '，登录页含回调提示' };
      },
    },
    {
      id: 'L2-UI-ROLE-ADMIN',
      name: '管理员导航',
      module: '角色',
      expected: 'body 有 is-admin；我的会话、开发清单、配置中心、项目管理、系统配置可见。',
      fn: async pg => {
        await boot(pg, 'admin');
        const info = await pg.evaluate(() => {
          const visible = sel => {
            const el = document.querySelector(sel);
            if (!el) return false;
            const s = getComputedStyle(el);
            return s.display !== 'none' && s.visibility !== 'hidden';
          };
          return {
            admin: document.body.classList.contains('is-admin'),
            mgr: document.body.classList.contains('is-project-mgr'),
            conv: visible('[data-view="conversations"]'),
            dev: [...document.querySelectorAll('#navLists .nav-item')].some(n => n.textContent.includes('开发清单')),
            cc: visible('[data-view="config-center"]'),
            proj: visible('.project-mgr-only'),
            sys: visible('.admin-only'),
          };
        });
        assert.equal(info.admin, true);
        assert.equal(info.mgr, true);
        assert.equal(info.conv && info.dev && info.cc && info.proj && info.sys, true);
        return { actual: JSON.stringify(info) };
      },
    },
    {
      id: 'L2-UI-SEARCH-DEV',
      name: '开发清单搜索与和我相关',
      module: '清单搜索',
      expected: '活动开发清单能按标题、模块、负责人、动态列、公式序号过滤；和我相关只留负责人含「测试开发」的行。',
      fn: async pg => {
        await openList(pg, '开发清单');
        const surface = await pg.evaluate(() => ({
          viewTasksActive: document.getElementById('viewTasks')?.classList.contains('active') || false,
          viewListActive: document.getElementById('viewList')?.classList.contains('active') || false,
          scopeCount: document.querySelectorAll('.scope-btn').length,
          searchId: document.getElementById('glSearch') ? 'glSearch' : '',
        }));
        const search = async q => {
          await pg.fill('#glSearch', q);
          await pg.waitForTimeout(50);
          return pg.locator('#glBody').innerText();
        };
        const byTitle = await search('会话标题优化');
        const byMod = await search('搜索模块词');
        const byAsg = await search('责任人张三');
        const byField = await search('ONLYFIELD99');
        const byCode = await search('DEV-001');
        assert.match(byTitle, /会话标题优化/);
        assert.doesNotMatch(byTitle, /首页权限/);
        assert.match(byMod, /搜索模块词/);
        assert.match(byAsg, /责任人张三/);
        assert.match(byField, /ONLYFIELD99/);
        assert.match(byCode, /DEV-001/);
        await pg.fill('#glSearch', '');
        const mineWrap = await pg.locator('#glMineWrap').isVisible();
        await pg.locator('#glMine').check();
        await pg.waitForTimeout(50);
        const mine = await pg.locator('#glBody').innerText();
        assert.match(mine, /首页权限/);
        assert.doesNotMatch(mine, /会话标题优化/);
        await pg.locator('#glMine').uncheck();
        return {
          actual: '五种搜索与和我相关均按字段命中。活动界面 viewList=' + surface.viewListActive + ' viewTasks=' + surface.viewTasksActive,
          note: '契约偏差：开发清单已并入通用清单。活动搜索是 #glSearch / #glMine，不是 #taskSearchInput / .scope-btn。旧视图 #viewTasks active=' + surface.viewTasksActive + '。',
          classification: '测试契约偏差（行为通过）',
        };
      },
    },
    {
      id: 'L2-UI-SEARCH-LIST',
      name: '自定义清单任意列搜索',
      module: '清单搜索',
      expected: '#glSearch 能命中非标题列；未配置负责人字段时 #glMineWrap 隐藏。',
      fn: async pg => {
        await openList(pg, '原型Changelog');
        await pg.fill('#glSearch', 'UNIQUECOL77');
        await pg.waitForFunction(() => (document.getElementById('glBody')?.innerText || '').includes('交互规范'));
        const mine = await pg.evaluate(() => {
          const el = document.getElementById('glMineWrap');
          return { hiddenAttr: !!el?.hidden, display: el ? getComputedStyle(el).display : 'missing' };
        });
        assert.equal(mine.hiddenAttr, true, '未配置负责人时 #glMineWrap 的 hidden 属性仍为 false');
        assert.equal(mine.display, 'none', 'hidden 属性已设置但样式仍显示：' + mine.display);
        const text = await pg.locator('#glBody').innerText();
        assert.match(text, /交互规范 V2/);
        assert.doesNotMatch(text, /视觉验收单/);
        await pg.fill('#glSearch', '');
        return { actual: '非标题列命中，和我相关开关 hidden=' + mine.hiddenAttr + ' display=' + mine.display };
      },
    },
    {
      id: 'L2-UI-DRAWER-FORMULA',
      name: '公式列不进入保存',
      module: '清单编辑',
      allow: ['/api/lists/dev/records/dev_field', '/api/lists/dev/sync'],
      expected: '编辑开发清单时公式/只读列没有输入框，保存体不含「公式序号」。',
      fn: async pg => {
        await openList(pg, '开发清单');
        await pg.fill('#glSearch', 'ONLYFIELD99');
        await pg.locator('[data-gl-edit="dev_field"]').click();
        await pg.locator('#glEditDrawer').waitFor({ state: 'visible' });
        const fields = await pg.locator('#glEditBody [data-gledit-name]').evaluateAll(nodes => nodes.map(n => n.getAttribute('data-gledit-name')));
        assert.ok(!fields.includes('公式序号'), '公式列出现在抽屉: ' + fields.join(','));
        await pg.fill('#glEditBody [data-gledit-name="备注"]', '行内备注已改');
        const before = db.writes.length;
        await pg.click('#glEditSave');
        await pg.waitForFunction(() => document.getElementById('glEditDrawer')?.getAttribute('aria-hidden') === 'true');
        const write = db.writes.slice(before).find(w => w.path.includes('/records/dev_field'));
        assert.ok(write, '没有保存请求');
        const body = JSON.parse(write.body);
        assert.deepEqual(body.fields, { 备注: '行内备注已改' });
        assert.equal(Object.hasOwn(body.fields, '公式序号'), false);
        const legacyOpen = await pg.evaluate(() => document.getElementById('editDrawer')?.getAttribute('aria-hidden') !== 'true');
        return {
          actual: '保存字段=' + JSON.stringify(body.fields) + '；抽屉字段=' + fields.join(','),
          note: '契约偏差：活动编辑器是 #glEditDrawer，不是 #editDrawer。旧抽屉本次保持关闭=' + !legacyOpen + '。',
          classification: '测试契约偏差（字段完整性通过）',
        };
      },
    },
    {
      id: 'L2-SUP-IMG-DYNAMIC',
      name: '动态灯箱',
      module: '预览',
      expected: '点击缩略图后，可见灯箱是无 id 的 .img-viewer-img 且 naturalWidth>0；静态 #imgViewer 仍 hidden、src 为空。',
      fn: async pg => {
        await openList(pg, '回归问题清单');
        const thumb = pg.locator('#glBody .cell-thumb').first();
        await thumb.waitFor();
        await pg.waitForFunction(() => document.querySelector('#glBody .cell-thumb')?.naturalWidth > 0);
        await thumb.click();
        await pg.waitForFunction(() => [...document.querySelectorAll('.img-viewer-img')].some(img => img.naturalWidth > 0 && img.closest('.img-viewer')?.hidden === false));
        const snap = await pg.evaluate(() => ({
          legacyHidden: document.getElementById('imgViewer')?.hidden,
          legacySrc: document.getElementById('imgViewerImg')?.getAttribute('src'),
          legacyNw: document.getElementById('imgViewerImg')?.naturalWidth,
          dyn: [...document.querySelectorAll('.img-viewer-img')].map(img => ({ id: img.id, nw: img.naturalWidth, hidden: img.closest('.img-viewer')?.hidden })),
        }));
        assert.equal(snap.legacyHidden, true);
        assert.equal(snap.legacySrc, null);
        assert.ok(snap.dyn.some(d => d.id === '' && d.nw > 0 && d.hidden === false));
        return { actual: JSON.stringify(snap), classification: '产品与旧脚本契约不一致，动态灯箱本身可用' };
      },
    },
    {
      id: 'L2-SUP-5154-TAIL',
      name: '51-54 灯箱之后的步骤',
      module: '清单抽屉/总结/移动端',
      timeout: 90000,
      allow: [/^\/api\/lists\/regression\/ai-assist$/, /^\/api\/lists\/regression\/records$/, /^\/api\/lists\/regression\/sync$/, /^\/api\/conversations\/conv_sum\/summary$/],
      expected: '新建抽屉双栏、两次 AI 补全、附件保存、同步清空搜索并出现新行、总结可润色且字段选项为 3、390 宽抽屉不越出视口。',
      fn: async pg => {
        const subs = [];
        const sub = async (name, fn) => {
          try { subs.push(name + ': ' + await fn()); }
          catch (err) { subs.push(name + ' FAIL ' + err.message); }
        };
        await openList(pg, '回归问题清单');
        await sub('drawer', async () => {
          await pg.locator('#glBtnCreate').click();
          const modal = pg.locator('#glEditDrawer');
          await modal.waitFor({ state: 'visible' });
          const left = await modal.locator('.ai-form-conversation').boundingBox();
          const right = await modal.locator('.ai-form-fields').boundingBox();
          assert.ok(left && right && left.x + left.width <= right.x + 2, '双栏重叠或缺失');
          await pg.locator('#glAssistFiles').setInputFiles({ name: 'browser.png', mimeType: 'image/png', buffer: png });
          const pending = await modal.locator('#glAssistPendingPreviews img').count();
          const attached = await modal.locator('#glAssistPreviews img').count();
          assert.ok(pending + attached === 1, '附件没有预览 pending=' + pending + ' attached=' + attached);
          await pg.fill('#glAssistText', '截图红框里标题为空白');
          await pg.click('#glAssistRun');
          await pg.waitForFunction(() => document.querySelector('[data-gledit-name="问题描述"]')?.value === '截图中的项目名称为空白');
          assert.equal(await modal.locator('[data-gledit-name="处理意见"]').inputValue(), '');
          await pg.fill('#glAssistText', '刷新后仍然如此');
          await pg.click('#glAssistRun');
          await pg.waitForFunction(() => document.querySelector('[data-gledit-name="问题描述"]')?.value === '刷新后项目名称仍为空白');
          const before = db.writes.length;
          await pg.click('#glEditSave');
          await pg.waitForFunction(() => document.getElementById('glEditDrawer')?.getAttribute('aria-hidden') === 'true');
          const save = db.writes.slice(before).find(w => /\/records$/.test(w.path.split('?')[0]));
          assert.ok(save, '没有新建保存请求');
          assert.match(save.body, /刷新后项目名称仍为空白/);
          assert.match(save.body, /browser\.png/);
          return '双栏、两次补全、附件保存通过';
        });
        await sub('sync', async () => {
          await recover(pg);
          await openList(pg, '回归问题清单');
          await pg.fill('#glSearch', '已有记录');
          const before = db.writes.length;
          await pg.click('#glBtnSync');
          await pg.getByText('飞书新增验收记录', { exact: true }).waitFor();
          const sync = db.writes.slice(before).find(w => w.path.includes('/sync?wait=1'));
          assert.ok(sync, '同步请求缺少 wait=1');
          assert.equal(await pg.locator('#glSearch').inputValue(), '');
          return '同步清空搜索并显示新行';
        });
        await sub('summary', async () => {
          await pg.getByRole('button', { name: '我的会话', exact: true }).click();
          await pg.locator('[data-conv-id="conv_sum"]').click();
          await pg.click('#btnConversationSummary');
          await pg.locator('#conversationSummaryDialog').waitFor({ state: 'visible' });
          await pg.waitForFunction(() => document.getElementById('conversationSummaryText')?.value === '原因已定位，修复已验证。');
          await pg.fill('#conversationSummaryInstructions', '只保留结论');
          await pg.click('#conversationSummaryRefine');
          await pg.waitForFunction(() => document.getElementById('conversationSummaryText')?.value === '修复已验证。');
          const n = await pg.locator('#conversationSummaryField option').count();
          assert.equal(n, 3);
          await pg.click('#conversationSummaryClose');
          return '总结润色与 3 个字段选项通过';
        });
        await sub('mobile-drawer', async () => {
          await pg.setViewportSize({ width: 390, height: 844 });
          await openList(pg, '回归问题清单');
          await pg.locator('#glBtnCreate').click();
          const box = await pg.locator('#glEditDrawer').boundingBox();
          assert.ok(box && box.x >= 0 && box.x + box.width <= 391, '抽屉越出 390 视口 ' + JSON.stringify(box));
          await pg.setViewportSize({ width: 1440, height: 900 });
          return '390 宽抽屉在视口内';
        });
        const failed = subs.filter(s => s.includes(' FAIL '));
        if (failed.length) {
          const err = new Error(subs.join(' || '));
          err.actual = subs.join(' || ');
          throw err;
        }
        return { actual: subs.join(' || ') };
      },
    },
    {
      id: 'L2-UI-DISP-SUBMIT',
      name: '派发标题与附带开关',
      module: '派发',
      allow: ['/api/tasks-dispatch'],
      expected: '20 字标题且取消勾选时 POST conversation_title 与 attach_dev_profile=false，并选中新会话。界面写明 80 字，因此 40 字标题也必须提交；若被「不能超过 80 个字」拦住，则该子断言失败。',
      fn: async pg => {
        await pg.setViewportSize({ width: 1440, height: 900 });
        await pg.getByRole('button', { name: '我的会话', exact: true }).click();
        await pg.click('#btnNewConvThread');
        await pg.locator('#dispatchModal').waitFor({ state: 'visible' });
        const checkboxIsCard = await pg.evaluate(() => document.querySelector('#dispDevDocCard') instanceof HTMLInputElement);
        await pg.locator('#dispAttachProfile').uncheck();
        const longTitle = '测'.repeat(40);
        await pg.evaluate(() => document.getElementById('toastContainer')?.replaceChildren());
        await pg.fill('#dispConvTitle', longTitle);
        const beforeLong = db.writes.filter(w => w.path === '/api/tasks-dispatch').length;
        await pg.click('#btnConfirmDispatch');
        await pg.waitForTimeout(400);
        const longWrites = db.writes.filter(w => w.path === '/api/tasks-dispatch').length - beforeLong;
        const toast = await pg.locator('.toast-msg').allTextContents().catch(() => []);
        let longActual;
        let longFail = false;
        if (longWrites === 0 && toast.some(t => t.includes('不能超过 80'))) {
          longFail = true;
          longActual = '40 字被客户端拦住，提示「不能超过 80 个字」。maxlength=80，计数器也按 80。';
        } else if (longWrites === 1) {
          longActual = '40 字已提交';
        } else {
          longFail = true;
          longActual = '40 字结果异常 writes=' + longWrites + ' toast=' + toast.join('|');
        }
        if (await pg.locator('#dispatchModal').isHidden().catch(() => true)) {
          await pg.click('#btnNewConvThread');
          await pg.locator('#dispatchModal').waitFor({ state: 'visible' });
        }
        const shortTitle = '测'.repeat(20);
        await pg.locator('#dispAttachProfile').uncheck();
        await pg.fill('#dispConvTitle', shortTitle);
        const before = db.writes.length;
        await pg.click('#btnConfirmDispatch');
        await pg.waitForTimeout(500);
        const posted = db.writes.slice(before).filter(w => w.path === '/api/tasks-dispatch');
        assert.equal(posted.length, 1, '20 字标题没有提交。toast=' + (await pg.locator('.toast-msg').allTextContents().catch(() => [])).join('|'));
        const body = JSON.parse(posted[0].body);
        assert.equal(body.conversation_title, shortTitle);
        assert.equal(body.attach_dev_profile, false);
        await pg.waitForFunction(() => document.querySelector('[data-conv-id="conv_new"].active, [data-conv-id="conv_new"][aria-current="true"], .thread-item.active[data-conv-id="conv_new"]') || document.body.innerText.includes(shortTitle));
        const selected = await pg.locator('[data-conv-id="conv_new"]').count();
        assert.ok(selected > 0);
        if (longFail) {
          const err = new Error(longActual + '；20 字提交与取消勾选通过，新会话已出现。勾选框是 #dispAttachProfile，#dispDevDocCard 是输入框=' + checkboxIsCard);
          err.actual = err.message;
          err.classification = '产品缺陷';
          throw err;
        }
        return { actual: longActual + '；20 字与 attach_dev_profile=false 通过', note: '#dispDevDocCard 不是勾选框' };
      },
    },
    {
      id: 'L2-UI-BIND-SRC',
      name: '关联来源跳转',
      module: '会话',
      expected: '#topicSrcChip 打开菜单，点击条目后打开原型Changelog并按标题筛选。',
      fn: async pg => {
        await pg.getByRole('button', { name: '我的会话', exact: true }).click();
        await pg.locator('[data-conv-id="conv_bound"]').click();
        await pg.click('#topicSrcChip');
        await pg.waitForFunction(() => document.getElementById('topicSrcChip')?.getAttribute('aria-expanded') === 'true');
        await pg.locator('[data-src-list="list_changelog"]').click();
        await pg.waitForFunction(() => {
          const body = document.getElementById('glBody')?.innerText || '';
          return document.getElementById('glTitle')?.textContent === '原型Changelog'
            && (document.getElementById('glSearch')?.value || '').includes('交互规范')
            && body.includes('交互规范 V2')
            && !body.includes('正在加载');
        });
        const text = await pg.locator('#glBody').innerText();
        assert.match(text, /交互规范 V2/);
        return { actual: '来源菜单打开并跳到 Changelog，搜索框含标题' };
      },
    },
    {
      id: 'L2-UI-XSS-MD',
      name: '消息 Markdown XSS',
      module: '预览',
      allow: ['/api/link-titles'],
      expected: '脚本不执行；javascript: 链接和图片不进可执行地址；br 与 https 链接保留。',
      fn: async pg => {
        let dialog = false;
        const onDialog = () => { dialog = true; };
        pg.on('dialog', onDialog);
        await pg.getByRole('button', { name: '我的会话', exact: true }).click();
        await pg.locator('[data-conv-id="conv_xss"]').click();
        await pg.waitForSelector('#messageStream');
        await pg.waitForTimeout(200);
        const snap = await pg.evaluate(() => {
          const root = document.getElementById('messageStream');
          return {
            scripts: root.querySelectorAll('script').length,
            jsHref: [...root.querySelectorAll('a')].map(a => a.getAttribute('href')).filter(h => h && h.toLowerCase().startsWith('javascript:')),
            imgSrc: [...root.querySelectorAll('img')].map(img => img.getAttribute('src')),
            unsafe: root.querySelectorAll('.md-unsafe-link').length,
            br: root.querySelectorAll('br').length,
            https: [...root.querySelectorAll('a[href^="https:"]')].map(a => a.getAttribute('rel')),
            text: root.innerText,
          };
        });
        pg.off('dialog', onDialog);
        assert.equal(dialog, false);
        assert.equal(snap.scripts, 0);
        assert.deepEqual(snap.jsHref, []);
        assert.ok(snap.imgSrc.every(src => !String(src || '').toLowerCase().startsWith('javascript:')));
        assert.ok(snap.unsafe >= 1 || snap.text.includes('点我'));
        assert.ok(snap.br >= 1);
        assert.ok(snap.https.some(rel => String(rel || '').includes('noopener')));
        return { actual: JSON.stringify(snap) };
      },
    },
    {
      id: 'L2-UI-XSS-PREVIEW',
      name: 'HTML 文件预览与灯箱',
      module: '预览',
      expected: '.html 预览走 textContent，不插入可执行 script；图片灯箱可打开。',
      fn: async pg => {
        let dialog = false;
        pg.on('dialog', () => { dialog = true; });
        await pg.getByRole('button', { name: '我的会话', exact: true }).click();
        await pg.locator('[data-conv-id="conv_xss"]').click();
        await pg.locator('[data-dtab="files"]').click();
        await pg.locator('#filesPanel a.cf-name').click();
        await pg.locator('#filePreviewModal').waitFor({ state: 'visible' });
        await pg.waitForFunction(() => (document.getElementById('filePreviewBody')?.innerText || '').includes('alert(1)'));
        const preview = await pg.evaluate(() => {
          const body = document.getElementById('filePreviewBody');
          return {
            scripts: body.querySelectorAll('script').length,
            text: body.innerText,
            html: /<script[\s>]/i.test(body.innerHTML),
          };
        });
        assert.equal(preview.scripts, 0);
        assert.equal(preview.html, false);
        assert.match(preview.text, /alert\(1\)/);
        assert.equal(dialog, false);
        return { actual: '预览文本含 alert 字符串但没有 script 节点' };
      },
    },
    {
      id: 'L2-UI-CC-LOGS',
      name: '配置中心变更记录',
      module: '配置中心',
      expected: '#ccLogsBtn 打开 #ccLogsDialog 并显示模拟变更，关闭后不再 open。不点撤销，撤销 POST 为 0。',
      fn: async pg => {
        await pg.locator('[data-view="config-center"]').click();
        const label = await pg.locator('#ccLogsBtn').innerText();
        await pg.click('#ccLogsBtn');
        await pg.locator('#ccLogsDialog').waitFor({ state: 'visible' });
        await pg.waitForFunction(() => (document.getElementById('ccLogsDialog')?.innerText || '').includes('模拟变更'));
        const revert = await pg.locator('[data-cc-revert]').count();
        await pg.click('#ccLogsClose');
        const open = await pg.evaluate(() => document.getElementById('ccLogsDialog').open);
        const revertPosts = db.writes.filter(w => w.path.includes('/revert')).length;
        assert.equal(open, false);
        assert.equal(revertPosts, 0);
        return { actual: '按钮文案=' + label.trim() + '，撤销按钮数=' + revert + '，未发送 revert', note: '按钮文案是「变更记录」，不是「执行日志」' };
      },
    },
    {
      id: 'L2-UI-PROJ-HEADER',
      name: '项目请求头',
      module: '项目',
      expected: '切到非 default 项目并刷新后，API 请求带 X-Workbench-Project；切回 default 后不带。',
      fn: async pg => {
        await pg.selectOption('#sbProjectSelect', 'second');
        await pg.waitForLoadState('domcontentloaded');
        await pg.waitForFunction(() => document.getElementById('sbProjectSelect')?.value === 'second');
        await pg.waitForTimeout(400);
        const secondHits = db.seen.filter(s => s.project === 'second' && s.path.startsWith('/api/'));
        assert.ok(secondHits.length > 0, '切到第二项目后没有带 X-Workbench-Project 的请求');
        const mark = db.seen.length;
        await pg.selectOption('#sbProjectSelect', 'default');
        await pg.waitForLoadState('domcontentloaded');
        await pg.waitForTimeout(400);
        const after = db.seen.slice(mark).filter(s => s.path.startsWith('/api/'));
        const leaked = after.filter(s => s.project && s.project !== '');
        assert.equal(leaked.length, 0, 'default 项目仍带项目头 ' + JSON.stringify(leaked.slice(0, 3)));
        return { actual: 'second 请求 ' + secondHits.length + ' 条带头；default 之后带头 ' + leaked.length + ' 条' };
      },
    },
    {
      id: 'L2-UI-GLINKS',
      name: '项目默认工作区增删',
      module: '项目',
      allow: ['/api/projects/global-links', '/api/projects/global-links/remove'],
      expected: '从选择器提交 POST /api/projects/global-links，再移除时 POST /remove，界面先出现后消失。',
      fn: async pg => {
        await pg.locator('.nav-item[data-view="project-settings"]').click();
        await pg.locator('.proj-tab-btn[data-ptab="links"]').click();
        await pg.click('#projLinkAdd');
        await pg.locator('[data-ws-pick]').waitFor();
        const before = db.writes.length;
        await pg.locator('[data-ws-pick]').click();
        await pg.waitForFunction(() => (document.getElementById('projLinkList')?.innerText || '').includes('隔离测试夹'));
        const add = db.writes.slice(before).find(w => w.path === '/api/projects/global-links');
        assert.ok(add, '没有新增请求');
        const addBody = JSON.parse(add.body);
        assert.equal(addBody.link.name, '隔离测试夹');
        assert.equal(addBody.link.token, 'fld_mock');
        await pg.locator('[data-proj-del-gl="gl_mock"]').click();
        await pg.waitForFunction(() => !(document.getElementById('projLinkList')?.innerText || '').includes('隔离测试夹'));
        const del = db.writes.slice(before).find(w => w.path === '/api/projects/global-links/remove');
        assert.ok(del, '没有移除请求');
        assert.equal(JSON.parse(del.body).link_id, 'gl_mock');
        return {
          actual: '新增与移除都打在 mock 路由上',
          note: '契约偏差：当前入口是项目设置「默认工作区」的 #projLinkAdd，不是指南字面上的另一个全局链接抽屉。',
          classification: '测试契约偏差（写路径已拦截并断言）',
        };
      },
    },
    {
      id: 'L2-UI-LAYOUT-DESKTOP',
      name: '桌面 1440 布局',
      module: '布局',
      expected: '1440x900 页面不横向溢出，清单操作列在视口内，.m-topbar 为 display:none，pageerror 为 0。',
      fn: async pg => {
        await pg.setViewportSize({ width: 1440, height: 900 });
        await openList(pg, '开发清单');
        await pg.fill('#glSearch', '');
        await pg.waitForSelector('#glBody [data-gl-edit]');
        const box = await pg.evaluate(() => {
          const top = getComputedStyle(document.querySelector('.m-topbar')).display;
          const btn = document.querySelector('#glBody [data-gl-edit]');
          const r = btn?.getBoundingClientRect();
          return {
            top,
            overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
            actionRight: r ? r.right : -1,
            actionWidth: r ? r.width : 0,
            innerWidth: window.innerWidth,
          };
        });
        assert.equal(box.top, 'none');
        assert.ok(box.overflow <= 1, '横向溢出 ' + box.overflow);
        assert.ok(box.actionWidth > 0 && box.actionRight <= box.innerWidth + 1, JSON.stringify(box));
        return { actual: JSON.stringify(box) };
      },
    },
    {
      id: 'L2-UI-LAYOUT-MOBILE',
      name: '移动 390 布局',
      module: '布局',
      expected: '390x844 时 .m-topbar 为 flex 且在视口内；会话页、清单和派发弹窗右边缘不超过 390。',
      fn: async pg => {
        await pg.setViewportSize({ width: 390, height: 844 });
        await pg.getByRole('button', { name: '我的会话', exact: true }).click();
        await pg.click('#btnNewConvThread');
        await pg.locator('#dispatchModal').waitFor({ state: 'visible' });
        const box = await pg.evaluate(() => {
          const top = document.querySelector('.m-topbar');
          const ts = getComputedStyle(top);
          const modal = document.querySelector('#dispatchModal .modal-card')?.getBoundingClientRect();
          return {
            display: ts.display,
            topRight: top.getBoundingClientRect().right,
            overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
            modalRight: modal ? modal.right : -1,
            modalWidth: modal ? modal.width : 0,
          };
        });
        assert.equal(box.display, 'flex');
        assert.ok(box.topRight <= 391, JSON.stringify(box));
        assert.ok(box.overflow <= 2, '页面横向溢出 ' + box.overflow);
        assert.ok(box.modalWidth > 0 && box.modalRight <= 391, JSON.stringify(box));
        await pg.keyboard.press('Escape');
        return { actual: JSON.stringify(box) };
      },
    },
    {
      id: 'L2-UI-ROLE-MEMBER',
      name: '成员导航与敏感字段',
      module: '角色',
      role: 'member',
      allow: ['/api/project-profile'],
      expected: '成员看不到系统配置和项目管理；系统配置视图被退回；可见界面与保存体都不含 LEAK_APP_SECRET 或 app_token。保存只打到 /api/project-profile。',
      fn: async pg => {
        await boot(pg, 'member');
        const nav = await pg.evaluate(() => {
          const hidden = sel => getComputedStyle(document.querySelector(sel)).display === 'none';
          return {
            admin: document.body.classList.contains('is-admin'),
            sysHidden: hidden('.admin-only'),
            projHidden: hidden('.project-mgr-only'),
          };
        });
        assert.equal(nav.admin, false);
        assert.equal(nav.sysHidden, true);
        assert.equal(nav.projHidden, true);
        await pg.evaluate(() => document.querySelector('.nav-item[data-view="system-settings"]')?.click());
        await pg.waitForTimeout(200);
        const view = await pg.evaluate(() => ({
          settings: document.getElementById('viewSettings')?.classList.contains('active'),
          systemPane: document.getElementById('settingsPaneSystem') ? getComputedStyle(document.getElementById('settingsPaneSystem')).display : 'missing',
          text: document.body.innerText.includes('LEAK_APP_SECRET'),
          values: [...document.querySelectorAll('input, textarea')].filter(el => getComputedStyle(el).display !== 'none' && el.offsetParent !== null).map(el => el.value).filter(v => v && v.includes('LEAK_APP_SECRET')),
        }));
        assert.equal(view.text, false);
        assert.deepEqual(view.values, []);
        await pg.locator('#sidebarDevCard').click();
        await pg.waitForSelector('#cfgServerHost');
        const before = db.writes.length;
        await pg.fill('#cfgServerHost', '10.9.9.9');
        await pg.click('#btnSaveAllSettings');
        await pg.waitForTimeout(300);
        const saves = db.writes.slice(before);
        assert.ok(saves.some(w => w.path === '/api/project-profile'));
        assert.ok(!saves.some(w => w.path.includes('system-config')));
        const profile = saves.find(w => w.path === '/api/project-profile');
        const body = JSON.parse(profile.body);
        assert.equal(body.server.host, '10.9.9.9');
        assert.equal(JSON.stringify(body).includes(LEAK), false);
        assert.equal(JSON.stringify(body).includes('app_token'), false);
        return { actual: '导航已隐藏；保存体=' + JSON.stringify(body.server) + '；系统页 display=' + view.systemPane, note: '成员 /api/config 的模拟响应故意带了 feishu.app_secret，用来确认可见界面不渲染它。' };
      },
    },
    {
      id: 'L2-UI-PERSONAL',
      name: '个人提示词与云文档状态',
      module: '个人中心',
      role: 'member',
      allow: ['/api/my/prompts'],
      expected: '成员能看到 mock 云文档标识，保存提示词只 PUT 本人模板，不发送轮换或 Skill 上传。',
      fn: async pg => {
        if (!await pg.locator('#pcPromptText').count()) {
          await pg.locator('#sidebarDevCard').click();
        }
        await pg.locator('[data-pc-tab="prompts"]').click();
        await pg.waitForFunction(() => (document.getElementById('pcPromptTitle')?.textContent || '').includes('开发清单'));
        const doc = await pg.evaluate(() => document.getElementById('settingsDevDocStatus')?.textContent || '');
        assert.match(doc, /example\.invalid|dox_mock/);
        await pg.fill('#pcPromptText', '请处理{任务标题}');
        assert.equal(await pg.inputValue('#pcPromptText'), '请处理{任务标题}');
        const before = db.writes.length;
        await pg.click('#pcPromptSave');
        await pg.getByText('我的提示词已保存', { exact: true }).waitFor();
        const writes = db.writes.slice(before);
        const put = writes.find(w => w.path === '/api/my/prompts');
        assert.ok(put, '没有提示词保存');
        const body = JSON.parse(put.body);
        assert.equal(body.template, '请处理{任务标题}');
        assert.equal(body.menu_id, 'dev');
        assert.ok(!writes.some(w => w.path.includes('dev-doc/rotate') || w.path.includes('/api/my/skills')));
        assert.equal(JSON.stringify(body).includes(LEAK), false);
        return { actual: 'PUT template=' + body.template + '；轮换与 Skill 上传次数=0' };
      },
    },
  ];

  for (const spec of cases) {
    results.push(await runCase(page, spec, spec.fn));
  }
  const consoleRows = results.flatMap(r => r.console_error.map(text => r.case_id + ': ' + text));
  const pageRows = results.flatMap(r => r.pageerror.map(text => r.case_id + ': ' + text));
  const consoleCase = {
    case_id: 'L2-UI-CONSOLE',
    name: '控制台总闸',
    module: '控制台',
    status: consoleRows.length || pageRows.length ? 'fail' : 'pass',
    expected: '除未登录 401 的资源失败外，各模块 pageerror 与 console.error 都为 0。',
    actual: consoleRows.length || pageRows.length ? ('console=' + consoleRows.join(' || ') + ' pageerror=' + pageRows.join(' || ')) : '未发现非预期 console.error 或 pageerror',
    evidence: 'logs/round2-run.jsonl',
    console_error: consoleRows,
    pageerror: pageRows,
    violations: [],
    writes: [],
    note: '按模块记录。401 只在 L2-UI-AUTH-REDIRECT 中忽略。',
    classification: consoleRows.length || pageRows.length ? '页面错误' : '',
  };
  results.push(consoleCase);
  fs.writeFileSync(path.join(logDir, 'round2-results.json'), JSON.stringify({ sha: 'df41f5aefc331f6d58fdae6baefa06e460f522a3', base: db.base, results }, null, 2));
  await browser.close();
  server.close();
  const bad = results.filter(r => r.status !== 'pass').map(r => r.case_id + '=' + r.status);
  console.log('DONE ' + results.length + ' bad=' + (bad.join(',') || 'none'));
  if (bad.length) process.exitCode = 2;
}

main().catch(err => { console.error(err); process.exit(1); });
