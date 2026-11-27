const localWorkspace = (() => {
  const downloads = '/api/workspace/local-bridge/';
  const daemonBase = 'http://127.0.0.1:18099';
  const tokenKey = 'ibpc_local_bridge_token';
  const maxSize = 20 * 1024 * 1024;
  const projects = new Map();
  const mounts = new WeakMap();
  let memoryToken = '';
  let connection;
  let detection;
  let pickerProject;
  let installDialog;
  let installingProject;
  let installPollTimer;

  function randomHex(bytes) {
    const data = crypto.getRandomValues(new Uint8Array(bytes));
    return Array.from(data, b => b.toString(16).padStart(2, '0')).join('');
  }

  function getToken() {
    try {
      return localStorage.getItem(tokenKey) || memoryToken || '';
    } catch {
      return memoryToken || '';
    }
  }

  function setToken(token) {
    memoryToken = token || '';
    try {
      if (token) localStorage.setItem(tokenKey, token);
      else localStorage.removeItem(tokenKey);
    } catch { /* memory fallback */ }
  }

  function ensureInstallToken() {
    const current = getToken();
    if (/^[0-9a-f]{32,128}$/.test(current)) return current;
    const token = randomHex(32);
    setToken(token);
    return token;
  }

  async function detect() {
    if (!detection) {
      detection = (async () => {
        let status = { running: false, authorized: false };
        try {
          const health = await fetch(daemonBase + '/health', { method: 'GET', mode: 'cors' });
          if (!health.ok) {
            status = { running: false, authorized: false };
          } else {
            const token = getToken();
            const ping = await fetch(daemonBase + '/rpc', {
              method: 'POST',
              mode: 'cors',
              headers: {
                'Content-Type': 'application/json',
                ...(token ? { 'X-IBPC-Bridge-Token': token } : {}),
              },
              body: JSON.stringify({ op: 'ping' }),
            });
            if (ping.status === 401) {
              status = { running: true, authorized: false, code: 'UNAUTHORIZED' };
            } else if (ping.ok) {
              const body = await ping.json().catch(() => null);
              status = body?.ok
                ? { running: true, authorized: true }
                : { running: true, authorized: false, code: body?.code || 'UNAUTHORIZED' };
            } else {
              status = { running: true, authorized: false, code: 'UNAUTHORIZED' };
            }
          }
        } catch {
          status = { running: false, authorized: false };
        }
        if (!connection || Object.keys(status).some(key => status[key] !== connection[key])) {
          connection = status;
          if (installDialog?.open) paintInstall(status);
        }
        return connection;
      })().finally(() => { detection = null; });
    }
    return detection;
  }

  async function call(op, fields, timeout = 12000) {
    const token = getToken();
    const controller = typeof AbortController === 'function' ? new AbortController() : null;
    const timer = setTimeout(() => controller?.abort(), timeout);
    try {
      const reply = await fetch(daemonBase + '/rpc', {
        method: 'POST',
        mode: 'cors',
        signal: controller?.signal,
        headers: {
          'Content-Type': 'application/json',
          ...(token ? { 'X-IBPC-Bridge-Token': token } : {}),
        },
        body: JSON.stringify({ op, ...fields }),
      });
      if (reply.status === 401) {
        connection = { running: true, authorized: false, code: 'UNAUTHORIZED' };
        repaint();
        throw Object.assign(new Error('本机小程序未授权当前浏览器，请点击一键授权'), { code: 'UNAUTHORIZED' });
      }
      const body = await reply.json().catch(() => null);
      if (reply.ok && body?.ok) return body;
      const errors = {
        UNAUTHORIZED: '本机小程序未授权当前浏览器，请点击一键授权',
        TIMEOUT: '本地工作区请求超时，请重试',
        UNKNOWN_OPERATION: '当前本机小程序版本较旧，请前往「个人中心 → 项目配置 → 我的本地工作区 → 安装说明」重新安装升级后再试',
      };
      if (op === 'open_file' && !body) throw new Error(errors.UNKNOWN_OPERATION);
      throw Object.assign(new Error(body?.message || errors[body?.code] || '本地工作区操作失败'), { code: body?.code });
    } catch (error) {
      if (error?.name === 'AbortError') throw new Error('本地工作区请求超时，请重试');
      if (!error?.code && (error instanceof TypeError || /fetch|network|ECONNREFUSED/i.test(error?.message || ''))) {
        connection = { running: false, authorized: false };
        repaint();
        throw new Error('本机小程序未运行或连接失败，请前往「个人中心 → 项目配置 → 我的本地工作区」安装或启动后再试');
      }
      throw error;
    } finally {
      clearTimeout(timer);
    }
  }

  async function pair() {
    let reply;
    try {
      reply = await fetch(daemonBase + '/pair', { method: 'POST', mode: 'cors' });
    } catch {
      throw new Error('无法连接本机小程序，请先确认小程序已安装启动');
    }
    const body = await reply.json().catch(() => null);
    if (!reply.ok || !body?.ok || !body.token) {
      throw new Error(body?.message || '已取消浏览器授权');
    }
    setToken(body.token);
    return body.token;
  }

  function project(pid) {
    if (!projects.has(pid)) projects.set(pid, { dirs: new Map(), roots: null });
    return projects.get(pid);
  }

  function mount(box, pid, options) {
    if (!box) return;
    pid ||= '';
    box.dataset.localWorkspace = pid;
    mounts.set(box, { ...options });
    render(box, pid);
    if (pid && (!connection || (connection.authorized && project(pid).roots === null))) void checkInstall(pid);
  }

  function repaint(pid) {
    document.querySelectorAll('[data-local-workspace]').forEach(box => {
      const current = box.dataset.localWorkspace;
      if (!pid || current === pid) render(box, current);
    });
  }

  async function loadRoots(pid) {
    const model = project(pid);
    if (model.loading) return model.loading;
    model.loading = (async () => {
      try {
        model.roots = (await call('list_roots', { project_id: pid })).roots;
        model.error = '';
      } catch (error) {
        model.error = error.message;
      } finally {
        model.loading = null;
        repaint(pid);
      }
    })();
    return model.loading;
  }

  async function checkInstall(pid) {
    const status = await detect();
    repaint();
    if (status.authorized && pid) await loadRoots(pid);
  }

  async function refreshVisible() {
    const visible = Array.from(document.querySelectorAll('[data-local-workspace]'))
      .filter(box => box.getClientRects().length)
      .map(box => box.dataset.localWorkspace).filter(Boolean);
    if (installDialog?.open) visible.push(installingProject);
    await Promise.all([...new Set(visible)].map(checkInstall));
  }

  window.addEventListener('focus', () => { void refreshVisible(); });
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) void refreshVisible();
  });

  function element(tag, className, text) {
    const node = document.createElement(tag);
    node.className = className;
    if (text !== undefined) node.textContent = text;
    return node;
  }

  function button(label, handler, className = 'ws-add') {
    const node = element('button', className, label);
    node.type = 'button';
    node.addEventListener('click', handler);
    return node;
  }

  function hint(text) {
    return element('div', 'ws-hint', text);
  }

  function render(box, pid) {
    const mount = mounts.get(box);
    const { mode, onStateChange, statusBox } = mount;
    const personal = mode === 'personal';
    if (personal && statusBox && (mount.statusPid !== pid || mount.statusConnection !== connection)) {
      renderStatusBar(statusBox, pid);
      mount.statusPid = pid;
      mount.statusConnection = connection;
    }
    box.replaceChildren();
    const model = pid && connection?.authorized ? project(pid) : null;
    const empty = !!pid && !!connection && (!connection.authorized || (!model.error && model.roots?.length === 0));
    onStateChange?.(empty);
    if (!model) return;
    if (personal && model.error) box.append(hint(model.error));
    else if (personal && model.roots?.length === 0) {
      box.append(hint('暂无本地目录关联。点击「＋ 关联本地目录」添加。'));
    }
    for (const root of model.roots || []) {
      box.append(treeRow(pid, root.id, '', { name: root.name, kind: 'folder', hint: root.path_hint }, 0, personal));
    }
  }

  function directoryKey(root, path) { return JSON.stringify([root, path]); }

  function treeRow(pid, root, path, item, depth, personal) {
    const group = element('div', 'local-ws-group');
    const row = element('div', 'ws-row local-ws-row');
    row.style.paddingLeft = (6 + Math.min(depth, 20) * 14) + 'px';
    const folder = item.kind === 'folder';
    const previewable = !folder && (typeof isLocalFilePreviewable === 'function' ? isLocalFilePreviewable(item.name) : false);
    const dir = project(pid).dirs.get(directoryKey(root, path));
    const fields = { project_id: pid, root_id: root, rel_path: path };
    const label = button('', () => {
      if (folder) void toggle(pid, root, path);
      else if (previewable) void preview(fields, item);
      else void openLocalFile(fields);
    }, 'local-ws-label');
    label.title = item.hint || item.name;
    if (folder) label.setAttribute('aria-expanded', String(!!dir?.open));
    label.append(
      folder
        ? element('span', 'ws-arrow', dir?.open ? '▾' : '▸')
        : element('span', 'ws-arrow ws-arrow-empty'),
      element('span', 'ws-ico', folder ? '📁' : '📄'),
      element('span', 'ws-name', item.name),
    );
    row.append(label);
    if (!path && !personal) row.append(element('span', 'ws-loc-tag ws-loc-local', '本地'));
    if (!folder && !previewable) {
      const open = button('↗', () => { void openLocalFile(fields); }, 'ws-act ws-ext ws-ext-always');
      open.title = '使用本机默认应用打开';
      open.setAttribute('aria-label', '使用本机默认应用打开 ' + item.name);
      row.append(open);
    }
    if (!path && personal) {
      const remove = button('移除', () => { void removeRoot(pid, root); }, 'btn btn-sm btn-secondary');
      remove.setAttribute('aria-label', '移除 ' + item.name);
      remove.disabled = !!project(pid).removing?.has(root);
      row.append(remove);
    }
    if (!folder) {
      row.draggable = true;
      row.addEventListener('dragstart', event => {
        if (!event.dataTransfer) return;
        event.dataTransfer.effectAllowed = 'copy';
        event.dataTransfer.setData(WS_DRAG_MIME, JSON.stringify({
          from: 'local', project_id: pid, root_id: root, rel_path: path, size: item.size,
        }));
      });
    }
    group.append(row);
    if (dir?.open) {
      const subHint = text => {
        const el = hint(text);
        el.style.paddingLeft = (24 + Math.min(depth, 20) * 14) + 'px';
        return el;
      };
      if (dir.loading) group.append(subHint('正在读取…'));
      else if (dir.error) group.append(subHint(dir.error));
      else if (!dir.items.length) group.append(subHint('空目录'));
      else for (const child of dir.items) {
        group.append(treeRow(pid, root, path ? path + '/' + child.name : child.name, child, depth + 1, personal));
      }
    }
    return group;
  }

  async function toggle(pid, root, path) {
    const dirs = project(pid).dirs;
    const key = directoryKey(root, path);
    const dir = dirs.get(key) || {};
    dir.open = !dir.open;
    dirs.set(key, dir);
    if (!dir.open || dir.loading || dir.items) { repaint(pid); return; }
    dir.loading = true;
    dir.error = '';
    repaint(pid);
    try {
      dir.items = (await call('list_dir', { project_id: pid, root_id: root, rel_path: path })).entries;
    } catch (error) {
      dir.error = error.message;
    } finally {
      dir.loading = false;
      repaint(pid);
    }
  }

  async function removeRoot(pid, root) {
    const model = project(pid);
    model.removing ||= new Set();
    if (model.removing.has(root)) return;
    model.removing.add(root);
    repaint(pid);
    try {
      await call('remove_root', { project_id: pid, root_id: root });
      await model.loading;
      model.roots = (model.roots || []).filter(item => item.id !== root);
      for (const key of model.dirs.keys()) if (JSON.parse(key)[0] === root) model.dirs.delete(key);
    } catch (error) {
      showToast(error.message, 'error');
    } finally {
      model.removing.delete(root);
      repaint(pid);
    }
  }

  async function associate(pid) {
    if (!pid || pickerProject) return;
    pickerProject = pid;
    repaint();
    try {
      const status = await detect();
      if (!status.running) { openInstall(pid, status); return; }
      if (!status.authorized) {
        openInstall(pid, status);
        return;
      }
      if (installDialog?.open) installDialog.close();
      const result = await call('pick_root', { project_id: pid }, 5 * 60 * 1000);
      if (!result.cancelled) {
        await project(pid).loading;
        await loadRoots(pid);
      }
    } catch (error) {
      showToast(error.message, 'error');
    } finally {
      pickerProject = null;
      repaint();
    }
  }

  function downloadLink(text, file) {
    const link = element('a', 'btn btn-sm btn-secondary', text);
    link.href = downloads + file;
    link.download = '';
    return link;
  }

  function platform() {
    const agent = navigator.userAgentData?.platform || navigator.userAgent;
    return /Windows/i.test(agent) ? 'windows' : /Mac/i.test(agent) ? 'darwin' : 'linux';
  }

  function architecture() {
    const cpu = navigator.userAgentData?.architecture;
    if (cpu) return /^(arm|aarch64)/i.test(cpu) ? 'arm64' : 'amd64';
    return /arm64|aarch64/i.test([navigator.platform, navigator.userAgent].join(' ')) ? 'arm64' : 'amd64';
  }

  function installerQuery() {
    const params = new URLSearchParams({
      origin: location.origin,
      token: ensureInstallToken(),
    });
    return '?' + params.toString();
  }

  function installerFile(os) {
    return (os === 'windows' ? 'install.ps1' : 'install.sh') + installerQuery();
  }

  function installCommand(os) {
    const url = location.origin + downloads + installerFile(os);
    return os === 'windows'
      ? "Invoke-RestMethod -UseBasicParsing '" + url + "' | Invoke-Expression"
      : "curl --noproxy '*' -fsS '" + url + "' | bash";
  }

  async function copyCommand(command) {
    if (navigator.clipboard?.writeText) {
      try { await navigator.clipboard.writeText(command.value); return true; } catch { /* HTTP fallback */ }
    }
    command.focus();
    command.select();
    return document.execCommand('copy');
  }

  function statusLine(label, state, text) {
    const line = element('div', 'local-ws-status');
    line.append(element('span', '', label), element('span', 'local-ws-badge local-ws-badge-' + state, text));
    return line;
  }

  function statusSummary(status) {
    const summary = element('div', 'local-ws-summary');
    let host;
    if (!status) host = ['checking', '检测中…'];
    else if (!status.running) host = ['pending', '待安装'];
    else if (!status.authorized) host = ['warn', '未授权'];
    else host = ['ready', '已就绪'];
    summary.append(statusLine('本机小程序', ...host));
    return summary;
  }

  function inlineStatus(state, text) {
    const item = element('span', 'local-ws-inline-item');
    const dot = element('span', 'local-ws-dot is-' + state);
    dot.setAttribute('aria-hidden', 'true');
    item.append(dot, element('span', '', text));
    return item;
  }

  function renderStatusBar(box, pid) {
    box.replaceChildren();
    if (!pid) return;
    if (!connection) {
      box.append(inlineStatus('checking', '正在检测本地工作区环境…'));
      return;
    }
    const { running, authorized, code } = connection;
    const hostStatus = authorized ? ['ready', '已就绪']
      : !running ? ['pending', '待安装']
      : code === 'UNAUTHORIZED' || !authorized ? ['warn', '未授权']
      : ['pending', '待安装'];
    box.append(inlineStatus(hostStatus[0], '本机小程序：' + hostStatus[1]));
    const recheck = button('重新检测', () => { void checkInstall(pid); }, 'local-ws-link');
    const install = () => { void openInstall(pid, connection); };
    if (authorized) {
      box.append(recheck, button('安装说明', install, 'local-ws-link'));
    } else if (running && !authorized) {
      box.append(
        button('一键授权', async () => {
          try {
            await pair();
            await checkInstall(pid);
            showToast('已授权本机小程序', 'success');
          } catch (error) {
            showToast(error.message, 'error');
          }
        }, 'local-ws-link local-ws-link-primary'),
        button('安装说明', install, 'local-ws-link'),
        recheck,
      );
    } else {
      box.append(button('一键安装', install, 'local-ws-link local-ws-link-primary'), recheck);
    }
  }

  function stopInstallPoll() {
    if (installPollTimer) {
      clearInterval(installPollTimer);
      installPollTimer = null;
    }
  }

  function startInstallPoll() {
    stopInstallPoll();
    installPollTimer = setInterval(() => {
      if (!installDialog?.open || connection?.authorized) {
        stopInstallPoll();
        return;
      }
      void checkInstall(installingProject);
    }, 2000);
  }

  function openInstall(pid, status) {
    installingProject = pid;
    if (!installDialog) {
      installDialog = element('dialog', 'local-ws-dialog');
      installDialog.setAttribute('aria-labelledby', 'localWorkspaceInstallTitle');
      installDialog.addEventListener('close', stopInstallPoll);
      document.body.append(installDialog);
    }
    paintInstall(status);
    if (!installDialog.open) {
      installDialog.showModal();
      startInstallPoll();
    }
  }

  function paintInstall(status) {
    const header = element('div', 'ws-section-head');
    const title = element('h2', '', '启用本地工作区');
    title.id = 'localWorkspaceInstallTitle';
    const logo = element('img', 'local-ws-logo');
    logo.src = downloads + 'icon.png';
    logo.alt = '';
    const heading = element('div', 'local-ws-heading');
    heading.append(logo, title);
    header.append(heading, button('关闭', () => installDialog.close()));

    const primary = element('section', 'local-ws-primary');
    const selectors = element('div', 'local-ws-controls');
    const os = element('select', '');
    os.setAttribute('aria-label', '操作系统');
    os.append(new Option('macOS', 'darwin'), new Option('Windows', 'windows'), new Option('Linux', 'linux'));
    os.value = platform();
    const arch = element('select', '');
    arch.setAttribute('aria-label', '处理器架构');
    arch.append(new Option('Intel / AMD (64 位)', 'amd64'), new Option('ARM (64 位)', 'arm64'));
    arch.value = architecture();
    selectors.append(os, arch);
    const command = element('input', 'local-ws-command');
    command.readOnly = true;
    command.setAttribute('aria-label', '一键安装命令');
    const script = downloadLink('下载一键安装脚本', installerFile(os.value));
    const binary = downloadLink('下载二进制', 'binary');
    const sync = () => {
      command.value = installCommand(os.value);
      script.href = downloads + installerFile(os.value);
      binary.href = downloads + 'binary?os=' + os.value + '&arch=' + arch.value;
    };
    os.addEventListener('change', sync);
    let archSelected = false;
    arch.addEventListener('change', () => {
      archSelected = true;
      sync();
    });
    sync();
    const agentData = navigator.userAgentData;
    if (!agentData?.architecture && agentData?.getHighEntropyValues) {
      void agentData.getHighEntropyValues(['architecture']).then(({ architecture: cpu }) => {
        if (archSelected || !cpu) return;
        arch.value = /^(arm|aarch64)/i.test(cpu) ? 'arm64' : 'amd64';
        sync();
      }, () => {});
    }

    const downloadsRow = element('div', 'local-ws-controls');
    downloadsRow.append(button('复制一键安装命令', async () => {
      try {
        if (await copyCommand(command)) {
          showToast('已复制安装命令', 'success');
          return;
        }
      } catch { /* Manual copy remains available. */ }
      showToast('请选择并手动复制安装命令', 'info');
    }, 'btn btn-sm btn-primary'), script);
    primary.append(element('h3', '', '一键安装'), selectors, command, downloadsRow,
      hint('复制命令，粘贴到终端（Windows 使用 PowerShell）运行。脚本会自动识别本机架构并启动本机小程序。'),
      hint('完成后点击「重新检测」，或切回此窗口将自动刷新状态。'));

    const manual = element('details', 'local-ws-manual');
    const links = element('div', 'local-ws-controls');
    links.append(binary);
    manual.append(element('summary', '', '手动安装 / 离线下载'), links,
      hint('下载本机小程序后，在终端运行该二进制的 install 子命令（可附带 --origin 与 --token）。'));

    const actions = element('div', 'local-ws-controls local-ws-install-actions');
    actions.append(button('重新检测', () => { void checkInstall(installingProject); }));
    if (status?.running && !status?.authorized) {
      actions.append(button('一键授权', async () => {
        try {
          await pair();
          await checkInstall(installingProject);
          showToast('已授权本机小程序', 'success');
        } catch (error) {
          showToast(error.message, 'error');
        }
      }, 'btn btn-sm btn-primary'));
    }
    if (status?.authorized) {
      actions.append(button('＋ 关联本地目录', () => { void associate(installingProject); }, 'btn btn-sm btn-primary'));
    }
    if (status?.running && !status?.authorized) {
      const authSec = element('section', 'local-ws-primary');
      const authBtn = button('一键授权', async () => {
        try {
          await pair();
          await checkInstall(installingProject);
          showToast('已授权本机小程序', 'success');
        } catch (error) {
          showToast(error.message, 'error');
        }
      }, 'btn btn-sm btn-primary');
      const authCtrls = element('div', 'local-ws-controls');
      authCtrls.append(authBtn, button('重新检测', () => { void checkInstall(installingProject); }));
      authSec.append(
        element('h3', '', '授权当前浏览器'),
        hint('已检测到本机小程序正在运行，点击「一键授权」并在系统弹窗点「允许」即可启用，无需重装。'),
        authCtrls,
      );
      const reinstall = element('details', 'local-ws-manual');
      reinstall.append(element('summary', '', '如需重装或升级'), primary);
      const cleanActions = element('div', 'local-ws-controls local-ws-install-actions');
      cleanActions.append(button('重新检测', () => { void checkInstall(installingProject); }));
      installDialog.replaceChildren(header, statusSummary(status), authSec, reinstall, manual, cleanActions);
      return;
    }
    installDialog.replaceChildren(header, statusSummary(status), primary, manual, actions);
  }

  async function readFile(fields, expectedSize) {
    if (expectedSize > maxSize) throw new Error('文件超过 20 MB');
    const chunks = [];
    let offset = 0;
    let first;
    for (;;) {
      const chunk = await call('read_file', { ...fields, offset, limit: 512 * 1024 });
      if (chunk.size > maxSize) throw new Error('文件超过 20 MB');
      first ||= chunk;
      if (first.size !== chunk.size || first.mtime !== chunk.mtime || !Number.isSafeInteger(chunk.size) || chunk.size < 0) {
        throw new Error('文件在读取期间发生变化，请重试');
      }
      const bytes = Uint8Array.from(atob(chunk.chunk_b64), ch => ch.charCodeAt(0));
      offset += bytes.length;
      if (offset > first.size || (chunk.eof ? offset !== first.size : !bytes.length || offset >= first.size)) {
        throw new Error('本地文件读取不完整，请重试');
      }
      chunks.push(bytes);
      if (chunk.eof) return new File(chunks, first.name, { type: first.mime });
    }
  }

  async function preview(fields, item) {
    try {
      const file = await readFile(fields, item.size);
      await openLocalFilePreview(file);
    } catch (error) {
      showToast(error.message, 'error');
    }
  }

  async function openLocalFile(fields) {
    try {
      await call('open_file', fields);
    } catch (error) {
      showToast(error.message, 'error');
    }
  }

  async function attach(fields) {
    if (!el.chatInput || el.chatInput.disabled || fields.project_id !== wsCurrentProjectId()) return;
    const conv = state.selectedConvId;
    const pid = fields.project_id;
    try {
      if (!project(pid).roots?.some(root => root.id === fields.root_id)) throw new Error('本地目录关联已失效');
      const file = await readFile({ project_id: pid, root_id: fields.root_id, rel_path: fields.rel_path }, fields.size);
      if (pid !== wsCurrentProjectId() || conv !== state.selectedConvId || el.chatInput.disabled) {
        showToast('会话已切换，请在目标会话重新拖入文件', 'info');
        return;
      }
      addPendingFiles([file]);
    } catch (error) {
      showToast(error.message, 'error');
    }
  }

  return { mount, associate, attach };
})();
