'use strict';

const projectMemory = (() => {
  const projectKinds = {
    resolution: '解决方案', decision: '项目决策', acceptance: '验收标准', standard: '项目规范',
    architecture: '技术架构', rule: '业务规则', lesson: '经验教训',
  };
  const personalKinds = {
    preference: '个人偏好', habit: '工作习惯', output_format: '输出格式', terminology: '常用术语',
    common_field: '常用字段', background: '个人背景', draft: '草稿',
  };
  const sourceKinds = {list: '飞书清单', docx: '飞书云文档', wiki: '飞书 Wiki 节点', project_background: '项目背景文件', conversation: '群会话消息'};
  const recordKinds = new Set(['list', 'conversation']);
  const statusLabels = {
    candidate: '待审核', trusted: '已确认', returned: '已退回', needs_review: '需复核', invalid: '已失效',
  };
  const timeout = 30000;

  function validID(value) {
    return typeof value === 'string' && /^[a-zA-Z0-9_.:-]{1,160}$/.test(value) && value !== '.' && value !== '..';
  }

  function sourceRef({kind, source_id, record_id}) {
    if (!Object.hasOwn(sourceKinds, kind) || !validID(source_id) ||
        (recordKinds.has(kind) ? !validID(record_id) : !!record_id)) {
      throw new Error('请填写有效的来源 ID。清单与群会话还需要记录或消息 ID。');
    }
    return recordKinds.has(kind) ? {kind, source_id, record_id} : {kind, source_id};
  }

  function checkedText(value, required) {
    const text = value.trim();
    if ((required && !text) || new TextEncoder().encode(text).length > 32000) {
      throw new Error('请核对正文。必填项不可留空，正文上限为 32 KB。');
    }
    return text;
  }

  function projectPayload({kind, text, sources}, item) {
    if (!Object.hasOwn(projectKinds, kind)) throw new Error('请选择记忆类型。');
    const refs = sources.map(sourceRef);
    if (!refs.length || refs.length > 12 || new Set(refs.map(ref => JSON.stringify(ref))).size !== refs.length) {
      throw new Error('请选择 1 至 12 个不同的来源。');
    }
    return {kind, text: checkedText(text, !!item), sources: refs, ...(item ? {version: item.version} : {})};
  }

  function personalPayload({kind, text, disabled, duration}, item, now = Date.now()) {
    if (!Object.hasOwn(personalKinds, kind)) throw new Error('请选择个人记忆类型。');
    const expires = duration === 'keep' && item?.expires_at ? Date.parse(item.expires_at) : null;
    if (expires !== null && !(expires > now)) throw new Error('这条个人记忆已到期，请刷新列表。');
    const ttl = expires === null ? Number(duration) : Math.max(1, Math.floor((expires - now) / 1000));
    if (!Number.isSafeInteger(ttl) || ttl < 0 || ttl > 31536000) throw new Error('请选择有效的到期时间。');
    return {kind, text: checkedText(text, true), disabled, ttl_seconds: ttl, ...(item ? {version: item.version} : {})};
  }

  function validItem(mode, item) {
    if (!validID(item?.id) || !Number.isSafeInteger(item.version) || item.version < 1 || typeof item.text !== 'string') return false;
    if (mode === 'personal') {
      return Object.hasOwn(personalKinds, item.kind) && typeof item.disabled === 'boolean' &&
        (!item.expires_at || Number.isFinite(Date.parse(item.expires_at)));
    }
    return Object.hasOwn(projectKinds, item.kind) && Object.hasOwn(statusLabels, item.status) &&
      Array.isArray(item.dependencies) && item.dependencies.length > 0 && item.dependencies.every(dep => {
        try {
          sourceRef(dep);
          return typeof dep.version === 'string' && !!dep.version;
        } catch (_) { return false; }
      });
  }

  function sourceURL(dep, projectId) {
    const ref = sourceRef(dep);
    const id = encodeURIComponent(ref.source_id);
    const query = '?project_id=' + encodeURIComponent(projectId);
    switch (ref.kind) {
      case 'list':
        return ref.record_id.startsWith('rec') ? '/api/lists/' + id + '/record-link/' + encodeURIComponent(ref.record_id) + query : '';
      case 'project_background':
        return '/api/project-background/' + id + query + '&preview=1';
      case 'docx':
      case 'wiki':
        return 'https://www.feishu.cn/' + ref.kind + '/' + id;
      default:
        return '';
    }
  }

  function canAct(scope, mode, action, item) {
    if (mode === 'personal') return ['create', 'edit', 'delete'].includes(action);
    return action === 'create' || (scope.canManage === true && !!item && (
      action === 'edit' || action === 'delete' || (action === 'confirm' && item.status === 'candidate') ||
      (action === 'return' && item.status === 'candidate') ||
      (action === 'invalidate' && ['trusted', 'needs_review', 'returned'].includes(item.status))
    ));
  }

  function apiError(status) {
    const messages = {
      400: '请检查内容和来源。提交内容须能通过来源与敏感信息校验。',
      401: '登录或个人授权无法核实，请重新登录或授权后刷新。',
      403: '当前账号无法执行此操作，请核对项目和来源权限。',
      404: '记忆不存在或当前账号无法访问，请刷新。',
      409: '版本、状态或来源权限无法核实，请刷新后再操作。',
      503: '授权知识服务暂不可用，请稍后刷新。',
    };
    return Object.assign(new Error(messages[status] || '暂时无法取得服务端结果。'), {status});
  }

  function createSession(request, getScope) {
    let current = null;
    function enter() {
      const scope = getScope();
      current = scope?.userId && scope?.projectId ? {...scope} : null;
      return current;
    }
    function isCurrent(scope) {
      const live = getScope();
      return !!scope && scope === current && live?.userId === scope.userId &&
        live?.projectId === scope.projectId && live?.canManage === scope.canManage;
    }
    async function call(scope, mode, method, path = '', body) {
      if (!isCurrent(scope)) return undefined;
      let reply;
      try {
        reply = await request('/api/memory/' + mode + path, {
          method, projectId: scope.projectId, cache: 'no-store', timeout,
          ...(body !== undefined ? {body: JSON.stringify(body)} : {}),
        });
      } catch (error) {
        if (!isCurrent(scope)) return undefined;
        throw apiError(error?.status);
      }
      if (!isCurrent(scope)) return undefined;
      if (!reply?.ok || reply.json?.code !== 0) throw apiError(reply?.status);
      return reply.json.data;
    }
    return {enter, isCurrent, call, leave() { current = null; }};
  }

  function mount(root, {request, getScope, escapeHTML, confirm}) {
    const session = createSession(request, getScope);
    const list = root.querySelector('[data-memory-list]');
    const status = root.querySelector('[data-memory-status]');
    const projectName = root.querySelector('[data-memory-project]');
    const add = root.querySelector('[data-memory-action="new"]');
    const refresh = root.querySelector('[data-memory-action="refresh"]');
    const tabs = [...root.querySelectorAll('[data-memory-mode]')];
    const filter = root.querySelector('[data-memory-filter]');
    const dialog = root.querySelector('dialog');
    const panel = dialog.querySelector('[data-memory-panel]');
    const dialogStatus = dialog.querySelector('[data-memory-dialog-status]');
    let scope, operation, selected, editor, expiryTimer;
    let mode = 'project';
    let rows = [];
    let loaded = false;

    function showStatus(message = '', error = false) {
      status.textContent = message;
      status.classList.toggle('memory-error', error);
      dialogStatus.textContent = dialog.open ? message : '';
    }

    function clearPanel() {
      selected = null;
      editor = null;
      if (dialog.open) dialog.close();
      dialogStatus.textContent = '';
      panel.replaceChildren();
    }

    function leave() {
      clearTimeout(expiryTimer);
      session.leave();
      scope = operation = null;
      loaded = false;
      rows = [];
      clearPanel();
      list.replaceChildren();
      projectName.textContent = '';
      showStatus();
      add.disabled = refresh.disabled = true;
    }

    function active(job) {
      return operation === job && session.isCurrent(scope);
    }

    function controls() {
      const locked = operation?.type === 'write';
      add.disabled = !loaded || !!operation;
      refresh.disabled = !!operation;
      tabs.forEach(tab => {
        tab.setAttribute('aria-pressed', String(tab.dataset.memoryMode === mode));
        tab.disabled = locked;
      });
      filter.parentElement.hidden = mode !== 'project';
      list.setAttribute('aria-busy', String(!!operation));
      panel.querySelectorAll('button, input, textarea, select').forEach(el => { el.disabled = !!operation; });
    }

    function action(text, act, extra = '') {
      return '<button type="button" class="btn btn-secondary btn-sm ' + extra + '" data-memory-action="' + act + '">' + text + '</button>';
    }

    function when(value) {
      const date = new Date(value);
      return Number.isFinite(date.getTime()) ? date.toLocaleString('zh-CN') : '';
    }

    function renderList() {
      const personal = mode === 'personal';
      const want = filter.value;
      const now = Date.now();
      clearTimeout(expiryTimer);
      if (personal) {
        rows = rows.filter(item => !item.expires_at || Date.parse(item.expires_at) > now);
        if (selected?.expires_at && Date.parse(selected.expires_at) <= now) clearPanel();
        const next = rows.reduce((soonest, item) => item.expires_at
          ? Math.min(soonest, Date.parse(item.expires_at)) : soonest, Infinity);
        if (Number.isFinite(next)) expiryTimer = setTimeout(() => {
          if (session.isCurrent(scope)) renderList();
        }, Math.min(next - now, 2147483647));
      }
      const policy = root.querySelector('[data-memory-policy]');
      if (policy) policy.hidden = !personal;
      const visible = personal ? rows : rows.filter(item => want === 'all' || item.status === want);
      add.textContent = personal ? '新建个人记忆' : '提交候选记忆';
      if (loaded && !visible.length) list.textContent = personal ? '当前项目还没有个人记忆。' : '当前筛选下没有可访问的记忆。';
      else list.innerHTML = visible.map(item => {
        const label = personal ? (item.disabled ? '已禁用' : '已启用') : statusLabels[item.status];
        const kind = (personal ? personalKinds : projectKinds)[item.kind];
        const date = personal && item.expires_at ? '到期 ' + when(item.expires_at) : when(item.updated_at);
        return '<article class="memory-entry"><div class="memory-entry-meta"><span>' + kind +
          '</span><span class="memory-state">' + label + '</span>' +
          (date ? '<time>' + escapeHTML(date) + '</time>' : '') + '</div><p>' +
          escapeHTML(item.text) + '</p><button type="button" class="btn btn-secondary btn-sm" data-memory-id="' +
          escapeHTML(item.id) + '">' + (personal ? '查看或编辑' : scope.canManage && item.status === 'candidate' ? '查看及审核' : '查看详情') + '</button></article>';
      }).join('');
    }

    async function load(next = mode) {
      if (!session.isCurrent(scope) || operation?.type === 'write') return;
      const job = operation = {type: 'read'};
      mode = next;
      filter.value = 'all';
      rows = [];
      loaded = false;
      clearPanel();
      renderList();
      controls();
      showStatus('正在读取当前项目的记忆…');
      try {
        const items = await session.call(scope, next, 'GET');
        if (!active(job)) return;
        if (!Array.isArray(items) || !items.every(item => validItem(next, item))) throw apiError();
        rows = items;
        loaded = true;
        renderList();
        showStatus();
      } catch (error) {
        if (active(job)) showStatus(error.message, true);
      } finally {
        if (active(job)) {
          operation = null;
          controls();
        }
      }
    }

    function enter() {
      leave();
      scope = session.enter();
      if (!scope) {
        showStatus('项目或登录身份无法核实。', true);
        return;
      }
      projectName.textContent = scope.projectName || scope.projectId;
      void load();
    }

    function scopeChanged() {
      if (scope && !session.isCurrent(scope)) leave();
    }

    function openPanel(title, html) {
      dialog.querySelector('[data-memory-title]').textContent = title;
      panel.innerHTML = html;
      if (!dialog.open) dialog.showModal();
      controls();
    }

    function renderSources(item) {
      return '<h4>经核实的来源</h4><ul class="memory-sources">' + item.dependencies.map(dep => {
        const link = sourceURL(dep, scope.projectId);
        return '<li><strong>' + sourceKinds[dep.kind] + '</strong><dl><dt>来源 ID</dt><dd>' +
          escapeHTML(dep.source_id) + '</dd>' + (dep.record_id ? '<dt>记录 ID</dt><dd>' + escapeHTML(dep.record_id) + '</dd>' : '') +
          '<dt>来源版本</dt><dd>' + escapeHTML(dep.version) + '</dd></dl>' +
          (link ? '<a href="' + escapeHTML(link) + '" target="_blank" rel="noopener noreferrer">打开来源</a>' : '') + '</li>';
      }).join('') + '</ul>';
    }

    function renderDetail(item) {
      selected = item;
      editor = null;
      const buttons = [];
      if (canAct(scope, mode, 'confirm', item)) buttons.push(action('确认候选', 'approve'));
      if (canAct(scope, mode, 'return', item)) buttons.push(action('退回', 'return'));
      if (canAct(scope, mode, 'edit', item)) buttons.push(action('修改', 'edit'));
      if (canAct(scope, mode, 'invalidate', item)) buttons.push(action('标记失效', 'invalidate'));
      if (canAct(scope, mode, 'delete', item)) buttons.push(action('撤销记忆', 'remove', 'memory-danger'));
      openPanel('项目记忆', '<p class="memory-detail-meta">' + projectKinds[item.kind] + ' · ' + statusLabels[item.status] +
        ' · 版本 ' + item.version + '</p><p class="memory-detail-text">' + escapeHTML(item.text) + '</p>' +
        renderSources(item) + '<div class="memory-actions">' + buttons.join('') + '</div>');
    }

    function hideAfterFailure(error) {
      rows = [];
      loaded = false;
      clearPanel();
      renderList();
      showStatus(error.message + ' 当前内容已隐藏。', true);
    }

    async function detail(id) {
      if (!session.isCurrent(scope) || operation || !loaded) return;
      const item = rows.find(row => row.id === id);
      if (!item) return;
      if (mode === 'personal') {
        if (item.expires_at && Date.parse(item.expires_at) <= Date.now()) {
          rows = rows.filter(row => row !== item);
          renderList();
          showStatus('这条个人记忆已到期。');
        } else {
          edit(item);
        }
        return;
      }
      const job = operation = {type: 'read'};
      openPanel('项目记忆', '<p role="status">正在重新核实来源权限和版本…</p>');
      try {
        const data = await session.call(scope, 'project', 'GET', '/' + encodeURIComponent(id));
        if (!active(job) || !dialog.open) return;
        if (!validItem('project', data) || data.id !== id) throw apiError();
        renderDetail(data);
      } catch (error) {
        if (active(job)) hideAfterFailure(error);
      } finally {
        if (active(job)) {
          operation = null;
          controls();
        }
      }
    }

    function options(kinds, current) {
      return Object.entries(kinds).map(([key, label]) => '<option value="' + key + '"' +
        (key === current ? ' selected' : '') + '>' + label + '</option>').join('');
    }

    function sourceRow() {
      return '<fieldset class="memory-source-input"><legend>来源引用</legend><div class="memory-source-fields">' +
        '<label>类型<select name="source-kind">' + options(sourceKinds, 'list') + '</select></label>' +
        '<label>来源 ID<input type="text" name="source-id" maxlength="160" required></label>' +
        '<label>记录或消息 ID<input type="text" name="record-id" maxlength="160" required></label>' +
        action('移除', 'remove-source') + '</div></fieldset>';
    }

    function edit(item = null) {
      const personal = mode === 'personal';
      selected = item;
      editor = {item};
      const type = personal ? personalKinds : projectKinds;
      const title = item ? (personal ? '编辑个人记忆' : '修订项目记忆') : add.textContent;
      const expires = item?.expires_at;
      const end = personal
        ? '<label>有效期<select name="duration">' +
          (expires ? '<option value="keep">保留到期时间（' + escapeHTML(when(expires)) + '）</option>' : '') +
          '<option value="0">长期保留</option><option value="86400">从保存起 1 天</option>' +
          '<option value="604800">从保存起 7 天</option><option value="2592000">从保存起 30 天</option>' +
          '<option value="7776000">从保存起 90 天</option></select></label>' +
          '<label class="memory-check"><input type="checkbox" name="disabled"' + (item?.disabled ? ' checked' : '') + '>禁用此记忆</label>'
        : item
          ? renderSources(item) + '<p>修订保留原来源，保存后将重新进入待审核状态。正文须摘自授权来源。</p>'
          : '<p>填写当前项目中的来源标识。清单需要清单 ID 和记录 ID，群会话需要会话 ID 和消息 ID。</p>' +
            '<div data-memory-source-rows>' + sourceRow() + '</div>' + action('添加来源', 'add-source');
      openPanel(title, '<form data-memory-editor class="memory-editor"><label>类型<select name="kind">' + options(type, item?.kind) +
        '</select></label><label>正文<textarea name="text" rows="5" maxlength="32000"' + (personal || item ? ' required' : '') + '>' +
        escapeHTML(item?.text || '') + '</textarea></label>' +
        (!personal && !item ? '<p>正文留空时，服务端从授权来源提取候选内容。</p>' : '') + end +
        '<p role="alert" data-memory-form-error></p><div class="memory-actions">' +
        (personal && item ? action('删除记忆', 'remove', 'memory-danger') : '') +
        '<button type="submit" class="btn btn-primary">' + (personal ? '保存' : item ? '提交修订' : '提交候选') + '</button></div></form>');
    }

    function readEditor(form) {
      const fields = form.elements;
      const values = {kind: fields.namedItem('kind').value, text: fields.namedItem('text').value};
      const item = editor.item;
      if (mode === 'personal') {
        return personalPayload({...values, disabled: fields.namedItem('disabled').checked,
          duration: fields.namedItem('duration').value}, item);
      }
      const sources = item?.dependencies || [...form.querySelectorAll('.memory-source-input')].map(row => ({
        kind: row.querySelector('[name="source-kind"]').value,
        source_id: row.querySelector('[name="source-id"]').value.trim(),
        record_id: row.querySelector('[name="record-id"]').value.trim(),
      }));
      return projectPayload({...values, sources}, item);
    }

    async function mutate(verb, body) {
      const item = selected;
      if (!session.isCurrent(scope) || operation || !canAct(scope, mode, verb, item)) return;
      const job = operation = {type: 'write'};
      const create = verb === 'create';
      const remove = verb === 'delete';
      const confirmItem = verb === 'confirm';
      const suffix = confirmItem ? '/confirm' : verb === 'return' ? '/return' : verb === 'invalidate' ? '/invalidate' : '';
      const path = create ? '' : '/' + encodeURIComponent(item.id) + suffix;
      controls();
      showStatus('正在提交并核实权限…');
      try {
        const saved = await session.call(scope, mode, remove ? 'DELETE' : verb === 'edit' ? 'PUT' : 'POST', path, body);
        if (!active(job)) return;
        const expected = confirmItem ? 'trusted' : verb === 'return' ? 'returned' : verb === 'invalidate' ? 'invalid' : 'candidate';
        if (!remove && (!validItem(mode, saved) ||
            (!create && (saved.id !== item.id || saved.version <= item.version)) ||
            (mode === 'project' && saved.status !== expected))) throw apiError();
        rows = rows.filter(row => row.id !== (remove ? item.id : saved.id));
        if (!remove) rows.unshift(saved);
        filter.value = 'all';
        clearPanel();
        renderList();
        showStatus(remove ? (mode === 'project' ? '记忆已撤销。' : '个人记忆已删除。')
          : confirmItem ? '候选记忆已确认。' : verb === 'return' ? '候选已退回。' : verb === 'invalidate' ? '记忆已失效，不再复用。'
          : mode === 'project' ? '候选已提交，等待审核。' : '个人记忆已保存。');
      } catch (error) {
        if (!active(job)) return;
        const formError = panel.querySelector('[data-memory-form-error]');
        if (error.status === 400 && formError && dialog.open) {
          formError.textContent = error.message;
          showStatus();
        } else if (!error.status || error.status >= 500) {
          hideAfterFailure(new Error(error.message + ' 提交结果未确认，请勿重复提交。'));
        } else {
          hideAfterFailure(error);
        }
      } finally {
        if (active(job)) {
          operation = null;
          controls();
        }
      }
    }

    root.addEventListener('click', event => {
      const button = event.target.closest('button');
      if (!button || !session.isCurrent(scope)) return;
      if (button.dataset.memoryMode && button.dataset.memoryMode !== mode) void load(button.dataset.memoryMode);
      if (button.dataset.memoryId) void detail(button.dataset.memoryId);
      if (button.dataset.memoryAction === 'close' && operation?.type !== 'write') {
        if (dialog.open && operation?.type === 'read') operation = null;
        clearPanel();
        controls();
        return;
      }
      if (operation) return;
      switch (button.dataset.memoryAction) {
        case 'new': if (loaded) edit(); break;
        case 'refresh': void load(); break;
        case 'edit': if (canAct(scope, mode, 'edit', selected)) edit(selected); break;
        case 'approve': if (selected) void mutate('confirm', {version: selected.version}); break;
        case 'return':
          if (selected && canAct(scope, mode, 'return', selected)) void mutate('return', {version: selected.version});
          break;
        case 'invalidate':
          if (selected && canAct(scope, mode, 'invalidate', selected) && confirm('标记这条记忆失效？失效后不能再作为有效规则复用。')) {
            void mutate('invalidate', {version: selected.version});
          }
          break;
        case 'remove':
          if (selected && canAct(scope, mode, 'delete', selected) &&
              confirm(mode === 'personal' ? '删除这条个人记忆？' : '撤销这条项目记忆并清除正文？')) {
            void mutate('delete', {version: selected.version});
          }
          break;
        case 'add-source': {
          const refs = panel.querySelector('[data-memory-source-rows]');
          if (refs.children.length < 12) refs.insertAdjacentHTML('beforeend', sourceRow());
          else panel.querySelector('[data-memory-form-error]').textContent = '每条候选最多关联 12 个来源。';
          break;
        }
        case 'remove-source': {
          const row = button.closest('.memory-source-input');
          if (row.parentElement.children.length > 1) row.remove();
          break;
        }
      }
    });
    root.addEventListener('change', event => {
      if (!session.isCurrent(scope)) return;
      if (event.target === filter) renderList();
      if (event.target.name === 'source-kind') {
        const record = event.target.closest('fieldset').querySelector('[name="record-id"]');
        record.required = recordKinds.has(event.target.value);
        record.parentElement.hidden = !record.required;
        if (!record.required) record.value = '';
      }
    });
    dialog.addEventListener('cancel', event => {
      event.preventDefault();
      dialog.querySelector('[data-memory-action="close"]').click();
    });
    dialog.addEventListener('submit', event => {
      event.preventDefault();
      if (!editor || !session.isCurrent(scope) || operation) return;
      const error = panel.querySelector('[data-memory-form-error]');
      error.textContent = '';
      try {
        void mutate(editor.item ? 'edit' : 'create', readEditor(event.target));
      } catch (invalid) {
        error.textContent = invalid.message;
      }
    });

    return {enter, leave, scopeChanged};
  }

  return {mount, createSession, projectPayload, personalPayload, sourceURL, canAct, validItem};
})();

if (typeof module !== 'undefined') module.exports = projectMemory;
