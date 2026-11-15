// Configuration chat browser checks using local assets and synthetic APIs only.
const assert = require('node:assert/strict');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');

const root = path.resolve(__dirname, '../web');
const staticServer = http.createServer((request, response) => {
  const pathname = new URL(request.url, 'http://localhost').pathname;
  const file = path.resolve(root, '.' + (pathname === '/' ? '/index.html' : pathname));
  if (!file.startsWith(root + path.sep) || !fs.existsSync(file)) {
    response.writeHead(404).end();
    return;
  }
  const types = { '.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html' };
  response.setHeader('Content-Type', types[path.extname(file)] || 'application/octet-stream');
  fs.createReadStream(file).pipe(response);
});

const proposal = {
  id: 'p71',
  action: 'update',
  item_name: '开发机',
  summary: '主机改为 example.test',
  diff: [{ path: 'server.host', before: 'old.example.test', after: 'example.test' }],
};
const longReply = Array.from({ length: 24 }, (_, i) => `第 ${i + 1} 段配置说明`).join('\n\n');
const longQuestion = Array.from({ length: 24 }, (_, i) => `第 ${i + 1} 条需求`).join('\n');

(async () => {
  await new Promise(resolve => staticServer.listen(0, '127.0.0.1', resolve));
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_PATH,
    args: ['--no-sandbox', '--disable-dev-shm-usage', '--no-zygote', '--single-process'],
  });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    const errors = [];
    const chatRequests = [];
    let applies = 0;
    page.on('pageerror', error => errors.push(error.message));
    await page.route('**/api/**', route => {
      const request = route.request();
      const url = new URL(request.url());
      if (url.pathname === '/api/config-center/chat') {
        chatRequests.push({
          contentType: request.headers()['content-type'],
          body: request.postDataBuffer().toString(),
        });
        if (chatRequests.length === 1) {
          return route.fulfill({ status: 502, contentType: 'text/html', body: 'Bad Gateway' });
        }
        const data = chatRequests.length === 2 ? { reply: longReply, proposals: [proposal] } : { reply: '收到后续需求' };
        return route.fulfill({
          contentType: 'application/x-ndjson',
          body: JSON.stringify({ type: 'result', status: 200, response: { code: 0, data } }) + '\n',
        });
      }
      if (url.pathname.endsWith('/apply')) applies++;
      const responses = {
        '/api/auth/me': { open_id: 'test', name: '验收', role: 'admin' },
        '/api/projects': [{ id: 'default', name: '测试项目', can_manage: true }],
        '/api/lists': { lists: [] },
        '/api/conversations': [],
        '/api/list-items': { items: [] },
        '/api/config': { server: { mock: true }, developer: {}, bitable: { enabled: false }, feishu: {} },
        '/api/config-center/catalog': { items: [], ai_ready: true },
      };
      return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ code: 0, data: responses[url.pathname] || {} }) });
    });
    await page.goto('http://127.0.0.1:' + staticServer.address().port);
    await page.locator('[data-view="config-center"]').click();

    const composer = page.locator('#ccText');
    await composer.evaluate(node => {
      const clipboard = new DataTransfer();
      clipboard.items.add(new File(['synthetic png'], '截图.png', { type: 'image/png' }));
      node.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: clipboard }));
    });
    const chooserWait = page.waitForEvent('filechooser');
    await page.getByRole('button', { name: '添加附件' }).click();
    const chooser = await chooserWait;
    await chooser.setFiles([
      { name: '部署.md', mimeType: 'text/markdown', buffer: Buffer.from('# SSH host example.test') },
      { name: '不用的.txt', mimeType: 'text/plain', buffer: Buffer.from('remove me') },
    ]);
    await page.getByRole('button', { name: '移除 不用的.txt' }).click();
    assert.equal(await page.locator('#ccFiles .cc-file').count(), 2);
    await composer.fill(longQuestion);
    await page.locator('#ccSend').click();
    await page.locator('.cc-msg-ai .cc-err').getByText(/网关暂时无法完成/).waitFor();
    assert.equal(await composer.inputValue(), longQuestion);
    assert.equal(await page.locator('#ccFiles .cc-file').count(), 2);
    await page.locator('#ccSend').click();
    await page.locator('[data-cc-prop="p71"]').waitFor();
    await page.waitForFunction(() => document.querySelector('#ccFiles').hidden);

    for (const { contentType, body } of chatRequests) {
      assert.match(contentType, /^multipart\/form-data; boundary=/);
      assert.match(body, /name="request"/);
      assert.match(body, /filename="截图.png"/);
      assert.match(body, /filename="部署.md"/);
      assert.doesNotMatch(body, /不用的.txt/);
    }
    assert.equal(applies, 0);
    const lastUser = page.locator('.cc-msg-user').last();
    assert.equal(await lastUser.locator('.cc-sent-files li').count(), 2);
    const userFold = lastUser.getByRole('button', { name: '展开全文' });
    await userFold.click();
    assert.equal(await lastUser.getByRole('button', { name: '收起' }).getAttribute('aria-expanded'), 'true');
    const assistant = page.locator('.cc-msg-ai').last();
    await assistant.getByRole('button', { name: '展开全文' }).click();
    assert.equal(await assistant.getByRole('button', { name: '收起' }).getAttribute('aria-expanded'), 'true');
    await assistant.getByRole('button', { name: '收起' }).click();
    assert.equal(await assistant.getByRole('button', { name: '展开全文' }).getAttribute('aria-expanded'), 'false');

    await composer.fill('继续整理');
    await page.locator('#ccSend').click();
    await page.getByText('收到后续需求', { exact: true }).waitFor();
    assert.equal(chatRequests.length, 3);
    assert.match(chatRequests[2].contentType, /^application\/json/);
    const history = JSON.parse(chatRequests[2].body).messages;
    assert.equal(history.filter(message => message.content.includes('部署.md')).length, 1);
    assert(!chatRequests[2].body.includes('# SSH host example.test'));
    assert.equal(await page.locator('.cc-msg-user').nth(1).getByRole('button', { name: '收起' }).getAttribute('aria-expanded'), 'true');

    const shortLayout = await page.evaluate(() => {
      const box = document.getElementById('ccMsgs').getBoundingClientRect();
      const userBubbles = document.querySelectorAll('.cc-msg-user .cc-bubble');
      const shortUser = userBubbles[2].getBoundingClientRect();
      const aiBubble = document.querySelectorAll('.cc-msg-ai .cc-bubble')[1].getBoundingClientRect();
      const foldedUser = userBubbles[0].getBoundingClientRect();
      return {
        boxWidth: box.width,
        boxLeft: box.left,
        shortLeft: shortUser.left,
        shortWidth: shortUser.width,
        shortHeight: shortUser.height,
        aiLeft: aiBubble.left,
        foldedWidth: foldedUser.width,
        overflowX: document.getElementById('ccMsgs').scrollWidth > document.getElementById('ccMsgs').clientWidth,
      };
    });
    assert(Math.abs(shortLayout.shortLeft - shortLayout.aiLeft) <= 2, `user bubble should align left with AI (${shortLayout.shortLeft} vs ${shortLayout.aiLeft})`);
    assert(shortLayout.shortWidth < shortLayout.boxWidth * 0.4, `short user bubble should fit content (${shortLayout.shortWidth} / ${shortLayout.boxWidth})`);
    assert(shortLayout.shortHeight < 50, `single-line user bubble should not have blank vertical padding (${shortLayout.shortHeight})`);
    assert(shortLayout.foldedWidth <= shortLayout.boxWidth * 0.87, `long user bubble exceeds max width (${shortLayout.foldedWidth} / ${shortLayout.boxWidth})`);
    assert.equal(shortLayout.overflowX, false, 'ccMsgs should not overflow horizontally');

    // Long unbreakable token + mobile viewport wrapping check
    await composer.fill('https://example.com/' + 'a'.repeat(180));
    await page.locator('#ccSend').click();
    await page.waitForFunction(() => document.querySelectorAll('.cc-msg-user').length === 4);
    const wrappedDesktop = await page.evaluate(() => {
      const msgs = document.getElementById('ccMsgs');
      const b = document.querySelectorAll('.cc-msg-user .cc-bubble')[3].getBoundingClientRect();
      return { overflowX: msgs.scrollWidth > msgs.clientWidth, width: b.width, boxWidth: msgs.getBoundingClientRect().width };
    });
    assert.equal(wrappedDesktop.overflowX, false, 'unbreakable URL should wrap without horizontal overflow');
    assert(wrappedDesktop.width <= wrappedDesktop.boxWidth * 0.87, 'wrapped URL bubble respects 86% max width');
    await page.setViewportSize({ width: 390, height: 844 });
    const mobileWrap = await page.evaluate(() => {
      const msgs = document.getElementById('ccMsgs');
      const b = document.querySelectorAll('.cc-msg-user .cc-bubble')[3].getBoundingClientRect();
      return { overflowX: msgs.scrollWidth > msgs.clientWidth, width: b.width, boxWidth: msgs.getBoundingClientRect().width };
    });
    assert.equal(mobileWrap.overflowX, false, 'mobile ccMsgs should not overflow horizontally');
    assert(mobileWrap.width <= mobileWrap.boxWidth + 1, 'mobile bubble stays inside container');
    await page.setViewportSize({ width: 1440, height: 900 });

    await page.getByRole('button', { name: '确认生效' }).click();
    await page.locator('.cc-card-result').getByText('已生效').waitFor();
    assert.equal(applies, 1);
    assert.deepEqual(errors, []);
    console.log('PASS: paste, uploader, removal, multipart retry, follow-up, confirmation, persistent folding, left-aligned adaptive user bubbles');
  } finally {
    await browser.close();
    await new Promise(resolve => staticServer.close(resolve));
  }
})().catch(error => {
  console.error(error);
  staticServer.close();
  process.exitCode = 1;
});
