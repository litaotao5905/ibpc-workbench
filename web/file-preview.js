
const filePreviewTextTypes = new Set([
  'txt', 'log', 'md', 'markdown', 'json', 'go', 'js', 'mjs', 'cjs', 'ts', 'jsx', 'tsx',
  'yaml', 'yml', 'xml', 'html', 'css', 'sql', 'py', 'sh', 'bash', 'toml', 'ini', 'conf',
  'java', 'c', 'h', 'cpp', 'cs', 'rs', 'rb', 'php', 'vue',
]);
const filePreviewImageTypes = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'svg', 'avif', 'ico', 'heic', 'heif']);
const previewLibraries = new Map();

function filePreviewKind(file) {
  if (file.kind === 'image') return 'image';
  const ext = file.name?.split('.').pop()?.toLowerCase();
  if (filePreviewImageTypes.has(ext)) return 'image';
  if (file.url?.startsWith('/api/comm-chats/')) {
    if (['pdf', 'docx', 'xlsx', 'xls', 'xlsm', 'csv'].includes(ext)) return ['xls', 'xlsm', 'csv'].includes(ext) ? 'xlsx' : ext;
    if (filePreviewTextTypes.has(ext)) return 'text';
  }
  return '';
}

function feishuOpenURL(rawUrl) {
  if (!rawUrl) return rawUrl;
  try {
    const u = new URL(rawUrl, location.origin);
    if (u.origin === location.origin && (u.pathname.startsWith('/api/conversations/') || u.pathname.startsWith('/api/project-background/'))) {
      u.searchParams.set('open', 'feishu');
      return u.pathname + u.search;
    }
  } catch (e) { /* ignore */ }
  return rawUrl;
}

function filePreviewURL(file, preview) {
  const target = new URL(file.url, location.origin);
  let url = target;
  if (file.kind === 'link') {
    const token = target.pathname.match(/^\/(?:drive\/)?file\/([a-zA-Z0-9_-]+)$/)?.[1];
    if (!token) return '';
    url = new URL('/api/media-proxy', location.origin);
    url.searchParams.set('url', 'https://open.feishu.cn/open-apis/drive/v1/files/' + token + '/download');
    url.searchParams.set('name', file.name);
  } else if (target.origin !== location.origin || !(target.pathname.startsWith('/api/conversations/') || target.pathname.startsWith('/api/project-background/') || target.pathname.startsWith('/api/comm-chats/'))) {
    return '';
  }
  if (preview) url.searchParams.set('preview', '1');
  return url.pathname + url.search;
}

function loadPreviewLibrary(path) {
  if (!previewLibraries.has(path)) {
    previewLibraries.set(path, new Promise((resolve, reject) => {
      const script = document.createElement('script');
      script.src = path;
      script.onload = resolve;
      script.onerror = () => {
        previewLibraries.delete(path);
        script.remove();
        reject(new Error('文件解析组件加载失败，请重试'));
      };
      document.head.append(script);
    }));
  }
  return previewLibraries.get(path);
}

let previewController;
let localPreviewURL;

const localImageMimes = {
  png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', gif: 'image/gif',
  webp: 'image/webp', bmp: 'image/bmp', svg: 'image/svg+xml', avif: 'image/avif',
  ico: 'image/x-icon', heic: 'image/heic', heif: 'image/heif',
};

function localFileExtension(name) {
  const base = String(name || '').split(/[/\\]/).pop() || '';
  const i = base.lastIndexOf('.');
  if (i <= 0 || i === base.length - 1) return '';
  return base.slice(i + 1).toLowerCase();
}

function isLocalFilePreviewable(name) {
  const ext = localFileExtension(name);
  return !!ext && (Object.hasOwn(localImageMimes, ext) || ext === 'pdf' || filePreviewTextTypes.has(ext)
    || ext === 'docx' || ext === 'xlsx' || ext === 'xls');
}

async function openLocalFilePreview(file) {
  const ext = localFileExtension(file.name);
  let kind = '';
  let mime = 'application/octet-stream';
  if (Object.hasOwn(localImageMimes, ext)) {
    kind = 'image';
    mime = localImageMimes[ext];
  } else if (ext === 'pdf') {
    if (await file.slice(0, 5).text() !== '%PDF-') throw new Error('文件内容不是 PDF');
    kind = 'pdf';
    mime = 'application/pdf';
  } else if (filePreviewTextTypes.has(ext)) {
    kind = 'text';
  } else if (ext === 'docx') {
    kind = 'docx';
  } else if (ext === 'xlsx' || ext === 'xls') {
    kind = 'xlsx';
  }
  await openFilePreview(file, kind, file.slice(0, file.size, mime));
}

function releaseLocalPreviewURL() {
  if (localPreviewURL) URL.revokeObjectURL(localPreviewURL);
  localPreviewURL = undefined;
}

function initFilePreview() {
  const modal = document.getElementById('filePreviewModal');
  document.getElementById('filePreviewClose').addEventListener('click', () => modal.close());
  modal.addEventListener('close', () => {
    if (modal.open) return;
    previewController?.abort();
    previewController = undefined;
    releaseLocalPreviewURL();
    document.getElementById('filePreviewDownload').removeAttribute('href');
    document.getElementById('filePreviewBody').replaceChildren();
    document.getElementById('filePreviewToolbar').replaceChildren();
  });
}

async function openFilePreview(file, kind, blob) {
  const url = blob ? URL.createObjectURL(blob) : filePreviewURL(file, true);
  if (!url) {
    showToast('文件预览地址不可用', 'error');
    return;
  }
  if (kind === 'image') {
    const item = { src: url, alt: file.name, download: blob ? url : filePreviewURL(file, false) };
    if (blob) item.dispose = () => URL.revokeObjectURL(url);
    openImageViewerItems([item], 0);
    return;
  }
  releaseLocalPreviewURL();
  if (blob) localPreviewURL = url;
  const modal = document.getElementById('filePreviewModal');
  const body = document.getElementById('filePreviewBody');
  const toolbar = document.getElementById('filePreviewToolbar');
  const status = document.getElementById('filePreviewStatus');
  document.getElementById('filePreviewTitle').textContent = file.name;
  const download = document.getElementById('filePreviewDownload');
  download.href = blob ? url : filePreviewURL(file, false);
  download.download = file.name;
  body.replaceChildren();
  toolbar.replaceChildren();
  status.textContent = '正在加载预览…';
  status.classList.remove('is-error');
  previewController?.abort();
  const controller = new AbortController();
  previewController = controller;
  const {signal} = controller;
  const deadline = setTimeout(() => {
    if (!signal.aborted) {
      status.textContent = '文件预览超时，可以下载原文件';
      status.classList.add('is-error');
    }
    controller.abort();
  }, 90000);
  if (!modal.open) modal.showModal();
  try {
    if (blob && !kind) {
      status.textContent = '此文件类型可下载原文件';
      return;
    }
    const response = blob ? new Response(blob) : await fetch(url, {method: kind === 'pdf' ? 'HEAD' : 'GET', signal});
    if (!response.ok) {
      const error = await response.json().catch(() => ({}));
      throw new Error(error.msg || '无法读取文件（HTTP ' + response.status + '）');
    }
    if (kind === 'pdf') {
      if (!response.headers.get('content-type')?.startsWith('application/pdf')) throw new Error('文件内容不是 PDF');
      const frame = document.createElement('iframe');
      frame.className = 'file-preview-frame';
      frame.title = file.name;
      frame.src = url;
      body.replaceChildren(frame);
      status.textContent = '';
      status.classList.remove('is-error');
      return;
    }
    if (kind === 'text') {
      const {text, truncated} = await readPreviewText(response);
      if (!signal.aborted) renderPreviewText(body, status, text, file.name, truncated);
      return;
    }
    const buffer = await response.arrayBuffer();
    if (signal.aborted) return;
    if (kind === 'docx') {
      await renderPreviewWord(body, buffer, file.name, signal);
      if (!signal.aborted) {
        status.textContent = '';
        status.classList.remove('is-error');
      }
      return;
    }
    await loadPreviewLibrary('/vendor/xlsx.full.min.js');
    if (!signal.aborted) renderPreviewSheet(body, toolbar, status, buffer);
  } catch (err) {
    if (!signal.aborted) {
      status.textContent = err.message || '无法预览，可以下载原文件';
      status.classList.add('is-error');
    }
  } finally {
    clearTimeout(deadline);
  }
}

async function readPreviewText(response) {
  const maxBytes = 1 << 20;
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let text = '';
  let bytes = 0;
  for (;;) {
    const {value, done} = await reader.read();
    if (done) return {text: text + decoder.decode(), truncated: false};
    const room = maxBytes - bytes;
    if (value.length > room) {
      await reader.cancel();
      return {text: text + decoder.decode(value.subarray(0, room), {stream: true}), truncated: true};
    }
    text += decoder.decode(value, {stream: true});
    bytes += value.length;
  }
}

const previewCodeKeywords = new Set(('package import func type struct interface const var let class extends function export default ' +
  'return break continue yield async await if else switch case for while do in of try catch finally throw new ' +
  'public private static void int string bool boolean true false null nil undefined def from as with match ' +
  'SELECT INSERT UPDATE DELETE FROM WHERE JOIN GROUP ORDER BY CREATE TABLE VALUES AND OR NOT NULL').split(' '));

function renderPreviewText(body, status, text, name, truncated) {
  const plain = /\.(txt|log|md|markdown)$/i.test(name);
  const lines = text.split(/\r\n|\r|\n/);
  const list = document.createElement('ol');
  list.className = 'file-preview-code';
  for (const line of lines.slice(0, 4000)) {
    const row = document.createElement('li');
    const content = document.createElement('code');
    if (plain) content.textContent = line;
    else {
      const pattern = /("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')|(\/\/.*|#.*|-- .*)|(\b\d+(?:\.\d+)?\b)|(\b[A-Za-z_$][\w$]*\b)/g;
      let end = 0;
      for (const match of line.matchAll(pattern)) {
        content.append(line.slice(end, match.index));
        const token = match[0];
        const kind = match[1] ? 'string' : match[2] ? 'comment' : match[3] ? 'number' : previewCodeKeywords.has(token) ? 'keyword' : '';
        if (kind) {
          const span = document.createElement('span');
          span.className = 'file-preview-token-' + kind;
          span.textContent = token;
          content.append(span);
        } else content.append(token);
        end = match.index + token.length;
      }
      content.append(line.slice(end));
    }
    row.append(content);
    list.append(row);
  }
  body.replaceChildren(list);
  status.textContent = truncated || lines.length > 4000 ? '预览最多显示前 1 MiB、4,000 行' : '';
}

function renderPreviewWord(body, buffer, name, signal) {
  return new Promise((resolve, reject) => {
    const frame = document.createElement('iframe');
    frame.className = 'file-preview-frame';
    frame.title = name;
    frame.setAttribute('sandbox', 'allow-scripts');
    const onMessage = event => {
      if (event.source !== frame.contentWindow || signal.aborted) return;
      if (event.data === 'word-preview-ready') {
        frame.contentWindow.postMessage(buffer, '*', [buffer]);
      } else if (event.data === 'word-preview-loaded' || event.data === 'word-preview-failed') {
        cleanup();
        if (event.data === 'word-preview-loaded') resolve();
        else reject(new Error('Word 文件解析失败，可以下载原文件'));
      }
    };
    const onAbort = () => { cleanup(); reject(new DOMException('Aborted', 'AbortError')); };
    function cleanup() {
      window.removeEventListener('message', onMessage);
      signal.removeEventListener('abort', onAbort);
    }
    window.addEventListener('message', onMessage);
    signal.addEventListener('abort', onAbort, {once: true});
    frame.src = '/file-preview-word.html';
    body.replaceChildren(frame);
  });
}

function renderPreviewSheet(body, toolbar, status, buffer) {
  const workbook = XLSX.read(buffer, {type: 'array', sheetRows: 501, cellHTML: false, cellFormula: false, dense: true});
  if (!workbook.SheetNames.length) throw new Error('工作簿没有可预览的工作表');
  const sheets = document.createElement('select');
  sheets.setAttribute('aria-label', '工作表');
  sheets.replaceChildren(...workbook.SheetNames.map(name => new Option(name, name)));
  if (sheets.options.length > 1) toolbar.replaceChildren(sheets);
  function paint() {
    const sheet = workbook.Sheets[sheets.value];
    if (!sheet?.['!ref']) {
      body.textContent = '此工作表为空';
      status.textContent = '';
      return;
    }
    const full = XLSX.utils.decode_range(sheet['!fullref'] || sheet['!ref']);
    const range = XLSX.utils.decode_range(sheet['!ref']);
    range.e.r = Math.min(range.e.r, range.s.r + 499);
    range.e.c = Math.min(range.e.c, range.s.c + 79);
    const rows = XLSX.utils.sheet_to_json(sheet, {header: 1, raw: false, defval: '', range});
    const table = document.createElement('table');
    table.className = 'file-preview-sheet';
    const header = table.createTHead().insertRow();
    header.append(document.createElement('th'));
    for (let col = range.s.c; col <= range.e.c; col++) {
      const th = document.createElement('th');
      th.scope = 'col';
      th.textContent = XLSX.utils.encode_col(col);
      header.append(th);
    }
    const tbody = table.createTBody();
    rows.forEach((row, index) => {
      const tr = tbody.insertRow();
      const th = document.createElement('th');
      th.scope = 'row';
      th.textContent = range.s.r + index + 1;
      tr.append(th);
      for (const value of row) tr.insertCell().textContent = value;
    });
    body.replaceChildren(table);
    status.textContent = full.e.r > range.e.r || full.e.c > range.e.c ? '每张工作表最多预览 500 行、80 列' : '';
  }
  sheets.addEventListener('change', paint);
  paint();
}
