const localWorkspace = (() => {
  const channel = 'ibpc-local-bridge';
  const downloads = '/api/workspace/local-bridge/';
  const maxSize = 20 * 1024 * 1024;
  const pending = new Map();
  const projects = new Map();
  let connection;
  let detection;
  let pickerProject;
  let installDialog;
  let installingProject;

  window.addEventListener('message', event => {
    const data = event.data;
    if (event.source !== window || event.origin !== location.origin || data?.channel !== channel) return;
    if (data.type === 'response') pending.get(data.requestId)?.(data.result);
    if (data.type === 'ready') void refreshVisible();
  });

  function send(request, timeout) {
    const requestId = Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-');
    return new Promise(resolve => {
      const finish = result => {
        clearTimeout(timer);
        pending.delete(requestId);
        resolve(result);
      };
      const timer = setTimeout(() => finish({ ok: false, code: 'TIMEOUT' }), timeout);
      pending.set(requestId, finish);
      window.postMessage({ channel, type: 'request', requestId, request }, location.origin);
    });
  }

  function detect() {
    if (!detection) {
      detection = (async () => {
        const probe = await send({ op: 'probe' }, 500);
        const ping = probe?.ok ? await send({ op: 'ping' }, 3500) : null;
        connection = { extension: !!probe?.ok, host: !!ping?.ok, code: ping?.code };
        return connection;
      })().finally(() => { detection = null; });
    }
    return detection;
  }

  async function call(op, fields, timeout = 12000) {
    const reply = await send({ op, ...fields }, timeout);
    if (reply?.ok) return reply;
    const errors = {
      HOST_NOT_INSTALLED: '本机小程序待安装',
      HOST_DISCONNECTED: '本机小程序连接已断开',
      HOST_FORBIDDEN: '本机小程序未授权当前扩展',
      EXTENSION_DISCONNECTED: '浏览器扩展连接已断开',
      TIMEOUT: '本地工作区请求超时，请重试',
    };
    throw new Error(reply?.message || errors[reply?.code] || '本地工作区操作失败');
  }

  function project(pid) {
    if (!projects.has(pid)) projects.set(pid, { dirs: new Map(), roots: null });
    return projects.get(pid);
  }

  function mount(box, pid) {
    if (!box) return;
    pid ||= '';
    box.dataset.localWorkspace = pid;
    render(box, pid);
    if (pid && (!connection || (connection.host && project(pid).roots === null))) void refresh(pid);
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

  async function refresh(pid) {
    const status = await detect();
    repaint();
    if (status.host && pid) await loadRoots(pid);
  }

  async function refreshVisible() {
    if (installDialog?.open) void checkInstall();
    const visible = Array.from(document.querySelectorAll('[data-local-workspace]'))
      .filter(box => box.getClientRects().length)
      .map(box => box.dataset.localWorkspace).filter(Boolean);
    await Promise.all([...new Set(visible)].map(refresh));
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
    const title = element('div', 'ws-section-head');
    title.append(element('span', 'ws-section-title', '我的本地工作区（仅当前电脑）'));
    const add = button('＋ 关联本地目录', () => { void associate(pid); });
    add.disabled = !pid || !!pickerProject;
    title.append(add);
    box.replaceChildren(title);
    if (!pid) { box.append(hint('请选择项目')); return; }
    if (!connection) { box.append(hint('正在检测本地工作区…')); return; }
    if (!connection.host) {
      box.append(button('去启用本地工作区', () => { void associate(pid); }));
      return;
    }
    const model = project(pid);
    if (model.error) box.append(hint(model.error));
    if (!model.roots) {
      if (!model.error) box.append(hint('正在读取本地目录…'));
      return;
    }
    if (!model.roots.length) box.append(hint('尚未关联本地目录'));
    for (const root of model.roots) {
      box.append(treeRow(pid, root.id, '', { name: root.name, kind: 'folder', hint: root.path_hint }, 0));
    }
  }

  function directoryKey(root, path) { return JSON.stringify([root, path]); }

  function treeRow(pid, root, path, item, depth) {
    const group = element('div', 'local-ws-group');
    const row = element('div', 'ws-row local-ws-row');
    row.style.paddingInlineStart = Math.min(depth, 20) * 12 + 'px';
    const folder = item.kind === 'folder';
    const dir = project(pid).dirs.get(directoryKey(root, path));
    const prefix = folder ? (dir?.open ? '▾ 📁 ' : '▸ 📁 ') : '📄 ';
    const label = button(prefix + item.name, () => {
      if (folder) void toggle(pid, root, path);
      else void preview({ project_id: pid, root_id: root, rel_path: path }, item);
    }, 'local-ws-label');
    label.title = item.hint || item.name;
    if (folder) label.setAttribute('aria-expanded', String(!!dir?.open));
    row.append(label);
    if (!path) {
      const remove = button('×', () => { void removeRoot(pid, root); });
      remove.setAttribute('aria-label', '取消关联 ' + item.name);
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
      if (dir.loading) group.append(hint('正在读取…'));
      else if (dir.error) group.append(hint(dir.error));
      else if (!dir.items.length) group.append(hint('空目录'));
      else for (const child of dir.items) {
        group.append(treeRow(pid, root, path ? path + '/' + child.name : child.name, child, depth + 1));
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
      if (!status.host) { openInstall(pid, status); return; }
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
    const agent = navigator.userAgent;
    return /Windows/i.test(agent) ? 'windows' : /Macintosh|Mac OS/i.test(agent) ? 'darwin' : 'linux';
  }

  function installCommand(os) {
    const url = location.origin + downloads + (os === 'windows' ? 'install.ps1' : 'install.sh');
    return os === 'windows'
      ? "Invoke-RestMethod -UseBasicParsing '" + url + "' | Invoke-Expression"
      : "curl -fsS '" + url + "' | bash";
  }

  async function copyCommand(command) {
    if (navigator.clipboard?.writeText) {
      try { await navigator.clipboard.writeText(command.value); return true; } catch { /* HTTP fallback */ }
    }
    command.focus();
    command.select();
    return document.execCommand('copy');
  }

  function statusLine(text, ready) {
    return element('p', 'local-ws-status', text + (ready ? ' · 已就绪' : ' · 待安装'));
  }

  function openInstall(pid, status) {
    installingProject = pid;
    if (!installDialog) {
      installDialog = element('dialog', 'local-ws-dialog');
      installDialog.setAttribute('aria-labelledby', 'localWorkspaceInstallTitle');
      document.body.append(installDialog);
    }
    paintInstall(status);
    if (!installDialog.open) installDialog.showModal();
  }

  function paintInstall(status) {
    const header = element('div', 'ws-section-head');
    const title = element('h2', '', '启用本地工作区');
    title.id = 'localWorkspaceInstallTitle';
    header.append(title, button('关闭', () => installDialog.close()));
    const extension = element('section', 'local-ws-step');
    extension.append(statusLine('Chrome 扩展', status.extension));
    if (!status.extension) {
      extension.append(downloadLink('下载扩展 ZIP', 'extension.zip'));
      extension.append(hint('解压 ZIP，在 Chrome 地址栏打开 chrome://extensions，开启「开发者模式」，点击「加载已解压的扩展程序」并选择解压目录，然后刷新工作台。'));
    }
    const host = element('section', 'local-ws-step');
    host.append(statusLine('本机小程序', status.host));
    if (!status.host) {
      if (!status.extension) host.append(hint('安装扩展后可检测本机小程序。'));
      if (status.code === 'HOST_FORBIDDEN') host.append(hint('宿主授权与扩展不匹配，请使用下面的安装器重新安装。'));
      const os = element('select', '');
      os.setAttribute('aria-label', '操作系统');
      os.append(new Option('macOS', 'darwin'), new Option('Windows', 'windows'), new Option('Linux', 'linux'));
      os.value = platform();
      const arch = element('select', '');
      arch.setAttribute('aria-label', '处理器架构');
      arch.append(new Option('Intel / AMD (64 位)', 'amd64'), new Option('ARM (64 位)', 'arm64'));
      if (/arm64|aarch64/i.test(navigator.userAgent)) arch.value = 'arm64';
      const command = element('input', 'local-ws-command');
      command.readOnly = true;
      command.setAttribute('aria-label', '一键安装命令');
      const script = downloadLink('下载安装脚本', 'install.sh');
      const binary = downloadLink('下载二进制', 'binary');
      const sync = () => {
        command.value = installCommand(os.value);
        script.href = downloads + (os.value === 'windows' ? 'install.ps1' : 'install.sh');
        binary.href = downloads + 'binary?os=' + os.value + '&arch=' + arch.value;
      };
      os.addEventListener('change', sync);
      arch.addEventListener('change', sync);
      sync();
      host.append(os, arch, command, button('复制安装命令', async () => {
        try {
          if (await copyCommand(command)) showToast('已复制安装命令', 'success');
          else showToast('请选择并手动复制安装命令', 'info');
        } catch {
          showToast('请选择并手动复制安装命令', 'info');
        }
      }), script, binary);
      host.append(hint('将安装命令粘贴到终端运行。也可下载脚本，或下载对应二进制后在终端执行其 install 子命令。'));
    }
    const actions = element('div', 'ws-section-head');
    actions.append(button('重新检测', () => { void checkInstall(); }));
    if (status.host && status.extension) {
      actions.append(button('＋ 关联本地目录', () => { void associate(installingProject); }, 'btn btn-sm btn-primary'));
    }
    installDialog.replaceChildren(header, extension, host, actions);
  }

  async function checkInstall() {
    const previous = connection;
    const status = await detect();
    if (installDialog?.open && (!previous || previous.host !== status.host || previous.extension !== status.extension || previous.code !== status.code)) {
      paintInstall(status);
    }
    repaint();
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

  return { mount, attach };
})();
