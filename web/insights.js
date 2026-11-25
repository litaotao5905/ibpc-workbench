/* iBPC AI 项目洞察：多轮对话、标准看板与沙箱报告页签 */
const INS = {
  access: null,
  loaded: false,
  chatRun: null,
  briefRun: null,
  history: [],
  clearingChat: false,
  memoryDraftRun: null,
  pendingFiles: [],
  reportContext: null,
  bootstrapping: false,
  bootstrapped: false,
  projectId: '',
  overview: null,
  answer: null,
  generation: 0,
  lens: 'dev',
  selectedTab: 'chat',
  reportCounter: 0,
  reportTabs: new Map(),
  templates: [],
  templateListRun: null,
  pendingReviewCount: 0,
  tplData: null,
  tplDataRequest: null,
  studioEditId: '',
  studioSourceReport: null,
  studioSession: 0,
  studioSaving: false,
  studioRun: null,
  submitTargetId: '',
  reviewItems: [],
  reviewSelectedId: '',
  sandboxCounter: 0,
  sandboxChannels: new Map(), // channelId -> { iframe, getData }
  msgBound: false,
};

const INS_LENSES = {
  exec: { label: '老板 / 高管', headline: '交付信心与关键决策', rail: '数据范围与快捷入口' },
  pm:   { label: '项目经理',    headline: '进度风险与站会跟进', rail: '数据范围与快捷入口' },
  dev:  { label: '研发成员',    headline: '我的任务与待解除阻塞', rail: '数据范围与快捷入口' },
};
const INS_MAX_FILES = 5;
const INS_MAX_FILE_BYTES = 20 * 1024 * 1024;
const INS_WORKING_SESSION_PATH = '/api/insights/working-session';
const INS_WORKING_SESSION_MAX_TURNS = 16;
const INS_WORKING_SESSION_MAX_BYTES = 512 * 1024;
const INS_MEMORY_KINDS = {
  personal: {
    preference: '偏好', habit: '习惯', output_format: '输出格式', terminology: '术语',
    common_field: '常用字段', background: '背景', draft: '草稿',
  },
  project: {
    decision: '决策', rule: '规则', standard: '标准', resolution: '共识',
    acceptance: '验收', architecture: '架构', lesson: '经验',
  },
};

const INS_ICON_PATHS = {
  sparkle: 'M12 3l1.8 4.8 4.7 1.7-4.7 1.7L12 16l-1.8-4.8-4.7-1.7 4.7-1.7L12 3zM19 14v6m-3-3h6',
  document: 'M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8zM14 2v6h6M8 13h8M8 17h5',
  arrowUpRight: 'M7 17 17 7M7 7h10v10',
  save: 'M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h12l4 4v12a2 2 0 0 1-2 2zM7 21v-8h10v8M7 3v5h8',
};

function insDefaultLens(value) {
  return Object.hasOwn(INS_LENSES, value) ? value : 'dev';
}
function insEl(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined && text !== null) e.textContent = String(text);
  return e;
}
function insAgentAvatar() {
  const img = insEl('img', 'ins-agent-avatar');
  img.src = '/brand-workbench.png?v=20261123brand';
  img.alt = '项目洞察 Agent';
  return img;
}

function insUserAvatar(userName) {
  const isSelf = userName === '我' || userName === state.sessionUser?.name;
  const avatarUrl = (isSelf ? state.sessionUser?.avatar_url : '') || getUserAvatar(userName);
  const avatarClass = 'ins-user-avatar';
  if (!avatarUrl || !isSafeUrl(avatarUrl)) {
    const fallback = insEl('span', avatarClass);
    fallback.innerHTML = avatarFallbackContent();
    return fallback;
  }
  const img = insEl('img', avatarClass);
  img.alt = userName;
  img.dataset.fallbackClass = avatarClass;
  img.src = avatarUrl;
  return img;
}

function insIcon(name, size = 14) {
  const namespace = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(namespace, 'svg');
  svg.setAttribute('width', size);
  svg.setAttribute('height', size);
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '1.8');
  svg.setAttribute('stroke-linecap', 'round');
  svg.setAttribute('stroke-linejoin', 'round');
  svg.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS(namespace, 'path');
  path.setAttribute('d', INS_ICON_PATHS[name]);
  svg.append(path);
  return svg;
}
function insNode(id) { return document.getElementById(id); }
function insError(msg) { const e = insNode('insStatus'); if (e) e.textContent = msg || ''; }
function insEscapeHTML(s) {
  return String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}
function insDate(t) {
  if (!t) return '暂无时间';
  const d = new Date(t);
  return Number.isNaN(d.getTime()) ? '暂无时间' : d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
}

let insMarkedInst = null;
function insMarkdownToHTML(mdText) {
  const raw = String(mdText || '');
  if (typeof window !== 'undefined' && window.marked && typeof window.marked.Marked === 'function') {
    if (!insMarkedInst) {
      insMarkedInst = new window.marked.Marked({
        gfm: true,
        breaks: true,
        renderer: {
          html(tok) {
            return insEscapeHTML(typeof tok === 'string' ? tok : (tok?.raw ?? tok?.text ?? ''));
          },
          image(tok) {
            return insEscapeHTML(tok?.text || '');
          },
          link(tok) {
            const href = String(tok?.href || '');
            const inner = (this && this.parser && Array.isArray(tok?.tokens))
              ? this.parser.parseInline(tok.tokens)
              : insEscapeHTML(tok?.text || '');
            if (!/^https?:\/\//i.test(href)) return inner;
            return `<a href="${insEscapeHTML(href)}" target="_blank" rel="noopener noreferrer">${inner}</a>`;
          },
          table(tok) {
            const base = window.marked.Renderer ? window.marked.Renderer.prototype.table.call(this, tok) : '';
            return base ? `<div class="ins-md-table-wrap">${base.replace('<table>', '<table class="ins-md-table">')}</div>` : '';
          },
        },
      });
    }
    return insMarkedInst.parse(raw);
  }
  return '<p>' + insEscapeHTML(raw).replace(/\n/g, '<br>') + '</p>';
}

function insRenderMarkdown(container, mdText) {
  if (!container) return;
  container.innerHTML = insMarkdownToHTML(mdText);
}

async function insFetchSSE(url, { projectId, body, timeout = 175000, signal, onStep, onThinking, onAnswerDelta }) {
  const controller = new AbortController();
  const abort = () => controller.abort();
  if (signal?.aborted) abort();
  signal?.addEventListener('abort', abort, { once: true });
  const timer = setTimeout(abort, timeout);
  let reader;
  try {
    const multipart = body instanceof FormData;
    const res = await fetch(url, {
      method: 'POST',
      credentials: 'same-origin',
      headers: {
        ...(multipart ? {} : { 'Content-Type': 'application/json' }),
        Accept: 'text/event-stream',
        ...(projectId ? { 'X-Workbench-Project': projectId } : {}),
      },
      body: multipart ? body : JSON.stringify(body),
      signal: controller.signal,
    });
    const contentType = res.headers.get('Content-Type') || '';
    if (!res.ok) {
      const error = contentType.includes('application/json') ? await res.json().catch(() => null) : null;
      if (res.status === 401 && error?.need_login) window.location.replace('/login');
      throw new Error(error?.msg || (res.status === 401 ? '登录已过期，请重新登录' : `请求失败（HTTP ${res.status}）`));
    }
    if (!contentType.includes('text/event-stream') || !res.body) {
      throw new Error(res.redirected ? '登录已过期，请重新登录' : '服务未返回洞察分析流');
    }
    reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    let report;
    for (;;) {
      const { done, value } = await reader.read();
      buffer += decoder.decode(value, { stream: !done });
      let boundary;
      while ((boundary = /\r?\n\r?\n/.exec(buffer))) {
        const frame = buffer.slice(0, boundary.index);
        buffer = buffer.slice(boundary.index + boundary[0].length);
        let event = '';
        const dataLines = [];
        for (const line of frame.split(/\r?\n/)) {
          if (line.startsWith('event:')) event = line.slice(6).trim();
          if (line.startsWith('data:')) dataLines.push(line.slice(5).replace(/^ /, ''));
        }
        if (!dataLines.length) continue;
        let data;
        try { data = JSON.parse(dataLines.join('\n')); }
        catch (_) { throw new Error('洞察分析流格式异常'); }
        if (event === 'step') onStep?.(data.text);
        if (event === 'thinking') onThinking?.(data.delta);
        if (event === 'answer_delta') onAnswerDelta?.(data.delta);
        if (event === 'report') report = data.report || data;
        if (event === 'result') return report && !data.report ? { ...data, report } : data;
        if (event === 'error') throw new Error(data.msg || '洞察分析失败');
      }
      if (done) throw new Error('洞察分析流已中断，请重试');
    }
  } catch (err) {
    if (err.name === 'AbortError') throw new Error(signal?.aborted ? '请求已取消' : '请求超时，请稍后重试');
    throw err;
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener('abort', abort);
    if (reader) void reader.cancel().catch(() => {});
  }
}

function insCreateTraceController(container, { title, onCollapsedSummary, scrollThinking = false } = {}) {
  const started = Date.now();
  const formatTime = ms => Math.floor(Math.max(0, ms) / 1000) + 's';
  const card = insEl('div', 'ins-trace-card');
  const head = insEl('div', 'ins-trace-head');
  const star = insIcon('sparkle');
  star.classList.add('ins-trace-star');
  const status = insEl('span', 'ins-trace-status', title || '正在启动分析…');
  status.setAttribute('role', 'status');
  const timer = insEl('span', 'ins-trace-timer', '0s');
  const toggle = insEl('button', 'ins-trace-toggle', '收起过程');
  toggle.type = 'button';
  toggle.hidden = true;
  toggle.setAttribute('aria-expanded', 'true');
  const content = insEl('div', 'ins-trace-content');
  const steps = insEl('ol', 'ins-trace-steps');
  steps.hidden = true;
  const thinking = insEl('div', 'ins-trace-thinking');
  thinking.hidden = true;
  if (scrollThinking) thinking.tabIndex = 0;
  thinking.setAttribute('role', 'region');
  thinking.setAttribute('aria-label', 'AI 分析思路');
  toggle.addEventListener('click', () => {
    content.hidden = !content.hidden;
    toggle.textContent = content.hidden ? '展开过程' : '收起过程';
    toggle.setAttribute('aria-expanded', String(!content.hidden));
    if (scrollThinking && !content.hidden && followThinking) thinking.scrollTop = thinking.scrollHeight;
  });
  content.append(steps, thinking);
  head.append(star, status, timer, toggle);
  card.append(head, content);
  container.replaceChildren(card);
  container.hidden = false;
  const clock = setInterval(() => { timer.textContent = formatTime(Date.now() - started); }, 1000);
  let lastStep = '';
  let finished = false;
  let followThinking = true;
  let previousScrollTop = 0;
  if (scrollThinking) {
    thinking.addEventListener('wheel', e => { if (e.deltaY < 0) followThinking = false; }, { passive: true });
    thinking.addEventListener('scroll', () => {
      const top = thinking.scrollTop;
      if (thinking.scrollHeight - top - thinking.clientHeight < 12) followThinking = true;
      else if (top < previousScrollTop) followThinking = false;
      previousScrollTop = top;
    }, { passive: true });
  }
  return {
    step(text) {
      if (finished || !text || text === lastStep) return;
      status.textContent = text;
      lastStep = text;
      steps.lastElementChild?.classList.remove('is-current');
      steps.append(insEl('li', 'is-current', text));
      steps.hidden = false;
      toggle.hidden = false;
    },
    thinking(delta) {
      if (finished || !delta || (thinking.hidden && !delta.trim())) return;
      thinking.append(document.createTextNode(delta));
      thinking.hidden = false;
      toggle.hidden = false;
      if (scrollThinking && !content.hidden && followThinking) thinking.scrollTop = thinking.scrollHeight;
    },
    finish({ elapsedMs, hideIfEmpty = false, failed = false } = {}) {
      if (finished) return;
      finished = true;
      clearInterval(clock);
      if (card.parentNode !== container) return;
      const count = steps.childElementCount;
      if (!count && thinking.hidden && hideIfEmpty) {
        container.replaceChildren();
        container.hidden = true;
        return;
      }
      const elapsed = formatTime(elapsedMs ?? Date.now() - started);
      const label = failed ? '分析未完成' : (onCollapsedSummary?.() || '已完成分析');
      const done = insEl('details', 'ins-trace-done');
      done.append(insEl('summary', '', [label, count ? `${count} 步` : '', elapsed].filter(Boolean).join(' · ')));
      steps.lastElementChild?.classList.remove('is-current');
      if (failed) steps.lastElementChild?.classList.add('is-interrupted');
      content.hidden = false;
      done.append(content);
      container.replaceChildren(done);
    },
  };
}

function insCreateLiveMarkdown(container, active, onFirstDelta, onRender) {
  let markdown = '';
  let timer;
  return {
    delta(text) {
      if (!active() || !text) return;
      if (!markdown && onFirstDelta) onFirstDelta();
      markdown += text;
      if (timer === undefined) {
        timer = setTimeout(() => {
          timer = undefined;
          if (active()) {
            insRenderMarkdown(container, markdown);
            onRender?.();
          }
        }, 80);
      }
    },
    stop() { clearTimeout(timer); },
  };
}

async function insightUpdateAccess() {
  const projectId = state.currentProject?.id || 'default';
  INS.access = null;
  document.body.classList.remove('has-insights');
  try {
    const { json } = await apiFetch('/api/insights/access', { timeout: 12000, projectId });
    if (projectId !== (state.currentProject?.id || 'default')) return;
    if (json.code === 0 && json.data?.allowed) {
      INS.access = json.data;
      INS.pendingReviewCount = Number(json.data.pending_review_count) || 0;
      document.body.classList.add('has-insights');
      insUpdateReviewButton();
    }
  } catch (_) { /* 登录或项目仍在初始化 */ }
  if (projectId === (state.currentProject?.id || 'default') && !INS.access && state.currentView === 'insights') {
    switchView('tasks');
  }
}

function insUpdateReviewButton() {
  const btn = insNode('insBtnReviewTemplates');
  const badge = insNode('insReviewBadge');
  if (!btn) return;
  const isAdmin = !!INS.access?.is_system_admin;
  btn.hidden = !isAdmin;
  if (badge) {
    const cnt = Number(INS.pendingReviewCount) || 0;
    badge.textContent = String(cnt);
    badge.hidden = cnt <= 0;
  }
}

function insSendSandboxPayload(reg) {
  if (!reg?.ready || reg.sent || !reg.iframe.contentWindow) return;
  const payload = reg.getData ? reg.getData() : null;
  if (!payload) return;
  reg.sent = true;
  try {
    reg.iframe.contentWindow.postMessage({ type: 'IBPC_TEMPLATE_DATA', payload }, '*');
  } catch (_) { /* ignore */ }
}

function insInsightListsById() {
  const byId = new Map();
  for (const list of INS.tplData?.lists || INS.overview?.lists || []) {
    if (list?.id) byId.set(String(list.id), list);
  }
  return byId;
}

function insInsightRecordAuthorized(listId, recordId) {
  const list = insInsightListsById().get(String(listId || '').trim());
  if (!list) return false;
  const rid = String(recordId || '').trim();
  if (!rid) return false;
  return (list.records || []).some(r => String(r.record_id || '') === rid);
}

function insInsightListAuthorized(listId) {
  return insInsightListsById().has(String(listId || '').trim());
}

function insInsightRefusalText(text) {
  return String(text || '').includes('我仅支持基于当前项目数据的分析与问答');
}

async function insHandleHostAction(d) {
  if (!d || typeof d !== 'object') return;
  const action = String(d.action || '');
  if (!action) return;
  try { await insFetchTemplateDataset(); } catch (_) { /* use cached overview */ }
  if (action === 'openRecord') {
    const listId = String(d.listId || '').trim();
    const recordId = String(d.recordId || '').trim();
    const title = String(d.title || '').trim();
    if (!listId || !recordId || !insInsightRecordAuthorized(listId, recordId)) {
      showToast('无法定位该记录，可能无权查看或数据尚未同步', 'error');
      return;
    }
    const opener = typeof openInsightRecord === 'function' ? openInsightRecord : (typeof openTopicBindItem === 'function' ? openTopicBindItem : null);
    if (opener) opener(listId, recordId, title);
    else showToast('工作台跳转不可用', 'error');
    return;
  }
  if (action === 'openList') {
    const listId = String(d.listId || '').trim();
    if (!listId || !insInsightListAuthorized(listId)) {
      showToast('无法打开该清单', 'error');
      return;
    }
    switchView('list:' + listId);
    return;
  }
  if (action === 'askAI') {
    let prompt = String(d.prompt || '').trim();
    if (!prompt) return;
    prompt = [...prompt].slice(0, 1800).join('');
    insShowTab('chat');
    const input = insNode('insQuestion');
    input.value = prompt;
    if (INS.chatRun) {
      showToast('AI 正在分析中，请确认输入框内容后手动发送', 'info');
    } else {
      void insAsk();
    }
    return;
  }
  if (action === 'copyText') {
    const text = String(d.text || '');
    const label = String(d.label || '内容');
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      showToast((label || '内容') + '已复制', 'success');
    } catch (_) {
      showToast('复制失败，请手动选择文本', 'error');
    }
  }
}

function insBindSandboxMessaging() {
  if (INS.msgBound) return;
  INS.msgBound = true;
  window.addEventListener('message', (e) => {
    const d = e.data;
    if (!d || typeof d !== 'object' || !d.channel) return;
    const reg = INS.sandboxChannels.get(d.channel);
    if (!reg || !reg.iframe || e.source !== reg.iframe.contentWindow) return;
    if (d.type === 'IBPC_TEMPLATE_READY') {
      reg.ready = true;
      insSendSandboxPayload(reg);
    } else if (d.type === 'IBPC_TEMPLATE_SIZE' && Number.isFinite(d.height) && d.height > 0) {
      reg.iframe.style.setProperty('--ins-print-height', Math.min(Math.ceil(d.height), 30000) + 'px');
    } else if (d.type === 'IBPC_TEMPLATE_ERROR') {
      if (typeof reg.onError === 'function') reg.onError(String(d.message || '视图脚本运行异常'));
    } else if (d.type === 'IBPC_HOST_ACTION') {
      void insHandleHostAction(d);
    }
  });
}

function insBuildSandboxDoc(rawHTML, channel) {
  const chLiteral = JSON.stringify(String(channel));
  const cspMeta = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; connect-src 'none'; form-action 'none'; base-uri 'none';">`;
  const bridge = `<script>
(function(){
  var ch = ${chLiteral};
  window.__IBPC_CHANNEL = ch;
  function hostAction(action, payload){
    try {
      window.parent.postMessage(Object.assign({ type: 'IBPC_HOST_ACTION', channel: ch, action: action }, payload || {}), '*');
    } catch (_) {}
  }
  window.ibpcHost = {
    openRecord: function(listId, recordId, title){ hostAction('openRecord', { listId: listId, recordId: recordId, title: title || '' }); },
    openList: function(listId){ hostAction('openList', { listId: listId }); },
    askAI: function(prompt){ hostAction('askAI', { prompt: prompt || '' }); },
    copyText: function(text, label){ hostAction('copyText', { text: text || '', label: label || '内容' }); }
  };
  function reportErr(msg){
    try { window.parent.postMessage({ type: 'IBPC_TEMPLATE_ERROR', channel: ch, message: String(msg || '未知错误') }, '*'); } catch (_) {}
  }
  window.addEventListener('error', function(e){
    reportErr((e && e.message) ? e.message : '脚本执行错误');
  });
  window.addEventListener('unhandledrejection', function(e){
    var r = e && e.reason;
    reportErr(r && r.message ? r.message : String(r || '异步执行错误'));
  });
  function invokeRender(payload){
    window.IBPC_DATA = payload;
    try {
      if (typeof window.renderTemplate === 'function') window.renderTemplate(payload);
      window.dispatchEvent(new CustomEvent('ibpc:data', { detail: payload }));
    } catch (err) {
      reportErr(err && err.message ? err.message : String(err));
    }
  }
  window.addEventListener('message', function(ev){
    if (ev.source === window.parent && ev.data && ev.data.type === 'IBPC_TEMPLATE_DATA') {
      invokeRender(ev.data.payload);
    }
  });
  document.addEventListener('click', function(e){
    var node = e.target && e.target.closest ? e.target.closest('[data-ibpc-copy],[data-ibpc-ask],[data-ibpc-open-list],[data-ibpc-open-record]') : null;
    if (!node) return;
    if (node.hasAttribute('data-ibpc-copy')) {
      window.ibpcHost.copyText(node.getAttribute('data-ibpc-copy') || node.textContent || '', node.getAttribute('data-ibpc-copy-label') || '内容');
    } else if (node.hasAttribute('data-ibpc-ask')) {
      window.ibpcHost.askAI(node.getAttribute('data-ibpc-ask') || '');
    } else if (node.hasAttribute('data-ibpc-open-list')) {
      window.ibpcHost.openList(node.getAttribute('data-ibpc-open-list') || node.getAttribute('data-ibpc-list-id') || '');
    } else if (node.hasAttribute('data-ibpc-open-record')) {
      window.ibpcHost.openRecord(
        node.getAttribute('data-ibpc-list-id') || node.getAttribute('data-ibpc-open-record') || '',
        node.getAttribute('data-ibpc-record-id') || '',
        node.getAttribute('data-ibpc-title') || ''
      );
    }
  }, true);
  function notifyReady(){
    window.parent.postMessage({ type: 'IBPC_TEMPLATE_READY', channel: ch }, '*');
    var lastHeight = 0;
    function reportHeight(){
      var height = Math.max(document.body.scrollHeight, document.documentElement.scrollHeight);
      if (height !== lastHeight) {
        lastHeight = height;
        window.parent.postMessage({ type: 'IBPC_TEMPLATE_SIZE', channel: ch, height: height }, '*');
      }
    }
    if (document.body) {
      var observer = new ResizeObserver(reportHeight);
      observer.observe(document.body);
      window.addEventListener('resize', reportHeight);
      reportHeight();
    }
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', notifyReady);
  } else {
    setTimeout(notifyReady, 0);
  }
})();
</script>`;
  const baseStyle = `<style>html,body{margin:0;padding:12px;font-family:-apple-system,BlinkMacSystemFont,"PingFang SC","Segoe UI",sans-serif;color:#1f2937;background:#fff;box-sizing:border-box;}*,*:before,*:after{box-sizing:inherit;}[data-ibpc-open-record],[data-ibpc-open-list],[data-ibpc-ask],[data-ibpc-copy]{cursor:pointer;}.ibpc-link{color:#3370ff;text-decoration:none;}.ibpc-link:hover{text-decoration:underline;}.ibpc-chip{display:inline-flex;align-items:center;padding:2px 8px;border-radius:999px;border:1px solid #e5e7eb;font-size:12px;}</style>`;
  // Install CSP before parsing any template markup, including documents with malformed heads.
  const html = String(rawHTML || '').trimStart().replace(/^<!doctype\s+html\s*>/i, '');
  return `<!DOCTYPE html><meta charset="UTF-8">${cspMeta}${baseStyle}${bridge}${html}`;
}

function insFindSandbox(iframe) {
  return [...INS.sandboxChannels].find(([, reg]) => reg.iframe === iframe);
}

function insUnmountSandbox(iframe) {
  if (!iframe) return;
  const entry = insFindSandbox(iframe);
  if (entry) INS.sandboxChannels.delete(entry[0]);
  iframe.removeAttribute('srcdoc');
  if (iframe.parentElement?.id === 'insTplFrames') iframe.remove();
}

function insReloadSandboxData(iframe) {
  const reg = insFindSandbox(iframe)?.[1];
  if (!reg) return;
  reg.sent = false;
  insSendSandboxPayload(reg);
}

function insMountSandbox(iframe, rawHTML, getData, { onError } = {}) {
  if (!iframe) return;
  insBindSandboxMessaging();
  const channel = 'ch_' + (++INS.sandboxCounter);
  const entry = insFindSandbox(iframe);
  if (entry) INS.sandboxChannels.delete(entry[0]);
  iframe.style.removeProperty('--ins-print-height');
  INS.sandboxChannels.set(channel, { iframe, getData, onError, sent: false, ready: false });
  iframe.srcdoc = insBuildSandboxDoc(rawHTML, channel);
}

function insightInit() {
  if (INS.loaded || !insNode('insChatComposer')) return;
  INS.loaded = true;
  insBindSandboxMessaging();

  insNode('insChatComposer').addEventListener('submit', e => { e.preventDefault(); void insAsk(); });
  insNode('insClearChat').addEventListener('click', () => void insClearChat());
  insNode('insMemoryTarget').addEventListener('change', () => insSetMemoryKinds());
  for (const id of ['insMemoryClose', 'insMemoryCancel']) {
    insNode(id).addEventListener('click', () => insNode('insMemoryDialog').close());
  }
  insNode('insMemoryForm').addEventListener('submit', e => { e.preventDefault(); void insCommitMemory(); });
  insBindAttachments();
  insNode('insQuestion').addEventListener('input', insUpdateComposerControls);
  insNode('insRefresh').addEventListener('click', () => {
    if (INS.bootstrapped) void insStartDailyBrief(true);
    else void insightOpen();
  });
  insNode('insDashboardRetry').addEventListener('click', () => void insightOpen());
  insNode('insExport').addEventListener('click', insExportPDF);
  insNode('insTplExport').addEventListener('click', insExportPDF);
  insNode('insLensSwitcher').addEventListener('click', e => {
    const button = e.target.closest('button[data-ins-lens]');
    if (button) insSwitchLens(button.dataset.insLens);
  });
  insNode('insSuggestions').addEventListener('click', e => {
    const suggestion = e.target.closest('button[data-ins-suggestion]');
    if (suggestion && !INS.chatRun) {
      insNode('insQuestion').value = suggestion.dataset.insSuggestion;
      void insAsk();
    }
  });
  const tabList = insNode('insTabList');
  tabList.addEventListener('click', e => {
    const tab = e.target.closest('[data-ins-tab]');
    if (tab) insShowTab(tab.dataset.insTab);
  });
  tabList.addEventListener('keydown', e => {
    const tabs = [...tabList.querySelectorAll('[data-ins-tab]')];
    const index = tabs.indexOf(e.target);
    if (index < 0) return;
    const next = {
      ArrowLeft: (index + tabs.length - 1) % tabs.length,
      ArrowRight: (index + 1) % tabs.length,
      Home: 0,
      End: tabs.length - 1,
    }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    insShowTab(tabs[next].dataset.insTab);
    tabs[next].focus();
  });
  const menu = insNode('insTemplateMenu');
  document.addEventListener('click', e => {
    if (menu.open && !menu.contains(e.target)) menu.open = false;
  });
  insNode('insCancelReportContext').addEventListener('click', () => {
    insSetReportContext(null);
    insNode('insQuestion').focus();
  });

  // Permissions dialog
  insNode('insManage')?.addEventListener('click', () => void insPermissions());
  insNode('insGrantSave')?.addEventListener('click', () => void insSaveGrants());
  insNode('insGrantClose')?.addEventListener('click', () => { insNode('insGrantDialog').hidden = true; });

  // Custom Template Actions & Studio
  const activeReport = () => INS.reportTabs.get(INS.selectedTab);
  insNode('insBtnNewTemplate').addEventListener('click', () => {
    menu.open = false;
    void insOpenStudio();
  });
  insNode('insTplRefreshBtn').addEventListener('click', () => void insRefreshReportData(activeReport()));
  insNode('insTplRefineBtn').addEventListener('click', () => insRefineReport(activeReport()));
  insNode('insTplSaveBtn').addEventListener('click', () => void insSaveReportAsTemplate(activeReport()));
  insNode('insTplEditBtn').addEventListener('click', () => void insOpenStudio(activeReport()?.templateId));
  insNode('insTplSubmitBtn').addEventListener('click', () => insOpenSubmitDialog(activeReport()?.templateId));
  insNode('insTplDeleteBtn').addEventListener('click', () => void insDeleteActiveTemplate(activeReport()));
  insNode('insTplFixBtn').addEventListener('click', () => {
    const report = activeReport();
    if (!report?.scriptError) return;
    insRefineReport(report);
    insNode('insQuestion').value = '请修复此报告的脚本报错：' + report.scriptError;
    void insAsk();
  });

  insNode('insStudioClose')?.addEventListener('click', insCloseStudio);
  insNode('insStudioGenBtn')?.addEventListener('click', () => void insGenerateTemplateCode());
  insNode('insStudioPreviewBtn')?.addEventListener('click', () => void insPreviewStudioCode());
  insNode('insStudioSaveBtn')?.addEventListener('click', () => void insSaveStudioDraft(false));
  insNode('insStudioSaveSubmitBtn')?.addEventListener('click', () => void insSaveStudioDraft(true));

  // Submit Scope Modal
  insNode('insSubmitCancel')?.addEventListener('click', () => { insNode('insSubmitDialog').hidden = true; });
  insNode('insSubmitConfirm')?.addEventListener('click', () => void insConfirmSubmitScope());

  // System Admin Review Modal
  insNode('insBtnReviewTemplates')?.addEventListener('click', () => void insOpenReviewDialog());
  insNode('insReviewClose')?.addEventListener('click', insCloseReviewDialog);
  insNode('insReviewTabPreview')?.addEventListener('click', () => insToggleReviewTab(true));
  insNode('insReviewTabCode')?.addEventListener('click', () => insToggleReviewTab(false));
  insNode('insReviewApproveBtn')?.addEventListener('click', () => void insSubmitAdminDecision('approve'));
  insNode('insReviewRejectBtn')?.addEventListener('click', () => void insSubmitAdminDecision('reject'));
  insNode('insReviewUnpublishBtn')?.addEventListener('click', () => void insSubmitAdminDecision('unpublish'));

  document.addEventListener('keydown', e => {
    if (e.key !== 'Escape') return;
    if (menu.open) { menu.open = false; menu.querySelector('summary').focus(); }
    else if (!insNode('insGrantDialog')?.hidden) insNode('insGrantDialog').hidden = true;
    else if (!insNode('insSubmitDialog')?.hidden) insNode('insSubmitDialog').hidden = true;
    else if (!insNode('insStudioDialog')?.hidden) insCloseStudio();
    else if (!insNode('insReviewDialog')?.hidden) insCloseReviewDialog();
  });
}

function insSetLens(lens, enabled) {
  INS.lens = lens;
  insNode('insLensSwitcher').querySelectorAll('button[data-ins-lens]').forEach(button => {
    button.setAttribute('aria-pressed', String(button.dataset.insLens === lens));
    button.disabled = !enabled;
  });
  insNode('insReportLens').textContent = INS_LENSES[lens].label;
  insNode('insActionTitle').textContent = INS_LENSES[lens].rail;
}

function insCurrentScope(generation, projectId = INS.projectId) {
  return generation === INS.generation && projectId === (state.currentProject?.id || 'default');
}

function insSetBriefStatus(text) {
  const status = insNode('insBriefStatus');
  status.textContent = text;
  status.hidden = !text;
}

function insSetComposerReady(ready) {
  insNode('insQuestion').disabled = !ready;
  insUpdateComposerControls();
  insNode('insSuggestions').toggleAttribute('inert', !ready);
}

function insUpdateComposerControls() {
  const input = insNode('insQuestion');
  const locked = input.disabled || !!INS.chatRun || INS.clearingChat;
  insNode('insAttachBtn').disabled = locked;
  insNode('insSend').disabled = locked || (!input.value.trim() && !INS.pendingFiles.length);
  insNode('insClearChat').disabled = locked;
}

function insAttachmentChip(file, onRemove) {
  const chip = insEl('span', 'ins-attachment-chip');
  const name = insEl('span', 'ins-attachment-name', file.name);
  name.title = file.name;
  chip.append(insIcon('document'), name);
  if (onRemove) {
    const size = file.size < 1024 ? file.size + ' B'
      : file.size < 1024 * 1024 ? (file.size / 1024).toFixed(1) + ' KB'
      : (file.size / (1024 * 1024)).toFixed(1) + ' MB';
    const remove = insEl('button', 'ins-quiet-button ins-attachment-remove', '×');
    remove.type = 'button';
    remove.setAttribute('aria-label', '移除 ' + file.name);
    remove.addEventListener('click', onRemove);
    chip.append(insEl('span', 'ins-attachment-size', size), remove);
  }
  return chip;
}

function insRenderPendingFiles() {
  const host = insNode('insPendingFiles');
  host.replaceChildren(...INS.pendingFiles.map((file, index) => insAttachmentChip(file, () => {
    INS.pendingFiles.splice(index, 1);
    insError('');
    insRenderPendingFiles();
    (host.children[Math.min(index, INS.pendingFiles.length - 1)]?.querySelector('button') || insNode('insAttachBtn')).focus();
  })));
  host.hidden = !INS.pendingFiles.length;
  insUpdateComposerControls();
}

function insClearPendingFiles() {
  INS.pendingFiles = [];
  insNode('insFileInput').value = '';
  insRenderPendingFiles();
}

function insAddAttachments(files) {
  if (!files.length || insNode('insAttachBtn').disabled) return;
  const pending = [...INS.pendingFiles, ...files];
  if (pending.length > INS_MAX_FILES) { insError('最多可上传 5 个附件'); return; }
  if (pending.some(file => !file.size)) { insError('附件不能为空'); return; }
  if (pending.reduce((total, file) => total + file.size, 0) > INS_MAX_FILE_BYTES) {
    insError('附件合计不能超过 20 MB');
    return;
  }
  INS.pendingFiles = pending;
  insError('');
  insRenderPendingFiles();
}

function insBindAttachments() {
  const button = insNode('insAttachBtn');
  const picker = insNode('insFileInput');
  const card = insNode('insChatComposer').querySelector('.ins-composer-card');
  button.addEventListener('click', () => picker.click());
  picker.addEventListener('change', () => {
    insAddAttachments(picker.files);
    picker.value = '';
  });
  card.addEventListener('dragover', event => {
    if (!event.dataTransfer?.types.includes('Files')) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = button.disabled ? 'none' : 'copy';
    card.classList.toggle('is-dragging', !button.disabled);
  });
  card.addEventListener('dragleave', event => {
    if (!card.contains(event.relatedTarget)) card.classList.remove('is-dragging');
  });
  card.addEventListener('drop', event => {
    card.classList.remove('is-dragging');
    if (!event.dataTransfer?.files.length) return;
    event.preventDefault();
    insAddAttachments(event.dataTransfer.files);
  });
  insNode('insQuestion').addEventListener('paste', event => {
    const images = [...(event.clipboardData?.files || [])].filter(file => file.type.startsWith('image/'));
    if (!images.length || button.disabled) return;
    event.preventDefault();
    insAddAttachments(images);
  });
}

function insResetBrief() {
  INS.briefRun?.abort();
  INS.briefRun = null;
  INS.answer = null;
  insSetBriefStatus('正在读取今日简报…');
  const time = insNode('insReportTime');
  time.hidden = true;
  time.removeAttribute('datetime');
  time.textContent = '';
  for (const id of ['insAISummary', 'insAIProgress', 'insAICards']) insNode(id).replaceChildren();
  for (const id of ['insAISummary', 'insAnalysisHeading', 'insAIProgress']) insNode(id).hidden = true;
}

function insightLeave() {
  ++INS.generation;
  INS.bootstrapping = false;
  INS.bootstrapped = false;
  INS.chatRun?.abort();
  INS.chatRun = null;
  INS.history = [];
  INS.clearingChat = false;
  INS.memoryDraftRun = null;
  INS.overview = null;
  INS.tplData = null;
  INS.tplDataRequest = null;
  INS.templateListRun = null;
  INS.templates = [];
  INS.projectId = '';
  INS.selectedTab = 'chat';
  if (!INS.loaded) {
    INS.pendingFiles = [];
    return;
  }
  insResetBrief();
  insSetBriefStatus('正在读取当前项目数据…');
  insNode('insRefresh').disabled = true;
  insNode('insProjectName').textContent = state.currentProject?.name || '当前项目';
  insSetLens('dev', false);
  insNode('insReportLens').textContent = '';
  for (const id of ['insBriefMetrics', 'insOverviewMetrics', 'insOverviewCharts', 'insActions']) insNode(id).replaceChildren();
  insCloseStudio();
  insNode('insMemoryDialog').close();
  insSetReportContext(null);
  insNode('insQuestion').value = '';
  insSetComposerReady(false);
  insClearPendingFiles();
  insNode('insChatComposer').querySelector('.ins-composer-card').classList.remove('is-dragging');
  insNode('insManage').hidden = true;
  insNode('insBtnReviewTemplates').hidden = true;
  insNode('insChatThread').replaceChildren(insNode('insDailyBrief'));
  insNode('insChatMessages').scrollTop = 0;
  insNode('insTemplateMenu').open = false;
  insRenderTemplateMenu();
  insNode('insDashboardError').hidden = true;
  insNode('insDashboardLoading').hidden = false;
  for (const report of INS.reportTabs.values()) insUnmountSandbox(report.frame);
  INS.reportTabs.clear();
  insNode('insDynamicTabs').replaceChildren();
  for (const id of ['insGrantDialog', 'insSubmitDialog']) insNode(id).hidden = true;
  insCloseReviewDialog();
  insShowTab('chat');
  insError('');
}

function insSwitchLens(lens) {
  if (!INS.overview || !Object.hasOwn(INS_LENSES, lens) || lens === INS.lens) return;
  insSetLens(lens, true);
  insResetBrief();
  insRenderOverview(INS.overview);
  void insStartDailyBrief(false);
}

async function insRefreshTemplateList() {
  const { projectId, generation } = INS;
  const run = {};
  INS.templateListRun = run;
  const active = () => INS.templateListRun === run && insCurrentScope(generation, projectId);
  try {
    const { json } = await apiFetch('/api/insights/templates', { timeout: 15000, projectId });
    if (!active()) return;
    if (json.code !== 0 || !json.data) throw new Error(json.msg || '无法读取模板');
    INS.templates = Array.isArray(json.data.items) ? json.data.items : [];
    if (json.data.pending_review_count !== undefined) {
      INS.pendingReviewCount = Number(json.data.pending_review_count) || 0;
      insUpdateReviewButton();
    }
    insRenderTemplateMenu();
    for (const report of INS.reportTabs.values()) {
      if (!report.templateId) continue;
      const item = INS.templates.find(t => t.id === report.templateId);
      if (!item) {
        report.html = '';
        if (INS.reportContext === report) insSetReportContext(null);
        insCloseReport(report);
      } else if (report.template && report.template.updated_at !== item.updated_at) {
        void insLoadReport(report, true);
      }
    }
  } catch (err) {
    if (active()) insRenderTemplateMenu(err.message);
  }
}

function insRenderTemplateMenu(error) {
  const host = insNode('insTemplateMenuItems');
  host.replaceChildren();
  const groups = [
    ['我的模板', INS.templates.filter(t => t.is_owner)],
    ['已发布模板', INS.templates.filter(t => !t.is_owner)],
  ];
  for (const [label, items] of groups) {
    if (!items.length) continue;
    const group = insEl('div', 'ins-template-group');
    group.append(insEl('p', 'ins-template-group-label', label));
    for (const item of items) {
      const button = insEl('button');
      button.type = 'button';
      button.append(insEl('span', '', item.name));
      const scope = item.published_scope === 'global' ? '全局' : '本项目';
      const status = item.review_status === 'pending' && item.is_owner ? '审核中'
        : item.has_published ? scope : '私有';
      button.append(insEl('small', '', status));
      button.addEventListener('click', () => {
        insNode('insTemplateMenu').open = false;
        insOpenTemplateView(item);
        insFocusTab();
      });
      group.append(button);
    }
    host.append(group);
  }
  if (error || !host.childElementCount) {
    host.append(insEl('p', 'ins-template-group-label', error || '暂无可用模板'));
  }
}

function insFocusTab() {
  insNode('insTabList').querySelector('[aria-selected="true"]')?.focus();
}

function insShowTab(id) {
  const report = INS.reportTabs.get(id);
  if (!report && id !== 'chat' && id !== 'dashboard') return;
  const changed = INS.selectedTab !== id;
  INS.selectedTab = id;
  const tabList = insNode('insTabList');
  for (const button of tabList.querySelectorAll('[data-ins-tab]')) {
    const selected = button.dataset.insTab === id;
    button.setAttribute('aria-selected', String(selected));
    button.tabIndex = selected ? 0 : -1;
    if (selected) button.classList.remove('has-new-report');
  }
  insNode('insChatStage').hidden = id !== 'chat';
  insNode('insDashboard').hidden = !INS.bootstrapped || id !== 'dashboard';
  const stage = insNode('insTemplateStage');
  stage.hidden = !report;
  if (report) stage.setAttribute('aria-labelledby', report.tab.id);
  for (const tab of INS.reportTabs.values()) {
    if (!tab.frame) continue;
    tab.frame.hidden = tab !== report;
    tab.frame.removeAttribute('id');
  }
  if (report?.frame) {
    report.frame.id = 'insTemplateFrame';
    if (INS.tplData && report.data !== INS.tplData) {
      report.data = INS.tplData;
      report.scriptError = '';
      insReloadSandboxData(report.frame);
    }
  }
  insNode('insPrintable').classList.toggle('ins-chat-active', !insNode('insChatStage').hidden);
  if (changed) {
    insNode('insPrintable').scrollTop = 0;
    const selectedTab = report?.group || tabList.querySelector('[aria-selected="true"]');
    selectedTab?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }
  insRenderReportToolbar();
}

function insNewReport(values) {
  return { id: 'report-' + (++INS.reportCounter), ...values };
}

function insOpenReport(report, activate = true) {
  if (!INS.reportTabs.has(report.id)) {
    INS.reportTabs.set(report.id, report);
    const group = insEl('div', 'ins-report-tab');
    group.setAttribute('role', 'presentation');
    const tab = insEl('button');
    tab.type = 'button';
    tab.id = 'ins-tab-' + report.id;
    tab.setAttribute('role', 'tab');
    tab.setAttribute('aria-controls', 'insTemplateStage');
    tab.dataset.insTab = report.id;
    const tabLabel = insEl('span', 'ins-report-tab-label');
    tab.append(insIcon('document'), tabLabel);
    const close = insEl('button', 'ins-tab-close', '×');
    close.type = 'button';
    close.addEventListener('click', () => {
      insCloseReport(report);
      insFocusTab();
    });
    group.append(tab, close);
    insNode('insDynamicTabs').append(group);
    Object.assign(report, { group, tab, tabLabel, close });
  }
  insUpdateReportTab(report);
  insShowTab(activate ? report.id : INS.selectedTab);
  if (!report.frame) void insLoadReport(report);
}

function insUpdateReportTab(report) {
  report.tabLabel.textContent = report.title;
  report.tab.title = report.title;
  report.close.setAttribute('aria-label', '关闭 ' + report.title);
}

function insCloseReport(report) {
  const ids = ['chat', 'dashboard', ...INS.reportTabs.keys()];
  INS.reportTabs.delete(report.id);
  report.group.remove();
  insUnmountSandbox(report.frame);
  report.frame = null;
  report.request = null;
  if (INS.selectedTab === report.id) insShowTab(ids[ids.indexOf(report.id) - 1] || 'chat');
}

function insOpenTemplateView(item) {
  const report = [...INS.reportTabs.values()].find(r => r.templateId === item.id)
    || insNewReport({ templateId: item.id, title: item.name });
  insOpenReport(report);
}

function insInvalidateReportData(message) {
  INS.tplData = null;
  for (const report of INS.reportTabs.values()) {
    insUnmountSandbox(report.frame);
    report.frame = null;
    report.data = null;
    report.request = null;
    report.scriptError = '';
    report.notice = message;
  }
  insUnmountSandbox(insNode('insStudioPreviewFrame'));
  insUnmountSandbox(insNode('insReviewPreviewFrame'));
  insRenderReportToolbar();
}

function insFetchTemplateDataset(force = false) {
  if (INS.tplData && !force) return Promise.resolve(INS.tplData);
  if (INS.tplDataRequest) return INS.tplDataRequest;
  const { projectId, generation } = INS;
  const request = apiFetch('/api/insights/template-data', { timeout: 175000, projectId })
    .then(({ json, status }) => {
      if (!insCurrentScope(generation, projectId)) throw new Error('当前项目已切换');
      if (json.code !== 0 || !json.data) {
        const message = json.msg || '无法加载项目实时数据';
        if ([401, 403, 404].includes(status)) insInvalidateReportData(message);
        throw new Error(message);
      }
      INS.tplData = json.data;
      return INS.tplData;
    })
    .finally(() => {
      if (INS.tplDataRequest === request) INS.tplDataRequest = null;
    });
  INS.tplDataRequest = request;
  return request;
}

async function insLoadReport(report, reloadCode = false) {
  if (report.request && !reloadCode) return;
  const request = {};
  const { projectId, generation } = INS;
  report.request = request;
  report.notice = '';
  const current = () => insCurrentScope(generation, projectId) && report.request === request;
  insRenderReportToolbar();
  try {
    const codeRequest = report.templateId && (!report.html || reloadCode)
      ? apiFetch(`/api/insights/templates/${encodeURIComponent(report.templateId)}?mode=run`, { timeout: 20000, projectId })
      : null;
    const [response, data] = await Promise.all([codeRequest, insFetchTemplateDataset()]);
    if (!current()) return;
    if (response) {
      const { json } = response;
      if (json.code !== 0 || !json.data?.template) throw new Error(json.msg || '模板不存在或无权查看');
      report.template = json.data.template;
      report.html = json.data.code || '';
      report.title = report.template.name || '自定义视图';
      report.summary = report.template.description || '';
      insUpdateReportTab(report);
    }
    if (!report.html) throw new Error('报告没有可运行的 HTML');
    insRenderReportFrame(report, INS.tplData || data);
  } catch (err) {
    if (current()) {
      if (reloadCode) {
        insUnmountSandbox(report.frame);
        report.frame = null;
        report.html = '';
        if (INS.reportContext === report) insSetReportContext(null);
      }
      report.notice = '无法打开报告：' + err.message;
    }
  } finally {
    if (current()) {
      report.request = null;
      insRenderReportToolbar();
    }
  }
}

function insRenderReportFrame(report, data) {
  if (!report.frame) {
    const markup = insNode('insTemplateFrameMarkup');
    report.frame = markup.content.firstElementChild.cloneNode(false);
    report.frame.removeAttribute('id');
    insNode('insTplFrames').append(report.frame);
  }
  report.frame.title = report.title;
  const selected = INS.selectedTab === report.id;
  report.frame.hidden = !selected;
  if (selected) report.frame.id = 'insTemplateFrame';
  report.data = data;
  report.scriptError = '';
  insMountSandbox(report.frame, report.html, () => report.data, {
    onError: msg => {
      report.scriptError = msg.slice(0, 600);
      if (INS.selectedTab === report.id) insRenderReportToolbar();
    },
  });
}

function insRenderReportToolbar() {
  const report = INS.reportTabs.get(INS.selectedTab);
  if (!report) {
    insNode('insUpdatedAt').textContent = INS.overview ? '数据更新 ' + insDate(INS.overview.generated_at) : '';
    return;
  }
  const tpl = report.template;
  const isOwner = INS.templates.find(t => t.id === report.templateId)?.is_owner === true
    || !!(tpl && tpl.owner_open_id === state.sessionUser?.open_id && tpl.project_id === INS.projectId);
  const badge = (text, tone) => insEl('span', 'ins-tpl-badge ins-tone-' + tone, text);
  const badges = insNode('insTplBadges');
  badges.replaceChildren();
  if (!report.templateId) badges.append(badge(report.temporary ? '临时附件报告' : '对话生成 · 未保存', 'info'));
  if (isOwner) badges.append(badge('我创建的', 'info'));
  if (tpl?.published_scope) badges.append(badge('已发布 · ' + (tpl.published_scope === 'global' ? '全局' : '本项目'), 'good'));
  if (isOwner && tpl?.review_status === 'pending') badges.append(badge('待管理员审核', 'warn'));
  if (isOwner && tpl?.review_status === 'rejected') badges.append(badge('审核未通过', 'risk'));
  insNode('insTplTitle').textContent = report.title;
  insNode('insTplMeta').textContent = [tpl?.owner_name && '作者 ' + tpl.owner_name, report.summary,
    report.data && '数据更新 ' + insDate(report.data.generated_at),
    isOwner && tpl?.review_note && '审核意见 ' + tpl.review_note].filter(Boolean).join(' ｜ ');
  insNode('insTplLoading').hidden = !report.request || !!report.frame;
  const refresh = insNode('insTplRefreshBtn');
  refresh.disabled = !!report.request || !!report.refreshing;
  refresh.querySelector('span').textContent = report.refreshing ? '正在刷新数据…' : '刷新数据';
  insNode('insTplRefineBtn').disabled = !report.html;
  insNode('insTplExport').disabled = !report.frame;
  insNode('insTplSaveBtn').hidden = !!report.templateId || report.temporary || !report.html;
  insNode('insTplEditBtn').hidden = !isOwner;
  insNode('insTplSubmitBtn').hidden = !isOwner;
  insNode('insTplDeleteBtn').disabled = !!report.deleting;
  insNode('insTplDeleteBtn').hidden = !report.templateId || (!INS.access?.is_system_admin && !(isOwner && !tpl?.published_scope));
  insNode('insTplFixBtn').hidden = !report.scriptError || !report.html;
  insNode('insTplErrorText').textContent = [report.notice, report.scriptError && '报告脚本运行异常：' + report.scriptError].filter(Boolean).join(' ｜ ');
  insNode('insTplErrorBar').hidden = !report.notice && !report.scriptError;
}

async function insRefreshReportData(report) {
  if (!report || report.refreshing || report.request) return;
  const generation = INS.generation;
  report.refreshing = true;
  report.notice = '';
  insRenderReportToolbar();
  try {
    const data = await insFetchTemplateDataset(true);
    if (!insCurrentScope(generation) || !INS.reportTabs.has(report.id)) return;
    if (report.frame) {
      report.data = data;
      report.scriptError = '';
      insReloadSandboxData(report.frame);
    } else {
      await insLoadReport(report);
    }
  } catch (err) {
    if (insCurrentScope(generation)) report.notice = '刷新数据失败：' + err.message;
  } finally {
    report.refreshing = false;
    if (insCurrentScope(generation)) insRenderReportToolbar();
  }
}

async function insStartDailyBrief(force = false) {
  if (!INS.overview || !INS.access) return;
  const progress = insNode('insAIProgress');
  const summary = insNode('insAISummary');
  const refresh = insNode('insRefresh');
  if (!INS.overview.lists?.some(list => Number(list.total) > 0)) {
    insSetBriefStatus('当前可见清单暂无记录。');
    refresh.disabled = true;
    return;
  }
  const { lens, projectId, generation } = INS;
  const run = new AbortController();
  INS.briefRun?.abort();
  INS.briefRun = run;
  const active = () => INS.briefRun === run && insCurrentScope(generation, projectId);
  refresh.disabled = true;
  insSetBriefStatus('');
  const keepSummary = force && !!INS.answer;
  const trace = insCreateTraceController(progress, { title: force ? '正在刷新今日简报…' : '正在准备今日简报…' });
  const live = insCreateLiveMarkdown(summary, active, () => { summary.hidden = false; });
  try {
    const result = await insFetchSSE('/api/insights/brief', {
      projectId,
      body: { lens, force: !!force },
      signal: run.signal,
      onStep: text => { if (active()) trace.step(text); },
      onThinking: text => { if (active()) trace.thinking(text); },
      onAnswerDelta: keepSummary ? undefined : live.delta,
    });
    if (!active()) return;
    if (!result.answer) throw new Error('AI 分析失败');
    insRenderDailyBrief(result.answer, !!result.cached);
    trace.finish({ elapsedMs: result.elapsed_ms, hideIfEmpty: !!result.cached });
  } catch (err) {
    if (!active()) return;
    if (!keepSummary) {
      summary.replaceChildren();
      summary.hidden = true;
    }
    insSetBriefStatus((force ? '刷新简报失败：' : '简报暂不可用：') + err.message);
  } finally {
    live.stop();
    trace.finish({ failed: true, hideIfEmpty: true });
    if (active()) {
      INS.briefRun = null;
      refresh.disabled = false;
    }
  }
}

async function insightOpen() {
  insightInit();
  const project = state.currentProject?.id || 'default';
  if (INS.projectId !== project) {
    insightLeave();
    INS.projectId = project;
  }
  if (INS.bootstrapped || INS.bootstrapping) return;
  INS.bootstrapping = true;
  const generation = INS.generation;
  try {
    if (INS.access?.project_id !== project) await insightUpdateAccess();
    if (!insCurrentScope(generation, project) || INS.access?.project_id !== project) return;
    insSetLens(insDefaultLens(INS.access.default_lens), false);
    insNode('insProjectName').textContent = INS.access.project_name || '当前项目';
    insNode('insManage').hidden = !INS.access.can_manage;
    insUpdateReviewButton();
    insNode('insDashboardError').hidden = true;
    insNode('insDashboardLoading').hidden = false;
    insNode('insRefresh').disabled = true;
    insSetBriefStatus('正在读取当前项目数据…');
    void insRefreshTemplateList();
    const { json } = await apiFetch('/api/insights/dashboard', { timeout: 175000, projectId: project });
    if (!insCurrentScope(generation, project)) return;
    if (json.code !== 0) throw new Error(json.msg || '无法加载当前项目数据');
    INS.overview = json.data || {};
    insSetLens(insDefaultLens(INS.overview.default_lens || INS.access.default_lens), true);
    insRenderOverview(INS.overview);
    INS.bootstrapped = true;
    insNode('insDashboardLoading').hidden = true;
    insShowTab(INS.selectedTab);
    void insStartDailyBrief(false);
    await insRestoreWorkingSession(generation, project);
    if (insCurrentScope(generation, project)) insSetComposerReady(true);
  } catch (err) {
    if (!insCurrentScope(generation, project)) return;
    insNode('insDashboardLoading').hidden = true;
    insNode('insDashboardErrorText').textContent = '无法读取项目数据：' + err.message;
    insNode('insDashboardError').hidden = false;
    insSetBriefStatus('无法读取项目数据：' + err.message);
    insNode('insRefresh').disabled = false;
  } finally {
    if (insCurrentScope(generation, project)) INS.bootstrapping = false;
  }
}

function insMetric(title, value, sub, tone) {
  const el = insEl('article', 'ins-kpi ins-tone-' + tone);
  el.append(insEl('span', 'ins-kpi-label', title), insEl('strong', 'ins-kpi-value', value), insEl('span', 'ins-kpi-sub', sub));
  return el;
}

function insBar(label, value, scale, suffix = '', tone = 'info', detail = '') {
  const row = insEl('div', 'ins-list-bar-row ins-tone-' + tone);
  const name = insEl('span', 'ins-list-bar-label', label);
  name.title = label;
  const track = insEl('div', 'ins-list-bar-track');
  track.setAttribute('aria-hidden', 'true');
  const fill = insEl('span', 'ins-list-bar-fill');
  fill.style.width = (scale ? Math.min(100, value / scale * 100) : 0) + '%';
  track.append(fill);
  row.append(name, track, insEl('strong', 'ins-list-bar-value', value + suffix));
  if (detail) row.append(insEl('small', 'ins-list-bar-detail', detail));
  return row;
}

function insRenderListShortcuts(data) {
  const rail = insNode('insActions');
  if (!rail) return;
  rail.replaceChildren();
  const lists = Array.isArray(data?.lists) ? data.lists : [];
  if (!lists.length) {
    rail.append(insEl('p', 'ins-panel-empty', '当前可见范围内暂无清单。'));
    return;
  }
  for (const list of lists) {
    const tone = list.overdue ? 'risk' : (list.stale_count ? 'warn' : 'good');
    const item = insEl('article', 'ins-action ins-tone-' + tone);
    const rateTxt = list.status_field ? `完成率 ${Number(list.completion_rate_pct || 0).toFixed(1)}%` : '待识别状态列';
    item.append(insEl('span', 'ins-action-tag', rateTxt));
    item.append(insEl('h4', '', list.name || '未命名清单'));
    const stats = [`共 ${list.total || 0} 条`, `已完成 ${list.completed || 0}`];
    if (list.overdue) stats.push(`逾期 ${list.overdue}`);
    if (list.stale_count) stats.push(`3天未更 ${list.stale_count}`);
    item.append(insEl('p', '', stats.join(' · ')));
    const btn = insEl('button', 'btn btn-secondary btn-sm ins-action-button', '查看原表');
    btn.type = 'button';
    btn.append(insIcon('arrowUpRight'));
    btn.addEventListener('click', () => {
      if (list.id) switchView('list:' + list.id);
    });
    item.append(btn);
    rail.append(item);
  }
}

function insRenderOverview(data) {
  const lists = Array.isArray(data.lists) ? data.lists : [];
  const sum = (rows, key) => rows.reduce((total, row) => total + (Number(row[key]) || 0), 0);
  const trackedLists = lists.filter(list => list.status_field);
  const tracked = sum(trackedLists, 'total');
  const completed = sum(trackedLists, 'completed');
  const overdue = sum(lists, 'overdue');
  const stale = sum(lists, 'stale_count');
  const myTotal = sum(lists, 'my_total_count');
  const myTracked = sum(trackedLists, 'my_total_count');
  const myOpen = sum(trackedLists, 'my_open_count');
  const personal = lists.filter(list => Number(list.my_total_count) > 0);
  const openByAssignee = new Map();
  for (const list of lists) {
    for (const [name, count] of Object.entries(list.assignee_counts || {})) {
      openByAssignee.set(name, (openByAssignee.get(name) || 0) + Number(count));
    }
  }
  const rows = [];
  const progressRows = lists.map(list => {
    if (!list.status_field) return insEl('p', 'ins-panel-empty', list.name + ' · 缺少可识别的状态字段');
    const rate = Number(list.completion_rate_pct) || 0;
    return insBar(list.name, rate, 100, '%', list.overdue ? 'warn' : 'good', list.completed + ' / ' + list.total + ' 已完成');
  });
  const busiest = [...openByAssignee].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0], 'zh-CN')).slice(0, 8);
  const ownerRows = busiest.map(([name, count]) => insBar(name, count, busiest[0][1]));
  let kpis;
  const title = insEl('h4', 'ins-panel-title');
  if (INS.lens === 'exec') {
    kpis = [
      ['清单完成率', tracked ? (completed / tracked * 100).toFixed(1) + '%' : '—', '按已识别状态的记录统计', 'good'],
      ['已完成事项', tracked ? completed : '—', '状态已识别的记录 ' + tracked + ' 条', 'info'],
      ['已确认逾期', overdue, '有可识别的状态和截止日期', 'risk'],
      ['未完成事项', tracked ? tracked - completed : '—', '来自 ' + trackedLists.length + ' 个状态可识别的清单', 'warn'],
    ];
    title.textContent = '各清单交付进度';
    rows.push(...progressRows);
  } else if (INS.lens === 'pm') {
    kpis = [
      ['未完成事项', tracked ? tracked - completed : '—', '来自有可识别状态的清单', 'info'],
      ['已确认逾期', overdue, '有可识别的状态和截止日期', 'risk'],
      ['至少 3 天未更新', stale, '未完成且更新时间可解析', 'warn'],
      ['有待办的负责人', openByAssignee.size, '按清单中的负责人姓名统计', 'good'],
    ];
    title.textContent = '负责人工作量与清单瓶颈';
    if (ownerRows.length) {
      rows.push(insEl('h5', 'ins-panel-subtitle', openByAssignee.size > 8 ? '未完成事项最多的 8 位负责人' : '按负责人统计的未完成事项'));
      rows.push(...ownerRows);
    } else {
      rows.push(insEl('p', 'ins-panel-empty', '暂无同时识别到负责人和状态的未完成事项。'));
    }
    const bottlenecks = lists.filter(list => list.overdue || list.stale_count);
    if (bottlenecks.length) {
      rows.push(insEl('h5', 'ins-panel-subtitle', '逾期或长时间未更新的清单'));
      for (const list of bottlenecks) {
        rows.push(insEl('p', 'ins-bottleneck', list.name + ' · 逾期 ' + list.overdue + ' 条 · 至少 3 天未更新 ' + list.stale_count + ' 条'));
      }
    }
  } else {
    kpis = [
      ['我的未完成', myTracked ? myOpen : '—', '有可识别状态的本人事项', 'warn'],
      ['我的已完成', myTracked ? myTracked - myOpen : '—', '有可识别状态的本人事项', 'good'],
      ['分配给我的事项', myTotal, '按负责人姓名匹配', 'info'],
      ['状态未识别', myTotal - myTracked, '来自未识别状态字段的清单', 'risk'],
    ];
    title.textContent = data.viewer_name ? '个人任务分布 · ' + data.viewer_name : '个人任务分布';
    for (const list of personal) {
      const open = Number(list.my_open_count) || 0;
      const total = Number(list.my_total_count) || 0;
      if (list.status_field) rows.push(insBar(list.name, open, total, '', 'warn', open + ' 未完成 · ' + (total - open) + ' 已完成'));
      else rows.push(insBar(list.name, total, total, '', 'info', total + ' 项 · 状态未识别'));
    }
  }
  insNode('insOverviewMetrics').replaceChildren(...kpis.map(args => insMetric(...args)));
  insNode('insBriefMetrics').replaceChildren(...kpis.map(([label, value, , tone]) => {
    const metric = insEl('span', 'ins-brief-metric ins-tone-' + tone, label);
    metric.append(insEl('strong', '', value));
    return metric;
  }));
  if (!rows.length) rows.push(insEl('p', 'ins-panel-empty', INS.lens === 'dev' ? '当前可见清单中暂无匹配到本人姓名的负责人记录。' : '当前可见范围内暂无清单数据。'));
  if (INS.lens !== 'exec' && progressRows.length) rows.push(insEl('h5', 'ins-panel-subtitle', '各清单交付进度'), ...progressRows);
  if (INS.lens !== 'pm' && ownerRows.length) rows.push(insEl('h5', 'ins-panel-subtitle', '负责人待办负荷'), ...ownerRows);
  insNode('insOverviewCharts').replaceChildren(title, ...rows);
  insRenderListShortcuts(data);
  if (Array.isArray(data.warnings) && data.warnings.length) {
    insNode('insDataNote').textContent = '数据注意：' + data.warnings.slice(0, 2).join('；');
  } else {
    insNode('insDataNote').textContent = 'AI 分析仅围绕当前项目数据回答';
  }
}

function insRenderDailyBrief(answer, fromCache) {
  INS.answer = answer;
  const markdown = answer.markdown || answer.summary || answer.headline || '';
  const summary = insNode('insAISummary');
  insRenderMarkdown(summary, markdown);
  summary.hidden = false;
  const time = insNode('insReportTime');
  time.hidden = !answer.generated_at;
  if (answer.generated_at) time.setAttribute('datetime', answer.generated_at);
  else time.removeAttribute('datetime');
  time.textContent = insDate(answer.generated_at) + (fromCache ? ' · 缓存' : '');

  const cards = insNode('insAICards');
  cards.replaceChildren();
  const sections = markdown.split(/^##\s+/m).slice(1);
  for (const section of sections) {
    const [title, ...lines] = section.trim().split('\n');
    if (!['关键关注', '优先动作'].includes(title.trim()) || !lines.join('').trim()) continue;
    const card = insEl('article', 'ins-card');
    const body = insEl('div', 'ins-md');
    insRenderMarkdown(body, lines.join('\n'));
    card.append(insEl('h4', 'ins-card-title', title.trim()), body);
    cards.append(card);
  }
  insNode('insAnalysisHeading').hidden = !cards.childElementCount;
}

function insSetReportContext(report) {
  INS.reportContext = report;
  insNode('insReportContext').hidden = !report;
  insNode('insReportContextText').textContent = report ? '微调报告 · ' + report.title : '';
  const input = insNode('insQuestion');
  input.placeholder = report ? '描述你想怎样修改这份报告…' : '询问项目进度、风险，或生成报告…';
  if (report) input.setAttribute('aria-describedby', 'insReportContextText');
  else input.removeAttribute('aria-describedby');
}

function insRefineReport(report) {
  if (!report?.html) return;
  insSetReportContext(report);
  insShowTab('chat');
  insNode('insQuestion').focus();
}

function insSaveReportAsTemplate(report) {
  if (!report?.html || report.temporary) return;
  return report.templateId ? insOpenStudio(report.templateId) : insOpenStudio('', report);
}

function insConvertToInteractiveView(question, analysisMarkdown, triggerBtn) {
  if (INS.chatRun) {
    if (typeof showToast === 'function') showToast('AI 正在分析中，请稍候再试', 'info');
    return;
  }
  if (triggerBtn) triggerBtn.disabled = true;
  const intro = '请将以下分析做成可筛选、可下钻、可点击跳转工作台原表的交互式 HTML 看板：';
  const block = [intro, question ? '用户问题：' + question : '', '分析结论：\n' + (analysisMarkdown || '')].filter(Boolean).join('\n\n');
  insNode('insQuestion').value = [...block].slice(0, 1800).join('');
  void insAsk();
}

function insAppendReportCard(container, report) {
  const card = insEl('article', 'ins-chat-report-card');
  const info = insEl('div', 'ins-chat-report-info');
  const icon = insEl('span', 'ins-chat-report-icon');
  icon.append(insIcon('document', 16));
  const copy = insEl('div');
  copy.append(insEl('strong', '', report.title), insEl('p', '', report.summary || '基于当前项目数据的 HTML 报告'));
  info.append(icon, copy);
  const actions = insEl('div', 'ins-chat-report-actions');
  const open = insEl('button', 'btn btn-primary btn-sm', '在页签中查看');
  open.append(insIcon('arrowUpRight'));
  const save = insEl('button', 'btn btn-secondary btn-sm', '存为模板');
  save.prepend(insIcon('save'));
  open.type = save.type = 'button';
  open.addEventListener('click', () => { insOpenReport(report); insFocusTab(); });
  save.addEventListener('click', () => void insSaveReportAsTemplate(report));
  actions.append(open);
  if (!report.temporary) actions.append(save);
  card.append(info, actions);
  container.append(card);
}

function insCreateUserMessage(question, files, lens, attachmentContext = '') {
  const userName = (state.sessionUser?.name || INS.overview?.viewer_name || (typeof getMyName === 'function' ? getMyName() : '') || '').trim() || '我';
  const user = insEl('article', 'ins-chat-message ins-chat-user');
  const content = insEl('div', 'ins-chat-user-content');
  content.append(insEl('h3', 'ins-chat-author', lens ? `${userName} · ${INS_LENSES[lens].label}` : userName));
  if (question) content.append(insEl('p', 'ins-chat-question', question));
  if (files.length) {
    const attachments = insEl('div', 'ins-chat-attachments');
    attachments.setAttribute('aria-label', '本轮临时附件');
    attachments.append(...files.map(file => insAttachmentChip(file)));
    content.append(attachments);
  } else if (attachmentContext || !question) {
    content.append(insEl('small', 'ins-status', '已上传临时附件'));
  }
  user.append(content, insUserAvatar(userName));
  return user;
}

function insAppendAnswerActions(container, question, answer, hasReport) {
  if (!answer.trim() || answer.startsWith('分析失败：') || insInsightRefusalText(answer)) return;
  const actions = insEl('div', 'ins-convert-view-wrap');
  if (!hasReport) {
    const convert = insEl('button', 'btn btn-secondary btn-sm', '转为交互视图');
    convert.type = 'button';
    convert.addEventListener('click', () => insConvertToInteractiveView(question, answer, convert));
    actions.append(convert);
  }
  const distill = insEl('button', 'btn btn-secondary btn-sm', '沉淀为记忆');
  distill.type = 'button';
  distill.addEventListener('click', () => void insPreviewMemory(question, answer));
  actions.append(distill);
  container.append(actions);
}

async function insRestoreWorkingSession(generation, projectId) {
  let json;
  try {
    ({ json } = await apiFetch(INS_WORKING_SESSION_PATH, { projectId, timeout: 5000 }));
  } catch (_) {
    return;
  }
  if (!insCurrentScope(generation, projectId) || json.code !== 0 || !Array.isArray(json.data?.turns)) return;
  INS.history = json.data.turns;
  const thread = insNode('insChatThread');
  let question = '';
  for (const turn of INS.history) {
    if (turn.role === 'user') {
      question = turn.content;
      thread.append(insCreateUserMessage(question, [], null, turn.attachment_context));
    } else if (turn.role === 'assistant') {
      const assistant = insEl('article', 'ins-chat-message ins-chat-assistant');
      const content = insEl('div', 'ins-chat-content');
      const body = insEl('div', 'ins-md');
      insRenderMarkdown(body, turn.content);
      content.append(insEl('h3', 'ins-chat-author', '项目洞察 Agent'), body);
      insAppendAnswerActions(content, question, turn.content, !!turn.report_html);
      if (turn.report_html) {
        const report = insNewReport({
          title: turn.report_title || '项目数据报告',
          summary: turn.report_summary || '',
          html: turn.report_html,
          temporary: !!turn.report_temporary,
          prompt: question,
          chatDraft: true,
        });
        insAppendReportCard(content, report);
      }
      assistant.append(insAgentAvatar(), content);
      thread.append(assistant);
    }
  }
}

function insWorkingSessionBody(history) {
  // Count bytes with the same HTML escaping used by Go's JSON encoder.
  const encodedSize = body => new TextEncoder().encode(body.replace(/[<>&\u2028\u2029]/g, ch =>
    '\\u' + ch.charCodeAt(0).toString(16).padStart(4, '0'))).length;
  let turns = history;
  let body = JSON.stringify({ turns });
  const limit = INS_WORKING_SESSION_MAX_BYTES - 64; // Reserve space for the server timestamp.
  while (encodedSize(body) > limit && turns.length > 2) {
    turns = turns.slice(2);
    body = JSON.stringify({ turns });
  }
  if (encodedSize(body) > limit) {
    turns = turns.map(({ role, content, attachment_context }) => ({ role, content, attachment_context }));
    body = JSON.stringify({ turns });
  }
  return body;
}

async function insSaveWorkingSession(projectId, active) {
  try {
    const { json } = await apiFetch(INS_WORKING_SESSION_PATH, {
      projectId, method: 'PUT', body: insWorkingSessionBody(INS.history),
    });
    if (json.code !== 0) throw new Error(json.msg || '保存失败');
  } catch (err) {
    if (active() && typeof showToast === 'function') showToast('对话未能保存供下次续接：' + err.message, 'error');
  }
}

async function insClearChat() {
  if (!INS.bootstrapped || INS.chatRun || INS.clearingChat || insNode('insClearChat').disabled) return;
  const { generation, projectId } = INS;
  INS.clearingChat = true;
  insUpdateComposerControls();
  try {
    const { json } = await apiFetch(INS_WORKING_SESSION_PATH, { projectId, method: 'DELETE' });
    if (!insCurrentScope(generation, projectId)) return;
    if (json.code !== 0) throw new Error(json.msg || '清空失败');
    INS.history = [];
    insSetReportContext(null);
    for (const report of INS.reportTabs.values()) {
      if (report.chatDraft) insCloseReport(report);
    }
    insNode('insChatThread').replaceChildren(insNode('insDailyBrief'));
    insNode('insChatMessages').scrollTop = 0;
    insError('');
  } catch (err) {
    if (insCurrentScope(generation, projectId)) insError('无法清空对话：' + err.message);
  } finally {
    if (insCurrentScope(generation, projectId)) {
      INS.clearingChat = false;
      insUpdateComposerControls();
    }
  }
}

function insSetMemoryKinds(kind) {
  const target = insNode('insMemoryTarget').value;
  const select = insNode('insMemoryKind');
  select.replaceChildren(...Object.entries(INS_MEMORY_KINDS[target]).map(([value, label]) => {
    const option = insEl('option', '', label);
    option.value = value;
    return option;
  }));
  select.value = kind || (target === 'project' ? 'decision' : 'draft');
  insNode('insMemorySourceHint').hidden = target !== 'project';
  insSetMemoryStatus('');
}

function insSetMemoryStatus(text) {
  const status = insNode('insMemoryStatus');
  status.textContent = text;
  status.hidden = !text;
}

async function insPreviewMemory(question, answer) {
  const dialog = insNode('insMemoryDialog');
  if (dialog.open) return;
  const run = { generation: INS.generation, projectId: INS.projectId };
  INS.memoryDraftRun = run;
  const active = () => dialog.open && INS.memoryDraftRun === run && insCurrentScope(run.generation, run.projectId);
  const target = insNode('insMemoryTarget');
  const kind = insNode('insMemoryKind');
  const text = insNode('insMemoryText');
  const save = insNode('insMemorySave');
  target.value = 'personal';
  text.value = '';
  insSetMemoryKinds();
  target.disabled = kind.disabled = text.disabled = save.disabled = true;
  insSetMemoryStatus('正在提炼记忆草稿…');
  dialog.showModal();
  try {
    const { json } = await apiFetch('/api/insights/distill-memory', {
      projectId: run.projectId, method: 'POST', timeout: 28000,
      body: JSON.stringify({ mode: 'preview', question, answer: [...answer].slice(0, 12000).join('') }),
    });
    if (!active()) return;
    if (json.code !== 0) throw new Error(json.msg || '无法提炼记忆草稿');
    target.value = json.data.target;
    insSetMemoryKinds(json.data.kind);
    text.value = json.data.text;
  } catch (err) {
    if (active()) insSetMemoryStatus(err.message);
  } finally {
    if (active()) {
      target.disabled = kind.disabled = text.disabled = save.disabled = false;
      text.focus();
    }
  }
}

async function insCommitMemory() {
  const dialog = insNode('insMemoryDialog');
  const run = INS.memoryDraftRun;
  const save = insNode('insMemorySave');
  if (!dialog.open || !run || save.disabled || !insCurrentScope(run.generation, run.projectId)) return;
  const target = insNode('insMemoryTarget');
  const kind = insNode('insMemoryKind');
  const text = insNode('insMemoryText');
  if (!text.value.trim()) {
    insSetMemoryStatus('请输入记忆正文');
    return;
  }
  const selectedTarget = target.value;
  target.disabled = kind.disabled = text.disabled = save.disabled = true;
  insSetMemoryStatus('正在保存…');
  try {
    const { json } = await apiFetch('/api/insights/distill-memory', {
      projectId: run.projectId, method: 'POST', timeout: 28000,
      body: JSON.stringify({ mode: 'commit', target: selectedTarget, kind: kind.value, text: text.value.trim() }),
    });
    if (!insCurrentScope(run.generation, run.projectId) || INS.memoryDraftRun !== run) return;
    if (json.code !== 0) throw new Error(json.msg || '保存记忆失败');
    dialog.close();
    if (typeof showToast === 'function') showToast(selectedTarget === 'personal' ? '已写入「知识记忆 → 个人记忆」' : '项目记忆已提交审核', 'success');
  } catch (err) {
    if (dialog.open && INS.memoryDraftRun === run && insCurrentScope(run.generation, run.projectId)) insSetMemoryStatus(err.message);
  } finally {
    if (dialog.open && INS.memoryDraftRun === run) target.disabled = kind.disabled = text.disabled = save.disabled = false;
  }
}

async function insAsk() {
  const input = insNode('insQuestion');
  const question = input.value.trim();
  const files = INS.pendingFiles;
  if ((!question && !files.length) || INS.chatRun || !INS.access) return;
  if (input.disabled || INS.clearingChat) return;
  if ([...question].length > 1800) { insError('最多输入 1800 字'); return; }
  if (!INS.overview) { insError('项目数据尚未加载'); return; }

  const run = new AbortController();
  const { generation, projectId, lens, reportContext } = INS;
  INS.chatRun = run;
  const active = () => INS.chatRun === run && insCurrentScope(generation, projectId);
  input.value = '';
  insClearPendingFiles();
  insError('');

  const messages = insNode('insChatMessages');
  const user = insCreateUserMessage(question, files, lens);
  const assistant = insEl('article', 'ins-chat-message ins-chat-assistant');
  const content = insEl('div', 'ins-chat-content');
  const traceHost = insEl('div', 'ins-trace-host');
  const body = insEl('div', 'ins-md');
  content.append(insEl('h3', 'ins-chat-author', '项目洞察 Agent'), traceHost, body);
  assistant.append(insAgentAvatar(), content);
  insNode('insChatThread').append(user, assistant);
  messages.scrollTop = messages.scrollHeight;
  const trace = insCreateTraceController(traceHost, { title: '正在分析你的请求…' });
  let follow = true;
  const trackScroll = () => { follow = messages.scrollHeight - messages.scrollTop - messages.clientHeight < 60; };
  const scrollLatest = () => {
    if (follow && !insNode('insChatStage').hidden) messages.scrollTop = messages.scrollHeight;
  };
  messages.addEventListener('scroll', trackScroll);
  const live = insCreateLiveMarkdown(body, active, null, scrollLatest);

  try {
    const context = String(INS.answer?.markdown || INS.answer?.summary || '').slice(0, 900);
    const request = { text: question, context, lens, history: INS.history.slice(-8) };
    request.history.unshift(...INS.history.slice(0, -8).filter(turn => turn.attachment_context).slice(-8));
    request.history = request.history.map(({ role, content, attachment_context, report_summary }) => ({
      role, content: report_summary ? content + '\n' + report_summary : content, attachment_context,
    }));
    if (reportContext) {
      request.active_report = { id: reportContext.id, title: reportContext.title, code: reportContext.html };
      if (reportContext.temporary) request.active_report.temporary = true;
    }
    let requestBody = request;
    if (files.length) {
      requestBody = new FormData();
      requestBody.append('request', JSON.stringify(request));
      for (const file of files) requestBody.append('attachments', file);
    }
    const result = await insFetchSSE('/api/insights/chat', {
      projectId,
      body: requestBody,
      signal: run.signal,
      onStep: text => { if (active()) { trace.step(text); scrollLatest(); } },
      onThinking: text => { if (active()) { trace.thinking(text); scrollLatest(); } },
      onAnswerDelta: live.delta,
    });
    if (!active()) return;
    if (!result.answer) throw new Error('AI 分析失败');
    const answer = result.answer.markdown || result.answer.summary || '';
    insRenderMarkdown(body, answer);
    trace.finish({ elapsedMs: result.elapsed_ms });
    insAppendAnswerActions(content, question, answer, !!result.report?.html);

    const reply = { role: 'assistant', content: answer };
    if (result.report?.html) {
      // Refine a chat report in place. A saved template can only change through the studio.
      const temporary = !!result.report.temporary;
      const canUpdateDraft = reportContext && !reportContext.templateId && !!reportContext.temporary === temporary;
      const report = canUpdateDraft ? reportContext : insNewReport({});
      Object.assign(report, {
        title: result.report.title || '项目数据报告',
        summary: result.report.summary || '',
        html: result.report.html,
        temporary,
        chatDraft: true,
        prompt: reportContext?.prompt && reportContext.prompt !== question ? `${reportContext.prompt}\n${question}` : question,
      });
      // Keep the last instruction when the draft prompt reaches the studio's limit.
      report.prompt = [...report.prompt].slice(-2000).join('');
      insAppendReportCard(content, report);
      scrollLatest();
      Object.assign(reply, {
        report_title: report.title,
        report_summary: report.summary,
        report_html: report.html,
        report_temporary: report.temporary,
      });
      if (INS.reportContext === reportContext && reportContext) insSetReportContext(report);
      const activate = INS.selectedTab === 'chat' && !input.value;
      insOpenReport(report, activate);
      if (!activate && INS.selectedTab !== report.id) report.tab.classList.add('has-new-report');
      if (report.frame) insRenderReportFrame(report, INS.tplData || report.data);
      if (activate) insFocusTab();
    }
    const turn = { role: 'user', content: question };
    if (typeof result.attachment_context === 'string' && result.attachment_context) {
      turn.attachment_context = result.attachment_context;
    }
    INS.history = [...INS.history, turn, reply].slice(-INS_WORKING_SESSION_MAX_TURNS);
    scrollLatest();
    await insSaveWorkingSession(projectId, active);
  } catch (err) {
    if (!active()) return;
    body.textContent = '分析失败：' + err.message;
    if (!input.value) input.value = question;
    INS.pendingFiles = files;
    insRenderPendingFiles();
  } finally {
    messages.removeEventListener('scroll', trackScroll);
    live.stop();
    trace.finish({ failed: true, hideIfEmpty: true });
    if (active()) {
      INS.chatRun = null;
      insUpdateComposerControls();
      scrollLatest();
    }
  }
}

function insExportPDF() {
  if (INS.selectedTab === 'dashboard' || INS.reportTabs.get(INS.selectedTab)?.frame) window.print();
}

async function insPermissions() {
  const { generation, projectId } = INS;
  const dialog = insNode('insGrantDialog');
  const status = insNode('insGrantStatus');
  const button = insNode('insGrantSave');
  const host = insNode('insGrantMembers');
  const active = () => insCurrentScope(generation, projectId) && !dialog.hidden;
  dialog.hidden = false;
  status.textContent = '正在读取授权…';
  button.disabled = true;
  host.replaceChildren();
  try {
    const { json } = await apiFetch('/api/insights/permissions', { projectId });
    if (!active()) return;
    if (json.code !== 0) throw new Error(json.msg || '加载授权失败');
    (json.data || []).forEach(m => {
      const label = insEl('label', 'ins-grant-member');
      const cb = insEl('input');
      cb.type = 'checkbox';
      cb.value = m.open_id;
      cb.checked = !!m.allowed;
      cb.disabled = !!m.automatic;
      label.append(cb, insEl('span', '', m.name || m.open_id));
      if (m.automatic) label.append(insEl('small', '', '项目管理员自动授权'));
      host.append(label);
    });
    status.textContent = '';
    button.disabled = false;
  } catch (err) {
    if (active()) status.textContent = err.message;
  }
}

async function insSaveGrants() {
  const { generation, projectId } = INS;
  const button = insNode('insGrantSave');
  const status = insNode('insGrantStatus');
  if (button.disabled) return;
  button.disabled = true;
  status.textContent = '正在保存授权…';
  const ids = [...insNode('insGrantMembers').querySelectorAll('input:checked:not(:disabled)')].map(c => c.value);
  try {
    const { json } = await apiFetch('/api/insights/permissions', { method: 'PUT', projectId, body: JSON.stringify({ member_ids: ids }) });
    if (!insCurrentScope(generation, projectId)) return;
    if (json.code !== 0) throw new Error(json.msg || '保存失败');
    insNode('insGrantDialog').hidden = true;
  } catch (err) {
    if (insCurrentScope(generation, projectId)) {
      status.textContent = err.message;
      button.disabled = false;
    }
  }
}

/* ==================== 自定义 AI 模板工坊 & 沙箱预览 ==================== */

function insCloseStudio() {
  ++INS.studioSession;
  INS.studioSourceReport = null;
  INS.studioRun?.abort();
  insUnmountSandbox(insNode('insStudioPreviewFrame'));
  INS.studioRun = null;
  insNode('insStudioGenBtn').disabled = false;
  insNode('insStudioDialog').hidden = true;
}

async function insOpenStudio(tplId = '', report = null) {
  if (!INS.access || !INS.projectId) return;
  insCloseStudio();
  const { projectId, generation, studioSession } = INS;
  const active = () => insCurrentScope(generation, projectId) && INS.studioSession === studioSession;
  INS.studioEditId = tplId;
  INS.studioSourceReport = report;
  insNode('insStudioStatus').textContent = '';
  insNode('insStudioGenStatus').textContent = '';
  insNode('insStudioTrace').replaceChildren();
  insNode('insStudioTrace').hidden = true;
  insNode('insStudioDialog').hidden = false;

  const setRadioScope = (val) => {
    document.querySelectorAll('input[name="insStudioScope"]').forEach(r => {
      r.checked = r.value === (val === 'global' ? 'global' : 'project');
    });
  };

  insNode('insStudioName').value = report?.title || '';
  insNode('insStudioDesc').value = report?.summary || '';
  insNode('insStudioPrompt').value = report?.prompt || '';
  insNode('insStudioCode').value = report?.html || '';
  setRadioScope('project');
  if (!tplId) {
    insNode('insStudioHeading').textContent = report ? '保存对话报告为模板' : '新建自定义数据视图模板';
    if (report) {
      await insPreviewStudioCode();
    } else {
      insMountSandbox(insNode('insStudioPreviewFrame'), '<p>生成代码后可在此预览。</p>', () => null);
    }
    return;
  }

  insNode('insStudioHeading').textContent = '编辑与调试私有模板';
  try {
    const [tplRes, data] = await Promise.all([
      apiFetch(`/api/insights/templates/${encodeURIComponent(tplId)}?mode=draft`, { timeout: 20000, projectId }),
      insFetchTemplateDataset(false),
    ]);
    if (!active()) return;
    if (tplRes.json.code !== 0 || !tplRes.json.data?.template) {
      throw new Error(tplRes.json.msg || '无法加载模板草稿');
    }
    const tpl = tplRes.json.data.template;
    const code = tplRes.json.data.code || '';
    insNode('insStudioName').value = tpl.name || '';
    insNode('insStudioDesc').value = tpl.description || '';
    insNode('insStudioPrompt').value = tpl.prompt || '';
    insNode('insStudioCode').value = code;
    setRadioScope(tpl.submitted_scope || tpl.published_scope || 'project');
    insMountSandbox(insNode('insStudioPreviewFrame'), code, () => INS.tplData || data, {
      onError: (msg) => { insNode('insStudioGenStatus').textContent = '预览脚本报错：' + msg; },
    });
  } catch (err) {
    if (active()) insNode('insStudioStatus').textContent = err.message;
  }
}

async function insPreviewStudioCode() {
  const { generation, studioSession } = INS;
  const active = () => insCurrentScope(generation) && INS.studioSession === studioSession;
  const code = insNode('insStudioCode').value || '';
  if (!code.trim()) return;
  try {
    const data = await insFetchTemplateDataset(false);
    if (!active()) return;
    insNode('insStudioGenStatus').textContent = '';
    insMountSandbox(insNode('insStudioPreviewFrame'), code, () => data, {
      onError: (msg) => { insNode('insStudioGenStatus').textContent = '预览脚本报错：' + msg; },
    });
  } catch (err) {
    if (active()) insNode('insStudioGenStatus').textContent = '数据加载失败：' + err.message;
  }
}

async function insGenerateTemplateCode() {
  if (INS.studioRun) return;
  const { projectId } = INS;
  const name = (insNode('insStudioName').value || '').trim();
  const prompt = (insNode('insStudioPrompt').value || '').trim();
  if (!prompt) { insNode('insStudioGenStatus').textContent = '请先描述你想要生成的视图内容'; return; }

  const run = new AbortController();
  INS.studioRun = run;
  const genBtn = insNode('insStudioGenBtn');
  genBtn.disabled = true;
  insNode('insStudioGenStatus').textContent = '';
  const trace = insCreateTraceController(insNode('insStudioTrace'), {
    title: '正在启动模板生成…',
    onCollapsedSummary: () => '已完成模板生成',
    scrollThinking: true,
  });

  try {
    const [result, data] = await Promise.all([
      insFetchSSE('/api/insights/templates/generate', {
        projectId,
        body: { name, prompt, current_code: insNode('insStudioCode').value || '' },
        signal: run.signal,
        onStep: trace.step,
        onThinking: trace.thinking,
      }),
      insFetchTemplateDataset(false),
    ]);
    if (INS.studioRun !== run) return;
    const htmlCode = result.html_code;
    if (!htmlCode) throw new Error('生成失败');
    insNode('insStudioCode').value = htmlCode;
    if (!name) {
      insNode('insStudioName').value = prompt.slice(0, 18).replace(/[\r\n]/g, ' ');
    }
    insNode('insStudioGenStatus').textContent = '✓ 已生成并在右侧沙箱预览（未保存前仅草稿态）';
    insMountSandbox(insNode('insStudioPreviewFrame'), htmlCode, () => data, {
      onError: (msg) => { insNode('insStudioGenStatus').textContent = '预览脚本报错，可在下方输入修复要求继续让 AI 调整：' + msg; },
    });
    trace.finish();
  } catch (err) {
    if (INS.studioRun === run) insNode('insStudioGenStatus').textContent = err.message;
  } finally {
    run.abort();
    trace.finish({ failed: true, hideIfEmpty: true });
    if (INS.studioRun === run) {
      INS.studioRun = null;
      genBtn.disabled = false;
    }
  }
}

async function insSaveStudioDraft(andSubmit = false) {
  if (INS.studioSaving) return;
  const { projectId, generation, studioSession, studioSourceReport } = INS;
  const active = () => insCurrentScope(generation, projectId) && INS.studioSession === studioSession;
  const name = (insNode('insStudioName').value || '').trim();
  const description = (insNode('insStudioDesc').value || '').trim();
  const prompt = (insNode('insStudioPrompt').value || '').trim();
  const code = (insNode('insStudioCode').value || '').trim();
  if (!name) { insNode('insStudioStatus').textContent = '请先填写模板名称'; return; }
  if (!code) { insNode('insStudioStatus').textContent = '模板代码为空，请先让 AI 生成代码'; return; }

  const scope = document.querySelector('input[name="insStudioScope"]:checked')?.value || 'project';
  INS.studioSaving = true;
  insNode('insStudioSaveBtn').disabled = true;
  insNode('insStudioSaveSubmitBtn').disabled = true;
  insNode('insStudioStatus').textContent = '正在保存…';

  try {
    const url = INS.studioEditId
      ? `/api/insights/templates/${encodeURIComponent(INS.studioEditId)}`
      : '/api/insights/templates';
    const method = INS.studioEditId ? 'PUT' : 'POST';
    const saveRes = await apiFetch(url, {
      method,
      projectId,
      body: JSON.stringify({ name, description, prompt, code }),
    });
    if (saveRes.json.code !== 0 || !saveRes.json.data?.template) {
      throw new Error(saveRes.json.msg || '保存失败');
    }
    let savedTpl = saveRes.json.data.template;
    if (active()) INS.studioEditId = savedTpl.id;

    if (andSubmit) {
      const subRes = await apiFetch(`/api/insights/templates/${encodeURIComponent(savedTpl.id)}/submit`, {
        method: 'POST',
        projectId,
        body: JSON.stringify({ scope }),
      });
      if (subRes.json.code !== 0) throw new Error(subRes.json.msg || '提交审核失败');
      savedTpl = subRes.json.data.template;
    }

    if (!active()) return;
    insCloseStudio();
    const report = [...INS.reportTabs.values()].find(r => r.templateId === savedTpl.id)
      || studioSourceReport || insNewReport({});
    report.request = null;
    Object.assign(report, {
      templateId: savedTpl.id,
      template: savedTpl,
      title: savedTpl.name,
      summary: savedTpl.description || '',
      html: code,
      prompt,
    });
    insOpenReport(report);
    if (report.frame) insRenderReportFrame(report, INS.tplData || report.data);
    insFocusTab();
    await insRefreshTemplateList();
  } catch (err) {
    if (active()) insNode('insStudioStatus').textContent = err.message;
  } finally {
    INS.studioSaving = false;
    insNode('insStudioSaveBtn').disabled = false;
    insNode('insStudioSaveSubmitBtn').disabled = false;
  }
}

function insOpenSubmitDialog(tplId) {
  const item = INS.templates.find(t => t.id === tplId);
  if (!item) return;
  INS.submitTargetId = tplId;
  insNode('insSubmitStatus').textContent = '';
  insNode('insSubmitTplName').textContent = '模板：' + item.name;
  const preferred = item.submitted_scope || item.published_scope || 'project';
  document.querySelectorAll('input[name="insSubmitScope"]').forEach(r => {
    r.checked = r.value === (preferred === 'global' ? 'global' : 'project');
  });
  insNode('insSubmitDialog').hidden = false;
}

async function insConfirmSubmitScope() {
  const { submitTargetId, generation, projectId } = INS;
  if (!submitTargetId) return;
  const button = insNode('insSubmitConfirm');
  button.disabled = true;
  const scope = document.querySelector('input[name="insSubmitScope"]:checked')?.value || 'project';
  try {
    const { json } = await apiFetch(`/api/insights/templates/${encodeURIComponent(submitTargetId)}/submit`, {
      method: 'POST',
      projectId,
      body: JSON.stringify({ scope }),
    });
    if (json.code !== 0) throw new Error(json.msg || '提交失败');
    if (!insCurrentScope(generation, projectId) || INS.submitTargetId !== submitTargetId) return;
    insNode('insSubmitDialog').hidden = true;
    await insRefreshTemplateList();
  } catch (err) {
    if (insCurrentScope(generation, projectId)) insNode('insSubmitStatus').textContent = err.message;
  } finally {
    button.disabled = false;
  }
}

async function insDeleteActiveTemplate(report) {
  if (!report?.templateId || report.deleting) return;
  if (!window.confirm(`确认删除模板「${report.title}」？删除后不可恢复。`)) return;
  const { generation, projectId } = INS;
  report.deleting = true;
  insRenderReportToolbar();
  try {
    const { json } = await apiFetch(`/api/insights/templates/${encodeURIComponent(report.templateId)}`, {
      method: 'DELETE',
      projectId,
    });
    if (json.code !== 0) throw new Error(json.msg || '删除失败');
    if (!insCurrentScope(generation, projectId)) return;
    INS.templates = INS.templates.filter(item => item.id !== report.templateId);
    report.html = '';
    if (INS.reportContext === report) insSetReportContext(null);
    if (INS.reportTabs.has(report.id)) insCloseReport(report);
    insRenderTemplateMenu();
    await insRefreshTemplateList();
  } catch (err) {
    if (insCurrentScope(generation, projectId)) report.notice = err.message;
  } finally {
    report.deleting = false;
    if (insCurrentScope(generation, projectId)) insRenderReportToolbar();
  }
}

/* ==================== 系统管理员审核台 ==================== */

function insCloseReviewDialog() {
  INS.reviewSelectedId = '';
  insNode('insReviewDialog').hidden = true;
  insUnmountSandbox(insNode('insReviewPreviewFrame'));
}

async function insOpenReviewDialog() {
  if (!INS.access?.is_system_admin) return;
  const { projectId, generation } = INS;
  const active = () => insCurrentScope(generation, projectId) && !insNode('insReviewDialog').hidden;
  insNode('insReviewDialog').hidden = false;
  insNode('insReviewStatus').textContent = '';
  insNode('insReviewPane').hidden = true;
  insNode('insReviewEmpty').hidden = false;
  INS.reviewSelectedId = '';

  try {
    const { json } = await apiFetch('/api/insights/templates/reviews', { projectId });
    if (!active()) return;
    if (json.code !== 0) throw new Error(json.msg || '加载失败');
    INS.reviewItems = Array.isArray(json.data?.items) ? json.data.items : [];
    insRenderReviewList();
    if (INS.reviewItems.length) {
      await insSelectReviewItem(INS.reviewItems[0].id);
    }
  } catch (err) {
    if (active()) insNode('insReviewStatus').textContent = err.message;
  }
}

function insRenderReviewList() {
  const host = insNode('insReviewList');
  host.replaceChildren();
  if (!INS.reviewItems.length) {
    host.append(insEl('p', 'ins-panel-empty', '暂无待审核或已上架模板。'));
    return;
  }
  const statusMap = { pending: '待审核', approved: '已上架', rejected: '已驳回', private: '私有' };
  for (const item of INS.reviewItems) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'ins-review-item' + (item.id === INS.reviewSelectedId ? ' active' : '');
    const stTxt = statusMap[item.review_status] || item.review_status;
    const scopeTxt = (item.review_status === 'pending' ? item.submitted_scope : item.published_scope) === 'global' ? '全局' : '本项目';
    btn.append(
      insEl('strong', '', item.name),
      insEl('small', '', `${item.owner_name || '成员'} · ${item.project_name || item.project_id}`),
      insEl('small', '', `[${stTxt} · ${scopeTxt}]`),
    );
    btn.addEventListener('click', () => void insSelectReviewItem(item.id));
    host.append(btn);
  }
}

function insToggleReviewTab(showPreview) {
  insNode('insReviewTabPreview').setAttribute('aria-pressed', String(showPreview));
  insNode('insReviewTabCode').setAttribute('aria-pressed', String(!showPreview));
  insNode('insReviewPreviewFrame').hidden = !showPreview;
  insNode('insReviewCode').hidden = showPreview;
}

async function insSelectReviewItem(tplId) {
  const { projectId, generation } = INS;
  const active = () => insCurrentScope(generation, projectId) && INS.reviewSelectedId === tplId;
  INS.reviewSelectedId = tplId;
  insRenderReviewList();
  insNode('insReviewPane').hidden = true;
  insNode('insReviewStatus').textContent = '正在读取审核详情…';
  insUnmountSandbox(insNode('insReviewPreviewFrame'));
  insToggleReviewTab(true);
  try {
    const [res, data] = await Promise.all([
      apiFetch(`/api/insights/templates/${encodeURIComponent(tplId)}?mode=review`, { projectId }),
      insFetchTemplateDataset(false),
    ]);
    if (!active()) return;
    if (res.json.code !== 0 || !res.json.data?.template) throw new Error(res.json.msg || '加载详情失败');
    const tpl = res.json.data.template;
    const code = res.json.data.code || '';

    const isPending = tpl.review_status === 'pending';
    const hasPub = !!tpl.published_scope;
    const reqScope = isPending ? (tpl.submitted_scope || 'project') : (tpl.published_scope || 'project');

    insNode('insReviewMeta').textContent = `模板：${tpl.name} ｜ 作者：${tpl.owner_name || tpl.owner_open_id} ｜ 来源项目：${tpl.project_name || tpl.project_id} ｜ 状态：${isPending ? '待审核' : '已发布'}${tpl.description ? ' ｜ 说明：' + tpl.description : ''}`;
    insNode('insReviewCode').textContent = code;
    insNode('insReviewScope').value = reqScope;
    insNode('insReviewNote').value = tpl.review_note || '';
    insNode('insReviewApproveBtn').hidden = !isPending;
    insNode('insReviewRejectBtn').hidden = !isPending;
    insNode('insReviewUnpublishBtn').hidden = !hasPub;
    insNode('insReviewEmpty').hidden = true;
    insNode('insReviewPane').hidden = false;
    insNode('insReviewStatus').textContent = '';

    insMountSandbox(insNode('insReviewPreviewFrame'), code, () => data, {
      onError: (msg) => { insNode('insReviewStatus').textContent = '沙箱运行报错：' + msg; },
    });
  } catch (err) {
    if (active()) insNode('insReviewStatus').textContent = err.message;
  }
}

async function insSubmitAdminDecision(action) {
  const { reviewSelectedId, projectId, generation } = INS;
  if (!reviewSelectedId) return;
  const scope = insNode('insReviewScope').value;
  const note = insNode('insReviewNote').value || '';
  insNode('insReviewStatus').textContent = '处理中…';
  try {
    const { json } = await apiFetch(`/api/insights/templates/reviews/${encodeURIComponent(reviewSelectedId)}`, {
      method: 'POST',
      projectId,
      body: JSON.stringify({ action, scope, note }),
    });
    if (json.code !== 0) throw new Error(json.msg || '操作失败');
    if (!insCurrentScope(generation, projectId)) return;
    await insRefreshTemplateList();
    if (insCurrentScope(generation, projectId) && !insNode('insReviewDialog').hidden) await insOpenReviewDialog();
  } catch (err) {
    if (insCurrentScope(generation, projectId) && INS.reviewSelectedId === reviewSelectedId) insNode('insReviewStatus').textContent = err.message;
  }
}
