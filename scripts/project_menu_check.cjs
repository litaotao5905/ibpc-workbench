// Exercise project menu management with the real UI and synthetic HTTP responses.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');

const root = path.resolve(__dirname, '../web');
const server = http.createServer((request, response) => {
  const { pathname } = new URL(request.url, 'http://localhost');
  const file = path.resolve(root, '.' + (pathname === '/' ? '/index.html' : pathname));
  if (!file.startsWith(root + path.sep) || !fs.existsSync(file) || !fs.statSync(file).isFile()) {
    response.writeHead(404).end();
    return;
  }
  const types = { '.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html' };
  response.setHeader('Content-Type', types[path.extname(file)] || 'application/octet-stream');
  fs.createReadStream(file).pipe(response);
});

function deferred() {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  return { promise, resolve };
}

async function main() {
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_PATH,
    args: ['--no-sandbox', '--disable-dev-shm-usage', '--no-zygote', '--single-process'],
  });
  try {
    const page = await browser.newPage();
    page.setDefaultTimeout(7000);
    await page.addInitScript(() => {
      if (window === window.top) localStorage.setItem('ibpc_selected_project_id', 'alpha');
    });
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    page.on('dialog', dialog => dialog.accept());
    const link = 'https://example.feishu.cn/base/base123?table=tbl123';
    const menus = {
      alpha: [{ id: 'same', name: '甲项目菜单', source_url: link }],
      default: [{ id: 'same', name: '默认菜单', source_url: link }, { id: 'second', name: '第二菜单' }],
      beta: [{ id: 'same', name: '乙项目菜单', source_url: link }],
    };
    let failDefault = true;
    let delayBetaList = true;
    let delayDefaultData = true;
    const betaListStarted = deferred();
    const betaListRelease = deferred();
    const betaListSent = deferred();
    const defaultDataStarted = deferred();
    const defaultDataRelease = deferred();
    const defaultDataSent = deferred();
    const oldSearch = deferred();
    const releaseOldSearch = deferred();
    const searched = [];
    let pins = [];
    const writes = [];
    const managedReads = [];
    await page.route('**/api/**', async route => {
      const req = route.request();
      const url = new URL(req.url());
      const header = req.headers()['x-workbench-project'];
      const projectId = header || 'default';
      const method = req.method();
      const reply = data => route.fulfill({ json: { code: 0, data } });
      const menu = menus[projectId];
      if (url.pathname === '/api/lists' && method === 'GET') {
        if (url.searchParams.has('manage')) {
          managedReads.push(header);
          if (projectId === 'default' && failDefault) {
            failDefault = false;
            return route.fulfill({ status: 503, json: { code: 503, msg: '测试失败' } });
          }
          if (projectId === 'beta' && delayBetaList) {
            delayBetaList = false;
            betaListStarted.resolve();
            await betaListRelease.promise;
            await reply({ lists: menu });
            betaListSent.resolve();
            return;
          }
        }
        return reply({ lists: menu });
      }
      if (url.pathname.endsWith('/data') && url.pathname.startsWith('/api/lists/')) {
        if (projectId === 'default' && delayDefaultData) {
          delayDefaultData = false;
          defaultDataStarted.resolve();
          await defaultDataRelease.promise;
          await reply({ fields: [{ name: '默认字段', type: 1 }] });
          defaultDataSent.resolve();
          return;
        }
        return reply({ fields: [{ name: projectId + '字段', type: 1 }] });
      }
      if (method !== 'GET' && url.pathname.startsWith('/api/lists')) {
        writes.push([method, url.pathname, header, req.postDataJSON()]);
        const body = req.postDataJSON();
        const id = url.pathname.split('/')[3];
        if (url.pathname === '/api/lists-reorder') menus[projectId] = body.ids.map(id => menu.find(def => def.id === id));
        else if (method === 'POST') menu.push({ id: 'new', name: body.name, source_url: body.url });
        else if (method === 'PUT') menu.find(def => def.id === id).name = body.name;
        else if (method === 'DELETE') menus[projectId] = menu.filter(def => def.id !== id);
        return reply({});
      }
      if (url.pathname === '/api/comm-chats/candidates') {
        const query = url.searchParams.get('q') || '';
        searched.push(query);
        if (query === '旧关键词') {
          oldSearch.resolve();
          await releaseOldSearch.promise;
          return reply([{ chat_id: 'oc_old', name: '过期搜索结果' }]);
        }
        return reply(query ? [{ chat_id: 'oc_new', name: '最新搜索结果' }] : [{ chat_id: 'oc_default', name: '默认候选群' }]);
      }
      if (url.pathname === '/api/comm-chats') {
        if (method === 'PUT') pins = req.postDataJSON().chats.map(chat => ({ ...chat, in_chat: true, unread: 0 }));
        return reply(pins);
      }
      if (url.pathname.startsWith('/api/comm-chats/')) return reply({ messages: [] });
      const responses = {
        '/api/auth/me': { open_id: 'test', name: '验收', role: 'admin' },
        '/api/projects': [
          { id: 'alpha', name: '甲项目', can_manage: true },
          { id: 'default', name: '默认项目', can_manage: true },
          { id: 'beta', name: '乙项目', can_manage: true },
        ],
        '/api/config': { server: { mock: true }, developer: {}, bitable: { enabled: false }, feishu: {} },
        '/api/conversations': [],
        '/api/feishu/chats': [],
        '/api/list-items': { items: [] },
      };
      return reply(responses[url.pathname] || {});
    });

    await page.goto('http://127.0.0.1:' + server.address().port);
    let reloads = 0;
    page.on('framenavigated', frame => { if (frame === page.mainFrame()) reloads++; });
    await page.locator('#navLists').getByText('甲项目菜单').waitFor();
    await page.locator('[data-view="project-settings"]').click();
    const select = id => page.locator(`[data-pm-id="${id}"]`).click();
    const table = page.locator('#glAdminTable');
    const row = id => table.locator(`[data-gl-id="${id}"]`);
    const edit = id => row(id).getByRole('button', { name: '编辑' }).click();
    const name = page.locator('#glFName');
    await page.locator('#projMgmtTabs [data-ptab="lists"]').click();
    await table.getByText('甲项目菜单').waitFor();
    await select('beta');
    await betaListStarted.promise;
    await table.getByText('正在加载菜单').waitFor();
    assert.equal(await table.getByText('甲项目菜单').count(), 0);
    await select('default');
    await table.getByText('加载菜单失败').waitFor();
    await table.getByRole('button', { name: '重试' }).click();
    await table.getByText('默认菜单').waitFor();
    assert.deepEqual(managedReads.slice(-3), ['beta', undefined, undefined]);
    betaListRelease.resolve();
    await betaListSent.promise;
    await page.evaluate(() => loadLists());
    await table.getByText('默认菜单').waitFor();

    await edit('same');
    await defaultDataStarted.promise;
    await select('beta');
    await table.getByText('乙项目菜单').waitFor();
    await edit('same');
    await name.waitFor();
    assert.equal(await name.inputValue(), '乙项目菜单');
    defaultDataRelease.resolve();
    await defaultDataSent.promise;
    await page.waitForFunction(() => document.getElementById('glFTitle').options.length === 2);
    assert.match(await page.locator('#glFTitle').innerText(), /beta字段/);
    await name.fill('乙菜单已改名');
    await page.locator('#glFSave').click();
    await table.getByText('乙菜单已改名').waitFor();

    await select('default');
    await table.getByText('默认菜单').waitFor();
    assert.equal(await page.locator('#glAdminForm').isHidden(), true);
    await page.locator('#glAdminAdd').click();
    await name.fill('新增菜单');
    await page.locator('#glFUrl').fill(link);
    await page.locator('#glFSave').click();
    await table.getByText('新增菜单').waitFor();
    await edit('same');
    await name.fill('已改名菜单');
    await page.locator('#glFSave').click();
    await table.getByText('已改名菜单').waitFor();
    await row('new').getByRole('button', { name: '上移' }).click();
    await page.waitForFunction(() => document.querySelectorAll('#glAdminTable tbody tr')[1]?.dataset.glId === 'new');
    await row('new').getByRole('button', { name: '删除' }).click();
    await row('new').waitFor({ state: 'detached' });
    await table.getByText('已改名菜单').waitFor();
    assert.deepEqual(writes.map(([method, url, header]) => [method, url, header]), [
      ['PUT', '/api/lists/same', 'beta'],
      ['POST', '/api/lists', undefined],
      ['PUT', '/api/lists/same', undefined],
      ['POST', '/api/lists-reorder', undefined],
      ['DELETE', '/api/lists/new', undefined],
    ]);
    assert.equal(writes[2][3].url, '');
    assert.deepEqual(writes[3][3].ids, ['same', 'new', 'second']);
    assert.deepEqual(await page.evaluate(() => state.lists.map(def => def.name)), ['甲项目菜单']);
    assert.match(await page.locator('#navLists').innerText(), /甲项目菜单/);
    assert.equal(await page.locator('#sbProjectSelect').inputValue(), 'alpha');
    assert.equal(await page.locator('[data-pm-id="alpha"] .proj-mgmt-item-tag').innerText(), '当前');

    await select('alpha');
    await table.getByText('甲项目菜单').waitFor();
    await edit('same');
    await name.fill('甲菜单已改名');
    await page.locator('#glFSave').click();
    await table.getByText('甲菜单已改名').waitFor();
    await page.locator('#navLists').getByText('甲菜单已改名').waitFor();
    assert.equal(writes.at(-1)[2], 'alpha');
    menus.alpha[0].name = '甲菜单已刷新';
    await page.evaluate(() => loadLists());
    await table.getByText('甲菜单已刷新').waitFor();
    await page.locator('#navLists').getByText('甲菜单已刷新').waitFor();
    await page.locator('#glAdminAdd').click();
    await name.fill('尚未保存');
    await page.locator('#projMgmtTabs [data-ptab="basic"]').click();
    assert.equal(await page.locator('#glAdminForm').isHidden(), true);
    await page.locator('#projMgmtTabs [data-ptab="lists"]').click();
    await page.locator('#glAdminAdd').click();
    assert.equal(await name.inputValue(), '');
    await page.locator('[data-view="system-settings"]').first().click();
    assert.equal(await page.locator('#glAdminForm').isHidden(), true);
    await page.evaluate(() => switchView('settings'));
    await page.locator('#settingsTabs [data-tab="projectCfg"]').click();
    await page.locator('[data-pc-tab="comm"]').click();
    const pcSearch = page.locator('#pcSubComm [data-comm-search]');
    const hint = '输入群名关键词搜索你参与的飞书群';
    const pcResults = page.locator('#pcSubComm [data-comm-results]');
    await pcResults.getByText(hint).waitFor();
    assert.equal(await pcSearch.inputValue(), '');
    assert.equal(await pcResults.locator('[data-comm-edit="add"]').count(), 0);
    assert.deepEqual(searched, []);
    await pcSearch.fill('旧关键词');
    await oldSearch.promise;
    await pcSearch.fill('新关键词');
    await pcSearch.evaluate(input => input.setSelectionRange(1, 1));
    const candidate = page.locator('#pcSubComm [data-comm-results]').getByText('最新搜索结果');
    await candidate.waitFor();
    assert.deepEqual(await pcSearch.evaluate(input => [input === document.activeElement, input.value, input.selectionStart]), [true, '新关键词', 1]);
    await page.locator('#pcSubComm [data-comm-edit="add"]').click();
    await page.locator('#pcSubComm [data-comm-pins]').getByText('最新搜索结果').waitFor();
    assert.equal(await pcSearch.inputValue(), '新关键词');

    await pcSearch.fill('   ');
    await pcResults.getByText(hint).waitFor();
    assert.equal(await pcResults.locator('[data-comm-edit="add"]').count(), 0);
    const oldResponse = page.waitForResponse(response => new URL(response.url()).searchParams.get('q') === '旧关键词');
    releaseOldSearch.resolve();
    await oldResponse;
    await pcResults.getByText(hint).waitFor();
    assert.equal(await page.getByText('过期搜索结果').count(), 0);
    await page.evaluate(async () => {
      switchView('conversations');
      applyDetailTab('comm');
      await loadCommChats();
      await openCommManage();
    });
    const sideSearch = page.locator('#commPanel [data-comm-search]');
    const sideResults = page.locator('#commPanel [data-comm-results]');
    await sideResults.getByText(hint).waitFor();
    assert.equal(await sideSearch.inputValue(), '');
    assert.equal(await sideResults.locator('[data-comm-edit="add"]').count(), 0);
    assert.deepEqual(searched, ['旧关键词', '新关键词']);
    await sideSearch.fill('侧栏');
    await sideSearch.evaluate(input => input.setSelectionRange(1, 1));
    await page.evaluate(() => renderCommChats());
    await page.waitForFunction(() => document.querySelector('#commPanel [data-comm-results]').textContent.includes('没有其他可添加的群'));
    assert.deepEqual(await sideSearch.evaluate(input => [input === document.activeElement, input.value, input.selectionStart]), [true, '侧栏', 1]);
    await sideSearch.fill('');
    await sideResults.getByText(hint).waitFor();
    assert.equal(await sideResults.locator('[data-comm-edit="add"]').count(), 0);
    assert.deepEqual(searched, ['旧关键词', '新关键词', '侧栏']);
    assert.equal(reloads, 0);
    assert.deepEqual(errors, []);
    console.log('Project menu management and communication chat search browser checks passed');
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => server.close());
