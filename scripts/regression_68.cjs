// Synthetic workbench regression check for issue 68. No production data touched.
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
    const page = await context.newPage();
    const pageErrors = [];
    page.on('pageerror', err => pageErrors.push(err.message));

    let catalogRequests = 0;
    let workspaceRequests = [];
    const browserFailures = (route) => route.fulfill({status: 502, contentType: 'text/html', body: '<html>Bad Gateway</html>'});
    await page.route('**/api/**', async route => {
      const url = new URL(route.request().url());
      const ok = data => route.fulfill({json: {code: 0, data}});
      switch (url.pathname) {
        case '/api/auth/me': return ok({open_id: 'ou_test', name: '测试用户', role: 'admin'});
        case '/api/projects': return ok([{id: 'default', name: '演示项目', can_manage: true}]);
        case '/api/config': return ok({developer: {}, bitable: {}, feishu: {}, server: {mock: true}});
        case '/api/conversations': return ok([{id: 'conv_68', title: '目录测试会话', message_count: 1}]);
        case '/api/conversations/conv_68/messages': return ok([]);
        case '/api/workspace/links': return ok([{
          id: 'wiki', source: 'wiki', kind: 'node', name: '项目知识库', space_id: 'space_demo',
          token: 'node_demo', url: 'https://example.feishu.cn/wiki/node_demo', is_global: true,
        }]);
        case '/api/workspace/browse':
          workspaceRequests.push(Object.fromEntries(url.searchParams));
          if (workspaceRequests.length === 1) return browserFailures(route);
          if (workspaceRequests.length === 2) return route.fulfill({status: 202, json: {code: 0, loading: true}});
          return route.fulfill({json: {code: 0, data: [{
            source: 'wiki', kind: 'node', token: 'example_doc', name: '项目目录测试文档',
            url: 'https://example.feishu.cn/wiki/example_doc',
          }], updated_at: new Date().toISOString()}});
        case '/api/config-center/catalog':
          assert.equal(url.searchParams.get('stream'), '1');
          catalogRequests++;
          if (catalogRequests === 1 || catalogRequests === 3) return browserFailures(route);
          return route.fulfill({contentType: 'application/x-ndjson', body: [
            JSON.stringify({type: 'progress', message: '正在读取配置清单…'}),
            JSON.stringify({type: 'result', status: 200, response: {code: 0, data: {ai_ready: false, items: [
              {id: 'me.dev', group: '个人', name: '项目开发机配置', state: 'ok', state_text: '已配置', settings: 'personal:projectCfg'},
            ]}}}),
          ].join('\n') + '\n'});
        default: return ok({});
      }
    });

    await page.goto(baseUrl);
    await page.click('.nav-item[data-view="config-center"]');
    const catalog = page.locator('#ccCatalog');
    await catalog.getByText(/工作台网关暂时无法加载配置清单/).waitFor();
    await catalog.getByRole('button', {name: '重试'}).click();
    await catalog.getByText('项目开发机配置').waitFor();
    await page.locator('#ccRefresh').click();
    await catalog.getByRole('button', {name: '重试'}).waitFor();
    assert.equal(await catalog.getByText('项目开发机配置').count(), 1, 'retain last good catalog during gateway outage');
    await catalog.getByRole('button', {name: '重试'}).click();
    await catalog.getByRole('button', {name: '重试'}).waitFor({state: 'hidden'});

    await page.click('.nav-item[data-view="conversations"]');
    await page.locator('.thread-item[data-conv-id="conv_68"]').click();
    await page.locator('[data-dtab="workspace"]').click();
    const workspace = page.locator('#workspacePanel');
    await workspace.getByText('项目知识库').waitFor();
    await workspace.locator('[data-ws-toggle]').first().click();
    await workspace.getByText(/工作台网关暂时无法读取飞书目录/).waitFor();
    await workspace.getByRole('button', {name: '重试'}).click();
    await workspace.getByText('项目目录测试文档').waitFor();
    assert.equal(workspaceRequests.length, 3);
    assert(workspaceRequests.every(query => query.async === '1'));
    assert.equal(workspaceRequests[1].refresh, 'true');
    assert.equal(workspaceRequests[2].refresh, undefined, 'poll must not enqueue a refresh');
    assert.deepEqual(pageErrors, []);
    console.log('PASS: early catalog progress transport, friendly 502 messages, retry with preserved catalog, async workspace poll.');
  } finally {
    await browser.close();
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
}).finally(() => staticServer.close());
