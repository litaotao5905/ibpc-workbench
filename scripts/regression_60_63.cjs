// Synthetic workbench regression for issues 60–67 and 69–70.
const assert = require('node:assert/strict');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');

const webRoot = path.resolve(__dirname, '../web');
const mimeTypes = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.png': 'image/png',
  '.svg': 'image/svg+xml',
  '.json': 'application/json',
};

const staticServer = http.createServer((req, res) => {
  const urlPath = decodeURIComponent((req.url || '/').split('?')[0]);
  const rel = urlPath === '/' ? '/index.html' : urlPath;
  const target = path.resolve(webRoot, '.' + rel);
  if (!target.startsWith(webRoot + path.sep) || !fs.existsSync(target) || fs.statSync(target).isDirectory()) {
    res.writeHead(404);
    res.end('Not Found');
    return;
  }
  const ext = path.extname(target);
  res.writeHead(200, { 'Content-Type': mimeTypes[ext] || 'application/octet-stream' });
  fs.createReadStream(target).pipe(res);
});

(async () => {
  await new Promise(resolve => staticServer.listen(0, '127.0.0.1', resolve));
  const port = staticServer.address().port;
  const baseUrl = `http://127.0.0.1:${port}`;
  const launchArgs = process.env.CHROMIUM_SINGLE_PROCESS === '1'
    ? ['--no-sandbox', '--disable-dev-shm-usage', '--no-zygote', '--single-process']
    : ['--no-sandbox', '--disable-dev-shm-usage'];
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_PATH,
    args: launchArgs,
  });

  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    await context.addInitScript(() => {
      localStorage.setItem('ibpc.glist.cols.list_changelog', JSON.stringify(['名称', '说明', '状态']));
    });
    const page = await context.newPage();
    const projectWrites = [];
    const privateDocWrites = [];
    const dialogs = [];
    let rejectDocUpdate = false;
    let rejectIncomplete = false;
    let checkUnavailable = false;
    let checkedDrafts = 0;
    let savedProfiles = 0;
    const project = {id:'default', name:'百胜 iBPC', description:'项目主工作台描述文案', can_manage:true,
      repo_url:'https://git.example.com/repo.git', server_host:'10.0.0.1', background_files:[{id:'old-background', name:'原背景.md',size:24}]};
    let personalProfile = {server: {host: 'test.example.invalid', port: 22}, repos: []};
    const errors = [];
    page.on('pageerror', err => errors.push(`pageerror: ${err.message}`));
    page.on('console', msg => {
      if (msg.type() === 'error') errors.push(`console.error: ${msg.text()}`);
    });
    page.on('dialog', async d => {
      dialogs.push(d.message());
      if ((rejectDocUpdate && d.message().includes('确定更新文档吗')) ||
          (rejectIncomplete && d.message().includes('仍然保存当前配置吗'))) await d.dismiss();
      else await d.accept();
    });

    const lists = [
      { id: 'dev', kind: 'development', name: '开发清单', title_field: '任务标题', editable: true, allow_dispatch: true, order: 1 },
      { id: 'list_changelog', kind: 'custom', name: '原型Changelog', title_field: '名称', editable: true, allow_dispatch: true, order: 2 },
      { id: 'list_readonly', kind: 'custom', name: '只读清单', title_field: '标题', editable: false, allow_dispatch: true, order: 3 },
    ];
    const listData = {
      dev: {
        list: lists[0],
        fields: [
          { name: '任务标题', type: 1 },
          { name: '开发状态', type: 3, options: ['待开发', '开发中', '已完成'] },
          { name: '公式序号', type: 20, read_only: true },
        ],
        records: [
          { record_id: 'dev_rec_1', fields: { '任务标题': '首页权限适配', '开发状态': '开发中', '公式序号': 'DEV-001' } },
          { record_id: 'dev_rec_2', fields: { '任务标题': '会话标题优化', '开发状态': '待开发', '公式序号': 'DEV-002' } },
        ],
        syncing: false,
      },
      list_changelog: {
        list: lists[1],
        fields: [
          { name: '名称', type: 1 },
          { name: '说明', type: 1 },
          { name: '状态', type: 3, options: ['待处理', '已完成'] },
          { name: '隐藏字段', type: 1 },
        ],
        records: [
          { record_id: 'cl_1', fields: { '名称': '交互规范 V2', '说明': '初始说明', '状态': '待处理', '隐藏字段': 'SECRET_HIDDEN' } },
          { record_id: 'cl_2', fields: { '名称': '视觉验收单', '说明': '等待确认', '状态': '已完成', '隐藏字段': 'SECRET_HIDDEN_2' } },
        ],
        syncing: false,
      },
      list_readonly: {
        list: lists[2],
        fields: [
          { name: '标题', type: 1 },
          { name: '备注', type: 1 },
        ],
        records: [
          { record_id: 'ro_1', fields: { '标题': '只读规格项', '备注': '不可直接改写' } },
        ],
        syncing: false,
      },
    };

    const conversations = [
      {
        id: 'conv_bound_dev',
        title: '开发项关联会话：验证会话顶部区域宽松度与标题展示空间',
        feishu_chat_id: 'oc_1',
        feishu_root_msg_id: 'om_1',
        message_count: 2,
        source_items: [{ list_id: 'dev', record_id: 'dev_rec_1', title: '首页权限适配' }],
        updated_at: '2026-11-14T10:00:00Z',
      },
      {
        id: 'conv_general',
        title: '通用自由讨论会话',
        feishu_chat_id: 'oc_1',
        feishu_root_msg_id: 'om_2',
        message_count: 1,
        source_items: [],
        updated_at: '2026-11-14T09:00:00Z',
      },
    ];

    let devDoc = { exists: true, url: 'https://feishu.cn/docx/dox_initial', created_at: '2026-11-14T01:49:10Z', from_history: false };
    let rotateCalls = 0;
    let bindingCalls = [];
    let recordSaveCalls = [];
    let syncCalls = [];

    await page.route('**/api/**', async route => {
      const req = route.request();
      const url = new URL(req.url());
      const p = url.pathname;
      const ok = (data, extra = {}) => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ code: 0, data, ...extra }) });

      if (p === '/api/auth/me') return ok({ open_id: 'ou_test', name: '测试开发', role: 'admin' });
      if (p === '/api/projects' && req.method() === 'POST') {
        const raw = req.postData();
        const upload = req.headers()['content-type'].includes('multipart/form-data');
        const body = upload ? JSON.parse(raw.match(/name="request"\r\n\r\n([^\r]+)\r\n/)[1]) : req.postDataJSON();
        const names = upload ? [...raw.matchAll(/filename="([^"]+)"/g)].map(match => match[1]) : [];
        projectWrites.push({...body, files: names});
        if (body.id) {
          project.background_files = project.background_files.filter(file => !body.remove_background_ids?.includes(file.id));
          project.background_files.push(...names.map((name,index) => ({id:'new-'+index,name,size:20})));
        }
        return ok({ id: 'test_new' });
      }
      if (p === '/api/projects') return ok([project]);
      if (p.startsWith('/api/project-background/')) return route.fulfill({contentType:'text/plain',body:'SAP 实施范围'});
      if (p === '/api/project-background-brief') return ok({brief:'SAP 实施范围与数据接口。'});
      if (p === '/api/config') return ok({ server: { mock: true }, developer: { developer_name: '测试开发', server: { host: '10.0.0.1' }, git: { branch: 'main' } }, bitable: { enabled: true }, feishu: {} });
      if (p === '/api/feishu/auth/status') return ok({ is_authorized: true, need_reauth: false, user_name: '测试开发' });
      if (p === '/api/user-avatars') return ok({});
      if (p === '/api/my/prompts') return ok({ menus: [], skills: [] });
      if (p === '/api/bitable/fields') return ok({ fields: [] });
      if (p === '/api/bitable/status-options') return ok({ field: '开发状态', options: ['待开发', '开发中', '已完成'] });
      if (p === '/api/lists') return ok({ lists });
      if (p === '/api/list-items') {
        const items = [
          ...listData.list_changelog.records.map((r, i) => ({ list_id: 'list_changelog', list_name: '原型Changelog', record_id: r.record_id, title: r.fields['名称'], seq: i + 1 })),
          ...listData.list_readonly.records.map((r, i) => ({ list_id: 'list_readonly', list_name: '只读清单', record_id: r.record_id, title: r.fields['标题'], seq: i + 1 })),
        ];
        return ok({ items });
      }
      if (p === '/api/conversations/pins') return ok({ pins: [] });
      if (p === '/api/conversations') return ok(conversations);
      if (p === '/api/conversations/conv_bound_dev/messages' || p === '/api/conversations/conv_general/messages') {
        return ok([{ id: 'm1', sender_name: '测试开发', sender_type: 'user', content: '测试消息', created_at: '2026-11-14T10:00:00Z' }]);
      }
      if (p.endsWith('/binding') && req.method() === 'POST') {
        const convId = p.split('/')[3];
        const body = req.postDataJSON();
        bindingCalls.push({ convId, body });
        const conv = conversations.find(c => c.id === convId);
        conv.source_items = (body.source_items || []).map(it => {
          const all = [...(listData[it.list_id]?.records || [])];
          const rec = all.find(r => r.record_id === it.record_id);
          const tf = lists.find(l => l.id === it.list_id)?.title_field;
          return { list_id: it.list_id, record_id: it.record_id, title: rec?.fields?.[tf] || it.record_id };
        });
        return ok(conv, { msg: '已更新关联' });
      }
      if (p === '/api/project-profile/check') {
        checkedDrafts++;
        if (checkUnavailable) return ok({}, {code:1});
        const body = req.postDataJSON();
        return ok({missing:body.connection_notes ? ['SAP 系统编号'] : []});
      }
      if (p === '/api/project-profile' && req.method() === 'PUT') {
        savedProfiles++;
        personalProfile = req.postDataJSON();
        personalProfile.server.credentials = personalProfile.server.credentials.map((entry, index) => ({
          ...entry, id: 'test-' + index, [entry.type]: '******',
        }));
        return ok(personalProfile);
      }
      if (p === '/api/project-profile') return ok(personalProfile);
      if (p === '/api/dev-doc/save' && req.method() === 'POST') {
        const body = req.postDataJSON();
        privateDocWrites.push(body);
        devDoc = { exists: true, url: body.url || devDoc.url || 'https://feishu.cn/docx/generatedDemo', from_history: false };
        return ok(devDoc, { msg: body.confirm ? '已更新私密云文档' : '已生成私密云文档' });
      }
      if (p === '/api/dev-doc') return ok(devDoc);
      if (p === '/api/dev-doc/rotate' && req.method() === 'POST') {
        rotateCalls++;
        devDoc = { exists: true, url: `https://feishu.cn/docx/dox_rotated_${rotateCalls}`, created_at: '2026-11-14T11:15:00Z', from_history: false };
        return ok(devDoc, { msg: '已重新生成' });
      }
      const dataMatch = p.match(/^\/api\/lists\/([^/]+)\/data$/);
      if (dataMatch) return ok(listData[dataMatch[1]] || { list: null, fields: [], records: [] });
      const saveMatch = p.match(/^\/api\/lists\/([^/]+)\/records\/([^/]+)$/);
      if (saveMatch && req.method() === 'POST') {
        const [, lid, rid] = saveMatch;
        const body = req.postDataJSON();
        recordSaveCalls.push({ listId: lid, recordId: rid, fields: body.fields });
        const rec = (listData[lid]?.records || []).find(r => r.record_id === rid);
        if (rec) Object.assign(rec.fields, body.fields);
        return ok({ record: rec }, { msg: '已保存并同步飞书' });
      }
      const syncMatch = p.match(/^\/api\/lists\/([^/]+)\/sync$/);
      if (syncMatch && req.method() === 'POST') {
        syncCalls.push(syncMatch[1]);
        return ok(listData[syncMatch[1]] || {});
      }
      if (p === '/api/project-users') return ok([
        { open_id: 'ou_member_test_1', name: '王测试' },
        { open_id: 'ou_member_test_2', name: '王测试' },
        { open_id: 'ou_other_member', name: '其他人员' },
      ]);
      if (p === '/api/feishu/chats') return ok([
        { chat_id: 'oc_search_match', name: '泰和项目协同群' },
        { chat_id: 'oc_search_used', name: '泰和已绑定群', used_by: '其他项目' },
        { chat_id: 'oc_other', name: '其他研发群' },
      ]);
      if (p === '/api/projects/global-links') return ok({ links: [] });
      return ok({});
    });

    await page.goto(baseUrl, { waitUntil: 'networkidle' });

    // Switch to conversations view
    await page.click('.nav-item[data-view="conversations"]');
    await page.waitForSelector('.thread-item');

    // === Issue 77: Bordered card styling on conversation thread list ===
    const threadCardMetrics = await page.evaluate(() => {
      const items = [...document.querySelectorAll('#convThreadsList .thread-item')];
      return items.map((el) => {
        const cs = getComputedStyle(el);
        const r = el.getBoundingClientRect();
        return {
          active: el.classList.contains('active'),
          borderWidth: cs.borderTopWidth,
          borderStyle: cs.borderTopStyle,
          borderColor: cs.borderTopColor,
          radius: cs.borderTopLeftRadius,
          bg: cs.backgroundColor,
          boxShadow: cs.boxShadow,
          top: r.top,
          bottom: r.bottom,
          width: r.width,
        };
      });
    });
    assert.ok(threadCardMetrics.length >= 2, 'expected at least 2 thread items');
    const activeCard = threadCardMetrics.find(x => x.active);
    const idleCard = threadCardMetrics.find(x => !x.active);
    assert.ok(activeCard && idleCard, 'expected both active and idle thread cards');
    for (const c of threadCardMetrics) {
      assert.equal(c.borderWidth, '1px', 'thread card border width should stay 1px');
      assert.equal(c.borderStyle, 'solid', 'thread card border style should be solid');
      assert.equal(c.radius, '6px', 'thread card radius should match config checklist (6px)');
    }
    assert.ok(threadCardMetrics[1].top - threadCardMetrics[0].bottom >= 5.5, 'thread cards should have >= 6px vertical gap');
    assert.ok(Math.abs(activeCard.width - idleCard.width) <= 0.5, 'active thread card must not shift width');
    assert.notEqual(activeCard.bg, idleCard.bg, 'active thread card bg should differ from idle card');
    assert.notEqual(activeCard.borderColor, idleCard.borderColor, 'active thread card border should differ from idle card');
    assert.notEqual(activeCard.boxShadow, 'none', 'active thread card should render inset indicator');

    // === Issue 78: Scheme A (Titanium Gray + Graphite Primary + Brand Red Active) ===
    await page.waitForFunction(() => {
      const el = document.querySelector('.nav-item.active');
      return el && getComputedStyle(el).color === 'rgb(201, 37, 45)' && getComputedStyle(el).backgroundColor === 'rgb(253, 236, 238)';
    });
    const schemeA = await page.evaluate(async () => {
      const meta = document.querySelector('meta[name="theme-color"]')?.content;
      const mfResp = await fetch('/manifest.webmanifest?v=20261123brand');
      const manifest = await mfResp.json();
      const navCS = getComputedStyle(document.querySelector('.nav-item.active'));
      const btnCS = getComputedStyle(document.getElementById('btnNewConvThread'));
      const detailTabCS = getComputedStyle(document.querySelector('.detail-tab.active'));
      const threadActiveCS = getComputedStyle(document.querySelector('#convThreadsList .thread-item.active'));
      const loginHtml = await (await fetch('/login.html')).text();
      return {
        metaTheme: meta,
        manifestTheme: manifest.theme_color,
        manifestBg: manifest.background_color,
        navColor: navCS.color,
        navBg: navCS.backgroundColor,
        btnBg: btnCS.backgroundColor,
        detailTabColor: detailTabCS.color,
        threadActiveBg: threadActiveCS.backgroundColor,
        loginThemeMatch: loginHtml.includes('content="#F3F4F6"'),
        loginGraphiteMatch: loginHtml.includes('--primary: #303943'),
      };
    });
    assert.equal(schemeA.metaTheme, '#F3F4F6');
    assert.equal(schemeA.manifestTheme, '#F3F4F6');
    assert.equal(schemeA.manifestBg, '#F7F8FA');
    assert.equal(schemeA.navColor, 'rgb(201, 37, 45)');
    assert.equal(schemeA.navBg, 'rgb(253, 236, 238)');
    assert.equal(schemeA.btnBg, 'rgb(48, 57, 67)');
    assert.equal(schemeA.detailTabColor, 'rgb(201, 37, 45)');
    assert.equal(schemeA.threadActiveBg, 'rgb(253, 236, 238)');
    assert.equal(schemeA.loginThemeMatch, true);
    assert.equal(schemeA.loginGraphiteMatch, true);

    // === Issue 78 addendum: Sidebar brand header unification ===
    const brandCheck = await page.evaluate(() => {
      const sb = document.querySelector('.app-sidebar');
      const brand = document.querySelector('.sidebar-brand');
      const entry = document.querySelector('.brand-entry');
      const logoImg = document.querySelector('.brand-logo-img');
      const titleBox = document.querySelector('.brand-title');
      const sel = document.getElementById('sbProjectSelect');
      const sub = document.getElementById('sbProjectSub');
      const chev = document.querySelector('.brand-chevron');
      const sbRect = sb.getBoundingClientRect();
      const logoRect = logoImg.getBoundingClientRect();
      const titleRect = titleBox.getBoundingClientRect();
      const selCS = getComputedStyle(sel);
      const brandCS = getComputedStyle(brand);
      const logoCS = getComputedStyle(logoImg);
      const subCS = getComputedStyle(sub);
      const chevCS = getComputedStyle(chev);
      return {
        sbWidth: Math.round(sbRect.width),
        brandBg: brandCS.backgroundColor,
        brandBorderBottom: `${brandCS.borderBottomWidth} ${brandCS.borderBottomColor}`,
        logoSrc: logoImg.getAttribute('src'),
        logoObjectFit: logoCS.objectFit,
        logoSize: [Math.round(logoRect.width), Math.round(logoRect.height)],
        alignedVertically: Math.abs((logoRect.top + logoRect.height / 2) - (titleRect.top + titleRect.height / 2)) < 4,
        selBorderTop: selCS.borderTopWidth,
        selBg: selCS.backgroundColor,
        selFontSize: selCS.fontSize,
        selFontWeight: selCS.fontWeight,
        selColor: selCS.color,
        selOverflow: sel.scrollWidth > sel.clientWidth + 2,
        subDisplay: subCS.display,
        subText: sub.textContent,
        subFontSize: subCS.fontSize,
        subColor: subCS.color,
        chevDisplay: chevCS.display,
        chevColor: chevCS.color,
        entryBg: getComputedStyle(entry).backgroundColor,
        entryOverflow: entry.scrollWidth > entry.clientWidth + 1,
      };
    });
    assert.equal(brandCheck.entryBg, 'rgb(243, 244, 246)');
    await page.locator('.brand-entry').hover();
    await page.waitForFunction(() => getComputedStyle(document.querySelector('.brand-entry')).backgroundColor === 'rgb(253, 236, 238)');
    assert.equal(brandCheck.sbWidth, 184);
    assert.equal(brandCheck.brandBg, 'rgb(255, 255, 255)');
    assert.equal(brandCheck.brandBorderBottom, '1px rgb(229, 231, 235)');
    assert.equal(brandCheck.logoSrc, '/brand-workbench.png?v=20261123brand');
    assert.equal(brandCheck.logoObjectFit, 'contain');
    assert.deepEqual(brandCheck.logoSize, [38, 38]);
    assert.equal(brandCheck.alignedVertically, true);
    assert.equal(brandCheck.selBorderTop, '0px');
    assert.equal(brandCheck.selBg, 'rgba(0, 0, 0, 0)');
    assert.equal(brandCheck.selFontSize, '14px');
    assert.equal(brandCheck.selFontWeight, '600');
    assert.equal(brandCheck.selColor, 'rgb(37, 43, 55)');
    assert.equal(brandCheck.selOverflow, false);
    assert.notEqual(brandCheck.subDisplay, 'none');
    assert.equal(brandCheck.subText, '开发工作台');
    assert.equal(brandCheck.subFontSize, '11px');
    assert.equal(brandCheck.subColor, 'rgb(137, 147, 163)');
    assert.notEqual(brandCheck.chevDisplay, 'none');
    assert.equal(brandCheck.chevColor, 'rgb(152, 162, 179)');
    assert.equal(brandCheck.entryOverflow, false);

    // === Issue 63.3: Bind & Task items moved to upper bar ===
    const layoutBoxes = await page.evaluate(() => {
      const upper = document.querySelector('.chat-task-switcher-bar').getBoundingClientRect();
      const lower = document.querySelector('.chat-conv-meta-bar').getBoundingClientRect();
      const bindBar = document.getElementById('topicBindBar').getBoundingClientRect();
      const title = document.getElementById('chatConvTitle').getBoundingClientRect();
      const inUpper = document.querySelector('.chat-task-switcher-bar').contains(document.getElementById('topicBindBar'));
      return { upper, lower, bindBar, title, inUpper };
    });
    assert.equal(layoutBoxes.inUpper, true, 'topicBindBar must live inside upper .chat-task-switcher-bar');
    assert.ok(layoutBoxes.bindBar.top < layoutBoxes.lower.top, 'topicBindBar must sit visually above lower meta bar');
    assert.ok(layoutBoxes.title.width > 200, 'chat title should have wide space');

    // === Issue 63.1: Summary button always shown; unbound -> disabled + tooltip "未关联任务项" ===
    await page.click('[data-conv-id="conv_general"]');
    const unboundSummary = await page.evaluate(() => {
      const btn = document.getElementById('btnConversationSummary');
      return {
        hidden: btn.hidden,
        visible: btn.offsetParent !== null,
        ariaDisabled: btn.getAttribute('aria-disabled'),
        hasDisabledCls: btn.classList.contains('is-disabled'),
        title: btn.title,
      };
    });
    assert.equal(unboundSummary.hidden, false);
    assert.equal(unboundSummary.visible, true);
    assert.equal(unboundSummary.ariaDisabled, 'true');
    assert.equal(unboundSummary.hasDisabledCls, true);
    assert.equal(unboundSummary.title, '未关联任务项');
    await page.hover('#btnConversationSummary');
    await page.click('#btnConversationSummary', { force: true });
    assert.equal(await page.evaluate(() => document.getElementById('conversationSummaryDialog').open), false);

    // === Issue 63.2: Topic binding checklist selector linked with items ===
    await page.click('[data-conv-id="conv_bound_dev"]');
    await page.click('#topicBindChip');
    assert.equal(await page.inputValue('#topicBindListSelect'), 'dev', 'should auto-select bound checklist (dev)');
    assert.match(await page.textContent('#topicBindTags'), /开发清单 #1/);

    await page.selectOption('#topicBindListSelect', 'list_changelog');
    const clOptionsText = await page.textContent('#topicBindList');
    assert.match(clOptionsText, /名称：交互规范 V2/);
    assert.equal(await page.locator('#topicSrcBar').count(), 0);
    await page.click('#topicBindList .topic-bind-opt:first-child input');
    await page.click('#btnSaveTopicBind');
    await page.waitForFunction(() => !document.getElementById('btnConversationSummary').classList.contains('is-disabled'));
    assert.equal(bindingCalls.length, 1);
    assert.deepEqual(bindingCalls[0].body.source_items, [{ list_id: 'list_changelog', record_id: 'cl_1' }]);
    assert.equal(await page.getAttribute('#btnConversationSummary', 'aria-disabled'), 'false');

    // Re-open topic bind menu: should auto-link to list_changelog and show cl_1 checked
    await page.click('#topicBindChip');
    assert.equal(await page.inputValue('#topicBindListSelect'), 'list_changelog');
    assert.match(await page.textContent('#topicBindTags'), /交互规范 V2/);
    assert.equal(await page.isChecked('#topicBindList input[data-bind-pick="cl_1"]'), true);
    await page.keyboard.press('Escape');

    // === Issue 60: Detail sidebar checklist selector + display fields + inline edit/save/sync ===
    assert.equal(await page.inputValue('#detailListSelect'), 'list_changelog');
    assert.equal(await page.inputValue('#detailItemSelect'), 'cl_1');
    const detailKeys = await page.$$eval('#detailPanelBody .src-kv .detail-k', els => els.map(e => e.textContent.trim()));
    assert.deepEqual(detailKeys, ['名称', '说明', '状态'], 'must show only configured display fields in order');

    await page.fill('#detailPanelBody [data-detail-edit-name="说明"]', '行内编辑后说明');
    await page.selectOption('#detailPanelBody [data-detail-edit-name="状态"]', '已完成');
    await Promise.all([
      page.waitForResponse(r => r.url().endsWith('/api/lists/list_changelog/records/cl_1') && r.request().method() === 'POST'),
      page.waitForResponse(r => r.url().endsWith('/api/lists/list_changelog/sync') && r.request().method() === 'POST'),
      page.click('#btnDetailInlineSave'),
    ]);
    await page.waitForFunction(() => document.querySelector('#detailPanelBody [data-detail-edit-name="说明"]')?.value === '行内编辑后说明');
    assert.equal(recordSaveCalls.length, 1);
    assert.deepEqual(recordSaveCalls[0], { listId: 'list_changelog', recordId: 'cl_1', fields: { '说明': '行内编辑后说明', '状态': '已完成' } });
    assert.ok(syncCalls.includes('list_changelog'), 'saving inline edits must trigger background sync');

    // Switch to read-only list in detail sidebar: no Save button
    await page.selectOption('#detailListSelect', 'list_readonly');
    await page.waitForSelector('#detailPanelBody .src-kv');
    assert.equal(await page.locator('#btnDetailInlineSave').count(), 0);
    assert.match(await page.textContent('#detailPanelBody'), /不可直接改写/);

    // === Issue 62: Wider modal + auto-refresh checklist items on switch + dev-doc rotate ===
    await page.click('#btnNewConvThread');
    await page.waitForSelector('#dispatchModal', { state: 'visible' });
    const modalWidth = await page.$eval('#dispatchModal .modal-card', el => el.getBoundingClientRect().width);
    assert.ok(modalWidth >= 700, `modal-card width expected >= 700px, got ${modalWidth}`);

    // Switch checklist inside dispatch modal -> items MUST immediately be visible & belong to new checklist
    await page.selectOption('#dispListSelect', 'list_changelog');
    const dispListVisible = await page.evaluate(() => !document.getElementById('dispPickList').hidden);
    const dispListText = await page.textContent('#dispPickList');
    assert.equal(dispListVisible, true, 'dispPickList must open/refresh immediately after changing dispListSelect');
    assert.match(dispListText, /交互规范 V2/);
    assert.doesNotMatch(dispListText, /首页权限适配/);

    await page.selectOption('#dispListSelect', 'dev');
    assert.match(await page.textContent('#dispPickList'), /首页权限适配/);

    // Private cloud doc regenerate check
    const dispRotateTitle = await page.getAttribute('#dispDevDocCard [data-action="rotate-dev-doc"]', 'title');
    assert.match(dispRotateTitle, /立即生成新文档/);
    await page.click('#dispDevDocCard [data-action="rotate-dev-doc"]');
    await page.waitForFunction(() => document.getElementById('dispDevDocStatus').textContent.includes('dox_rotated_1'));
    assert.equal(rotateCalls, 1);
    assert.match(await page.textContent('#settingsDevDocStatus'), /dox_rotated_1/);
    await page.click('#btnCloseDispatchModal');

    // === Issue 61: Project management header tabs on left, title+desc on right ===
    await page.click('.nav-item[data-view="project-settings"]');
    await page.waitForSelector('.proj-mgmt-head');
    const pmLayout = await page.evaluate(() => {
      const tabs = document.getElementById('projMgmtTabs');
      const titleWrap = document.querySelector('.proj-mgmt-title-wrap');
      const head = document.querySelector('.proj-mgmt-head');
      const children = Array.from(head.children);
      return {
        domOrderOk: children.indexOf(tabs) < children.indexOf(titleWrap),
        tabsX: tabs.getBoundingClientRect().left,
        titleX: titleWrap.getBoundingClientRect().left,
      };
    });
    assert.equal(pmLayout.domOrderOk, true, 'projMgmtTabs should precede proj-mgmt-title-wrap in DOM');
    assert.ok(pmLayout.tabsX < pmLayout.titleX, `tabsX (${pmLayout.tabsX}) should be left of titleX (${pmLayout.titleX})`);

    // Issues 65–66: filtered member and group candidates submit the selected ID.
    await page.click('#projMgmtTabs [data-ptab="members"]');
    const member = page.locator('#projMemberSearch');
    await member.fill('找不到');
    await page.getByText('未找到该人员，请先让管理员添加人员', { exact: true }).waitFor();
    await member.fill('ou_member_test_2');
    await page.locator('#projMemberCandidates button[data-lookup-id="ou_member_test_2"]').click();
    await page.click('#projMemberAddForm button[type="submit"]');
    await page.waitForFunction(() => !document.querySelector('#projMemberSearch').value);
    assert.deepEqual(projectWrites[0].member_ids, ['ou_member_test_2']);

    await page.click('#btnProjAdminAdd');
    await page.fill('#projFName', '测试项目');
    await page.fill('#projGroupSearch', '泰和');
    await page.locator('#projGroupCandidates [data-lookup-id="oc_search_match"]').waitFor();
    assert.equal(await page.locator('#projGroupCandidates button').count(), 2);
    assert.equal(await page.locator('#projGroupCandidates [data-lookup-id="oc_search_used"]').isDisabled(), true);
    await page.locator('#projGroupCandidates [data-lookup-id="oc_search_match"]').click();
    await page.locator('#projBackgroundUpload').setInputFiles([
      {name:'scope.md',mimeType:'text/markdown',buffer:Buffer.from('# ERP')},
      {name:'description.pdf',mimeType:'application/pdf',buffer:Buffer.from('%PDF-1.5')},
    ]);
    await page.locator('#projBackgroundFiles').getByText('description.pdf', {exact:false}).waitFor();
    await page.click('#projFSave');
    await page.waitForFunction(() => document.querySelector('#projMgmtTitle').textContent !== '新建项目');
    assert.equal(projectWrites[1].group_chat_id, 'oc_search_match');
    assert.deepEqual(projectWrites[1].files, ['scope.md','description.pdf']);

    await page.click('#projMgmtTabs [data-ptab="basic"]');
    await page.locator('[data-background-view="old-background"]').click();
    await page.locator('#filePreviewBody').getByText('SAP 实施范围', {exact:false}).waitFor();
    await page.click('#filePreviewClose');
    await page.locator('[data-background-remove="old-background"]').click();
    await page.locator('#projBackgroundUpload').setInputFiles({name:'new-scope.md',mimeType:'text/markdown',buffer:Buffer.from('SAP 新范围')});
    await page.click('#projFSave');
    await page.locator('[data-background-view="new-0"]').waitFor();
    assert.deepEqual(projectWrites[2].remove_background_ids, ['old-background']);
    assert.deepEqual(projectWrites[2].files, ['new-scope.md']);

    // Issues 67, 69, 70: one binding panel, full title width, personal settings shortcut.
    await page.click('.nav-item[data-view="conversations"]');
    await page.click('[data-conv-id="conv_bound_dev"]');
    const chatTitle = page.locator('#chatConvTitle');
    const titleWidth = (await chatTitle.boundingBox()).width;
    assert.match(await chatTitle.getAttribute('title'), /验证会话顶部区域宽松度与标题展示空间/);
    await chatTitle.click();
    const editWidth = (await chatTitle.locator('input').boundingBox()).width;
    assert.ok(Math.abs(editWidth - titleWidth) <= 2);
    await chatTitle.locator('input').press('Escape');
    await page.click('#topicBindChip');
    await page.locator('#topicBindList [data-open-bound-record="cl_1"]').click();
    await page.waitForSelector('#glBody [data-rec="cl_1"]');
    assert.equal(await page.inputValue('#glSearch'), '交互规范 V2');
    await page.click('.nav-item[data-view="conversations"]');
    await page.click('[data-conv-id="conv_general"]');
    assert.match(await page.getAttribute('#chatAssigneeMeta', 'title'), /会话协同人员范围/);
    assert.match(await page.textContent('#chatDevHost'), /开发环境：未配置/);
    await page.click('#chatDevConfig');
    await page.waitForSelector('#settingsPaneProjectCfg #pcSubDev.active #cfgServerHost', { state: 'visible' });

    // Issue 64: save two different credentials, then create or update a private document.
    devDoc = {exists: false, url: ''};
    await page.evaluate(() => loadProjectDevDoc());
    await page.getByRole('button', {name: '生成文档', exact: true}).waitFor();
    await page.locator('#cfgAddCredential').click();
    let card = page.locator('#cfgCredentials .server-credential').last();
    await card.locator('[data-credential="username"]').fill('test-password-user');
    await card.locator('[data-credential="password"]').fill('fictional-password');
    await page.locator('#cfgAddCredential').click();
    card = page.locator('#cfgCredentials .server-credential').last();
    await card.locator('[data-credential="type"]').selectOption('ssh_key');
    await card.locator('[data-credential="username"]').fill('test-key-user');
    await card.locator('[data-credential="ssh_key"]').fill('fictional-key');
    await page.locator('#pcDevDocSave').click();
    assert.equal(privateDocWrites.length, 0, 'save the project profile before generating a doc');
    await page.locator('#btnSaveAllSettings').click();
    await page.waitForSelector('#cfgCredentials [data-credential-id="test-1"]');
    assert.deepEqual(personalProfile.server.credentials.map(x => x.type), ['password', 'ssh_key']);
    assert.equal(await page.locator('#cfgCredentials [data-credential-id="test-1"] [data-credential="ssh_key"]').inputValue(), '');
    await page.locator('#pcDevDocSave').click();
    await page.waitForSelector('#pcDevDocStatus a[href$="/generatedDemo"]');
    assert.deepEqual(privateDocWrites[0], {url: '', confirm: false});
    rejectDocUpdate = true;
    await page.locator('#pcDevDocSave').click();
    assert.match(dialogs.at(-1), /确定更新文档吗/);
    assert.equal(privateDocWrites.length, 1);
    rejectDocUpdate = false;
    await page.locator('#pcDevDocURL').fill('https://feishu.cn/docx/customDemo');
    await page.locator('#pcDevDocSave').click();
    await page.waitForSelector('#pcDevDocStatus a[href$="/customDemo"]');
    assert.deepEqual(privateDocWrites[1], {url: 'https://feishu.cn/docx/customDemo', confirm: true});

    // Issue 75: AI hints do not save a draft until the user confirms.
    const previousSaves = savedProfiles;
    rejectIncomplete = true;
    await page.locator('#pcConnectionNotes').fill('SAP 主机：test.invalid');
    await page.locator('#btnSaveAllSettings').click();
    await page.waitForFunction(() => !document.getElementById('btnSaveAllSettings').disabled);
    assert.match(dialogs.at(-1), /SAP 系统编号/);
    assert.equal(savedProfiles, previousSaves);
    rejectIncomplete = false;
    await page.locator('#btnSaveAllSettings').click();
    await page.waitForFunction(() => !document.getElementById('btnSaveAllSettings').disabled);
    assert.equal(savedProfiles, previousSaves + 1);
    assert.equal(personalProfile.connection_notes, 'SAP 主机：test.invalid');

    checkUnavailable = true;
    await page.locator('#pcConnectionNotes').fill('SAP 登录方式：SSO');
    await page.locator('#btnSaveAllSettings').click();
    await page.waitForFunction(() => !document.getElementById('btnSaveAllSettings').disabled);
    assert.match(dialogs.at(-1), /暂时无法完成 AI 检查/);
    assert.equal(savedProfiles, previousSaves + 2);
    assert(checkedDrafts >= 4);

    await page.click('.nav-item[data-view="conversations"]');
    await page.click('#btnNewConvThread');
    await page.locator('#dispBackgroundBrief').click();
    await page.waitForFunction(() => document.getElementById('dispPrompt').value.includes('SAP 实施范围与数据接口'));
    await page.click('#btnCloseDispatchModal');

    // Mobile viewport check (390x844)
    await page.setViewportSize({ width: 390, height: 844 });
    await page.click('.nav-item[data-view="conversations"]');
    const overflow = await page.evaluate(() => {
      const top = document.querySelector('.chat-task-switcher-bar');
      return top ? top.scrollWidth - top.clientWidth : 0;
    });
    assert.ok(overflow <= 2, `mobile header horizontal overflow too large: ${overflow}px`);
    const mobileThreadList = await page.evaluate(() => {
      const back = document.getElementById('mBackToThreads');
      if (back && document.body.classList.contains('m-conv-chat')) back.click();
      const list = document.getElementById('convThreadsList');
      const items = [...document.querySelectorAll('#convThreadsList .thread-item')];
      const first = items[0];
      const second = items[1];
      const cs = first ? getComputedStyle(first) : null;
      return {
        listOverflow: list ? list.scrollWidth - list.clientWidth : 999,
        count: items.length,
        borderWidth: cs?.borderTopWidth,
        borderStyle: cs?.borderTopStyle,
        paddingLeft: cs?.paddingLeft,
        gap: first && second ? second.getBoundingClientRect().top - first.getBoundingClientRect().bottom : 0,
      };
    });
    assert.ok(mobileThreadList.count >= 2, 'mobile thread list should show cards');
    assert.ok(mobileThreadList.listOverflow <= 1, `mobile thread list overflowed horizontally: ${mobileThreadList.listOverflow}`);
    assert.equal(mobileThreadList.borderWidth, '1px', 'mobile thread card border width should be 1px');
    assert.equal(mobileThreadList.borderStyle, 'solid', 'mobile thread card border style should be solid');
    assert.equal(mobileThreadList.paddingLeft, '10px', 'mobile thread card side padding should be 10px');
    assert.ok(mobileThreadList.gap >= 5.5, 'mobile thread cards should keep >= 6px gap');

    assert.deepEqual(errors, [], `unexpected runtime errors: ${errors.join('; ')}`);
    console.log('PASS: workbench conversation and project management regression (60–67, 69–70, 75, 77, 78)');
  } finally {
    await browser.close();
    staticServer.close();
  }
})();
