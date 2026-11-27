// ========================================================
// iBPC 开发工作台 - 前端核心交互 (Light SaaS UI & 动态多维表格)
// ========================================================

const state = {
  waitReply: null, // 等待呆呆鸟首次回复 {convId, since, startedAt}
  currentView: 'tasks', // 'tasks' | 'conversations' | 'settings'
  pageSize: (() => { const v = Number(localStorage.getItem('wb.pageSize')); return v === 100 ? 100 : 50; })(), // 每页条数：默认 50，最大 100
  devPage: 1, // 开发清单当前页
  glPage: 1, // 可配置清单当前页
  config: null,
  bitableFields: [],
  cellSync: {}, // {taskId:[{field,state,msg,at}]} 列表单元格回写状态
  convOnlyMine: false, // 会话页「仅查看本人会话」
  listColumns: null, // {columns:[字段名], configured:bool}，开发清单列配置（全员共用）
  tasks: [],
  lists: [],
  selectedTaskId: null,
  selectedTask: null,
  conversations: [], // 当前过滤后的会话列表
  allConversations: [], // 全量会话缓存 (包含通用自由问答及各个任务的会话)
  convFilter: 'all', // 'all' (全部会话) | 'current' (当前项) | 'general' (通用问答)
  convSearchOpen: false,
  convSearchQuery: '',
  convSearchHits: {}, // { [convId]: { conversation_id, match_count, snippet, sender_name, matched_at } }
  convSearchSeq: 0,
  convSearchTimer: null,
  isDetailSidebarOpen: true, // 最右侧开发项详情面板显示开关
  selectedConvId: null,
  messages: [],
  messageCache: {}, // convId -> 最近一次消息列表。切换会话时先画出来，不等飞书
  incrementalTimer: null, // 打开会话后补拉增量结果
  incrementalTimer2: null,
  renderedConvId: '', // 当前 DOM 里画的是哪个会话
  renderedStart: 0, // state.messages 中已画出来的第一条下标
  renderedEnd: 0, // 不含。已画到的下标
  renderedIds: [],
  renderedContent: [],
  historyArmed: false, // 首屏滚到底之前，不因顶部哨兵在视口里就把历史补出来
  msgPrependLock: false,
  msgObserver: null,
  sendQueue: [], // 消息发送队列
  isProcessingQueue: false,
  filterScope: 'mine', // 'mine' | 'all'
  filterStatus: 'all',
  searchQuery: '',
  msgPollTimer: null, // 当前打开会话的消息兜底轮询
  eventSource: null,
  eventWSReady: false,
  convListPollTimer: null, // 会话列表轮询（30 秒，只拿含新消息标记的列表，不拉内容）
  lastSyncTime: null,
  userAvatars: {}, // 飞书通讯录人员头像字典 { [name/id]: avatar_url }
  personOptionsCache: {}, // { [projectId]: { items: [], loadedAt: 0, promise: null } }
  userAuth: null, // 当前飞书个人授权用户（不含令牌）
  feishuAuth: null, // /api/feishu/auth/status 的完整 data
  statusOptionIDs: {},
  statusOptions: [], // 多维表格「开发状态」列真实选项（/api/bitable/status-options）
  statusField: '', // 状态列名（来自 /api/bitable/status-options 的 field）
  devDoc: null, // 本人私密云文档状态 { exists, url, created_at }
  msgRenderSig: '', // 上次渲染消息区的签名（轮询时未变化则跳过重绘）
  convListSig: '', // 上次渲染会话列表的签名
  sessionUser: null, // 工作台登录身份 { open_id, name, role, avatar_url }
  topicBindBusy: false,
  devSel: new Set(), // 开发清单勾选的开发项 ID（发起多条目会话）
  devVisibleIds: [],
  dispItems: [], // 新建会话弹窗已选条目
  listItems: [], // 各可配置清单本地缓存条目（跨清单候选）
  topicBindPending: [], // 绑定弹窗里暂存的已选条目 ID（点「保存」才提交）
  topicBindListId: 'dev', // 绑定弹窗当前选中的清单 ID
  topicBindPendingByList: {}, // 绑定弹窗按清单暂存的已选条目 ID，切换清单保留联动
  detailConvId: '', // 右侧详情当前关联的会话 ID
  detailBindSig: '', // 右侧详情当前对应的会话绑定签名
  detailListId: 'dev', // 右侧详情当前选中的清单 ID
  detailRecordId: '', // 右侧详情当前选中的条目 record_id
  detailInlineSaving: false,
  detailInlineInitial: null, // 右侧详情内联编辑初始值 { listId, recordId, values }
  taskListReady: false,
  openBindSig: '',
  tasksSyncing: false, // 服务端正在后台刷新飞书开发清单
  uiHydrating: false, // 正在从存储恢复界面，这段时间不要把半成品写回去
  pendingConvRestore: false, // 刷新后要回到上次的会话，先别用清单第一项覆盖任务
};

// 当前登录开发者姓名（会话身份 > 个人令牌 > 配置），不再写死任何人名
function getMyName() {
  return state.sessionUser?.name || state.userAuth?.name || state.config?.feishu?.my_user_name || state.config?.developer?.developer_name || '';
}

// 「和我相关」过滤用的姓名：本人在「个人配置 → 我的姓名」里填的（按人保存），没填则用飞书登录姓名
function getFilterName() {
  return String(state.config?.developer?.developer_name || state.sessionUser?.name || getMyName() || '').trim();
}

// 统一 API 请求：默认 JSON 头、15 秒超时、校验 HTTP 状态与 JSON 响应
// 返回 { ok, status, json }；网络/超时/非 JSON 时抛出带友好信息的 Error
async function apiFetch(url, opts = {}) {
  const { timeout = 15000, headers = {}, projectId, ...rest } = opts;
  const method = (rest.method || 'GET').toUpperCase();
  const finalHeaders = { Accept: 'application/json', ...headers };
  // projectId 显式指定项目（个人中心按左侧选中的项目读写）；未指定时用侧栏当前项目
  const pid = projectId !== undefined ? projectId : state.currentProject?.id;
  if (pid && pid !== 'default') {
    finalHeaders['X-Workbench-Project'] = pid;
  }
  if (method !== 'GET' && method !== 'HEAD' && !finalHeaders['Content-Type'] && !(typeof FormData !== 'undefined' && rest.body instanceof FormData)) {
    finalHeaders['Content-Type'] = 'application/json';
  }
  if (method !== 'GET' && method !== 'HEAD' && rest.body === undefined) {
    rest.body = '{}';
  }
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeout);
  let res;
  try {
    res = await fetch(url, { ...rest, method, headers: finalHeaders, signal: ctrl.signal });
  } catch (err) {
    if (err && err.name === 'AbortError') throw new Error('请求超时，请检查工作台服务状态');
    throw new Error('网络连接失败，请检查工作台服务是否运行');
  } finally {
    clearTimeout(timer);
  }
  const ctype = res.headers.get('Content-Type') || '';
  if (!ctype.includes('application/json')) {
    throw Object.assign(new Error(`服务返回了非 JSON 响应（HTTP ${res.status}）`), { status: res.status });
  }
  let json;
  try {
    json = await res.json();
  } catch (_) {
    throw Object.assign(new Error(`服务响应解析失败（HTTP ${res.status}）`), { status: res.status });
  }
  if (!res.ok && json && typeof json === 'object' && !json.msg) {
    json.msg = `HTTP ${res.status}`;
  }
  if (res.status === 401 && json?.need_login === true) {
    window.location.replace('/login');
  }
  return { ok: res.ok, status: res.status, json: json || {} };
}

// 安全 URL：仅允许 http/https/mailto 与相对路径（javascript:、data:、vbscript: 等一律丢弃）
function isSafeUrl(raw) {
  if (raw === null || raw === undefined) return false;
  const s = String(raw).replace(/[\u0000-\u0020\u007f-\u009f]/g, '');
  if (!s) return false;
  const m = s.match(/^([a-zA-Z][a-zA-Z0-9+.-]*):/);
  if (!m) return true; // 相对路径 / 锚点 / 查询串
  return ['http', 'https', 'mailto'].includes(m[1].toLowerCase());
}

function avatarFallbackContent(fallbackText) {
  if (fallbackText === '呆') return '呆';
  return '<svg class="default-avatar-svg" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><circle cx="12" cy="8" r="4"/><path d="M4 21v-2a8 6 0 0 1 16 0v2z"/></svg>';
}

// 缺少头像或图片加载失败时，显示相同的默认头像。
function avatarImgHTML(url, name, imgClass, fallbackClass, fallbackTag = 'span', fallbackText) {
  if (!url || !isSafeUrl(url)) {
    return `<${fallbackTag} class="${fallbackClass}">${avatarFallbackContent(fallbackText)}</${fallbackTag}>`;
  }
  const bot = fallbackText === '呆' ? ' data-fallback-text="呆"' : '';
  return `<img class="${imgClass}" src="${escapeHTML(url)}" alt="${escapeHTML(name || '')}" data-fallback-class="${escapeHTML(fallbackClass)}" data-fallback-tag="${fallbackTag}"${bot}/>`;
}

function installImageFallback() {
  document.addEventListener('error', (e) => {
    const img = e.target;
    if (!(img instanceof HTMLImageElement)) return;
    // 消息中的图片（含飞书卡片图片）：加载失败显示文字占位
    if (img.classList.contains('md-img')) {
      const ph = document.createElement('span');
      ph.className = 'md-img-failed';
      ph.textContent = '[图片加载失败]';
      img.replaceWith(ph);
      return;
    }
    if (!img.dataset.fallbackClass) return;
    const tag = img.dataset.fallbackTag === 'div' ? 'div' : 'span';
    const ph = document.createElement(tag);
    ph.className = img.dataset.fallbackClass;
    ph.innerHTML = avatarFallbackContent(img.dataset.fallbackText);
    img.replaceWith(ph);
  }, true);
}

// 获取指定人员的飞书头像 URL
function getUserAvatar(nameOrId) {
  const clean = String(nameOrId || '').trim();
  if (!clean) return '';
  if (clean === '我') return state.userAuth?.avatar_url || state.sessionUser?.avatar_url || '';
  const avatars = state.userAvatars;
  if (avatars && Object.hasOwn(avatars, clean) && avatars[clean]) return avatars[clean];
  if (clean === '呆呆鸟' || clean === 'bot') {
    return 'https://s1-imfile.feishucdn.com/static-resource/v1/v3_0013i_62c3c241-fd87-4e38-be56-05b699bf1b2g~?image_size=100x100&cut_type=&quality=&format=jpeg&sticker_format=.webp';
  }
  return '';
}

// 异步拉取后台团队人员头像字典
async function fetchUserAvatars() {
  try {
    const { json } = await apiFetch('/api/user-avatars');
    if (json.code === 0 && json.data) {
      state.userAvatars = { ...state.userAvatars, ...json.data };
      if (state.config) {
        updateSidebarProfile(state.config);
      }
    }
  } catch (err) {
    console.warn('获取人员头像字典异常:', err);
  }
}

// DOM 元素引用缓存
const el = {
  // 侧边栏
  navItems: document.querySelectorAll('.sidebar-menu .nav-item'),
  sidebarDevCard: document.getElementById('sidebarDevCard'),
  sbHostText: document.getElementById('sbHostText'),
  sbBranchText: document.getElementById('sbBranchText'),
  sbUserAvatar: document.getElementById('sbUserAvatar'),
  sbUserName: document.getElementById('sbUserName'),

  // 视图容器
  viewTasks: document.getElementById('viewTasks'),
  viewConversations: document.getElementById('viewConversations'),
  viewSettings: document.getElementById('viewSettings'),

  // 开发清单视图
  taskSearchInput: document.getElementById('taskSearchInput'),
  taskStatusFilter: document.getElementById('taskStatusFilter'),
  btnRefreshBitable: document.getElementById('btnRefreshBitable'),
  tableCountText: document.getElementById('tableCountText'),
  lastSyncTimeText: document.getElementById('lastSyncTimeText'),
  tasksTableHead: document.getElementById('tasksTableHead'),
  tasksTableBody: document.getElementById('tasksTableBody'),

  // 会话视图 (4 列架构)
  topicBindBar: document.getElementById('topicBindBar'),
  topicBindChip: document.getElementById('topicBindChip'),
  topicBindMenu: document.getElementById('topicBindMenu'),
  topicBindListSelect: document.getElementById('topicBindListSelect'),
  topicBindCurrent: document.getElementById('topicBindCurrent'),
  btnUnbindTopic: document.getElementById('btnUnbindTopic'),
  topicBindTags: document.getElementById('topicBindTags'),
  topicBindSearch: document.getElementById('topicBindSearch'),
  topicBindList: document.getElementById('topicBindList'),
  topicBindCount: document.getElementById('topicBindCount'),
  btnSaveTopicBind: document.getElementById('btnSaveTopicBind'),
  tabFilterAll: document.getElementById('tabFilterAll'),
  tabFilterCurrent: document.getElementById('tabFilterCurrent'),
  tabFilterGeneral: document.getElementById('tabFilterGeneral'),
  convSearchBox: document.getElementById('convSearchBox'),
  btnToggleConvSearch: document.getElementById('btnToggleConvSearch'),
  convSearchInput: document.getElementById('convSearchInput'),
  btnClearConvSearch: document.getElementById('btnClearConvSearch'),
  convListCountBadge: document.getElementById('convListCountBadge'),
  btnNewConvThread: document.getElementById('btnNewConvThread'),
  convThreadsList: document.getElementById('convThreadsList'),

  chatTaskCode: document.getElementById('chatTaskCode'),
  chatTaskModule: document.getElementById('chatTaskModule'),
  chatTaskStatusBadge: document.getElementById('chatTaskStatusBadge'),
  chatConvTitle: document.getElementById('chatConvTitle'),
  chatTaskAssignee: document.getElementById('chatTaskAssignee'),
  chatDevHost: document.getElementById('chatDevHost'),
  chatAutoSyncIndicator: document.getElementById('chatAutoSyncIndicator'),
  btnToggleDetailSidebar: document.getElementById('btnToggleDetailSidebar'),
  convTaskDetailSidebar: document.getElementById('convTaskDetailSidebar'),
  detailPanelBody: document.getElementById('detailPanelBody'),
  detailTaskStatusBadge: document.getElementById('detailTaskStatusBadge'),
  chatStatusSelect: document.getElementById('chatStatusSelect'),
  messageStream: document.getElementById('messageStream'),
  chatInput: document.getElementById('chatInput'),
  btnSendMessage: document.getElementById('btnSendMessage'),

  // 配置视图
  btnSaveAllSettings: document.getElementById('btnSaveAllSettings'),
  cfgServerHost: document.getElementById('cfgServerHost'),
  cfgServerPort: document.getElementById('cfgServerPort'),
  cfgServerWorkDir: document.getElementById('cfgServerWorkDir'),
  cfgRepoList: document.getElementById('cfgRepoList'),
  dispRepoGroup: document.getElementById('dispRepoGroup'),
  dispRepoList: document.getElementById('dispRepoList'),
  cfgCurrentUser: document.getElementById('cfgCurrentUser'),
  cfgParentField: document.getElementById('cfgParentField'),
  cfgAppId: document.getElementById('cfgAppId'),
  cfgAppSecret: document.getElementById('cfgAppSecret'),
  cfgBotUserId: document.getElementById('cfgBotUserId'),
  btnReauth: document.getElementById('btnReauth'),
  sbUserProfile: document.getElementById('sbUserProfile'),
  sbAuthDot: document.getElementById('sbAuthDot'),
  sbAuthText: document.getElementById('sbAuthText'),

  // 发起群话题弹窗
  dispatchModal: document.getElementById('dispatchModal'),
  btnCloseDispatchModal: document.getElementById('btnCloseDispatchModal'),
  btnCancelDispatch: document.getElementById('btnCancelDispatch'),
  btnConfirmDispatch: document.getElementById('btnConfirmDispatch'),
  dispTaskSelect: document.getElementById('dispTaskSelect'),
  dispBindHint: document.getElementById('dispBindHint'),
  dispTaskCode: document.getElementById('dispTaskCode'),
  dispConvTitle: document.getElementById('dispConvTitle'),
  dispTitleCounter: document.getElementById('dispTitleCounter'),
  dispPrompt: document.getElementById('dispPrompt'),
  dispPromptLabel: document.getElementById('dispPromptLabel'),
  dispDevDocStatus: document.getElementById('dispDevDocStatus'),
  sendIdentityHint: document.getElementById('sendIdentityHint'),
  settingsDevDocStatus: document.getElementById('settingsDevDocStatus'),
  dispAttachProfile: document.getElementById('dispAttachProfile'),

  // 飞书个人身份授权元素
  authProfileCard: document.getElementById('authProfileCard'),
  authAvatarImg: document.getElementById('authAvatarImg'),
  authAvatarFallback: document.getElementById('authAvatarFallback'),
  authUserName: document.getElementById('authUserName'),
  authStatusPill: document.getElementById('authStatusPill'),
  authStatusText: document.getElementById('authStatusText'),
  authOpenIdText: document.getElementById('authOpenIdText'),
  authTypeText: document.getElementById('authTypeText'),
  authExpireText: document.getElementById('authExpireText'),
  authCardActions: document.getElementById('authCardActions'),
  authAlert: document.getElementById('authAlert'),
  authAlertText: document.getElementById('authAlertText'),
  authRenewRow: document.getElementById('authRenewRow'),
  authNextRenewText: document.getElementById('authNextRenewText'),
  authDeadlineText: document.getElementById('authDeadlineText'),
  btnTestBitableAuth: document.getElementById('btnTestBitableAuth'),
  btnSyncNowAuth: document.getElementById('btnSyncNowAuth'),
  btnClearAuth: document.getElementById('btnClearAuth'),
  btnStartOAuth: document.getElementById('btnStartOAuth'),
  oauthCallbackUrlText: document.getElementById('oauthCallbackUrlText'),
  inputManualToken: document.getElementById('inputManualToken'),
  btnSaveManualToken: document.getElementById('btnSaveManualToken'),
  btnLogout: document.getElementById('btnLogout'),
  memberAddForm: document.getElementById('memberAddForm'),
  memberOpenID: document.getElementById('memberOpenID'),
  memberName: document.getElementById('memberName'),
  memberRole: document.getElementById('memberRole'),
  memberTable: document.getElementById('memberTable'),
};

// 线性图标（stroke 1.75，与 index.html 保持一致）
const ICONS = {
  pin: '<svg class="i" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5"/><path d="M9 3h6l-1 6 3 3v2H7v-2l3-3z"/></svg>',
  copy: '<svg class="i" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="12" height="12" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>',
  check: '<svg class="i" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"/></svg>',
  refresh: '<svg class="i" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><polyline points="23 4 23 10 17 10"/><polyline points="1 20 1 14 7 14"/><path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15"/></svg>',
  send: '<svg class="i" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><line x1="22" y1="2" x2="11" y2="13"/><polygon points="22 2 15 22 11 13 2 9 22 2"/></svg>',
  save: '<svg class="i" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2z"/><polyline points="17 21 17 13 7 13 7 21"/><polyline points="7 3 7 8 15 8"/></svg>',
  clip: '<svg class="i" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M21.44 11.05l-9.19 9.19a6 6 0 0 1-8.49-8.49l9.19-9.19a4 4 0 0 1 5.66 5.66l-9.2 9.19a2 2 0 0 1-2.83-2.83l8.49-8.48"/></svg>',
  doc: '<svg class="i" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/></svg>',
  chat: '<svg class="i" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>',
  inbox: '<svg class="i" width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><polyline points="22 12 16 12 14 15 10 15 8 12 2 12"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/></svg>',
  spark: '<svg class="i" width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M9 18h6"/><path d="M10 22h4"/><path d="M12 2a7 7 0 0 0-4 12.7V17h8v-2.3A7 7 0 0 0 12 2z"/></svg>',
  ext: '<svg class="i" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/><polyline points="15 3 21 3 21 9"/><line x1="10" y1="14" x2="21" y2="3"/></svg>',
};
const SPINNER = '<span class="spinner" aria-hidden="true"></span>';

// 右上角轻提示：type = 'success' | 'error' | 'info'，默认 3 秒自动消失（悬停时暂停）
// action（可选）：{ label, onClick }，在提示内显示一个操作按钮（如「去授权」）
function showToast(msg, type = 'info', duration = 3000, action = null) {
  let wrap = document.getElementById('toastContainer');
  if (!wrap) {
    wrap = document.createElement('div');
    wrap.id = 'toastContainer';
    wrap.className = 'toast-container';
    wrap.setAttribute('role', 'status');
    wrap.setAttribute('aria-live', 'polite');
    document.body.appendChild(wrap);
  }
  const kind = ['success', 'error', 'info', 'warning'].includes(type) ? type : 'info';
  const iconPath = {
    success: '<circle cx="12" cy="12" r="10"/><polyline points="16 9 10.5 15 8 12.5"/>',
    error: '<circle cx="12" cy="12" r="10"/><line x1="15" y1="9" x2="9" y2="15"/><line x1="9" y1="9" x2="15" y2="15"/>',
    info: '<circle cx="12" cy="12" r="10"/><line x1="12" y1="16" x2="12" y2="11"/><line x1="12" y1="8" x2="12.01" y2="8"/>',
    warning: '<path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/>',
  }[kind];
  const toast = document.createElement('div');
  toast.className = `toast toast-${kind}`;
  toast.innerHTML = `
    <svg class="toast-icon" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">${iconPath}</svg>
    <div class="toast-msg"></div>
    <button type="button" class="toast-close" aria-label="关闭">&times;</button>
  `;
  toast.querySelector('.toast-msg').textContent = String(msg ?? '');
  if (action && action.label && typeof action.onClick === 'function') {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'toast-action';
    btn.textContent = action.label;
    btn.addEventListener('click', () => {
      action.onClick();
      dismiss();
    });
    toast.querySelector('.toast-msg').after(btn);
  }
  wrap.appendChild(toast);
  requestAnimationFrame(() => toast.classList.add('show'));

  let timer = null;
  const dismiss = () => {
    clearTimeout(timer);
    toast.classList.remove('show');
    setTimeout(() => toast.remove(), 200);
  };
  const arm = () => { timer = setTimeout(dismiss, duration); };
  toast.querySelector('.toast-close').addEventListener('click', dismiss);
  toast.addEventListener('mouseenter', () => clearTimeout(timer));
  toast.addEventListener('mouseleave', arm);
  arm();
}
window.showToast = showToast;

// 代码块与复制功能（按渲染批次重建，避免无限增长）
let codeSnippets = {};
let codeSnippetIdCounter = 0;
let markedReady = false;

function tokenText(t) {
  if (t && typeof t === 'object') return String(t.text ?? t.raw ?? '');
  return String(t ?? '');
}

// 配置 marked：禁止原始 HTML、过滤危险链接/图片地址；兼容 v13+ token 对象签名与旧位置参数签名
// ---- 飞书链接显示文档名 ----
const FEISHU_LINK_RE = /^https?:\/\/[^/\s]+\.(feishu\.cn|larkoffice\.com|larksuite\.com)\/(docx|docs|doc|sheets|base|file|slides|mindnote|wiki|drive\/folder)\/[A-Za-z0-9_-]{8,64}/i;
function isFeishuDocLink(href) { return FEISHU_LINK_RE.test(String(href || '').trim()); }
function stripTags(h) { return String(h || '').replace(/<[^>]*>/g, ''); }

let linkTitleTimer = 0;
const linkTitleInFlight = new Map();
const linkTitleMissCooldown = 30_000;
function scheduleLinkTitles() {
  clearTimeout(linkTitleTimer);
  linkTitleTimer = setTimeout(resolvePendingLinkTitles, 150);
}
function needsLinkTitle(url) {
  return !!url && !state.linkTitles?.[url] && !(state.linkTitleMiss?.[url] > Date.now());
}
function paintMessageLinkTitles() {
  const need = [];
  const nodes = el.messageStream?.querySelectorAll('a.flink[data-flink]') || [];
  for (const a of nodes) {
    const url = a.dataset.flink;
    if (needsLinkTitle(url)) {
      need.push(url);
      continue;
    }
    const label = '📄 ' + (state.linkTitles?.[url] || '飞书链接');
    if (a.textContent !== label) a.textContent = label;
    a.classList.remove('flink-pending');
  }
  return need;
}
function requestLinkTitles(candidates) {
  const urls = [...new Set(candidates)].filter(needsLinkTitle);
  const waiting = new Set();
  const fresh = [];
  for (const url of urls) {
    const pending = linkTitleInFlight.get(url);
    if (pending) waiting.add(pending);
    else if (fresh.length < 50) fresh.push(url);
  }
  if (fresh.length) {
    const pending = Promise.resolve().then(async () => {
      let titles = {};
      try {
        const { json } = await apiFetch('/api/link-titles', { method: 'POST', body: JSON.stringify({ urls: fresh }) });
        titles = (json.code === 0 && json.data) || {};
      } catch {
        // A later refresh can retry the batch after the cooldown.
      }
      state.linkTitles ||= {};
      state.linkTitleMiss ||= {};
      const retryAt = Date.now() + linkTitleMissCooldown;
      for (const url of fresh) {
        if (titles[url]) state.linkTitles[url] = titles[url];
        if (state.linkTitles[url]) delete state.linkTitleMiss[url];
        else state.linkTitleMiss[url] = retryAt;
        linkTitleInFlight.delete(url);
      }
      paintMessageLinkTitles();
      if (WS.tab === 'files' && CF.items.some(f => f.kind === 'link' && titles[f.url])) renderConvFiles();
    });
    for (const url of fresh) linkTitleInFlight.set(url, pending);
    waiting.add(pending);
  }
  return Promise.all(waiting);
}
function resolvePendingLinkTitles() {
  return requestLinkTitles(paintMessageLinkTitles());
}

function setupMarkedRenderer() {
  if (typeof marked === 'undefined' || typeof marked.use !== 'function') {
    console.error('Markdown 渲染组件加载失败（/vendor/marked.min.js 未加载或版本不兼容），消息将以纯文本显示');
    return;
  }
  marked.use({
    gfm: true,
    breaks: true,
    tokenizer: {
      // 仅将双波浪号 ~~...~~ 识别为删除线，避免 "C-196~C-217 ... C-196~C-222" 等单波浪号范围被误画删除线
      del(src) {
        const cap = /^~~(?=[^\s~])([\s\S]*?[^\s~])~~(?=[^~]|$)/.exec(src);
        if (cap) {
          return {
            type: 'del',
            raw: cap[0],
            text: cap[1],
            tokens: this.lexer.inlineTokens(cap[1]),
          };
        }
      },
    },
    renderer: {
      // 允许安全的分隔符与换行标签，其余一律按文本转义
      html(tokenOrHtml) {
        const raw = tokenText(tokenOrHtml).trim();
        if (/^<hr\s*\/?>$/i.test(raw)) return '<hr/>';
        if (/^<br\s*\/?>$/i.test(raw)) return '<br/>';
        return escapeHTML(raw);
      },
      link(tokenOrHref, title, text) {
        const isTok = tokenOrHref && typeof tokenOrHref === 'object';
        const href = isTok ? tokenOrHref.href : tokenOrHref;
        const ttl = isTok ? tokenOrHref.title : title;
        let inner;
        if (isTok) {
          inner = (this && this.parser && Array.isArray(tokenOrHref.tokens))
            ? this.parser.parseInline(tokenOrHref.tokens)
            : escapeHTML(tokenOrHref.text || '');
        } else {
          inner = text || escapeHTML(href || '');
        }
        if (!isSafeUrl(href)) {
          return `<span class="md-unsafe-link">${inner}</span>`;
        }
        const titleAttr = ttl ? ` title="${escapeHTML(ttl)}"` : '';
        // 飞书文档链接：文字本身就是网址时，改显示文档名（缓存里有就直接用，没有先显示占位、随后批量查）
        if (isFeishuDocLink(href) && /^\s*https?:\/\//i.test(stripTags(inner))) {
          const known = state.linkTitles && state.linkTitles[href];
          const label = known ? escapeHTML(known) : '飞书文档';
          return `<a class="flink${known ? '' : ' flink-pending'}" data-flink="${escapeHTML(href)}" href="${escapeHTML(href)}"${titleAttr || ` title="${escapeHTML(href)}"`} target="_blank" rel="noopener noreferrer">📄 ${label}</a>`;
        }
        let resolvedHref = href;
        if (resolvedHref.startsWith('/api/conversations/') && resolvedHref.includes('/resources/') && resolvedHref.includes('type=file')) {
          const rawLabel = stripTags(inner);
          const ext = rawLabel.split('.').pop()?.toLowerCase();
          if (typeof filePreviewImageTypes === 'undefined' || !filePreviewImageTypes.has(ext)) {
            resolvedHref = typeof feishuOpenURL === 'function' ? feishuOpenURL(resolvedHref) : resolvedHref;
          }
        }
        return `<a href="${escapeHTML(resolvedHref)}"${titleAttr} target="_blank" rel="noopener noreferrer">${inner}</a>`;
      },
      image(tokenOrHref, title, text) {
        const isTok = tokenOrHref && typeof tokenOrHref === 'object';
        const src = isTok ? tokenOrHref.href : tokenOrHref;
        const ttl = isTok ? tokenOrHref.title : title;
        const alt = isTok ? (tokenOrHref.text || '') : (text || '');
        if (!isSafeUrl(src)) {
          return escapeHTML(alt);
        }
        const titleAttr = ttl ? ` title="${escapeHTML(ttl)}"` : '';
        // md-img：点击在页面内弹层预览、加载失败显示占位（均由全局事件委托处理，不写内联事件）
        return `<img class="md-img" src="${escapeHTML(src)}" alt="${escapeHTML(alt)}"${titleAttr} loading="lazy" referrerpolicy="no-referrer"/>`;
      },
      code(codeOrToken, infostring) {
        let code = codeOrToken;
        let info = infostring;
        if (codeOrToken && typeof codeOrToken === 'object') {
          code = codeOrToken.text || '';
          info = codeOrToken.lang || '';
        }
        code = String(code ?? '');
        const lang = String(info || '').match(/\S*/)?.[0] || 'text';
        const snippetId = 'code_' + (++codeSnippetIdCounter);
        codeSnippets[snippetId] = code;
        return `
      <div class="code-block-wrapper">
        <div class="code-block-header">
          <span class="code-lang-tag">${escapeHTML(lang.toUpperCase())}</span>
          <button class="btn-copy-code" type="button" data-copy="code" data-snippet-id="${snippetId}">
            ${ICONS.copy}<span>复制</span>
          </button>
        </div>
        <pre><code class="language-${escapeHTML(lang)}">${escapeHTML(code)}</code></pre>
      </div>
    `;
      },
    },
  });
  markedReady = true;
}

// 规范化 Markdown 源文：修复飞书/助手常见的「行中 ```fence」写法。
// 若不处理，后面那一行单独的闭合 ``` 会被当成新的开口 fence，后续正文（含 GFM 表格）会整段掉进 TEXT 代码块。
function normalizeMarkdownSource(src) {
  let s = String(src ?? '');
  // 将行首全角空格转为两个半角空格，制表符转为 4 个空格，保护列表缩进
  s = s.replace(/^[\u3000]+/gm, m => '  '.repeat(m.length));
  s = s.replace(/\t/g, '    ');
  // 保护在行内单独出现的 <hr> 或 <hr/> 前后换行，避免粘在段落文本中
  s = s.replace(/([^\n])\s*(<hr\s*\/?>)/gi, '$1\n\n$2');
  s = s.replace(/(<hr\s*\/?>)\s*([^\n])/gi, '$1\n\n$2');
  // 行中开口 fence（如「重新编译：```plain_text」）拆到下一行
  s = s.replace(/([^\n`])```([\w+-]*)[ \t]*(?:\n|$)/g, '$1\n\n```$2\n');
  // GFM 表格前补空行，避免粘在上一段落后无法识别
  s = s.replace(/([^\n])\n(\|[^\n]*\|)\n(\|?\s*:?-{3,}[-| :]*\|?\s*)\n/g, '$1\n\n$2\n$3\n');
  return s;
}

// 安全 Markdown 渲染：marked 不可用或解析异常时降级为转义文本 + 换行
function wrapMarkdownTables(html) {
  return String(html ?? '').replace(/<table\b[\s\S]*?<\/table>/gi, (m) => {
    if (/class=["'][^"']*md-table-wrap/.test(m)) return m;
    // 表格按气泡宽度自动换行；短单元格（≤8 字）不换行，避免被长列挤成一字一行
    const t = m.replace(/<(td|th)(\s[^>]*)?>([\s\S]*?)<\/\1>/gi, (cell, tag, attrs = '', inner) => {
      const plain = inner.replace(/<[^>]*>/g, '').replace(/&[a-z#0-9]+;/gi, 'x').trim();
      if (Array.from(plain).length > 8 || /class=/.test(attrs)) return cell;
      return `<${tag}${attrs} class="md-nowrap">${inner}</${tag}>`;
    });
    return `<div class="md-table-wrap">${t}</div>`;
  });
}

function renderMarkdown(text) {
  const src = normalizeMarkdownSource(text);
  if (markedReady) {
    try {
      return wrapMarkdownTables(marked.parse(src));
    } catch (err) {
      console.warn('Markdown 渲染失败，降级为纯文本:', err);
    }
  }
  return escapeHTML(src).replace(/\n/g, '<br/>');
}

// 复制按钮统一事件委托：只从 state 中取原文，不把内容拼进 HTML 属性
function handleCopyClick(btn) {
  const kind = btn.dataset.copy;
  let text = '';
  if (kind === 'code') {
    text = codeSnippets[btn.dataset.snippetId] || '';
  } else if (kind === 'msg') {
    const m = state.messages.find(message => messageKey(message) === btn.dataset.msgId);
    if (m) text = m.sender_type === 'user' ? (m.content || '') : sanitizeMessageContent(m.content || '');
  } else if (kind === 'task-code') {
    text = taskNo(state.selectedTask) || '';
  } else if (kind === 'task-desc') {
    const t = state.selectedTask;
    text = t ? (t.description || t.title || '') : '';
  }
  if (!text) {
    showToast('没有可复制的内容', 'info');
    return;
  }
  copyTextToClipboard(text, btn, btn.dataset.copyLabel || '复制');
}

// ---------- 图片预览弹层 ----------
// 在页面内预览消息图片：适应窗口显示，点击图片切换原始尺寸，←/→ 切换同一会话内的图片，Esc/点空白处/× 关闭。
// 图片列表在打开时快照，期间会话轮询重绘消息不影响预览。
const imageViewer = { root: null, img: null, counter: null, download: null, list: [], index: 0, lastFocus: null };

function ensureImageViewer() {
  if (imageViewer.root) return imageViewer.root;
  const root = document.createElement('div');
  root.className = 'img-viewer';
  root.hidden = true;
  root.setAttribute('role', 'dialog');
  root.setAttribute('aria-modal', 'true');
  root.setAttribute('aria-label', '图片预览');
  root.innerHTML = `
    <div class="img-viewer-toolbar">
      <span class="img-viewer-counter"></span>
      <a class="img-viewer-btn img-viewer-download" download title="下载图片">下载</a>
      <button type="button" class="img-viewer-btn img-viewer-close" title="关闭（Esc）" aria-label="关闭">&times;</button>
    </div>
    <button type="button" class="img-viewer-nav img-viewer-prev" title="上一张（←）" aria-label="上一张">&#8249;</button>
    <div class="img-viewer-stage"><img class="img-viewer-img" alt=""/></div>
    <button type="button" class="img-viewer-nav img-viewer-next" title="下一张（→）" aria-label="下一张">&#8250;</button>
  `;
  document.body.appendChild(root);
  imageViewer.root = root;
  imageViewer.img = root.querySelector('.img-viewer-img');
  imageViewer.counter = root.querySelector('.img-viewer-counter');
  imageViewer.download = root.querySelector('.img-viewer-download');

  root.addEventListener('click', (e) => {
    if (e.target.closest('.img-viewer-close')) { closeImageViewer(); return; }
    if (e.target.closest('.img-viewer-prev')) { stepImageViewer(-1); return; }
    if (e.target.closest('.img-viewer-next')) { stepImageViewer(1); return; }
    if (e.target === imageViewer.img) { root.classList.toggle('is-actual'); return; }
    if (e.target.closest('.img-viewer-toolbar')) return;
    closeImageViewer(); // 点空白处关闭
  });
  imageViewer.img.addEventListener('error', () => {
    imageViewer.root.classList.add('is-failed');
  });
  document.addEventListener('keydown', (e) => {
    if (imageViewer.root.hidden) return;
    if (e.key === 'Escape') { e.preventDefault(); e.stopImmediatePropagation(); closeImageViewer(); }
    else if (e.key === 'ArrowLeft') { e.preventDefault(); stepImageViewer(-1); }
    else if (e.key === 'ArrowRight') { e.preventDefault(); stepImageViewer(1); }
  }, true);
  return root;
}

function openImageViewer(imgEl) {
  const scope = imgEl.closest('#messageStream') || document;
  const imgs = Array.from(scope.querySelectorAll('img.md-img'))
    .filter(i => !i.closest('a') && isSafeUrl(i.getAttribute('src')));
  const items = imgs.map(i => ({src: i.getAttribute('src'), alt: i.getAttribute('alt') || ''}));
  if (!items.length) items.push({src: imgEl.getAttribute('src'), alt: imgEl.getAttribute('alt') || ''});
  openImageViewerItems(items, Math.max(0, imgs.indexOf(imgEl)));
}

function openImageViewerItems(items, index) {
  ensureImageViewer();
  imageViewer.list.forEach(item => item.dispose?.());
  imageViewer.list = items;
  imageViewer.index = index;
  imageViewer.lastFocus = document.activeElement;
  imageViewer.root.hidden = false;
  document.body.classList.add('img-viewer-open');
  showImageViewerItem();
  imageViewer.root.querySelector('.img-viewer-close').focus();
}

function showImageViewerItem() {
  const { root, img, counter, download, list, index } = imageViewer;
  const item = list[index];
  root.classList.remove('is-actual', 'is-failed');
  img.src = item.src;
  img.alt = item.alt;
  download.href = item.download || item.src;
  download.download = item.alt || '';
  counter.textContent = list.length > 1 ? `${index + 1} / ${list.length}` : '';
  root.classList.toggle('is-single', list.length <= 1);
}

function stepImageViewer(delta) {
  const n = imageViewer.list.length;
  if (n <= 1) return;
  imageViewer.index = (imageViewer.index + delta + n) % n;
  showImageViewerItem();
}

function closeImageViewer() {
  if (!imageViewer.root || imageViewer.root.hidden) return;
  imageViewer.root.hidden = true;
  imageViewer.img.removeAttribute('src');
  imageViewer.download.removeAttribute('href');
  imageViewer.list.forEach(item => item.dispose?.());
  imageViewer.list = [];
  document.body.classList.remove('img-viewer-open');
  const f = imageViewer.lastFocus;
  imageViewer.lastFocus = null;
  if (f && typeof f.focus === 'function' && document.contains(f)) f.focus();
}

// 全局点击委托：复制、跳转会话、选择会话、新建会话、选择探测到的数据表
function installDelegatedHandlers() {
  document.addEventListener('click', (e) => {
    // 消息图片：点击在页面内弹层预览（图片本身已在链接内时交给链接处理）
    const mdImg = e.target.closest('img.md-img');
    if (mdImg && !mdImg.closest('a') && isSafeUrl(mdImg.getAttribute('src'))) {
      e.preventDefault();
      openImageViewer(mdImg);
      return;
    }
    const pinBtn = e.target.closest('#convContextMenu [data-pin-conv]');
    if (pinBtn) {
      e.preventDefault();
      e.stopPropagation();
      const convId = pinBtn.dataset.pinConv;
      if (!convId || pinBtn.disabled) return;
      closeConvContextMenu();
      toggleConvPin(convId);
      return;
    }
    const archiveBtn = e.target.closest('#convContextMenu [data-archive-conv]');
    if (archiveBtn) {
      e.preventDefault();
      e.stopPropagation();
      const convId = archiveBtn.dataset.archiveConv;
      if (!convId || archiveBtn.disabled) return;
      closeConvContextMenu();
      toggleConvArchive(convId);
      return;
    }
    if (!e.target.closest('#convContextMenu')) closeConvContextMenu();
    if (e.target.closest('#chatConvTitle') && !state.titleEditing) {
      startTitleEdit();
      return;
    }
    const copyBtn = e.target.closest('[data-copy]');
    if (copyBtn) {
      e.preventDefault();
      handleCopyClick(copyBtn);
      return;
    }
    const treeToggle = e.target.closest('[data-tree-toggle]');
    if (treeToggle) {
      e.preventDefault();
      toggleTreeNode(treeToggle.dataset.treeToggle);
      return;
    }
    const treeAll = e.target.closest('[data-tree-all]');
    if (treeAll && !treeAll.disabled) {
      e.preventDefault();
      toggleTreeAll(treeAll.dataset.treeAll);
      return;
    }
    const taskEl = e.target.closest('[data-open-task]');
    if (taskEl) {
      openTaskConversations(taskEl.dataset.openTask);
      return;
    }
    const bindRemove = e.target.closest('[data-bind-remove]');
    if (bindRemove) {
      e.preventDefault();
      toggleTopicBindPick(bindRemove.dataset.bindRemove, false);
      return;
    }
    const convEl = e.target.closest('[data-conv-id]');
    if (convEl) {
      if (Date.now() < convPressSuppressUntil && convEl.dataset.convId === convPressSuppressId) {
        e.preventDefault();
        e.stopPropagation();
        return;
      }
      selectConversation(convEl.dataset.convId);
      return;
    }
    const actionEl = e.target.closest('[data-action]');
    if (actionEl) {
      const action = actionEl.dataset.action;
      if (action === 'open-dispatch') {
        openDispatchModal();
      } else if (action === 'unbind-topic') {
        setTopicBinding([], state.topicBindListId || DEV_LIST_ID);
      } else if (action === 'save-topic-bind') {
        setTopicBinding(state.topicBindPending || [], state.topicBindListId || DEV_LIST_ID);
      } else if (action === 'rotate-dev-doc') {
        rotateDevDoc(actionEl);
      } else if (action === 'go-auth') {
        goToAuthPanel();
      }
      return;
    }
    if (e.target.closest('#btnDetailInlineSave')) {
      saveDetailInlineRecord();
      return;
    }
  });
  document.addEventListener('change', (e) => {
    const statusSel = e.target.closest('[data-status-task]');
    if (statusSel) {
      changeTaskStatusOption(statusSel.dataset.statusTask, statusSel.value, statusSel);
      return;
    }
    const detailListSel = e.target.closest('[data-detail-list]');
    if (detailListSel) {
      onDetailListChange(detailListSel.value);
      return;
    }
    const detailItemSel = e.target.closest('[data-detail-item]');
    if (detailItemSel) {
      onDetailItemChange(detailItemSel.value);
      return;
    }
    const sel = e.target.closest('[data-bind-task]');
    if (sel) {
      // 在本话题已绑定的开发项之间切换聚焦：留在当前话题，不跳到别的会话
      const conv = currentConv();
      const target = state.tasks.find(t => t.id === sel.value);
      selectTask(sel.value, { openLatestConv: !(conv && target && convHasTask(conv, target)) });
      return;
    }
    const pick = e.target.closest('[data-bind-pick]');
    if (pick) {
      toggleTopicBindPick(pick.dataset.bindPick, pick.checked);
    }
  });
}

function copyTextToClipboard(text, btn, label) {
  if (navigator.clipboard && window.isSecureContext) {
    navigator.clipboard.writeText(text).then(() => {
      showCopiedFeedback(btn, label);
    }).catch(() => {
      copyTextFallback(text, btn, label);
    });
  } else {
    copyTextFallback(text, btn, label);
  }
}

function copyTextFallback(text, btn, label) {
  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.style.position = 'fixed';
  textarea.style.opacity = '0';
  document.body.appendChild(textarea);
  textarea.select();
  try {
    document.execCommand('copy');
    showCopiedFeedback(btn, label);
  } catch (e) {
    showToast('复制失败，请手动选择复制', 'error');
  }
  document.body.removeChild(textarea);
}

function showCopiedFeedback(btn, label) {
  if (!btn) return;
  if (btn.dataset.copying === '1') return;
  btn.dataset.copying = '1';
  const originalHTML = btn.innerHTML;
  btn.innerHTML = btn.classList.contains('detail-btn-copy') ? '已复制' : `${ICONS.check}<span>已复制</span>`;
  btn.classList.add('is-copied');
  setTimeout(() => {
    btn.innerHTML = originalHTML;
    btn.classList.remove('is-copied');
    delete btn.dataset.copying;
  }, 2000);
}

// 轮询间隔：当前会话消息 5 秒；会话列表（新消息标记）30 秒
const MSG_POLL_SSE_INTERVAL = 30000; // 飞书长连接与 SSE 均可用时的兜底间隔
const MSG_POLL_INTERVAL = 5000;      // 空闲时轮询当前会话
const MSG_POLL_FAST_INTERVAL = 2000;  // 等待首次回复或存在活跃状态卡时加快
const MSG_POLL_TICK = 1000;           // 定时器基础节拍，实际间隔由 pollActiveConversation 判断
const REPLY_WAIT_MAX_MS = 15 * 60 * 1000;
const CONV_LIST_POLL_INTERVAL = 30000;
// 开发清单本地缓存（按登录用户分开）。整页刷新先画这份，再对齐服务端缓存。
const TASK_CACHE_KEY = 'ibpc.devlist.v1';
// 上次停留的界面（视图、筛选、选中的开发项和会话）。localStorage 按 open_id 分开；
// sessionStorage 只给同标签页的刷新用，好在拿到登录身份之前先把视图摆对。
const UI_STATE_KEY = 'ibpc.uistate.v1';
const UI_VIEWS = new Set(['tasks', 'conversations', 'insights', 'settings', 'project-settings', 'system-settings', 'config-center', 'project-memory', 'no-project']);
let memoryWorkspace;
// 可配置清单视图名为 list:<清单 ID>
function isUIView(v) { return UI_VIEWS.has(v) || (typeof v === 'string' && /^list:[\w-]{1,80}$/.test(v)); }
const UI_CONV_FILTERS = new Set(['all', 'current', 'general']);
const UI_SCOPES = new Set(['mine', 'all']);
const UI_SETTINGS_TABS = new Set(['feishuAuth', 'projectCfg', 'archives', 'system', 'members', 'ai', 'proxy']);
const UI_PC_SUBS = new Set(['dev', 'prompts', 'skills', 'workspace', 'comm']);
const UI_PROJ_TABS = new Set(['basic', 'members', 'lists', 'links', 'env']);
const TASK_RESYNC_MAX = 30;
let taskResyncTimer = null;
let taskResyncTries = 0;
let uiBootOpenId = '';

function uiOpenId() {
  return state.sessionUser?.open_id || '';
}

function uiStateStorageKey(openId) {
  return UI_STATE_KEY + '.' + openId;
}

function parseJSON(raw) {
  if (!raw) return null;
  try {
    return JSON.parse(raw);
  } catch (e) {
    return null;
  }
}

function cleanUIId(value) {
  if (typeof value !== 'string') return '';
  const s = value.trim();
  if (!s || s.length > 200 || /[\u0000-\u001f]/.test(s)) return '';
  return s;
}

// 丢掉别的用户、坏掉的字段。筛选只接受界面上真有的选项。
function normalizeUIState(data, openId) {
  if (!data || typeof data !== 'object' || !openId || data.openId !== openId) return null;
  const view = isUIView(data.view) ? data.view : 'tasks';
  const convFilter = UI_CONV_FILTERS.has(data.convFilter) ? data.convFilter : 'all';
  const filterScope = UI_SCOPES.has(data.filterScope) ? data.filterScope : 'mine';
  let filterStatus = 'all';
  if (typeof data.filterStatus === 'string' && el.taskStatusFilter) {
    const ok = Array.from(el.taskStatusFilter.options).some(o => o.value === data.filterStatus);
    if (ok) filterStatus = data.filterStatus;
  }
  const searchQuery = typeof data.searchQuery === 'string'
    ? data.searchQuery.trim().toLowerCase().slice(0, 200)
    : '';
  return {
    openId,
    view,
    projectId: cleanUIId(data.projectId),
    convFilter,
    filterScope,
    filterStatus,
    searchQuery,
    selectedTaskId: cleanUIId(data.selectedTaskId),
    selectedConvId: cleanUIId(data.selectedConvId),
    settingsTab: UI_SETTINGS_TABS.has(data.settingsTab) ? data.settingsTab : '',
    pcProjectId: cleanUIId(data.pcProjectId),
    pcSub: UI_PC_SUBS.has(data.pcSub) ? data.pcSub : '',
    projMgmtId: cleanUIId(data.projMgmtId),
    projTab: UI_PROJ_TABS.has(data.projTab) ? data.projTab : '',
  };
}

function readStoredUIState(openId) {
  if (!openId) return null;
  let localRaw = '';
  try { localRaw = localStorage.getItem(uiStateStorageKey(openId)) || ''; } catch (e) { localRaw = ''; }
  const fromLocal = normalizeUIState(parseJSON(localRaw), openId);
  if (fromLocal) return fromLocal;
  let sessionRaw = '';
  try { sessionRaw = sessionStorage.getItem(UI_STATE_KEY) || ''; } catch (e) { sessionRaw = ''; }
  return normalizeUIState(parseJSON(sessionRaw), openId);
}

function persistUIState() {
  if (state.uiHydrating) return;
  const openId = uiOpenId();
  if (!openId) return;
  const settingsTab = document.querySelector('#settingsTabs .settings-tab-btn.active')?.dataset.tab || '';
  const payload = {
    openId,
    view: isUIView(state.currentView) ? state.currentView : 'tasks',
    projectId: cleanUIId(state.currentProject?.id || ''),
    selectedTaskId: cleanUIId(state.selectedTaskId || ''),
    selectedConvId: cleanUIId(state.selectedConvId || ''),
    convFilter: UI_CONV_FILTERS.has(state.convFilter) ? state.convFilter : 'all',
    filterScope: UI_SCOPES.has(state.filterScope) ? state.filterScope : 'mine',
    filterStatus: state.filterStatus || 'all',
    searchQuery: String(state.searchQuery || '').trim().toLowerCase().slice(0, 200),
    settingsTab: UI_SETTINGS_TABS.has(settingsTab) ? settingsTab : '',
    pcProjectId: cleanUIId(pc.projectId || ''),
    pcSub: UI_PC_SUBS.has(pc.sub) ? pc.sub : '',
    projMgmtId: cleanUIId(PM.selectedId || ''),
    projTab: UI_PROJ_TABS.has(PM.tab) ? PM.tab : '',
  };
  const raw = JSON.stringify(payload);
  try { localStorage.setItem(uiStateStorageKey(openId), raw); } catch (e) { /* 配额满或隐私模式 */ }
  try { sessionStorage.setItem(UI_STATE_KEY, raw); } catch (e) { /* 忽略 */ }
}

function clearUIState() {
  wsResetProject();
  const openId = uiOpenId();
  try { sessionStorage.removeItem(UI_STATE_KEY); } catch (e) { /* 忽略 */ }
  if (!openId) return;
  try { localStorage.removeItem(uiStateStorageKey(openId)); } catch (e) { /* 忽略 */ }
}

function applyUISnapshot(snap, opts = {}) {
  state.filterScope = snap.filterScope;
  document.querySelectorAll('.scope-btn').forEach(btn => {
    btn.classList.toggle('active', btn.dataset.scope === snap.filterScope);
  });
  state.filterStatus = snap.filterStatus;
  if (el.taskStatusFilter) el.taskStatusFilter.value = snap.filterStatus;
  state.searchQuery = snap.searchQuery;
  if (el.taskSearchInput) el.taskSearchInput.value = snap.searchQuery;

  setConvFilter(snap.convFilter);
  state.selectedTaskId = snap.selectedTaskId || '';
  state.selectedConvId = snap.selectedConvId || '';
  state.pendingConvRestore = snap.view === 'conversations' && !!snap.selectedConvId;
  state.uiSettingsTab = snap.settingsTab || '';
  if (snap.pcProjectId) pc.projectId = snap.pcProjectId;
  if (snap.pcSub) pc.sub = snap.pcSub;
  if (snap.projMgmtId) PM.selectedId = snap.projMgmtId;
  if (snap.projTab) PM.tab = snap.projTab;

  // 手机上会话页默认是话题列表。上次停在某条会话时，刷新后直接回到对话，而不是先闪一下列表。
  if (snap.view === 'conversations' && snap.selectedConvId) {
    document.body.classList.add('m-conv-chat');
  } else {
    document.body.classList.remove('m-conv-chat', 'm-conv-detail');
  }
  switchView(snap.view, { chromeOnly: true, skipProjectGuard: !!opts.skipProjectGuard });
}

function resetUIShell() {
  state.uiHydrating = true;
  try {
    state.selectedTaskId = null;
    state.selectedTask = null;
    state.selectedConvId = null;
    state.convFilter = 'all';
    clearConvSearch({ render: false });
    state.filterScope = 'mine';
    state.filterStatus = 'all';
    state.searchQuery = '';
    state.pendingConvRestore = false;
    document.querySelectorAll('.scope-btn').forEach(btn => {
      btn.classList.toggle('active', btn.dataset.scope === 'mine');
    });
    if (el.taskStatusFilter) el.taskStatusFilter.value = 'all';
    if (el.taskSearchInput) el.taskSearchInput.value = '';
    setConvFilter('all');
    document.body.classList.remove('m-conv-chat', 'm-conv-detail');
    switchView('tasks', { chromeOnly: true });
    try { sessionStorage.removeItem(UI_STATE_KEY); } catch (e) { /* 忽略 */ }
  } finally {
    state.uiHydrating = false;
  }
}

// 同标签页刷新：DOMContentLoaded 之前就把左侧视图摆好，避免先闪「开发清单」。
function bootUIFromSession() {
  let data = null;
  try { data = parseJSON(sessionStorage.getItem(UI_STATE_KEY) || ''); } catch (e) { data = null; }
  const openId = data && typeof data.openId === 'string' ? data.openId : '';
  const snap = normalizeUIState(data, openId);
  if (!snap) return;
  uiBootOpenId = snap.openId;
  state.uiHydrating = true;
  try {
    applyUISnapshot(snap, { skipProjectGuard: true });
    // 登录态尚未就绪：用快照 / 本地上次项目 ID 提前画出左侧清单菜单，避免刷新后空白一阵。
    let projectId = snap.projectId || '';
    if (!projectId) {
      try { projectId = localStorage.getItem(PROJ_STORAGE_KEY) || ''; } catch (e) { projectId = ''; }
    }
    hydrateNavListsFromCache(snap.openId, projectId || 'default');
  } finally {
    state.uiHydrating = false;
  }
}

// 登录身份确定后再读 localStorage。对不上当前用户的记录直接忽略。
function restoreUIPlace() {
  const openId = uiOpenId();
  const snap = readStoredUIState(openId);
  if (!snap) {
    if (uiBootOpenId && uiBootOpenId !== openId) resetUIShell();
    return null;
  }
  state.uiHydrating = true;
  try {
    applyUISnapshot(snap);
  } finally {
    state.uiHydrating = false;
  }
  return snap;
}

function openMemoryWorkspace() {
  if (!memoryWorkspace) {
    memoryWorkspace = projectMemory.mount(document.getElementById('viewProjectMemory'), {
      request: apiFetch,
      getScope: () => ({
        userId: state.sessionUser?.open_id,
        projectId: state.currentProject?.id,
        projectName: state.currentProject?.name,
        canManage: state.currentProject?.can_manage === true,
      }),
      escapeHTML,
      confirm: message => window.confirm(message),
    });
  }
  memoryWorkspace.enter();
}

// 应用入口
function bindSendOnEnter(input, send) {
  if (!input) return;
  let composing = false;
  let lastCompositionEnd = null;
  input.addEventListener('compositionstart', () => {
    composing = true;
    lastCompositionEnd = null;
  });
  input.addEventListener('compositionend', () => {
    composing = false;
    lastCompositionEnd = performance.now();
  });
  input.addEventListener('keydown', event => {
    if (event.key !== 'Enter') return;
    const justComposed = lastCompositionEnd !== null && performance.now() - lastCompositionEnd <= 80;
    lastCompositionEnd = null;
    if (event.isComposing || event.keyCode === 229 || composing) return;
    if (event.shiftKey) return;
    event.preventDefault();
    if (!justComposed) send();
  });
}

async function init() {
  setupMarkedRenderer();
  installImageFallback();
  installDelegatedHandlers();
  installWorkspaceHandlers();
  installFilesHandlers();
  installCommChatHandlers();
  initFilePreview();
  restoreDetailTab();
  installWorkspaceDrag();
  bindEvents();
  if (typeof insightInit === 'function') insightInit();
  if (el.messageStream) new MutationObserver(() => { if (el.messageStream.querySelector('a.flink-pending')) scheduleLinkTitles(); }).observe(el.messageStream, { childList: true, subtree: true });
  const authed = await loadSession();
  if (!authed) return;
  window.addEventListener('message', onFeishuOAuthMessage);
  await loadProjects();
  if (!state.projects.length) {
    switchView('no-project', { chromeOnly: true });
    void loadFeishuAuthStatus();
    return;
  }
  void loadMyPrompts();
  // 开发清单和左侧菜单先画本人本地缓存，再后台静默拉取服务端校验；关联条目按需打开弹窗再加载。
  hydrateTasksFromCache();
  hydrateListsFromCache();
  const restored = restoreUIPlace();
  if (state.currentView.startsWith('list:') && gl.id !== state.currentView.slice(5)) {
    glOpen(state.currentView.slice(5));
  }
  if (state.currentView === 'settings' || state.currentView.endsWith('-settings')) {
    applySettingsScope(state.currentView);
  }
  if (state.currentView === 'project-memory') openMemoryWorkspace();
  if (state.currentView === 'insights' && typeof insightOpen === 'function') void insightOpen();
  else if (typeof insightUpdateAccess === 'function') void insightUpdateAccess();
  if (state.currentView === 'config-center' && typeof ccOpen === 'function') ccOpen();
  setChatInputEnabled(false, '请先在左侧选择或新建会话');
  const tasksPromise = loadTasks();
  // 会话列表不依赖开发清单：与开发清单并行请求，省掉一个串行往返（渲染与选中仍等开发清单加载完）
  const convPrefetch = apiFetch('/api/conversations').catch(() => null);
  const extras = Promise.allSettled([
    loadConfig(),
    loadFeishuAuthStatus(),
    fetchUserAvatars(),
    loadConvPins(),
    loadBitableFields(),
    loadLists(),
  ]);
  await tasksPromise;
  void extras.then(() => {
    if (state.config) updateSidebarProfile(state.config);
    if (state.currentView === 'tasks' && !taskTableEditing()) renderTasksTable();
    if (state.currentView === 'conversations') renderTopicBinding();
  });
  loadDevDoc();
  await loadAllConversations(convPrefetch);
  // 失效的开发项 / 会话已经在加载时丢掉了，把核对后的位置写回去。
  state.pendingConvRestore = false;
  if (restored) persistUIState();
  scheduleIdleListPrefetch();

  connectWorkbenchEvents();
  state.msgPollTimer = setInterval(pollActiveConversation, MSG_POLL_TICK);
  state.convListPollTimer = setInterval(pollConversationList, CONV_LIST_POLL_INTERVAL);
}

// 事件绑定
function bindEvents() {
  bindConversationSummary();
  // 左侧主菜单切换
  el.navItems.forEach(item => {
    item.addEventListener('click', () => {
      switchView(item.dataset.view);
    });
  });
  // 可配置清单菜单是动态渲染的，用事件委托
  document.getElementById('navLists')?.addEventListener('click', (e) => {
    const item = e.target.closest('.nav-item[data-view]');
    if (item) switchView(item.dataset.view);
  });
  bindGenericLists();
  bindProjectHandlers();
  bindPager();
  bindImgViewer();
  bindDispPicker();
  bindDevSelection();
  document.getElementById('btnCopyNoProjOpenID')?.addEventListener('click', () => {
    const id = state.sessionUser?.open_id || '';
    if (!id) return;
    navigator.clipboard?.writeText(id).then(() => showToast('已复制 Open ID', 'success')).catch(() => showToast(id, 'info'));
  });
  document.getElementById('btnRefreshNoProject')?.addEventListener('click', () => window.location.reload());
  document.getElementById('btnNoProjectSettings')?.addEventListener('click', () => switchView('settings'));

  // 侧边栏开发机卡片快捷前往个人配置
  el.sidebarDevCard.addEventListener('click', () => openPersonalCenter('projectCfg'));

  // 开发清单：和我相关 / 全部任务切换
  document.querySelectorAll('.scope-btn').forEach(btn => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('.scope-btn').forEach(b => b.classList.remove('active'));
      btn.classList.add('active');
      state.filterScope = btn.dataset.scope;
      renderTasksTable();
      persistUIState();
    });
  });

  // 任务搜索与状态筛选
  el.taskSearchInput.addEventListener('input', (e) => {
    state.searchQuery = e.target.value.trim().toLowerCase();
    renderTasksTable();
    persistUIState();
  });

  el.taskStatusFilter.addEventListener('change', (e) => {
    state.filterStatus = e.target.value;
    renderTasksTable();
    persistUIState();
  });

  // 刷新多维表格
  el.btnRefreshBitable?.addEventListener('click', () => switchView('list:' + DEV_LIST_ID));

  // 会话页面列 2 分类 Tab (全部会话 / 当前项 / 通用问答)
  document.querySelectorAll('.conv-filter-tabs .conv-tab-btn').forEach(btn => {
    btn.addEventListener('click', () => {
      setConvFilter(btn.dataset.filter || 'all');
      filterAndRenderConversations();
    });
  });

  // 会话页面列 4 开发项详情面板展开/折叠
  if (el.btnToggleDetailSidebar && el.convTaskDetailSidebar) {
    el.btnToggleDetailSidebar.addEventListener('click', () => {
      state.isDetailSidebarOpen = !state.isDetailSidebarOpen;
      el.convTaskDetailSidebar.classList.toggle('collapsed', !state.isDetailSidebarOpen);
      el.btnToggleDetailSidebar.classList.toggle('active', state.isDetailSidebarOpen);
    });
  }

  // 新建会话弹窗：关闭按钮 / 取消 / 点击遮罩 / Esc 关闭
  el.btnNewConvThread.addEventListener('click', openDispatchModal);
  el.btnCloseDispatchModal.addEventListener('click', closeDispatchModal);
  el.detailPanelBody?.addEventListener('click', (e) => {
    const snapBtn = e.target.closest('[data-action="view-conv-snapshot"]');
    if (snapBtn && snapBtn.dataset.convId) {
      void openConvSnapshotDialog(snapBtn.dataset.convId);
      return;
    }
  });
  document.getElementById('convSnapshotClose')?.addEventListener('click', () => {
    document.getElementById('convSnapshotDialog')?.close?.();
  });
  document.getElementById('convSnapshotDialog')?.addEventListener('click', (e) => {
    const img = e.target.closest('[data-snap-img]');
    if (img && img.src) {
      openImgViewer(img.src, img.dataset.snapImg || '');
      return;
    }
    if (e.target === e.currentTarget) e.currentTarget.close?.();
  });
  el.btnCancelDispatch.addEventListener('click', closeDispatchModal);
  el.dispatchModal.addEventListener('mousedown', (e) => {
    if (e.target === el.dispatchModal) closeDispatchModal();
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      const dispMenu = document.getElementById('dispPickMenu');
      if (dispMenu && !dispMenu.hidden) {
        setDispPickMenuOpen(false);
        return;
      }
      if (el.dispatchModal.style.display !== 'none') {
        closeDispatchModal();
      }
      setTopicBindMenu(false);
    }
  });
  if (el.topicBindChip) {
    el.topicBindChip.addEventListener('click', (e) => {
      e.stopPropagation();
      setTopicBindMenu(!!(el.topicBindMenu && el.topicBindMenu.hidden));
    });
  }
  document.addEventListener('click', (e) => {
    // 弹窗内点了小标签的 × 等会重绘，事件目标已不在页面上：不算点到外面
    if (!e.target.isConnected) return;
    if (!el.topicBindBar || el.topicBindBar.hidden || el.topicBindBar.contains(e.target)) return;
    setTopicBindMenu(false);
  });
  el.topicBindList?.addEventListener('click', e => {
    const button = e.target.closest('[data-open-bound-title]');
    if (button) openTopicBindItem(state.topicBindListId, button.dataset.openBoundRecord, button.dataset.openBoundTitle);
  });
  document.getElementById('chatDevConfig')?.addEventListener('click', () => {
    pc.projectId = state.currentProject?.id || '';
    pc.sub = 'dev';
    openPersonalCenter('projectCfg');
  });
  if (el.topicBindSearch) {
    el.topicBindSearch.addEventListener('input', () => renderTopicBindPicker());
  }
  if (el.topicBindListSelect) {
    el.topicBindListSelect.addEventListener('change', () => {
      const nextListId = el.topicBindListSelect.value || DEV_LIST_ID;
      state.topicBindPendingByList[state.topicBindListId || DEV_LIST_ID] = [...(state.topicBindPending || [])];
      state.topicBindListId = nextListId;
      state.topicBindPending = [...(state.topicBindPendingByList[nextListId] || [])];
      if (el.topicBindSearch) el.topicBindSearch.value = '';
      renderTopicBindPicker();
      if (nextListId !== DEV_LIST_ID) {
        loadListItems().then(() => {
          if (el.topicBindMenu && !el.topicBindMenu.hidden && state.topicBindListId === nextListId) {
            renderTopicBindPicker();
          }
        });
      }
    });
  }
  el.btnConfirmDispatch.addEventListener('click', handleConfirmDispatch);
  document.getElementById('dispIncludeBg')?.addEventListener('change', onDispIncludeBgChange);
  if (el.dispAttachProfile) el.dispAttachProfile.addEventListener('change', syncDispatchRepoVisibility);
  document.addEventListener('click', (e) => {
    if (e.target.closest('[data-repo-add]')) {
      e.preventDefault();
      addRepoCard(e.target.closest('.form-section').querySelector('.repo-list'));
      return;
    }
    const rm = e.target.closest('[data-repo-remove]');
    if (rm) { e.preventDefault(); removeRepoCard(rm); }
  });
  if (el.dispTaskSelect) {
    el.dispTaskSelect.addEventListener('change', (e) => {
      updateModalPromptForTask(e.target.value);
    });
  }
  if (el.dispConvTitle) {
    el.dispConvTitle.addEventListener('input', updateDispTitleCounter);
  }

  // 聊天对话操作
  el.btnSendMessage.addEventListener('click', sendMessage);
  initAttachments();
  el.chatInput.addEventListener('input', autoGrowChatInput);
  document.getElementById('btnExpandInput')?.addEventListener('click', () => setInputExpanded(!state.inputExpanded));
  el.chatInput.addEventListener('keydown', (e) => { if (e.key === 'Escape' && state.inputExpanded) { e.preventDefault(); setInputExpanded(false); } });
  window.addEventListener('resize', autoGrowChatInput);
  autoGrowChatInput();
  bindSendOnEnter(el.chatInput, sendMessage);
  observeChatScrollbar(el.messageStream);

  // 会话详情侧栏状态选择（真实「开发状态」选项）
  if (el.chatStatusSelect) {
    el.chatStatusSelect.addEventListener('change', (e) => {
      if (!state.selectedTaskId) return;
      changeTaskStatusOption(state.selectedTaskId, e.target.value, el.chatStatusSelect);
    });
  }

  // 侧栏用户区：点击查看授权状态
  if (el.sbUserProfile) {
    el.sbUserProfile.addEventListener('click', () => openPersonalCenter());
    el.sbUserProfile.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        openPersonalCenter();
      }
    });
  }

  // 配置页面 Tab 切换
  document.querySelectorAll('#settingsTabs .settings-tab-btn').forEach(tab => {
    tab.addEventListener('click', () => {
      document.querySelectorAll('#settingsTabs .settings-tab-btn').forEach(t => t.classList.remove('active'));
      document.querySelectorAll('#settingsPanesCard .pane').forEach(p => p.classList.remove('active'));
      tab.classList.add('active');
      const targetPane = document.getElementById('settingsPane' + tab.dataset.tab.charAt(0).toUpperCase() + tab.dataset.tab.slice(1));
      if (targetPane) targetPane.classList.add('active');
      const tabName = tab.dataset.tab;
      state.uiSettingsTab = tabName || '';
      el.btnSaveAllSettings.hidden = !(tabName === 'system' || (tabName === 'projectCfg' && pc.sub === 'dev'));
      if (tabName === 'projectCfg') pcOpen();
      if (tabName === 'archives') renderArchivesPane();
      if (tabName === 'auth') void loadDevDoc();
      if (tabName === 'system') void loadSystemSettings();
      if (tabName === 'members') loadMembers();
      if (tab.dataset.tab === 'ai') {
        aiCfgLoad();
        proxyCfgLoad(false);
      }
      if (tab.dataset.tab === 'proxy') proxyCfgLoad(true);
      persistUIState();
    });
  });
  document.getElementById('archivesFilterInput')?.addEventListener('input', () => renderArchivesPane());
  document.getElementById('archivesSelectAll')?.addEventListener('change', (e) => {
    document.querySelectorAll('#archivesList [data-archive-check]').forEach((box) => {
      box.checked = !!e.target.checked;
    });
    syncArchivesBatchBtn();
  });
  document.getElementById('archivesBatchUnarchive')?.addEventListener('click', () => batchUnarchiveSelected());
  document.getElementById('archivesList')?.addEventListener('change', (e) => {
    if (e.target.matches('[data-archive-check]')) syncArchivesBatchBtn();
  });
  document.getElementById('archivesList')?.addEventListener('click', async (e) => {
    const openBtn = e.target.closest('[data-archive-open]');
    if (openBtn) {
      e.preventDefault();
      const id = openBtn.dataset.archiveOpen;
      if (!id) return;
      switchView('conversations');
      await selectConversation(id);
      return;
    }
    const unBtn = e.target.closest('[data-archive-unarchive]');
    if (unBtn) {
      e.preventDefault();
      if (unBtn.disabled) return;
      const id = unBtn.dataset.archiveUnarchive;
      if (!id) return;
      unBtn.disabled = true;
      try {
        await setConvArchive(id, false);
        filterAndRenderConversations();
        renderArchivesPane();
        showToast('已取消归档', 'info');
      } catch (err) {
        showToast('取消归档失败: ' + (err?.message || '请求失败'), 'error');
      } finally {
        unBtn.disabled = false;
      }
    }
  });

  // 保存所有配置
  el.btnSaveAllSettings.addEventListener('click', saveAllSettings);
  bindCellEditing();
  bindPersonPickers();
  loadConvOnlyMine();
  document.getElementById('convOnlyMine')?.addEventListener('change', (e) => {
    state.convOnlyMine = !!e.target.checked;
    try { localStorage.setItem(CONV_ONLY_MINE_KEY, state.convOnlyMine ? '1' : '0'); } catch (err) { /* 忽略 */ }
    filterAndRenderConversations();
  });
  if (el.btnToggleConvSearch) {
    el.btnToggleConvSearch.addEventListener('click', () => {
      setConvSearchOpen(true, { focus: true });
    });
  }
  if (el.convSearchInput) {
    el.convSearchInput.addEventListener('input', (e) => {
      const q = e.target.value || '';
      state.convSearchQuery = q;
      filterAndRenderConversations();
      scheduleConvBodySearch(q);
    });
    el.convSearchInput.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        clearConvSearch({ collapse: true, render: true });
        el.btnToggleConvSearch?.focus();
      }
    });
    el.convSearchInput.addEventListener('blur', (e) => {
      if (!(el.convSearchInput.value || '').trim() && e.relatedTarget !== el.btnClearConvSearch) {
        setConvSearchOpen(false);
      }
    });
  }
  if (el.btnClearConvSearch) {
    el.btnClearConvSearch.addEventListener('click', () => {
      clearConvSearch({ collapse: true, render: true });
      el.btnToggleConvSearch?.focus();
    });
  }
  if (el.convThreadsList) {
    el.convThreadsList.addEventListener('click', (e) => {
      if (e.target.closest('[data-conv-search-clear]')) {
        clearConvSearch({ collapse: false, render: true });
        el.convSearchInput?.focus();
      }
    });
  }
  document.addEventListener('keydown', (e) => {
    if (!(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return;
    if (String(e.key || '').toLowerCase() !== 'k') return;
    if (!document.getElementById('viewConversations')?.classList.contains('active')) return;
    if (el.dispatchModal && el.dispatchModal.style.display !== 'none') return;
    if (document.querySelector('dialog[open], .edit-drawer.open, .img-viewer:not([hidden]), .ins-grant-overlay:not([hidden])')) return;
    e.preventDefault();
    setConvSearchOpen(true, { focus: true });
  });

  // 飞书个人身份授权相关事件绑定
  if (el.btnStartOAuth) el.btnStartOAuth.addEventListener('click', () => startFeishuOAuth(el.btnStartOAuth));
  if (el.btnReauth) el.btnReauth.addEventListener('click', () => startFeishuOAuth(el.btnReauth));
  if (el.btnSaveManualToken) el.btnSaveManualToken.addEventListener('click', saveManualToken);
  if (el.btnClearAuth) el.btnClearAuth.addEventListener('click', clearFeishuAuth);
  if (el.btnTestBitableAuth) el.btnTestBitableAuth.addEventListener('click', testBitableAuth);
  if (el.btnSyncNowAuth) el.btnSyncNowAuth.addEventListener('click', () => switchView('list:' + DEV_LIST_ID));
  if (el.btnLogout) el.btnLogout.addEventListener('click', logoutWorkbench);
  if (el.memberAddForm) el.memberAddForm.addEventListener('submit', addMember);
  if (el.memberTable) {
    el.memberTable.addEventListener('change', onMemberRoleChange);
    el.memberTable.addEventListener('click', onMemberRemoveClick);
  }
}

// 视图切换控制器。chromeOnly 只改高亮和页面，不拉数据（刷新恢复时用，避免和 init 抢一次会话列表）。
const glEditState = { listId: '', recordId: '', initial: {}, clientToken: '', saving: false, draft: null, pendingFiles: [], files: [] };

function switchView(viewName, opts = {}) {
  if (viewName === 'tasks') viewName = 'list:' + DEV_LIST_ID; // 开发清单已并入通用清单
  if (!isUIView(viewName)) return;
  const hasProjects = Array.isArray(state.projects) && state.projects.length > 0;
  if (!opts.skipProjectGuard && !hasProjects && !['no-project', 'settings', 'project-settings', 'system-settings'].includes(viewName)) {
    viewName = 'no-project';
  }
  // 刷新早期会话 / 项目尚未就绪：跳过权限类重定向，避免先闪到 no-project。
  if (!opts.skipProjectGuard) {
    if (viewName === 'project-settings' && !document.body.classList.contains('is-project-mgr')) viewName = hasProjects ? 'tasks' : 'no-project';
    if (viewName === 'system-settings' && state.sessionUser?.role !== 'admin') viewName = hasProjects ? 'tasks' : 'no-project';
  }
  if (glEditState.listId && viewName !== 'list:' + glEditState.listId) glCloseEdit({scopeChanged: true});
  if (state.currentView === 'project-settings' && viewName !== 'project-settings' && gl.editProjectId) glCloseAdminForm();
  if (viewName !== 'project-memory') memoryWorkspace?.leave();
  if (state.currentView === 'insights' && viewName !== 'insights' && typeof insightLeave === 'function') insightLeave();
  state.currentView = viewName;
  document.querySelectorAll('.sidebar-menu .nav-item').forEach(item => {
    item.classList.toggle('active', item.dataset.view === viewName);
  });
  document.getElementById('viewNoProject')?.classList.toggle('active', viewName === 'no-project');
  const isList = viewName.startsWith('list:');
  document.getElementById('viewList')?.classList.toggle('active', isList);
  if (isList && !opts.chromeOnly) glOpen(viewName.slice(5));

  el.viewTasks.classList.toggle('active', viewName === 'tasks');
  el.viewConversations.classList.toggle('active', viewName === 'conversations');
  document.getElementById('viewProjectMemory')?.classList.toggle('active', viewName === 'project-memory');
  document.getElementById('viewConfigCenter')?.classList.toggle('active', viewName === 'config-center');
  document.getElementById('viewInsights')?.classList.toggle('active', viewName === 'insights');
  el.viewSettings.classList.toggle('active', viewName === 'settings' || viewName.endsWith('-settings'));
  if (el.viewSettings.classList.contains('active')) applySettingsScope(viewName, opts);

  if (!opts.chromeOnly) {
    if (viewName === 'tasks') {
      renderTasksTable();
    } else if (viewName === 'project-memory') {
      openMemoryWorkspace();
    } else if (viewName === 'config-center') {
      ccOpen();
    } else if (viewName === 'insights') {
      if (typeof insightOpen === 'function') void insightOpen();
    } else if (viewName === 'conversations') {
      void loadCommChats();
      loadAllConversations();
      renderTaskDetailSidebar();
    }
  }
  persistUIState();
}

function settingsTabVisible(btn, scope) {
  if (!btn || btn.dataset.settingsScope !== scope || btn.hidden) return false;
  if (btn.classList.contains('admin-only') && !document.body.classList.contains('is-admin')) return false;
  return true;
}

function findSettingsTabBtn(scope, tabName) {
  const buttons = Array.from(document.querySelectorAll('#settingsTabs .settings-tab-btn'));
  if (tabName) {
    const match = buttons.find(btn => btn.dataset.tab === tabName && settingsTabVisible(btn, scope));
    if (match) return match;
  }
  return buttons.find(btn => settingsTabVisible(btn, scope)) || null;
}

function activateSettingsTabChrome(tabBtn) {
  if (!tabBtn) return;
  document.querySelectorAll('#settingsTabs .settings-tab-btn').forEach(t => t.classList.remove('active'));
  document.querySelectorAll('#settingsPanesCard .pane').forEach(p => p.classList.remove('active'));
  tabBtn.classList.add('active');
  const tabName = tabBtn.dataset.tab || '';
  const targetPane = document.getElementById('settingsPane' + tabName.charAt(0).toUpperCase() + tabName.slice(1));
  if (targetPane) targetPane.classList.add('active');
  el.btnSaveAllSettings.hidden = !(tabName === 'system' || (tabName === 'projectCfg' && pc.sub === 'dev'));
  if (tabName === 'projectCfg') {
    pcBind();
    pcRenderProjects();
    document.querySelectorAll('.pc-subtab').forEach(b => b.classList.toggle('active', b.dataset.pcTab === pc.sub));
    const panes = { dev: 'pcSubDev', prompts: 'pcSubPrompts', skills: 'pcSubSkills', workspace: 'pcSubWorkspace', comm: 'pcSubComm' };
    Object.entries(panes).forEach(([k, id]) => document.getElementById(id)?.classList.toggle('active', k === pc.sub));
  }
}

function applySettingsScope(viewName, opts = {}) {
  const scope = viewName === 'project-settings' ? 'project' : viewName === 'system-settings' ? 'system' : 'personal';
  const labels = {
    personal: ['个人中心', '飞书个人授权、各项目开发机与 Git、我的提示词和 Skill、已归档会话'],
    project: ['项目管理', '维护项目基本信息、成员、菜单与默认工作区'],
    system: ['系统配置', '飞书企业应用、全局 AI 和工作台账号'],
  };
  const [title, description] = labels[scope];
  document.getElementById('settingsTitle').textContent = title;
  document.getElementById('settingsDescription').textContent = description;
  el.viewSettings.querySelectorAll('[data-settings-scope]').forEach(node => {
    node.hidden = node.dataset.settingsScope !== scope;
  });
  // 项目管理是独立的左右布局，不用个人中心 / 系统配置的页签与「保存配置并应用」
  const isProject = scope === 'project';
  const tabs = document.getElementById('settingsTabs');
  const card = document.getElementById('settingsPanesCard');
  if (tabs) tabs.hidden = isProject;
  if (card) card.hidden = isProject;
  if (isProject) {
    el.btnSaveAllSettings.hidden = true;
    if (opts.chromeOnly) {
      const projects = typeof pmProjects === 'function' ? pmProjects() : [];
      const list = document.getElementById('projMgmtList');
      if (list && projects.length) {
        if (!PM.creating && !projects.some(p => p.id === PM.selectedId)) {
          PM.selectedId = (projects.find(p => p.id === state.currentProject?.id) || projects[0])?.id || '';
        }
        list.innerHTML = projects.map(p => `
          <button type="button" class="proj-mgmt-item${!PM.creating && p.id === PM.selectedId ? ' active' : ''}" data-pm-id="${escapeHTML(p.id)}" role="option" aria-selected="${!PM.creating && p.id === PM.selectedId}">
            <span class="proj-mgmt-item-name">${escapeHTML(p.name)}</span>
            ${p.id === state.currentProject?.id ? '<span class="proj-mgmt-item-tag">当前</span>' : ''}
          </button>`).join('');
      }
      const tab = UI_PROJ_TABS.has(PM.tab) ? PM.tab : 'basic';
      PM.tab = tab;
      document.querySelectorAll('#projMgmtTabs .proj-tab-btn').forEach(b => b.classList.toggle('active', b.dataset.ptab === tab));
      document.querySelectorAll('#projMgmt .ppane').forEach(pane => pane.classList.toggle('active', pane.dataset.ptab === tab));
      return;
    }
    renderProjectMgmt();
    return;
  }
  const preferred = findSettingsTabBtn(scope, state.uiSettingsTab || '');
  if (opts.chromeOnly) {
    activateSettingsTabChrome(preferred);
    return;
  }
  // pc.projectId / pc.sub 已在 applyUISnapshot 恢复；点 projectCfg 时 pcOpen 会沿用。
  preferred?.click();
}

function openPersonalCenter(tab = 'projectCfg') {
  state.uiSettingsTab = UI_SETTINGS_TABS.has(tab) ? tab : 'projectCfg';
  switchView('settings');
  document.querySelector('.settings-tab-btn[data-tab="' + tab + '"]')?.click();
}

// 加载后台配置
async function loadConfig() {
  try {
    const { json } = await apiFetch('/api/config');
    if (json.code === 0 && json.data) {
      state.config = json.data;
      updateSidebarProfile(json.data);
    }
  } catch (err) {
    console.error('加载后台配置异常:', err);
  }
}

function updateSidebarProfile(cfg) {
  if (cfg && cfg.developer) {
    const host = cfg.developer.server?.host || '未配置';
    const branch = cfg.developer.git?.branch || '未配置';
    el.sbHostText.textContent = host;
    el.sbBranchText.textContent = branch;
    const source = cfg.dev_environment_source;
    const status = {personal: '个人配置', public: '项目公共配置', mixed: '个人配置＋项目公共补充'}[source] || '未配置';
    el.chatDevHost.textContent = '开发环境：' + status;
    el.chatDevHost.closest('button').title = '查看或配置个人开发机与 Git。个人项目配置优先，未填写的开发机或仓库使用项目公共配置。当前：' + status;
  }
  const name = state.sessionUser?.name || state.userAuth?.name || cfg?.developer?.developer_name || cfg?.feishu?.my_user_name || '未设置';
  if (el.sbUserName) el.sbUserName.textContent = name;
  const identity = state.sessionUser?.open_id || state.userAuth?.open_id || state.sessionUser?.name || state.userAuth?.name;
  const myAvatar = state.sessionUser?.avatar_url || state.userAuth?.avatar_url || getUserAvatar(identity);
  if (el.sbUserAvatar) {
    el.sbUserAvatar.innerHTML = avatarImgHTML(myAvatar, name, 'sidebar-avatar-img', 'sb-user-avatar');
  }
  if (window.ibpcMobile) window.ibpcMobile.syncSession();
}

// 动态拉取飞书多维表格字段列定义
async function loadBitableFields() {
  try {
    const { json } = await apiFetch('/api/bitable/fields');
    if (json.code === 0 && Array.isArray(json.data)) {
      state.bitableFields = json.data;
    }
  } catch (err) {
    console.error('加载多维表格列结构异常:', err);
  }
}

function taskTableEditing() {
  const ae = document.activeElement;
  return !!(ae && ae.classList && (ae.classList.contains('status-pill-select') || ae.classList.contains('cell-edit-input')));
}

function hydrateTasksFromCache() {
  const openId = state.sessionUser?.open_id || '';
  if (!openId) return;
  let data;
  try {
    data = JSON.parse(localStorage.getItem(TASK_CACHE_KEY) || '');
  } catch (e) {
    return;
  }
  if (!data || data.openId !== openId || (data.projectId || 'default') !== (state.currentProject?.id || 'default') || !Array.isArray(data.tasks) || data.tasks.length === 0) return;
  state.tasks = data.tasks;
  if (data.at) state.lastSyncTime = new Date(data.at);
  renderTasksTable();
}

function writeTaskCache() {
  const openId = state.sessionUser?.open_id || '';
  if (!openId || !Array.isArray(state.tasks)) return;
  try {
    localStorage.setItem(TASK_CACHE_KEY, JSON.stringify({
      openId,
      projectId: state.currentProject?.id || 'default',
      at: Date.now(),
      tasks: state.tasks,
    }));
  } catch (e) {
    // 配额满或隐私模式：不影响本次显示
  }
}

function showTaskSyncingPlaceholder() {
  el.tableCountText.textContent = '正在从飞书同步开发清单…';
  if (el.lastSyncTimeText) el.lastSyncTimeText.textContent = '正在后台同步飞书…';
  el.tasksTableBody.innerHTML = `<tr class="table-empty-row"><td colspan="${cols.length + 3}"><div class="empty-state">${SPINNER}<div class="empty-title">正在同步飞书多维表格</div><div class="empty-desc">本地还没有开发清单缓存，同步完成后会自动显示</div></div></td></tr>`;
}

// 后台同步还没结束时，隔一会儿再读一次本地缓存（接口本身不再等飞书）。
function scheduleTaskResync() {
  if (taskResyncTimer || taskResyncTries >= TASK_RESYNC_MAX) return;
  taskResyncTimer = setTimeout(() => {
    taskResyncTimer = null;
    taskResyncTries += 1;
    loadTasks({ fromResync: true });
  }, 2000);
}

function refreshTaskDecorations() {
  Promise.allSettled([loadBitableFields()]).then(() => {
    if (state.currentView === 'tasks' && !taskTableEditing()) renderTasksTable();
  });
}

// 加载任务数据。服务端先回本地缓存；syncing 时飞书在后台刷新，随后再拉一次。
// 开发清单条目（通用清单 dev 的本地缓存）转成会话侧栏使用的条目对象：id=record_id，编号=「清单名 #位置」
function devItemsFromListData(data) {
  const def = (state.lists || []).find(l => l.id === DEV_LIST_ID) || { id: DEV_LIST_ID, name: '开发清单' };
  const fields = Array.isArray(data?.fields) ? data.fields : [];
  const tf = (def.title_field && fields.some(f => f.name === def.title_field)) ? def.title_field
    : (fields.find(f => f.type === 1) || fields.find(f => f.ui_type === 'Text') || fields.find(f => f.primary) || fields[0] || {}).name || '';
  return (data?.records || []).map((r, i) => {
    const f = r.fields || {};
    return {
      id: r.record_id, bitable_record_id: r.record_id, code: `${def.name} #${i + 1}`, code_hidden: false, seq_no: i + 1,
      title: f[tf] || `${def.name} #${i + 1}`, assignee: def.assignee_field ? (f[def.assignee_field] || '') : '',
      fields: f, links: r.links || {}, images: r.images || {},
    };
  });
}

async function loadTasks(opts = {}) {
  try {
    const { json: raw } = await apiFetch('/api/lists/' + DEV_LIST_ID + '/data');
    if (raw.code !== 0 || !raw.data) throw new Error(raw.msg || '返回数据格式异常');
    SRC_DETAIL.data[DEV_LIST_ID] = raw.data;
    const json = { code: 0, data: devItemsFromListData(raw.data), syncing: !!raw.data.syncing };
    const syncing = !!json.syncing;
    state.tasksSyncing = syncing;
    // 同步进行中且服务端还是空的：保留已画出的本地缓存，避免刷新时先闪成空白
    const keepPainted = syncing && json.data.length === 0 && state.tasks.length > 0;
    if (!keepPainted) {
      state.tasks = json.data;
      state.lastSyncTime = new Date();
      // 正在恢复某条会话时，不要拿清单第一项盖掉上次的开发项；清单还是空的且飞书在同步时，也先留着这个 ID。
      const restoringConv = state.pendingConvRestore && !!state.selectedConvId;
      if (!state.taskListReady && !state.selectedTaskId && state.tasks.length > 0 && !restoringConv) {
        state.selectedTaskId = state.tasks[0].id;
        state.selectedTask = state.tasks[0];
      } else if (state.selectedTaskId) {
        state.selectedTask = state.tasks.find(t => t.id === state.selectedTaskId) || null;
        const holdEmptySync = state.pendingConvRestore && state.tasksSyncing && state.tasks.length === 0;
        if (!state.selectedTask && !holdEmptySync) {
          state.selectedTaskId = '';
          if (state.pendingConvRestore && state.convFilter === 'current') setConvFilter('all');
        }
      }
      state.taskListReady = true;
      if (state.tasks.length > 0) writeTaskCache();
      else {
        try { localStorage.removeItem(TASK_CACHE_KEY); } catch (e) { /* 忽略 */ }
      }
    }
    updateTaskCountBadges();
    if (!el.dispatchModal || el.dispatchModal.style.display === 'none') {
      populateConvTaskDropdown();
    }
    if (syncing) {
      scheduleTaskResync();
    } else if (opts.fromResync) {
      taskResyncTries = 0;
      refreshTaskDecorations();
    }
  } catch (err) {
    console.error('获取开发清单失败:', err);
    if (opts.fromResync && state.tasksSyncing && taskResyncTries < TASK_RESYNC_MAX) {
      scheduleTaskResync();
      return;
    }
    if (state.tasks.length > 0) return;
    el.tableCountText.textContent = '加载失败，请检查服务状态';
    el.tasksTableBody.innerHTML = `<tr class="table-empty-row"><td colspan="8"><div class="empty-state">${ICONS.inbox}<div class="empty-title">开发清单加载失败</div><div class="empty-desc">请检查工作台服务状态后点击「刷新多维表格」重试</div></div></td></tr>`;
  }
}

// 手动刷新多维表格 (调用服务端强刷新)
async function refreshBitableData() {
  el.btnRefreshBitable.disabled = true;
  el.btnRefreshBitable.classList.add('is-loading');
  el.btnRefreshBitable.innerHTML = `${SPINNER}<span>正在同步...</span>`;

  try {
    const { json } = await apiFetch('/api/tasks-sync?force=true', { method: 'POST', timeout: 180000 });
    if (json.code === 0) {
      if (json.data?.skipped) {
        showToast(json.msg, 'info');
        return;
      }
      if (json.data?.fields) {
        state.bitableFields = json.data.fields;
      }
      await loadTasks();
      await loadStatusOptions();
      if (state.currentView === 'tasks' && !taskTableEditing()) renderTasksTable();
      showToast(`飞书多维表格刷新成功！已加载 ${json.data?.synced_count || state.tasks.length} 项开发项及最新字段。`, 'success');
    } else {
      if (json.msg && json.msg.includes('99991672')) {
        showToast('【飞书多维表格权限待开通】\n当前应用尚未开通多维表格读取权限。\n\n请在飞书开放平台为该应用申请并开通 [bitable:app:readonly] 权限，并确保将机器人添加为多维表格协作者。\n直达开通链接已在交接手册与文档中提供。', 'error', 8000);
      } else {
        showToast('同步失败: ' + json.msg, 'error');
      }
    }
  } catch (err) {
    showToast('请求异常: ' + err.message, 'error');
  } finally {
    el.btnRefreshBitable.disabled = false;
    el.btnRefreshBitable.classList.remove('is-loading');
    el.btnRefreshBitable.innerHTML = `${ICONS.refresh}<span>刷新多维表格</span>`;
  }
}

// 渲染多维表格任务数据列表 (动态表头与单元格)
function taskMatchesFilters(t) {
    if (state.filterScope === 'mine') {
      const myName = getFilterName().toLowerCase();
      const myId = (state.sessionUser?.open_id || '').toLowerCase();
      if (!myName && !myId) return true; // 未配置本人身份时不做过滤
      const assignee = (t.assignee || '').toLowerCase();
      const assigneeId = (t.assignee_id || '').toLowerCase();
      
      let matched = (myName && assignee.includes(myName)) || (myId && assigneeId.includes(myId));
      if (!matched) {
        return false;
      }
    }

    if (state.filterStatus !== 'all' && taskStatusCategory(t) !== state.filterStatus) {
      return false;
    }

    if (state.searchQuery) {
      const q = state.searchQuery;
      const matchCode = taskNo(t).toLowerCase().includes(q) || (t.code || '').toLowerCase().includes(q);
      const matchAnyField = t.fields && Object.values(t.fields).some(v => formatFieldValue(v).toLowerCase().includes(q));
      const matchTitle = (t.title || '').toLowerCase().includes(q);
      const matchModule = (t.module || '').toLowerCase().includes(q);
      const matchAssignee = (t.assignee || '').toLowerCase().includes(q);
      if (!matchCode && !matchTitle && !matchModule && !matchAssignee && !matchAnyField) {
        return false;
      }
    }

    return true;
}

// ---------- 开发清单分组（按所选字段分组，组内按多维表格「排序」） ----------
// 分组字段与收起状态按浏览器保存；默认按「功能菜单」分组。有搜索或状态筛选时忽略收起，保证命中项可见。
const PARENT_FIELD_DEFAULT = '父记录 6'; // 个人配置里「父子项关联字段」的默认值

function taskStartTime(t) { return t.start_date || formatFieldValue(t.fields?.['开发开始时间'] || t.fields?.['开始时间'] || t.fields?.['开始日期'] || t.fields?.['FS开始时间']); }

// ---------- 按父子项分组：父子关系取个人配置里的「父子项关联字段」（默认「父记录 6」），按 record_id 对应 ----------
function parentFieldName() {
  return String(state.config?.developer?.parent_field || '').trim() || PARENT_FIELD_DEFAULT;
}
function linkRecordIds(v) {
  const out = [];
  const walk = (x) => {
    if (!x) return;
    if (typeof x === 'string') { if (/^rec[A-Za-z0-9]+$/.test(x)) out.push(x); return; }
    if (Array.isArray(x)) { x.forEach(walk); return; }
    if (typeof x === 'object') {
      ['record_ids', 'link_record_ids'].forEach(k => walk(x[k]));
      ['record_id', 'id'].forEach(k => { if (typeof x[k] === 'string') walk(x[k]); });
    }
  };
  walk(v);
  return out;
}
// 缓存：任务数组、字段名不变就不重算
function parentIndex() {
  const field = parentFieldName();
  const c = state._parentIdx;
  if (c && c.tasks === state.tasks && c.field === field && c.len === (state.tasks || []).length) return c;
  const byRecord = new Map();
  (state.tasks || []).forEach(t => { if (t.bitable_record_id) byRecord.set(t.bitable_record_id, t); });
  const parentOf = new Map();   // 任务 id → 父任务（父记录已不在清单里按没有父项处理，指向自己也忽略）
  const hasChildren = new Set(); // 有子项的任务 id
  (state.tasks || []).forEach(t => {
    const pid = linkRecordIds(t.fields ? t.fields[field] : undefined)[0];
    const p = pid ? byRecord.get(pid) : null;
    if (!p || p.id === t.id) return;
    // 父子成环（A 的父项是 B、B 的父项又是 A）时忽略这一条，避免整条链不显示
    for (let cur = p, n = 0; cur && n < 100; cur = parentOf.get(cur.id), n++) { if (cur.id === t.id) return; }
    parentOf.set(t.id, p); hasChildren.add(p.id);
  });
  state._parentIdx = { tasks: state.tasks, field, len: (state.tasks || []).length, parentOf, hasChildren, byId: new Map((state.tasks || []).map(t => [t.id, t])) };
  return state._parentIdx;
}
// 编号显示：动态序号模式（code_hidden）显示 #表内位置，否则显示开发编号
function taskNo(t) {
  if (!t) return '';
  return t.code_hidden ? (t.seq_no ? '#' + t.seq_no : '') : (t.code || '');
}
// 写进话题标题/提示词的开发项称呼：动态序号会变，改用开发项名称
function taskRef(t) {
  if (!t) return '';
  return t.code_hidden ? (t.title || '') : (t.code || '');
}
function taskSeqNum(t) {
  if (t.code_hidden) return t.seq_no > 0 ? t.seq_no : Number.MAX_SAFE_INTEGER;
  const m = String(t.code || '').match(/(\d+)\s*$/);
  return m ? Number(m[1]) : Number.MAX_SAFE_INTEGER;
}
// 显示顺序：多维表格「排序」（全员共用，管理员可拖动调整）优先，未设置的排在后面再按编号
function compareTaskSeq(a, b) {
  const sa = Number(a.sort_order) || 0, sb = Number(b.sort_order) || 0;
  if ((sa > 0) !== (sb > 0)) return sa > 0 ? -1 : 1;
  if (sa !== sb) return sa - sb;
  const d = taskSeqNum(a) - taskSeqNum(b);
  if (d !== 0) return d;
  return String(a.id).localeCompare(String(b.id));
}
// ---------- 表头点击排序（只在本人浏览器生效，不回写多维表格） ----------
// 点列头循环：升序 → 降序 → 恢复默认顺序（多维表格自身顺序）；空值始终排在最后。
const LIST_SORT_KEY = 'ibpc.devlist.sort';
function listSortState() {
  if (state.listSort === undefined) {
    try { state.listSort = JSON.parse(localStorage.getItem(LIST_SORT_KEY) || 'null'); } catch (e) { state.listSort = null; }
  }
  const ls = state.listSort;
  // 列已不存在（表结构变了）时自动失效
  if (ls && ls.name !== '__seq' && !(state.bitableFields || []).some(f => f.field_name === ls.name)) return null;
  return ls;
}
function cycleListSort(name) {
  const cur = listSortState();
  let next = { name, dir: 'asc' };
  if (cur && cur.name === name) next = cur.dir === 'asc' ? { name, dir: 'desc' } : null;
  state.listSort = next;
  try { if (next) localStorage.setItem(LIST_SORT_KEY, JSON.stringify(next)); else localStorage.removeItem(LIST_SORT_KEY); } catch (e) { /* 忽略 */ }
  renderTasksTable();
}
function sortValueOf(t, f) {
  const v = t.fields ? t.fields[f.field_name] : undefined;
  if (v === null || v === undefined || v === '') return null;
  const text = formatFieldValue(v);
  if (text === '-' || text === '') return null;
  const kind = fieldKind(f);
  if (kind === 'number') { const n = Number(v); return Number.isFinite(n) ? n : null; }
  if (kind === 'date') { return typeof v === 'number' ? v : (Date.parse(text) || null); }
  if (kind === 'check') return v === true ? 1 : 0;
  if (kind === 'select' || kind === 'multi') {
    const i = (f.options || []).indexOf(text.split(',')[0].trim());
    if (i >= 0) return i; // 单选/多选按选项在多维表格里的先后顺序
  }
  const asNum = Number(String(text).replace(/%$/, ''));
  if (text !== '' && Number.isFinite(asNum) && /^-?[\d.]+%?$/.test(text)) return asNum;
  return text;
}
function taskComparator() {
  const ls = listSortState();
  if (!ls) return compareTaskSeq;
  const f = ls.name === '__seq' ? null : (state.bitableFields || []).find(x => x.field_name === ls.name);
  const sign = ls.dir === 'desc' ? -1 : 1;
  return (a, b) => {
    let va, vb;
    if (!f) { va = taskSeqNum(a); vb = taskSeqNum(b); } else { va = sortValueOf(a, f); vb = sortValueOf(b, f); }
    const ea = va === null, eb = vb === null;
    if (ea !== eb) return ea ? 1 : -1; // 空值始终在最后，与升降序无关
    if (!ea) {
      let c;
      if (typeof va === 'number' && typeof vb === 'number') c = va - vb;
      else c = String(va).localeCompare(String(vb), 'zh-CN');
      if (c !== 0) return c * sign;
    }
    return compareTaskSeq(a, b);
  };
}
function sortThAttrs(name) {
  const ls = listSortState();
  const on = ls && ls.name === name;
  const arrow = on ? (ls.dir === 'asc' ? ' ▲' : ' ▼') : '';
  return { cls: 'th-sortable' + (on ? ' is-sorted' : ''), arrow, title: on ? (ls.dir === 'asc' ? '升序（再点一次降序）' : '降序（再点一次恢复默认顺序）') : '点击排序' };
}

function listFilterActive() {
  return !!state.searchQuery || state.filterStatus !== 'all';
}

// ---------- 父子层级展示（开发清单固定按父子关系展开，同级按多维表格「排序」） ----------
// 展开状态按浏览器保存（记的是「收起」的父项，默认全部展开）；有搜索或状态筛选时全部展开，命中项的上级一并显示。
const TREE_COLLAPSE_KEY = 'ibpc.devlist.treeCollapsed';
function treeCollapsedSet() {
  if (!state.treeCollapsed) {
    try {
      const a = JSON.parse(localStorage.getItem(TREE_COLLAPSE_KEY) || '[]');
      state.treeCollapsed = new Set(Array.isArray(a) ? a : []);
    } catch (e) { state.treeCollapsed = new Set(); }
  }
  return state.treeCollapsed;
}
function saveTreeCollapsed() {
  try { localStorage.setItem(TREE_COLLAPSE_KEY, JSON.stringify([...treeCollapsedSet()])); } catch (e) { /* 忽略 */ }
}

// 返回 {rows:[{task,depth,parentKey,hasKids,open,context}], matchedCount, siblings:Map(父项 id|'' → 可见兄弟), parentIds}
function buildTaskTree() {
  const idx = parentIndex();
  const all = (state.tasks || []).slice().sort(taskComparator());
  const children = new Map();
  const roots = [];
  all.forEach(t => {
    const p = idx.parentOf.get(t.id);
    if (!p) { roots.push(t); return; }
    if (!children.has(p.id)) children.set(p.id, []);
    children.get(p.id).push(t);
  });
  const matched = new Set(all.filter(taskMatchesFilters).map(t => t.id));
  const visible = new Set(matched);
  matched.forEach(id => {
    for (let p = idx.parentOf.get(id), n = 0; p && n < 100; p = idx.parentOf.get(p.id), n++) visible.add(p.id);
  });
  const filtering = listFilterActive();
  const collapsed = treeCollapsedSet();
  const rows = [];
  const siblings = new Map();
  const walk = (t, depth, parentKey) => {
    if (!visible.has(t.id)) return;
    const kids = children.get(t.id) || [];
    const open = filtering || !collapsed.has(t.id);
    rows.push({ task: t, depth, parentKey, hasKids: kids.length > 0, open, context: !matched.has(t.id) });
    if (!siblings.has(parentKey)) siblings.set(parentKey, []);
    siblings.get(parentKey).push(t);
    if (open) kids.forEach(k => walk(k, depth + 1, t.id));
  };
  roots.forEach(t => walk(t, 0, ''));
  // 收起的父项下的兄弟也要进入 siblings（拖动时只会拖到可见行，这里补齐保证一次提交的是完整兄弟序）
  children.forEach((kids, pid) => {
    if (siblings.has(pid)) return;
    const vis = kids.filter(k => visible.has(k.id));
    if (vis.length) siblings.set(pid, vis);
  });
  return { rows, matchedCount: matched.size, siblings, parentIds: [...children.keys()] };
}

function toggleTreeNode(id) {
  const set = treeCollapsedSet();
  if (set.has(id)) set.delete(id); else set.add(id);
  saveTreeCollapsed();
  renderTasksTable();
}
function toggleTreeAll(mode) {
  const set = treeCollapsedSet();
  set.clear();
  if (mode === 'collapse') (state.lastTree?.parentIds || []).forEach(id => set.add(id));
  saveTreeCollapsed();
  renderTasksTable();
}
function syncTreeToggleAllButton(tree) {
  const btn = document.getElementById('treeToggleAllBtn');
  if (!btn) return;
  btn.hidden = tree.parentIds.length === 0;
  const anyCollapsed = tree.parentIds.some(id => treeCollapsedSet().has(id));
  btn.textContent = anyCollapsed ? '全部展开' : '全部收起';
  btn.dataset.treeAll = anyCollapsed ? 'expand' : 'collapse';
  btn.disabled = listFilterActive();
  btn.title = listFilterActive() ? '搜索或筛选时自动展开全部' : '';
}

// 同一父项下当前可见的兄弟（拖动排序用）
function groupVisibleTasks(parentKey) {
  return state.lastTree?.siblings.get(parentKey) || [];
}
function clearDropMarks() {
  document.querySelectorAll('.task-row.drop-before, .task-row.drop-after, .task-row.is-dragging')
    .forEach(r => r.classList.remove('drop-before', 'drop-after', 'is-dragging'));
}


// ---------- 拖动调整顺序（全员共用一份，仅管理员；回写多维表格「排序」） ----------
// 只在同一父项下的兄弟之间拖；服务端只在这些兄弟现有的排序值之间互换，搜索/筛选时拖动也不会打乱未显示的行
function canReorderTasks() {
  if (state.sessionUser?.role !== 'admin') return false;
  if (!fieldMappingCfg().sort) return false; // 没有排序字段：不能拖动，改用表头点击排序
  return !window.matchMedia('(max-width: 820px)').matches;
}

function initTaskReorder() {
  const body = el.tasksTableBody;
  if (!body || body.dataset.reorderBound) return;
  body.dataset.reorderBound = '1';
  body.addEventListener('dragstart', (e) => {
    const h = e.target.closest?.('[data-drag-task]');
    if (!h) return;
    const tr = h.closest('tr.task-row');
    state.dragTask = { id: tr.dataset.taskId, group: tr.dataset.groupKey || '' };
    tr.classList.add('is-dragging');
    e.dataTransfer.effectAllowed = 'move';
    try { e.dataTransfer.setData('text/plain', state.dragTask.id); e.dataTransfer.setDragImage(tr, 20, 20); } catch (err) { /* 忽略 */ }
  });
  body.addEventListener('dragover', (e) => {
    const d = state.dragTask;
    const tr = e.target.closest?.('tr.task-row');
    if (!d || !tr) return;
    document.querySelectorAll('.task-row.drop-before, .task-row.drop-after').forEach(r => r.classList.remove('drop-before', 'drop-after'));
    if ((tr.dataset.groupKey || '') !== d.group || tr.dataset.taskId === d.id) return; // 只能在同一父项下的兄弟之间调整
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    const rect = tr.getBoundingClientRect();
    tr.classList.add(e.clientY < rect.top + rect.height / 2 ? 'drop-before' : 'drop-after');
  });
  body.addEventListener('drop', async (e) => {
    const d = state.dragTask;
    const tr = e.target.closest?.('tr.task-row');
    if (!d || !tr || (tr.dataset.groupKey || '') !== d.group || tr.dataset.taskId === d.id) return;
    e.preventDefault();
    const before = tr.classList.contains('drop-before');
    clearDropMarks();
    state.dragTask = null;
    const ids = groupVisibleTasks(d.group).map(t => t.id).filter(id => id !== d.id);
    let at = ids.indexOf(tr.dataset.taskId);
    if (at < 0) return;
    if (!before) at += 1;
    ids.splice(at, 0, d.id);
    await saveTaskOrder(ids);
  });
  body.addEventListener('dragend', () => { clearDropMarks(); state.dragTask = null; });
}

async function saveTaskOrder(ids) {
  // 先在页面上生效（这组任务现有排序值按新顺序重新分配），失败再按服务端数据恢复
  const prev = new Map(state.tasks.map(t => [t.id, t.sort_order]));
  const byId = new Map(state.tasks.map(t => [t.id, t]));
  const slots = ids.map(id => Number(byId.get(id)?.sort_order) || 0).sort((a, b) => a - b);
  // 与服务端同一套补齐规则：缺失(0)排到整表末尾之后，重复的往后顺延一点，保证一定能立即在页面上生效
  let maxSort = state.tasks.reduce((m, t) => Math.max(m, Number(t.sort_order) || 0), 0);
  for (let i = 0; i < slots.length; i++) {
    if (!(slots[i] > 0)) { maxSort = (Math.floor(maxSort / 10) + 1) * 10; slots[i] = maxSort; }
  }
  slots.sort((a, b) => a - b);
  for (let i = 1; i < slots.length; i++) if (slots[i] <= slots[i - 1]) slots[i] = slots[i - 1] + 0.001;
  ids.forEach((id, i) => { const t = byId.get(id); if (t) t.sort_order = slots[i]; });
  renderTasksTable();
  try {
    const { json } = await apiFetch('/api/tasks-reorder', {
      method: 'POST',
      timeout: 30000,
      body: JSON.stringify({ task_ids: ids }),
    });
    if (json.code === 0) {
      showToast('顺序已调整', 'success'); // 多维表格由服务端后台回写，页面已是新顺序，无需再拉取
      return;
    }
    showToast('调整顺序失败: ' + (json.msg || '未知错误'), 'error');
  } catch (err) {
    showToast('调整顺序失败: ' + err.message, 'error');
  }
  state.tasks.forEach(t => { if (prev.has(t.id)) t.sort_order = prev.get(t.id); });
  renderTasksTable();
  loadTasks();
}

// ---------- 开发清单列配置（多维表格字段 → 列表列；全员共用一份，管理员在「设置 → 列显示」维护） ----------
function fieldMappingCfg() { return state.config?.bitable?.field_mapping || {}; }

function fieldKind(f) {
  const t = Number(f?.type) || 0;
  const u = f?.ui_type || '';
  if (t === 3 || u === 'SingleSelect') return 'select';
  if (t === 4 || u === 'MultiSelect') return 'multi';
  if (t === 11 || u === 'User') return 'user';
  if (t === 7 || u === 'Checkbox') return 'check';
  if (t === 5 || u === 'DateTime') return 'date';
  if (t === 15 || u === 'Url') return 'url';
  if (t === 17 || u === 'Attachment') return 'attach';
  if (t === 2 || u === 'Number') return 'number';
  return 'text';
}

// 可选的列：多维表格的全部字段，除去固定的「编号」（对应编号映射字段）
function mapCols(v) { return String(v || '').split(/[,，、;；]/).map(x => x.trim()).filter(Boolean); }
function listColumnCandidates() {
  const codeField = fieldMappingCfg().code || ''; // 未配置编号字段 = 动态序号，所有字段都可选
  return (state.bitableFields || []).filter(f => f && f.field_name && f.field_name !== codeField);
}

// 没配置过时的默认列：描述、开始、结束、状态、责任人（多维表格里有才显示）
function defaultListColumnNames() {
  const fm = fieldMappingCfg();
  const names = new Set(listColumnCandidates().map(f => f.field_name));
  // 默认列完全由字段映射决定：标题、截止日期、状态、负责人（映射的列在表里有才显示）
  const want = [...mapCols(fm.title).slice(0, 1), ...mapCols(fm.deadline), ...mapCols(fm.status).slice(0, 1), ...mapCols(fm.assignee)];
  return want.filter((n, i) => n && names.has(n) && want.indexOf(n) === i);
}

function activeListColumns() {
  const cands = listColumnCandidates();
  const byName = new Map(cands.map(f => [f.field_name, f]));
  const saved = state.listColumns;
  const names = (saved && saved.configured) ? (saved.columns || []) : defaultListColumnNames();
  const out = [];
  names.forEach(n => {
    const f = byName.get(n);
    if (f) out.push(f); // 多维表格里已没有的字段自动跳过
  });
  if (!out.length && saved && saved.configured) { // 换了表、已存的列一个都不在了：退回默认列，避免整张表没有列
    return defaultListColumnNames().map(n => byName.get(n)).filter(Boolean);
  }
  return out;
}

function thClassForColumn(f) {
  const fm = fieldMappingCfg();
  if (mapCols(fm.title)[0] === f.field_name) return 'th-desc';
  if (f.field_name === statusFieldName()) return 'th-status';
  if (mapCols(fm.assignee).includes(f.field_name) || fieldKind(f) === 'user') return 'th-assignee';
  return 'th-dyn';
}

async function loadListColumns() {
  try {
    const { json } = await apiFetch('/api/list-columns');
    if (json.code === 0 && json.data) state.listColumns = json.data;
  } catch (err) {
    console.error('加载列配置异常:', err);
  }
}

function assigneePillsHTML(task, rawNames) {
  const assignees = String(rawNames || '').split(',').map(s => s.trim()).filter(s => s && s !== '-');
  if (!assignees.length) return '<span class="unassigned-text">未分配</span>';
  return assignees.map(name => {
    let avatarUrl = '';
    if (Array.isArray(task.assignee_users)) {
      const match = task.assignee_users.find(u => u.name === name);
      if (match && match.avatar_url) avatarUrl = match.avatar_url;
    }
    if (!avatarUrl) avatarUrl = getUserAvatar(name);
    return `
      <span class="assignee-pill" title="${escapeHTML(name)}">
        ${avatarImgHTML(avatarUrl, name, 'assignee-avatar-img', 'assignee-avatar')}
        <span class="assignee-name">${escapeHTML(name)}</span>
      </span>
    `;
  }).join('');
}

function listCellBaseHTML(task, f) {
  const fm = fieldMappingCfg();
  const name = f.field_name;
  const label = `data-label="${escapeHTML(name)}"`;
  if (mapCols(fm.title)[0] === name) {
    const title = task.title || '未命名开发项';
    const moduleTag = task.module && task.module !== '默认模块'
      ? `<span class="badge-phase" title="${escapeHTML(task.module)}">${escapeHTML(task.module)}</span>` : '';
    // 主标题一行；备注/说明进 tooltip
    const tipParts = [title];
    if (task.description && task.description !== title) tipParts.push(task.description);
    return `<td class="td-desc cell-title-wrap" ${label}>
      <div class="cell-title" data-open-task="${escapeHTML(task.id)}" title="${escapeHTML(tipParts.join('\n'))}">
        <span class="title-text">${escapeHTML(title)}</span>${moduleTag}
      </div></td>`;
  }
  if (name === statusFieldName()) {
    return `<td class="td-status" ${label}>${statusPillSelectHTML(task)}</td>`;
  }
  if (mapCols(fm.assignee).includes(name)) {
    const raw = formatFieldValue(task.fields?.[name]);
    return `<td class="td-assignee" ${label}><div class="assignee-group">${assigneePillsHTML(task, raw)}</div></td>`;
  }
  const v = task.fields?.[name];
  const kind = fieldKind(f);
  const text = formatFieldValue(v);
  let inner;
  if (kind === 'user') {
    inner = `<div class="assignee-group">${assigneePillsHTML(task, text)}</div>`;
  } else if (kind === 'url') {
    const href = linkOf(v);
    inner = href ? linkHTML(href, text) : `<span class="cell-text">${escapeHTML(text)}</span>`;
  } else if (kind === 'attach') {
    const imgs = imagesOf(v);
    inner = imgs.length ? imgThumbsHTML(imgs) : `<span class="cell-text" title="${escapeHTML(text)}">${escapeHTML(text)}</span>`;
  } else if ((kind === 'select' || kind === 'multi') && text !== '-') {
    inner = text.split(',').map(s => s.trim()).filter(Boolean)
      .map(s => `<span class="badge-phase" title="${escapeHTML(s)}">${escapeHTML(s)}</span>`).join(' ');
  } else if (kind === 'check') {
    inner = v === true ? '✓' : '-';
  } else {
    inner = `<span class="cell-text" title="${escapeHTML(text)}">${escapeHTML(text)}</span>`;
  }
  return `<td class="td-dyn${kind === 'date' ? ' date-cell' : ''}${kind === 'attach' ? ' td-media' : ''}" ${label}>${inner}</td>`;
}

function listCellHTML(task, f) { return listCellBaseHTML(task, f); }

// ---------- 列表单元格编辑与同步状态 ----------
function editableColumnSet() { return new Set(state.listColumns?.editable || []); }

function canEditCell(task, f) {
  if (!f || !editableColumnSet().has(f.field_name) || !isEditCapable(f)) return false;
  const u = state.sessionUser;
  if (!u) return false;
  if (u.role === 'admin') return true;
  if (task.assignee_id && task.assignee_id === u.open_id) return true;
  if (Array.isArray(task.assignee_users) && task.assignee_users.some(x => x.open_id && x.open_id === u.open_id)) return true;
  return !!(u.name && String(task.assignee || '').includes(u.name));
}

function hasSyncColumn() { return (state.listColumns?.editable || []).length > 0; }

const SYNC_LABEL = { queued: '等待同步', syncing: '同步中', ok: '同步成功', failed: '同步失败' };
const SYNC_RANK = { failed: 3, syncing: 2, queued: 1, ok: 0 };

function syncIconHTML(taskId) {
  const items = state.cellSync[taskId];
  if (!items || !items.length) return '';
  const worst = items.reduce((a, b) => (SYNC_RANK[b.state] > SYNC_RANK[a] ? b.state : a), 'ok');
  const lines = items.map(it => {
    const t = it.at ? new Date(it.at).toLocaleTimeString() : '';
    return `${it.field}：${SYNC_LABEL[it.state] || it.state}${it.msg ? '（' + it.msg + '）' : ''} ${t}`;
  });
  if (worst === 'failed') lines.push('点击图标重试；修改的值已保留，重试成功前不会被多维表格的旧值覆盖');
  const svg = {
    ok: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"/></svg>',
    failed: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><line x1="12" y1="8" x2="12" y2="13"/><circle cx="12" cy="16.5" r=".6" fill="currentColor"/></svg>',
    busy: '<svg class="sync-spin" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 1 1-3-6.7"/><polyline points="21 3 21 9 15 9"/></svg>',
  }[worst === 'ok' ? 'ok' : worst === 'failed' ? 'failed' : 'busy'];
  return `<button type="button" class="sync-ico sync-${worst}" data-sync-task="${escapeHTML(taskId)}" ${worst === 'failed' ? 'data-sync-retry="1"' : ''} title="${escapeHTML(lines.join('\n'))}" aria-label="${escapeHTML(SYNC_LABEL[worst])}">${svg}</button>`;
}

// 只刷新各行的同步图标，不重画整张表（避免打断正在进行的行内编辑）
function refreshSyncIcons() {
  document.querySelectorAll('#tasksTableBody tr.task-row').forEach(tr => {
    const td = tr.querySelector('td.td-sync');
    if (td) td.innerHTML = syncIconHTML(tr.dataset.taskId);
  });
}

let cellSyncTimer = null;
function cellSyncBusy() {
  return Object.values(state.cellSync).some(list => list.some(it => it.state === 'queued' || it.state === 'syncing'));
}
async function loadCellSync() {
  try {
    const { json } = await apiFetch('/api/cell-sync');
    if (json.code === 0 && json.data) {
      const hadCol = hasSyncColumn();
      state.cellSync = json.data;
      if (hadCol) refreshSyncIcons();
    }
  } catch (err) {
    console.warn('读取同步状态失败:', err);
  }
  ensureCellSyncPoll();
}
function ensureCellSyncPoll() {
  if (cellSyncTimer || !cellSyncBusy()) return;
  cellSyncTimer = setInterval(async () => {
    await loadCellSync();
    if (!cellSyncBusy() && cellSyncTimer) { clearInterval(cellSyncTimer); cellSyncTimer = null; }
  }, 1500);
}

// 该开发项当前用户可编辑的字段（列配置里设为可编辑，且有权限）
function rowEditableFields(task) {
  return (state.bitableFields || []).filter(f => canEditCell(task, f));
}

let editDrawerTaskId = '';
let editDrawerInitial = {};

function cellEditText(task, name) {
  const v = formatFieldValue(task.fields?.[name]);
  return v === '-' ? '' : v;
}

function openEditDrawer(taskId) {
  const task = state.tasks.find(t => t.id === taskId);
  if (!task) return;
  const fields = rowEditableFields(task);
  if (!fields.length) { showToast('没有可编辑的字段，请管理员在「设置 → 列显示」里勾选「可编辑」', 'info'); return; }
  editDrawerTaskId = taskId;
  editDrawerInitial = {};
  document.getElementById('editDrawerTitle').textContent = `编辑 ${taskNo(task)} 开发项`;
  document.getElementById('editDrawerBody').innerHTML = fields.map((f, i) => {
    const name = f.field_name;
    const kind = cellKindOf(f);
    const cur = cellEditText(task, name);
    editDrawerInitial[name] = cur;
    let input;
    if (kind === 'select') {
      const opts = [''].concat(f.options || []);
      if (cur && !opts.includes(cur)) opts.push(cur);
      input = `<select data-edit-name="${escapeHTML(name)}">${opts.map(o => `<option value="${escapeHTML(o)}"${o === cur ? ' selected' : ''}>${o ? escapeHTML(o) : '（清空）'}</option>`).join('')}</select>`;
    } else if (kind === 'text') {
      input = `<textarea data-edit-name="${escapeHTML(name)}" rows="${cur.length > 40 || cur.includes('\n') ? 4 : 2}">${escapeHTML(cur)}</textarea>`;
    } else {
      input = `<input data-edit-name="${escapeHTML(name)}" type="${kind === 'number' ? 'number' : 'date'}" ${kind === 'number' ? 'step="any"' : ''} value="${escapeHTML(cur)}">`;
    }
    return `<div class="form-group"><label>${escapeHTML(name)}<span class="edit-kind">${FIELD_KIND_LABEL[kind] || ''}</span></label>${input}</div>`;
  }).join('');
  document.getElementById('editDrawerMask').style.display = 'block';
  const dr = document.getElementById('editDrawer');
  dr.setAttribute('aria-hidden', 'false');
  requestAnimationFrame(() => dr.classList.add('open'));
  dr.querySelector('[data-edit-name]')?.focus();
}

function closeEditDrawer() {
  const dr = document.getElementById('editDrawer');
  if (!dr) return;
  dr.classList.remove('open');
  dr.setAttribute('aria-hidden', 'true');
  document.getElementById('editDrawerMask').style.display = 'none';
  editDrawerTaskId = '';
}

async function saveEditDrawer() {
  const taskId = editDrawerTaskId;
  if (!taskId) return;
  const changes = [];
  document.querySelectorAll('#editDrawerBody [data-edit-name]').forEach(inp => {
    const name = inp.dataset.editName;
    if (inp.value !== editDrawerInitial[name]) changes.push([name, inp.value]);
  });
  if (!changes.length) { closeEditDrawer(); return; }
  const btn = document.getElementById('btnEditDrawerSave');
  btn.disabled = true;
  try {
    for (const [field, value] of changes) {
      const { status, json } = await apiFetch(`/api/tasks/${encodeURIComponent(taskId)}/cell`, {
        method: 'PUT', timeout: 15000, body: JSON.stringify({ field, value })
      });
      if (json.code !== 0 || !json.data) {
        showToast(`【${field}】保存失败：${json.msg || status}`, 'error', 5000);
        return; // 已成功的字段已生效；抽屉保持打开，修正后可再次保存
      }
      const idx = state.tasks.findIndex(t => t.id === taskId);
      if (idx >= 0) state.tasks[idx] = { ...state.tasks[idx], ...json.data };
      editDrawerInitial[field] = value;
    }
    renderTasksTable();
    closeEditDrawer();
    await loadCellSync();
    showToast('已保存，正在同步到多维表格', 'success');
  } catch (err) {
    showToast('保存失败：' + err.message, 'error');
  } finally {
    btn.disabled = false;
  }
}

async function retryCellSync(taskId) {
  try {
    const { json } = await apiFetch(`/api/tasks/${encodeURIComponent(taskId)}/cell-retry`, { method: 'POST', body: JSON.stringify({}) });
    if (json.code !== 0) showToast('重试失败：' + (json.msg || '未知错误'), 'error');
  } catch (err) {
    showToast('重试失败：' + err.message, 'error');
  }
  await loadCellSync();
}

function bindCellEditing() {
  const body = el.tasksTableBody;
  if (body && !body.dataset.cellBound) {
    body.dataset.cellBound = '1';
    body.addEventListener('click', (e) => {
      const edit = e.target.closest('[data-row-edit]');
      if (edit) { e.stopPropagation(); openEditDrawer(edit.dataset.rowEdit); return; }
      const retry = e.target.closest('[data-sync-retry]');
      if (retry) { e.stopPropagation(); retryCellSync(retry.dataset.syncTask); }
    });
  }
  document.getElementById('btnCloseEditDrawer')?.addEventListener('click', closeEditDrawer);
  document.getElementById('btnEditDrawerCancel')?.addEventListener('click', closeEditDrawer);
  document.getElementById('editDrawerMask')?.addEventListener('click', closeEditDrawer);
  document.getElementById('btnEditDrawerSave')?.addEventListener('click', saveEditDrawer);
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && editDrawerTaskId) closeEditDrawer(); });
}

// 字段能否在列表里编辑：文本 / 数字 / 单选 / 日期；状态（有专门下拉）、排序（拖动）、编号字段除外
function cellKindOf(f) {
  const t = Number(f?.type) || 0;
  const u = f?.ui_type || '';
  if (t === 1 || u === 'Text') return 'text';
  if (t === 2 || u === 'Number') return 'number';
  if (t === 3 || u === 'SingleSelect') return 'select';
  if (t === 5 || u === 'DateTime') return 'date';
  return '';
}
function isEditCapable(f) {
  if (!f || !cellKindOf(f)) return false;
  const fm = fieldMappingCfg();
  return f.field_name !== statusFieldName() && f.field_name !== fm.sort && f.field_name !== fm.code;
}

const FIELD_KIND_LABEL = { select: '单选', multi: '多选', user: '人员', check: '勾选', date: '日期', number: '数字', text: '文本/其他' };


function renderTasksTable() {
  // 1. 筛选过滤 + 按父子关系展开
  const tree = buildTaskTree();
  state.lastTree = tree;
  const reorderable = canReorderTasks();

  el.tableCountText.textContent = `显示 ${tree.matchedCount} / ${state.tasks.length} 项`
    + (state.sessionUser?.role === 'admin' && reorderable ? ' · 拖动左侧 ⋮⋮ 可在同一父项下调整顺序' : '');
  syncTreeToggleAllButton(tree);
  if (state.tasksSyncing) {
    el.lastSyncTimeText.textContent = '正在后台同步飞书…';
  } else if (state.lastSyncTime) {
    el.lastSyncTimeText.textContent = `上次同步: ${state.lastSyncTime.toLocaleTimeString()}`;
  }

  // 2. 表头：编号、操作固定；中间列由管理员在「设置 → 列显示」里配置（取自多维表格字段，全员共用）
  const cols = activeListColumns();
  if (!el.tasksTableHead.dataset.sortBound) {
    el.tasksTableHead.dataset.sortBound = '1';
    el.tasksTableHead.addEventListener('click', (e) => {
      const th = e.target.closest('[data-sort-col]');
      if (th) cycleListSort(th.dataset.sortCol);
    });
  }
  // 分页：默认 50 条/页，可切到 100 条/页
  const page = pagerSlice(state.devPage, tree.rows.length, state.pageSize);
  state.devPage = page.page;
  const pageRows = tree.rows.slice(page.start, page.start + page.size);
  renderPager('dev', page.total, page.page, page.pages, page.size);
  const selectable = pageRows.filter(r => !r.context).map(r => r.task.id);
  state.devVisibleIds = selectable;
  const devAllOn = selectable.length > 0 && selectable.every(id => state.devSel.has(id));
  el.tasksTableHead.innerHTML = `
    <tr>
      <th class="th-sel"><input type="checkbox" id="devSelAll" title="全选当前筛选结果"${devAllOn ? ' checked' : ''}></th>
      ${(() => { const a = sortThAttrs('__seq'); return `<th class="th-code ${a.cls}" data-sort-col="__seq" title="${escapeHTML(a.title)}">${fieldMappingCfg().code ? '编号' : '#'}${a.arrow}</th>`; })()}
      ${cols.map(f => { const a = sortThAttrs(f.field_name); return `<th class="${thClassForColumn(f)} ${a.cls}" data-sort-col="${escapeHTML(f.field_name)}" title="${escapeHTML(f.field_name + ' · ' + a.title)}">${escapeHTML(f.field_name)}${a.arrow}</th>`; }).join('')}
      ${hasSyncColumn() ? '<th class="th-sync" title="可编辑列修改后同步回写多维表格的状态">同步</th>' : ''}
      <th class="th-action">操作</th>
    </tr>
  `;

  // 3. 渲染数据行
  if (tree.matchedCount === 0) {
    // 提示与过滤用同一个姓名（见上）；全局配置里的 current_user 是租户级的，不能代表当前登录人
    const who = getFilterName();
    const hint = state.filterScope === 'mine' ? `当前以“${who || '本人'}”过滤，可切换至「全部任务」查看所有开发项` : '';
    el.tasksTableBody.innerHTML = `<tr class="table-empty-row"><td colspan="8"><div class="empty-state">${ICONS.inbox}<div class="empty-title">暂无符合条件的开发项</div><div class="empty-desc">${escapeHTML(hint || '可调整搜索关键词或状态筛选')}</div></div></td></tr>`;
    renderPager('dev', 0, 1, 1, state.pageSize);
    syncDevSelBar();
    return;
  }

  if (el.tasksTableBody) el.tasksTableBody.classList.toggle('is-reorderable', reorderable);
  const renderRow = (row) => {
    const task = row.task;
    const code = taskNo(task) || '-';
    return `
      <tr class="task-row${row.context ? ' is-context' : ''}" data-task-id="${escapeHTML(task.id)}" data-group-key="${escapeHTML(row.parentKey)}">
        <td class="td-sel"><input type="checkbox" data-dev-sel="${escapeHTML(task.id)}"${state.devSel.has(task.id) ? ' checked' : ''} aria-label="选择 ${escapeHTML(code)}"></td>
        <td class="td-code" data-label="编号">
          <div class="tree-cell" style="padding-left:${row.depth * 20}px">
            ${row.hasKids
              ? `<button type="button" class="tree-caret" data-tree-toggle="${escapeHTML(task.id)}" aria-expanded="${row.open}" title="${row.open ? '收起子项' : '展开子项'}">${row.open ? '▾' : '▸'}</button>`
              : '<span class="tree-caret-gap"></span>'}
            ${reorderable ? `<span class="drag-handle" draggable="true" data-drag-task="${escapeHTML(task.id)}" title="拖动调整顺序（同一父项下），会同步到多维表格">⋮⋮</span>` : ''}
            <span class="cell-code" data-open-task="${escapeHTML(task.id)}" title="进入【${escapeHTML(code)}】协同会话">
              <span class="code-pill">${escapeHTML(code)}</span>
            </span>
          </div>
        </td>
        ${cols.map(f => listCellHTML(task, f)).join('')}
        ${hasSyncColumn() ? `<td class="td-sync" data-label="同步">${syncIconHTML(task.id)}</td>` : ''}
        <td class="td-action" data-label="操作">
          ${rowEditableFields(task).length ? `<button class="btn-table-action btn-row-edit" data-row-edit="${escapeHTML(task.id)}" title="编辑【${escapeHTML(code)}】（修改会同步回写多维表格）"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg><span>编辑</span></button>` : ''}
          <button class="btn-table-action" data-open-task="${escapeHTML(task.id)}" title="进入【${escapeHTML(code)}】协同会话">
            ${ICONS.chat}
            <span>会话</span>
            ${Number(task.conversation_count) > 0 ? `<span class="action-count">${Number(task.conversation_count)}</span>` : ''}
          </button>
        </td>
      </tr>
    `;
  };

  const rowsHTML = pageRows.map(renderRow).join('');

  el.tasksTableBody.innerHTML = rowsHTML;
  syncDevSelBar();
}

function syncDevSelBar() {
  const bar = document.getElementById('devSelBar');
  if (!bar) return;
  // 选中项可能已不存在（同步后被删）
  state.devSel.forEach(id => { if (!(state.tasks || []).some(t => t.id === id)) state.devSel.delete(id); });
  bar.hidden = false;
  const clear = document.getElementById('devSelClear');
  if (clear) clear.hidden = state.devSel.size === 0;
  const b = document.getElementById('devSelDispatch');
  if (b) b.textContent = `发起会话（${state.devSel.size}）`;
}

function clearDevSel() {
  state.devSel.clear();
  document.querySelectorAll('[data-dev-sel], #devSelAll').forEach(cb => { cb.checked = false; });
  syncDevSelBar();
}

// ---------- 分页（开发清单 / 可配置清单共用，默认 50 条/页，最多 100 条） ----------

// pagerSlice 按当前页码切出本页数据（页码越界自动收敛）
function pagerSlice(page, total, size) {
  const pages = Math.max(1, Math.ceil(total / size));
  const p = Math.min(Math.max(1, page || 1), pages);
  return { page: p, pages, size, total, start: (p - 1) * size };
}

// renderPager 刷新分页控件（prefix：dev / gl）
function renderPager(prefix, total, page, pages, size) {
  const box = document.getElementById(prefix + 'Pager');
  if (!box) return;
  box.hidden = total <= 0;
  const num = document.getElementById(prefix + 'PageNum');
  if (num) num.textContent = `${page}/${pages}`;
  const prev = document.getElementById(prefix + 'PagePrev');
  const next = document.getElementById(prefix + 'PageNext');
  if (prev) prev.disabled = page <= 1;
  if (next) next.disabled = page >= pages;
  const sel = document.getElementById(prefix + 'PageSize');
  if (sel && Number(sel.value) !== size) sel.value = String(size);
}

function setPageSize(size) {
  state.pageSize = Number(size) === 100 ? 100 : 50;
  try { localStorage.setItem('wb.pageSize', String(state.pageSize)); } catch (e) { /* 隐私模式忽略 */ }
  state.devPage = 1;
  gl.page = 1;
}

function bindPager() {
  const wire = (prefix, getPage, setPage, rerender) => {
    document.getElementById(prefix + 'PagePrev')?.addEventListener('click', () => {
      if (getPage() > 1) { setPage(getPage() - 1); rerender(); }
    });
    document.getElementById(prefix + 'PageNext')?.addEventListener('click', () => {
      setPage(getPage() + 1);
      rerender();
    });
  };
  wire('dev', () => state.devPage, (p) => { state.devPage = p; }, renderTasksTable);
  wire('gl', () => gl.page, (p) => { gl.page = p; }, glRender);
  // 每页条数两张表共用：改一处两边都跟着变
  document.querySelectorAll('.pager-select').forEach((sel) => {
    sel.addEventListener('change', (e) => {
      setPageSize(e.target.value);
      document.querySelectorAll('.pager-select').forEach((s) => { s.value = String(state.pageSize); });
      renderTasksTable();
      if (String(state.currentView || '').startsWith('list:')) glRender();
    });
  });
}

// ---------- 图片放大查看 ----------
function openImgViewer(url, name) {
  if (!url) return;
  openImageViewerItems([{ src: url, alt: name || '图片', download: url }], 0);
}

function closeImgViewer() {
  if (imageViewer.root && !imageViewer.root.hidden) closeImageViewer();
}

function bindImgViewer() {
  // 表格/附件里的缩略图统一走带约束的灯箱预览（支持缩放、翻页与下载）
  document.addEventListener('click', (e) => {
    const t = e.target.closest('[data-img-url]');
    if (!t) return;
    e.preventDefault();
    e.stopPropagation();
    const url = t.getAttribute('data-img-url');
    if (!url) return;
    const scope = t.closest('.gl-cell, .gl-attachment-previews, .cell-thumbs, td');
    const siblings = scope ? [...scope.querySelectorAll('[data-img-url]')] : [t];
    const items = siblings.map(el => {
      const src = el.getAttribute('data-img-url') || '';
      return { src, alt: el.getAttribute('data-img-name') || '图片', download: src };
    }).filter(it => it.src);
    const idx = Math.max(0, siblings.indexOf(t));
    openImageViewerItems(items.length ? items : [{ src: url, alt: t.getAttribute('data-img-name') || '图片', download: url }], idx);
  });
}

// ---------- 超链接 / 图片字段 ----------
const IMG_EXTS = /\.(png|jpe?g|gif|webp|bmp|svg)$/i;

// linkOf 取超链接字段的地址（原生值 {link,text}，公式/查找引用外层是 {type,value}）
function linkOf(v) {
  if (!v) return '';
  if (Array.isArray(v)) return v.length === 1 ? linkOf(v[0]) : '';
  if (typeof v !== 'object') return '';
  if (v.value !== undefined) return linkOf(v.value);
  const s = typeof v.link === 'string' ? v.link : (typeof v.text === 'string' ? v.text : '');
  return /^https?:\/\//i.test(s) ? s.trim() : '';
}

// imagesOf 取附件字段里能直接展示的图片（只保留 http(s) 地址）
function imagesOf(v) {
  if (!Array.isArray(v)) return [];
  return v.map((it) => {
    if (!it || typeof it !== 'object') return null;
    const name = String(it.name || '');
    const isImg = IMG_EXTS.test(name) || String(it.type || '').toLowerCase() === 'image';
    const url = String(it.url || it.tmp_url || '');
        if (!isImg || !/^https?:\/\//i.test(url)) return null;
    const project = state.currentProject?.id || 'default';
    const proxied = /^https?:\/\/open\.feishu\.cn\//i.test(url)
      ? '/api/media-proxy?' + new URLSearchParams({url, project_id: project}) : url;
    return { name, url: proxied, raw_url: url };
  }).filter(Boolean);
}

function imgThumbsHTML(imgs) {
  return `<span class="cell-imgs">${imgs.map((im) => `<img class="cell-thumb" src="${escapeHTML(im.url)}" alt="${escapeHTML(im.name)}" title="${escapeHTML(im.name)}（点击放大）" loading="lazy" data-img-url="${escapeHTML(im.url)}" data-img-name="${escapeHTML(im.name)}"/>`).join('')}</span>`;
}

function linkHTML(href, text) {
  const label = text && text !== '-' ? text : href;
  return `<a class="cell-link" href="${escapeHTML(href)}" target="_blank" rel="noopener noreferrer" title="${escapeHTML(href)}">${escapeHTML(label)}</a>`;
}

function bindDevSelection() {
  el.tasksTableBody?.addEventListener('change', (e) => {
    const cb = e.target.closest('[data-dev-sel]');
    if (!cb) return;
    if (cb.checked) state.devSel.add(cb.dataset.devSel); else state.devSel.delete(cb.dataset.devSel);
    const all = document.getElementById('devSelAll');
    if (all) all.checked = (state.devVisibleIds || []).length > 0 && state.devVisibleIds.every(id => state.devSel.has(id));
    syncDevSelBar();
  });
  el.tasksTableBody?.addEventListener('click', (e) => { if (e.target.closest('.td-sel')) e.stopPropagation(); });
  el.tasksTableHead?.addEventListener('change', (e) => {
    if (e.target.id !== 'devSelAll') return;
    (state.devVisibleIds || []).forEach(id => { if (e.target.checked) state.devSel.add(id); else state.devSel.delete(id); });
    renderTasksTable();
  });
  document.getElementById('devSelDispatch')?.addEventListener('click', () => {
    // 按开发清单当前显示顺序带入
    const order = new Map((state.tasks || []).map((t, i) => [t.id, i]));
    (state.lastTree?.rows || []).forEach((r, i) => order.set(r.task.id, -100000 + i));
    const tasks = [...state.devSel].map(id => (state.tasks || []).find(t => t.id === id)).filter(Boolean)
      .sort((a, b) => order.get(a.id) - order.get(b.id));
    if (!tasks.length) { showToast('请先选择会话', 'info'); return; }
    openDispatchModal({ listId: DEV_LIST_ID, items: tasks.map(devItemOf) });
  });
  document.getElementById('devSelClear')?.addEventListener('click', clearDevSel);
}

function getNormalizedValue(t, col) {
  switch (col) {
    case '任务名称': return t.title || '';
    case '状态': return taskStatusText(t);
    case '优先级': return t.priority || 'P1';
    case '负责人': return t.assignee || '-';
    case '截止日期': return t.deadline || '-';
    case '所属模块': return t.module || '-';
    case '需求描述': return t.description || '';
    default: return '';
  }
}

// ---------- 开发状态（多维表格「开发状态」单选列真实选项） ----------

// 状态列名：接口返回值 > 配置的字段映射 > 默认「开发状态」
function statusFieldName() {
  return state.statusField || state.config?.bitable?.field_mapping?.status || FIELD_MAPPING_DEFAULTS.status;
}

async function loadStatusOptions() {
  try {
    const { json } = await apiFetch('/api/bitable/status-options');
    if (json.code === 0 && json.data) {
      state.statusOptions = Array.isArray(json.data.options) ? json.data.options.filter(o => typeof o === 'string' && o.trim()) : [];
      state.statusOptionIDs = json.data.option_ids || {};
      state.statusField = json.data.field || '';
      return;
    }
    console.warn('获取开发状态选项失败:', json.msg);
  } catch (err) {
    console.warn('获取开发状态选项异常:', err);
  }
}

// 任务当前状态的真实选项文字（取 Fields[状态列]，缺失时按内部状态兜底）
function taskStatusText(task) {
  if (!task) return '';
  const raw = task.fields ? task.fields[statusFieldName()] : undefined;
  const text = formatFieldValue(raw);
  if (text && text !== '-') return text;
  return mapStatusLabel(task.status);
}

// 选项文字 → 类别（与后端 ParseStatus 口径一致）：
// todo 未开始 / doing 进行中 / done 已完成 / delayed 已延迟 / paused 暂缓 / cancelled 已取消 / na 不涉及
function statusCategoryOf(text, fallbackStatus) {
  const t = String(text || '').trim();
  if (t) {
    if (t.includes('不涉及')) return 'na';
    if (t.includes('取消')) return 'cancelled';
    if (t.includes('延迟') || t.includes('延期')) return 'delayed';
    if (t.includes('暂缓') || t.includes('挂起') || t.includes('暂停')) return 'paused';
    if (t.includes('完成')) return 'done';
    if (t.includes('进行中') || /\d+\s*%/.test(t)) return 'doing';
    if (t.includes('未开始') || t.includes('待')) return 'todo';
  }
  switch (fallbackStatus) {
    case 'done': return 'done';
    case 'in_progress':
    case 'review': return 'doing';
    case 'blocked': return 'paused';
    default: return 'todo';
  }
}

function taskStatusCategory(task) {
  return statusCategoryOf(taskStatusText(task), task?.status);
}

const STATUS_CATEGORIES = ['todo', 'doing', 'done', 'delayed', 'paused', 'cancelled', 'na'];
function statusCatClass(cat) {
  return `sc-${STATUS_CATEGORIES.includes(cat) ? cat : 'todo'}`;
}

// 下拉选项：真实选项列表；当前值不在列表里时（如列表未加载）补在最前，保证显示正确
function statusOptionsHTML(current) {
  const opts = [...state.statusOptions];
  if (current && !opts.includes(current)) opts.unshift(current);
  return opts.map(o => `<option value="${escapeHTML(o)}"${o === current ? ' selected' : ''}>${escapeHTML(o)}</option>`).join('');
}

// 开发清单状态胶囊：显示真实选项文字，颜色按类别；胶囊上覆盖透明下拉用于切换
function statusPillSelectHTML(task) {
  const text = taskStatusText(task);
  const cls = statusCatClass(taskStatusCategory(task));
  const canEdit = state.statusOptions.length > 0;
  return `
    <span class="badge-status status-pill ${cls}${canEdit ? ' is-editable' : ''}" title="${canEdit ? '点击修改开发状态（回写多维表格）' : escapeHTML(text)}">
      <i class="dot"></i><span class="status-pill-text">${escapeHTML(text)}</span>
      ${canEdit ? `<svg class="status-pill-caret" width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><polyline points="6 9 12 15 18 9"/></svg>
      <select class="status-pill-select" data-status-task="${escapeHTML(task.id)}"${statusUpdating.has(task.id) ? ' disabled' : ''} aria-label="修改 ${escapeHTML(taskNo(task))} 的开发状态">${statusOptionsHTML(text)}</select>` : ''}
    </span>
  `;
}

const statusUpdating = new Set(); // 正在提交状态的任务，避免重复提交

// 修改开发状态（真实选项）：先回写多维表格，成功后才更新本地；失败回滚并提示
async function changeTaskStatusOption(taskId, option, selectEl) {
  const task = state.tasks.find(t => t.id === taskId);
  const prev = task ? taskStatusText(task) : '';
  const rollback = () => {
    if (selectEl && prev) selectEl.value = prev;
  };
  if (!task || !option || option === prev) {
    rollback();
    return;
  }
  if (statusUpdating.has(taskId)) {
    rollback();
    return;
  }
  statusUpdating.add(taskId);
  if (selectEl) selectEl.disabled = true;
  try {
    const optionID = Object.hasOwn(state.statusOptionIDs, option) ? state.statusOptionIDs[option] : option;
    const { status, json } = await apiFetch(`/api/tasks/${encodeURIComponent(taskId)}/status`, {
      method: 'PUT',
      timeout: 30000,
      body: JSON.stringify({ status_option: optionID, sync_to_bitable: true })
    });
    if (json.code === 0) {
      applyUpdatedTask(taskId, json.data, option);
      showToast(json.msg || '开发状态已更新', 'success');
      if (state.selectedConvId) await loadConversationMessages(state.selectedConvId);
    } else if (handleNeedAuth(status, json, '修改开发状态')) {
      rollback();
    } else {
      rollback();
      const reason = json.msg || '未知错误';
      showToast(status === 502 ? `状态未修改：${reason}` : `状态更新失败：${reason}`, 'error', 6000);
    }
  } catch (err) {
    console.error('更新状态异常:', err);
    rollback();
    showToast('状态更新失败：' + err.message, 'error');
  } finally {
    statusUpdating.delete(taskId);
    if (selectEl && selectEl.isConnected && selectEl !== el.chatStatusSelect) selectEl.disabled = false;
    if (el.chatStatusSelect && state.selectedTaskId === taskId) {
      el.chatStatusSelect.disabled = state.statusOptions.length === 0;
    }
  }
}

// 用服务端返回的任务替换本地缓存；返回体缺失时只改状态列文字
function applyUpdatedTask(taskId, updated, option) {
  const idx = state.tasks.findIndex(t => t.id === taskId);
  if (idx < 0) return;
  let next;
  if (updated && typeof updated === 'object' && updated.id === taskId) {
    next = { ...state.tasks[idx], ...updated };
  } else {
    next = { ...state.tasks[idx] };
  }
  next.fields = { ...(next.fields || {}) };
  if (!updated || !updated.fields || updated.fields[statusFieldName()] === undefined) {
    next.fields[statusFieldName()] = option;
  }
  state.tasks[idx] = next;
  if (state.selectedTask && state.selectedTask.id === taskId) state.selectedTask = next;
  if (state.selectedTaskId === taskId) {
    syncChatTopTaskInfo(next);
    renderTaskDetailSidebar();
  }
  renderTasksTable();
}

// 优先级 class：仅 P0-P3 生成，其余不加 class
function priorityClass(p) {
  return /^P[0-3]$/.test(String(p || '')) ? `priority-${p}` : '';
}

function taskProgress(task) {
  const text = taskStatusText(task);
  const m = String(text || '').match(/(\d{1,3})\s*%/);
  if (m) return Math.max(0, Math.min(100, Number(m[1])));
  if (taskStatusCategory(task) === 'done') return 100;
  let progress = Number(task.progress);
  if (task.progress === undefined || task.progress === null || Number.isNaN(progress)) {
    if (task.status === 'done') progress = 100;
    else if (task.status === 'review') progress = 80;
    else if (task.status === 'in_progress') progress = 40;
    else progress = 0;
  }
  return Math.max(0, Math.min(100, Math.round(progress)));
}

function formatFieldValue(v) {
  if (v === null || v === undefined) return '-';
  if (typeof v === 'number') {
    // 飞书时间戳毫秒 (13位)
    if (v > 1000000000000 && v < 3000000000000) {
      const d = new Date(v);
      const y = d.getFullYear();
      const m = String(d.getMonth() + 1).padStart(2, '0');
      const day = String(d.getDate()).padStart(2, '0');
      return `${y}-${m}-${day}`;
    }
    return String(v);
  }
  if (typeof v === 'object') {
    if (Array.isArray(v)) {
      const items = v.map(item => {
        if (!item) return '';
        if (typeof item === 'object') {
          if (item.text) return item.text;
          if (item.name) return item.name;
          if (Array.isArray(item.text_arr) && item.text_arr.length > 0) {
            return item.text_arr.filter(s => s && s.trim() !== '').join(', ');
          }
          return '';
        }
        return String(item);
      }).filter(s => s && s.trim() !== '');
      return items.length > 0 ? items.join(', ') : '-';
    }
    if (Object.hasOwn(v, 'value')) {
      const dateType = [5, 1001, 1002].includes(Number(v.type));
      return firstFormulaField(v.value, dateType) ?? '-';
    }
    if (v.text) return v.text;
    if (v.name) return v.name;
    if (Array.isArray(v.text_arr) && v.text_arr.length > 0) {
      return v.text_arr.filter(s => s && s.trim() !== '').join(', ');
    }
    return '-';
  }
  const s = String(v).trim();
  return s === '' ? '-' : s;
}

const formulaIntegerFormat = new Intl.NumberFormat('en-US', { useGrouping: false, maximumFractionDigits: 20 });

function firstFormulaField(value, dateType) {
  if (Array.isArray(value)) {
    for (const item of value) {
      const display = firstFormulaField(item, dateType);
      if (display !== null) return display;
    }
    return null;
  }
  if (value && typeof value === 'object') {
    if (Object.hasOwn(value, 'value')) {
      const type = Number(value.type);
      return firstFormulaField(value.value, type ? [5, 1001, 1002].includes(type) : dateType);
    }
    value = value.text ?? value.name;
  }
  if (typeof value === 'number' && Number.isFinite(value)) {
    if (!dateType) return formulaIntegerFormat.format(value);
    return new Date(value).toLocaleDateString('sv-SE', { timeZone: 'Asia/Shanghai' });
  }
  if (typeof value === 'boolean') return value ? '是' : '否';
  if (typeof value !== 'string' || !value.trim()) return null;
  if (dateType && Number.isNaN(Date.parse(value))) return null;
  return value.trim();
}

// 从开发清单进入某个开发项：左侧话题列表切到「当前项」，只显示绑定到该项的会话。
// 默认筛选是「全部」，若不切换，中间会显示「当前开发项暂无会话」，左侧却仍是整份群话题。
window.openTaskConversations = function(taskId) {
  setConvFilter('current');
  selectTask(taskId, { openLatestConv: true });
  switchView('conversations');
};

// 按时间倒序排列（最新在上）。时间字段优先最后消息时间，其次更新时间，再回退创建时间。
// 不再把 has_new 红点会话置顶，避免打乱时间序；红点仍由列表 UI 单独展示。
function convActivityTime(c) {
  if (!c) return 0;
  return new Date(c.last_message_at || c.updated_at || c.created_at || 0).getTime() || 0;
}

// 会话显示标题：用户自定义的优先，没改过就是默认标题
function convTitleOf(c) {
  return (c && (c.custom_title || c.title)) || '';
}

// 方案 C：会话右键/触屏长按菜单。只在操作菜单中改变置顶状态。
let convPress = null;
let convPressSuppressUntil = 0;
let convPressSuppressId = '';

function closeConvContextMenu(restoreFocus = false) {
  const menu = document.getElementById('convContextMenu');
  if (!menu || menu.hidden) return;
  const convId = menu.dataset.convId;
  menu.hidden = true;
  menu.dataset.convId = '';
  if (restoreFocus && convId) {
    const row = [...document.querySelectorAll('#convThreadsList .thread-item[data-conv-id]')]
      .find(node => node.dataset.convId === convId);
    row?.focus();
  }
}

function openConvContextMenu(convId, x, y) {
  const menu = document.getElementById('convContextMenu');
  const action = document.getElementById('convContextPin');
  const label = document.getElementById('convContextPinLabel');
  const archiveAction = document.getElementById('convContextArchive');
  const archiveLabel = document.getElementById('convContextArchiveLabel');
  if (!menu || !action || !label || !archiveAction || !archiveLabel || !convId) return;
  // Don't trust a stale DOM row or arbitrary IDs. The user must have the
  // conversation in their currently visible, authorized list.
  const conv = (state.conversations || []).find(c => c.id === convId)
    || (state.allConversations || []).find(c => c.id === convId);
  if (!conv) return;
  closeConvContextMenu();
  menu.dataset.convId = convId;
  action.dataset.pinConv = convId;
  label.textContent = state.convPins?.[convId] ? '取消置顶' : '置顶会话';
  archiveAction.dataset.archiveConv = convId;
  archiveLabel.textContent = conv.archived ? '取消归档' : '归档会话';
  menu.hidden = false;
  menu.style.left = '0px';
  menu.style.top = '0px';
  const rect = menu.getBoundingClientRect();
  const pad = 8;
  const left = Math.max(pad, Math.min(x, window.innerWidth - rect.width - pad));
  const top = Math.max(pad, Math.min(y, window.innerHeight - rect.height - pad));
  menu.style.left = Math.round(left) + 'px';
  menu.style.top = Math.round(top) + 'px';
  action.focus({ preventScroll: true });
}

function cancelConvLongPress() {
  if (!convPress) return;
  clearTimeout(convPress.timer);
  convPress = null;
}

document.addEventListener('contextmenu', (event) => {
  const row = event.target.closest('#convThreadsList .thread-item[data-conv-id]');
  if (!row) return;
  event.preventDefault();
  cancelConvLongPress();
  const rect = row.getBoundingClientRect();
  // Supports mouse right-click and browser-generated long-press contextmenu.
  openConvContextMenu(row.dataset.convId,
    event.clientX || rect.left + rect.width / 2,
    event.clientY || rect.top + rect.height / 2);
});

document.addEventListener('touchstart', (event) => {
  cancelConvLongPress();
  if (event.touches.length !== 1) return;
  const row = event.target.closest('#convThreadsList .thread-item[data-conv-id]');
  if (!row) return;
  const touch = event.touches[0];
  const id = row.dataset.convId;
  convPress = { id, x: touch.clientX, y: touch.clientY, activated: false, timer: null };
  convPress.timer = setTimeout(() => {
    if (!convPress || convPress.id !== id) return;
    convPress.activated = true;
    convPressSuppressUntil = Date.now() + 1000;
    convPressSuppressId = id;
    openConvContextMenu(id, convPress.x, convPress.y);
  }, 550);
}, { passive: true });

document.addEventListener('touchmove', (event) => {
  if (!convPress) return;
  if (event.touches.length !== 1 ||
      Math.hypot(event.touches[0].clientX - convPress.x,
        event.touches[0].clientY - convPress.y) > 12) cancelConvLongPress();
}, { passive: true });

document.addEventListener('touchend', (event) => {
  if (!convPress) return;
  const activated = convPress.activated;
  cancelConvLongPress();
  // Long-press opens menu only; it must not also select the conversation.
  if (activated) event.preventDefault();
}, { passive: false });

document.addEventListener('touchcancel', cancelConvLongPress);
document.addEventListener('scroll', () => { cancelConvLongPress(); closeConvContextMenu(); }, true);
window.addEventListener('resize', () => closeConvContextMenu());
window.addEventListener('blur', () => closeConvContextMenu());
document.addEventListener('keydown', (event) => {
  if (event.key === 'Escape' && !document.getElementById('convContextMenu')?.hidden) {
    event.preventDefault();
    closeConvContextMenu(true);
    return;
  }
  const row = event.target.closest('#convThreadsList .thread-item[data-conv-id]');
  if (!row) return;
  if (event.key === 'ContextMenu' || (event.key === 'F10' && event.shiftKey)) {
    event.preventDefault();
    const rect = row.getBoundingClientRect();
    openConvContextMenu(row.dataset.convId, rect.left + 24, rect.top + 24);
  } else if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault();
    closeConvContextMenu();
    selectConversation(row.dataset.convId);
  }
});

// 置顶（每人独立）：state.convPins = { convId: 置顶时间毫秒 }
function sortConvsDesc(list) {
  const pins = state.convPins || {};
  return [...list].sort((a, b) => {
    const pa = pins[a.id] || 0;
    const pb = pins[b.id] || 0;
    if (!!pa !== !!pb) return pa ? -1 : 1;
    if (pa && pb && pa !== pb) return pb - pa; // 后置顶的在前
    return convActivityTime(b) - convActivityTime(a);
  });
}

async function loadConvPins() {
  try {
    const { json } = await apiFetch('/api/conversation-pins');
    if (json.code === 0 && json.data && typeof json.data === 'object') state.convPins = json.data;
  } catch (e) { /* 置顶读取失败不影响使用 */ }
}

async function toggleConvPin(convId) {
  const pinned = !(state.convPins && state.convPins[convId]);
  try {
    const { json } = await apiFetch(`/api/conversations/${encodeURIComponent(convId)}/pin`, { method: 'PUT', body: JSON.stringify({ pinned }) });
    if (json.code !== 0) { showToast('置顶失败: ' + (json.msg || ''), 'error'); return; }
    state.convPins = json.data || {};
    filterAndRenderConversations();
    showToast(pinned ? '会话已置顶' : '已取消置顶', 'info');
  } catch (err) {
    showToast('置顶失败: ' + err.message, 'error');
  }
}

function applyArchiveLocal(convId, archived, archivedAt) {
  const patch = (list) => {
    (list || []).forEach((c) => {
      if (c.id === convId) {
        c.archived = !!archived;
        c.archived_at = archived ? (archivedAt || Date.now()) : 0;
      }
    });
  };
  patch(state.allConversations);
  patch(state.conversations);
  if (archived && state.convPins && state.convPins[convId]) {
    const next = { ...state.convPins };
    delete next[convId];
    state.convPins = next;
  }
}

async function setConvArchive(convId, archived) {
  const { json } = await apiFetch(`/api/conversations/${encodeURIComponent(convId)}/archive`, {
    method: 'PUT',
    body: JSON.stringify({ archived: !!archived }),
  });
  if (json.code !== 0) throw new Error(json.msg || '归档失败');
  applyArchiveLocal(convId, !!archived, json.data?.archived_at || 0);
  return json.data;
}

async function toggleConvArchive(convId) {
  const conv = (state.allConversations || []).find(c => c.id === convId)
    || (state.conversations || []).find(c => c.id === convId);
  const archived = !(conv && conv.archived);
  try {
    await setConvArchive(convId, archived);
    filterAndRenderConversations();
    if (archived && state.selectedConvId === convId) {
      const next = (state.conversations || []).find(c => c.id !== convId && !c.archived)
        || (state.allConversations || []).find(c => c.id !== convId && !c.archived);
      if (next) await selectConversation(next.id);
      else showNoConversationState();
    }
    if (document.getElementById('settingsPaneArchives')?.classList.contains('active')) renderArchivesPane();
    showToast(archived ? '会话已归档' : '已取消归档', 'info');
  } catch (err) {
    showToast('归档失败: ' + err.message, 'error');
  }
}

function archivedConversations() {
  return (state.allConversations || [])
    .filter(c => c && c.archived)
    .sort((a, b) => (Number(b.archived_at) || 0) - (Number(a.archived_at) || 0));
}

function syncArchivesBatchBtn() {
  const btn = document.getElementById('archivesBatchUnarchive');
  const boxes = [...document.querySelectorAll('#archivesList [data-archive-check]:checked')];
  if (btn) btn.disabled = boxes.length === 0;
  const all = document.getElementById('archivesSelectAll');
  const total = document.querySelectorAll('#archivesList [data-archive-check]');
  if (all) {
    all.disabled = total.length === 0;
    all.checked = total.length > 0 && boxes.length === total.length;
    all.indeterminate = boxes.length > 0 && boxes.length < total.length;
  }
}

function renderArchivesPane() {
  const listEl = document.getElementById('archivesList');
  if (!listEl) return;
  const q = String(document.getElementById('archivesFilterInput')?.value || '').trim().toLowerCase();
  let list = archivedConversations();
  if (q) {
    list = list.filter((c) => {
      const title = String(convTitleOf(c) || '').toLowerCase();
      const codes = convBoundCodes(c).join(' ').toLowerCase();
      const src = convSourceItems(c).map(srcItemText).join(' ').toLowerCase();
      return title.includes(q) || codes.includes(q) || src.includes(q) || String(c.id || '').toLowerCase().includes(q);
    });
  }
  if (!list.length) {
    listEl.innerHTML = `<div class="empty-state-sm"><div class="empty-title">${q ? '没有匹配的已归档会话' : '暂无已归档会话'}</div><div class="empty-desc">在会话列表右键可归档；被 @ 本人时会自动恢复</div></div>`;
    syncArchivesBatchBtn();
    return;
  }
  listEl.innerHTML = list.map((c) => {
    const title = escapeHTML(convTitleOf(c));
    const codes = convBoundCodes(c);
    const codeText = codes.length ? escapeHTML(codes.join('、')) : '—';
    const lastAt = escapeHTML(formatTime(c.last_message_at || c.updated_at || c.created_at));
    const archivedAt = escapeHTML(formatTime(c.archived_at ? new Date(Number(c.archived_at)) : ''));
    return `<div class="archives-row" data-archive-id="${escapeHTML(c.id)}">
      <label class="archives-check"><input type="checkbox" data-archive-check="${escapeHTML(c.id)}" /></label>
      <div class="archives-main">
        <div class="archives-title" title="${title}">${title}</div>
        <div class="archives-meta">编号 ${codeText} · 最后消息 ${lastAt} · 归档于 ${archivedAt}</div>
      </div>
      <div class="archives-actions">
        <button type="button" class="btn btn-secondary btn-sm" data-archive-open="${escapeHTML(c.id)}">打开会话</button>
        <button type="button" class="btn btn-secondary btn-sm" data-archive-unarchive="${escapeHTML(c.id)}">取消归档</button>
      </div>
    </div>`;
  }).join('');
  syncArchivesBatchBtn();
}

async function batchUnarchiveSelected() {
  const ids = [...document.querySelectorAll('#archivesList [data-archive-check]:checked')].map((el) => el.dataset.archiveCheck).filter(Boolean);
  if (!ids.length) return;
  let ok = 0;
  for (const id of ids) {
    try {
      await setConvArchive(id, false);
      ok += 1;
    } catch (err) {
      showToast('取消归档失败: ' + err.message, 'error');
      break;
    }
  }
  filterAndRenderConversations();
  renderArchivesPane();
  if (ok) showToast(`已取消归档 ${ok} 个会话`, 'info');
}

// 会话关联的开发清单条目 record_id（source_items 里 list_id=dev 的条目，按关联顺序）
function convTaskIds(c) {
  if (!c || !Array.isArray(c.source_items)) return [];
  return c.source_items.filter(it => it && it.list_id === DEV_LIST_ID && it.record_id).map(it => it.record_id);
}

// 会话关联的开发清单条目标题快照（与 convTaskIds 一一对应）
function convTaskCodes(c) {
  if (!c || !Array.isArray(c.source_items)) return [];
  return c.source_items.filter(it => it && it.list_id === DEV_LIST_ID && it.record_id).map(it => String(it.title || ''));
}

function hasTaskIdConv(c) {
  return convTaskIds(c).length > 0;
}

// 会话是否关联该开发清单条目
function convHasTask(c, task) {
  return !!(c && task && task.id && convTaskIds(c).includes(task.id));
}

// 通用协同会话：没有关联任何清单条目
function isGeneralConv(c) {
  return !c || !Array.isArray(c.source_items) || c.source_items.length === 0;
}

// 按活动时间倒序（不考虑新消息标记），用于「切到某开发项后打开最新会话」
function latestConvOf(list) {
  return [...list].sort((a, b) => convActivityTime(b) - convActivityTime(a))[0] || null;
}

// 会话绑定的全部开发项（按绑定顺序；清单里找不到的跳过）
function boundTasksOfConv(conv) {
  if (!conv) return [];
  const out = [];
  const seen = new Set();
  const add = t => { if (t && !seen.has(t.id)) { seen.add(t.id); out.push(t); } };
  const ids = convTaskIds(conv);
  const codes = convTaskCodes(conv);
  ids.forEach(id => add(state.tasks.find(t => t.id === id)));
  void codes;
  return out;
}

// 会话所属开发项（用于聚焦）：当前聚焦的开发项在绑定里就保持它，否则取主开发项（第一个）
function taskOfConv(conv) {
  if (!conv || isGeneralConv(conv)) return null;
  const tasks = boundTasksOfConv(conv);
  if (!tasks.length) return null;
  return tasks.find(t => t.id === state.selectedTaskId) || tasks[0];
}

// 绑定编号的展示：不超过 2 个全部列出，超过折叠为「DEV-111 等 3 项」
function bindCodesLabel(codes) {
  if (!codes.length) return '';
  if (codes.length <= 2) return codes.join('、');
  return `${codes[0]} 等 ${codes.length} 项`;
}

// 会话绑定的编号列表（优先用清单里的当前编号）
function convBoundCodes(conv) {
  const tasks = boundTasksOfConv(conv);
  const codes = convTaskCodes(conv);
  if (tasks.length >= codes.length) return tasks.map(t => t.title || t.code).filter(Boolean);
  return codes;
}

function convsOfTask(task) {
  if (!task) return sortConvsDesc((state.allConversations || []).filter(isGeneralConv));
  return sortConvsDesc((state.allConversations || []).filter(c => convHasTask(c, task)));
}

function currentConv() {
  if (!state.selectedConvId) return null;
  return (state.allConversations || []).find(c => c.id === state.selectedConvId)
    || (state.conversations || []).find(c => c.id === state.selectedConvId)
    || null;
}

function convIsBound(conv) {
  return !!conv && !isGeneralConv(conv);
}

function convBindSig(conv) {
  if (!conv) return '';
  const srcSig = convSourceItems(conv).map(dispItemKey).join(',');
  return `${convTaskIds(conv).join(',')}|${convTaskCodes(conv).join(',')}|${srcSig}`;
}

function convAllBoundItems(conv) {
  if (!conv) return [];
  const items = [];
  const seen = new Set();
  if (Array.isArray(conv.source_items)) {
    conv.source_items.forEach(it => {
      if (!it || !it.list_id || !it.record_id) return;
      const k = dispItemKey(it);
      if (seen.has(k)) return;
      seen.add(k);
      items.push({ list_id: it.list_id, record_id: it.record_id, title: it.title || '' });
    });
  }
  if (!items.length) {
    boundTasksOfConv(conv).forEach(t => {
      const it = devItemOf(t);
      const k = dispItemKey(it);
      if (!seen.has(k)) { seen.add(k); items.push(it); }
    });
  }
  return items;
}

function convBoundListId(conv) {
  const items = convAllBoundItems(conv);
  if (items.length) return items[0].list_id;
  return (dispListOptions()[0]?.id) || DEV_LIST_ID;
}

function setConvFilter(filter) {
  state.convFilter = UI_CONV_FILTERS.has(filter) ? filter : 'all';
  document.querySelectorAll('.conv-filter-tabs .conv-tab-btn').forEach(b => {
    b.classList.toggle('active', (b.dataset.filter || 'all') === state.convFilter);
  });
  persistUIState();
}

function refreshLocalConversationCounts() {
  (state.tasks || []).forEach(t => {
    t.conversation_count = convsOfTask(t).length;
  });
}

function setTopicBindMenu(open) {
  if (!el.topicBindMenu || !el.topicBindChip) return;
  const wasOpen = !el.topicBindMenu.hidden;
  if (open && !wasOpen) {
    // 每次打开都从会话当前的绑定及对应清单开始挑选（清单与已选任务项联动）
    const conv = currentConv();
    const boundItems = convAllBoundItems(conv);
    const listId = convBoundListId(conv);
    state.topicBindListId = listId;
    state.topicBindPendingByList = {};
    if (boundItems.length) {
      state.topicBindPendingByList[listId] = boundItems.map(it => it.record_id);
    }
    state.topicBindPending = [...(state.topicBindPendingByList[listId] || [])];
    if (el.topicBindSearch) el.topicBindSearch.value = '';
    if (listId !== DEV_LIST_ID || !(state.listItems || []).length) {
      void loadListItems().then(() => {
        if (el.topicBindMenu && !el.topicBindMenu.hidden) renderTopicBindPicker();
      });
    }
  }
  el.topicBindMenu.hidden = !open;
  el.topicBindChip.setAttribute('aria-expanded', open ? 'true' : 'false');
  if (open) {
    renderTopicBindPicker();
    if (!wasOpen && el.topicBindSearch && !window.matchMedia('(max-width: 768px)').matches) el.topicBindSearch.focus();
  }
}

// 话题上方绑定胶囊：所有会话显示总结按钮（无关联时置灰提示）；绑定支持全部清单条目
function renderTopicBinding() {
  const bar = el.topicBindBar;
  const conv = currentConv();
  const btnSummary = document.getElementById('btnConversationSummary');
  if (btnSummary) {
    const targets = summaryTargets(conv);
    const hasTargets = targets.length > 0;
    btnSummary.hidden = false;
    btnSummary.classList.toggle('is-disabled', !hasTargets);
    btnSummary.setAttribute('aria-disabled', hasTargets ? 'false' : 'true');
    btnSummary.title = hasTargets ? '生成会话总结并回写多维表格' : '未关联任务项';
  }
  if (!bar) return;
  if (!conv) {
    bar.hidden = true;
    state.openBindSig = '';
    state.topicBindConvId = '';
    setTopicBindMenu(false);
    return;
  }
  if (state.topicBindConvId !== conv.id) {
    state.topicBindConvId = conv.id;
    setTopicBindMenu(false);
  }
  bar.hidden = false;
  const boundItems = convAllBoundItems(conv);
  const srcItems = convSourceItems(conv);
  const bound = boundItems.length > 0 || convIsBound(conv);
  const tasks = boundTasksOfConv(conv);
  const codes = convBoundCodes(conv);
  let short = '未绑定';
  let fullList = '';
  if (srcItems.length) {
    const lname = listNameOf(srcItems[0].list_id);
    short = srcItems.length === 1 ? `${lname} · ${srcItemTitle(srcItems[0])}` : `${lname} · ${srcItems.length} 项`;
    fullList = srcItems.map(srcItemText).join('\n');
  } else if (bound) {
    short = bindCodesLabel(codes) || '已绑定';
    fullList = tasks.length
      ? tasks.map(t => `[${taskNo(t)}] ${t.title || ''}`.trim()).join('\n')
      : codes.join('\n');
  }
  const totalCount = srcItems.length || codes.length || boundItems.length;
  if (el.topicBindCurrent) el.topicBindCurrent.textContent = short;
  if (el.topicBindChip) {
    el.topicBindChip.classList.toggle('is-bound', bound);
    el.topicBindChip.title = bound
      ? `本话题绑定 ${totalCount || 1} 个任务项：\n${fullList}\n点击可切换清单、增删或清空`
      : '本话题未绑定任务项。点击可选择清单并绑定（可多选）';
    el.topicBindChip.dataset.bindCount = String(totalCount);
  }
  state.openBindSig = convBindSig(conv);
  if (el.topicBindMenu && !el.topicBindMenu.hidden) renderTopicBindPicker();
}

function srcItemTitle(it) {
  return it.title || (state.listItems || []).find(x => x.list_id === it.list_id && x.record_id === it.record_id)?.title || '（无标题）';
}

function openTopicBindItem(listId, recordId, title) {
  setTopicBindMenu(false);
  if (!glDef(listId)) { showToast('该清单已删除或无权查看', 'error'); return; }
  switchView('list:' + listId);
  // Use the title as a visible filter and the record ID to locate the exact row.
  gl.search = String(title || '').trim().toLowerCase();
  gl.mine = false;
  gl.collapsed?.clear();
  gl.page = 1;
  gl.revealRecord = recordId;
  document.getElementById('glSearch').value = title || '';
  glRender();
}

function openInsightRecord(listId, recordId, title) {
  openTopicBindItem(listId, recordId, title);
}

// 绑定弹窗：清单选择 + 已选小标签 + 搜索 + 复选框列表（清单与已选条目联动，点「保存」才提交）
function renderTopicBindPicker() {
  const conv = currentConv();
  if (!conv || !el.topicBindList) return;
  const opts = dispListOptions();
  let listId = state.topicBindListId || convBoundListId(conv) || DEV_LIST_ID;
  if (!opts.some(o => o.id === listId)) opts.push({ id: listId, name: listNameOf(listId) });
  state.topicBindListId = listId;
  if (el.topicBindListSelect) {
    el.topicBindListSelect.innerHTML = opts.map(o => `<option value="${escapeHTML(o.id)}">${escapeHTML(o.name)}</option>`).join('');
    el.topicBindListSelect.value = listId;
  }
  const pending = state.topicBindPending || [];
  state.topicBindPendingByList[listId] = [...pending];
  const candidates = candidatesOfList(listId);
  const byId = new Map(candidates.map(c => [c.record_id, c]));
  const currentBoundItems = convAllBoundItems(conv);
  if (el.topicBindTags) {
    if (pending.length) {
      el.topicBindTags.innerHTML = pending.map(id => {
        const c = byId.get(id) || currentBoundItems.find(it => it.list_id === listId && it.record_id === id);
        const label = listId === DEV_LIST_ID
          ? (c?._code || id)
          : `${listNameOf(listId)} · ${c?.title || id}`;
        const fullTitle = c ? `${c._code ? `[${c._code}] ` : ''}${c.title || ''}`.trim() : id;
        return `<span class="topic-bind-tag${listId === DEV_LIST_ID ? '' : ' is-src'}" title="${escapeHTML(fullTitle)}"><span class="topic-bind-tag-label">${escapeHTML(label)}</span><button type="button" class="topic-bind-tag-x" data-bind-remove="${escapeHTML(id)}" aria-label="移除 ${escapeHTML(label)}">×</button></span>`;
      }).join('');
    } else if (currentBoundItems.length && currentBoundItems[0].list_id !== listId) {
      const curListName = listNameOf(currentBoundItems[0].list_id);
      el.topicBindTags.innerHTML = `<span class="topic-bind-empty">当前已绑定「${escapeHTML(curListName)}」(${currentBoundItems.length} 项)，在当前清单勾选并保存将切换关联</span>`;
    } else {
      el.topicBindTags.innerHTML = `<span class="topic-bind-empty">未选择「${escapeHTML(listNameOf(listId))}」条目</span>`;
    }
  }
  const q = String(el.topicBindSearch ? el.topicBindSearch.value : '').trim().toLowerCase();
  const qNoHash = q.replace(/^#/, '');
  const list = candidates.filter(c => !q
    || String(c.title || '').toLowerCase().includes(q)
    || String(c._code || '').toLowerCase().includes(q)
    || (c._seq && c._seq === qNoHash));
  const sel = new Set(pending);
  // 已选的排在前面，便于取消
  list.sort((a, b) => (sel.has(b.record_id) ? 1 : 0) - (sel.has(a.record_id) ? 1 : 0));
  const scrollTop = el.topicBindList.scrollTop;
  const shown = list.slice(0, 120);
  el.topicBindList.innerHTML = shown.length
    ? shown.map(c => {
        const titleText = `${c.title_field || '标题'}：${c.title || '（无标题）'}`;
        return `
        <div class="topic-bind-row">
          <label class="topic-bind-opt${sel.has(c.record_id) ? ' is-on' : ''}" title="${escapeHTML(titleText)}">
            <input type="checkbox" data-bind-pick="${escapeHTML(c.record_id)}"${sel.has(c.record_id) ? ' checked' : ''}>
            ${c._code ? `<span class="topic-bind-opt-code">${escapeHTML(c._code)}</span>` : ''}
            <span class="topic-bind-opt-title">${escapeHTML(titleText)}</span>
          </label>
          <button class="cc-link" type="button" data-open-bound-record="${escapeHTML(c.record_id)}" data-open-bound-title="${escapeHTML(c.title || '')}" title="打开此条目所在清单">打开</button>
        </div>`;
      }).join('') + (list.length > shown.length ? `<div class="topic-bind-empty">还有 ${list.length - shown.length} 项，请输入关键词缩小范围</div>` : '')
    : `<div class="topic-bind-empty">${q ? '没有匹配的条目' : `「${escapeHTML(listNameOf(listId))}」暂无条目`}</div>`;
  el.topicBindList.scrollTop = scrollTop;
  const sameList = currentBoundItems.length > 0 ? currentBoundItems[0].list_id === listId : true;
  const curIds = sameList ? currentBoundItems.map(it => it.record_id) : [];
  const changed = sameList
    ? (curIds.length !== pending.length || curIds.some((id, i) => id !== pending[i]))
    : pending.length > 0;
  if (el.btnSaveTopicBind) el.btnSaveTopicBind.disabled = !changed || state.topicBindBusy;
  if (el.btnUnbindTopic) el.btnUnbindTopic.hidden = !convIsBound(conv) && pending.length === 0;
  if (el.topicBindCount) el.topicBindCount.textContent = pending.length ? `已选 ${pending.length} 项` : '';
}

function toggleTopicBindPick(recordId, on) {
  const pending = state.topicBindPending || [];
  const i = pending.indexOf(recordId);
  if (on && i < 0) pending.push(recordId);
  if (!on && i >= 0) pending.splice(i, 1);
  state.topicBindPending = pending;
  state.topicBindPendingByList[state.topicBindListId || DEV_LIST_ID] = [...pending];
  renderTopicBindPicker();
}

function rememberConversation(conv) {
  if (!conv || !conv.id) return conv;
  const list = state.allConversations || [];
  const i = list.findIndex(c => c.id === conv.id);
  const prev = i >= 0 ? list[i] : null;
  const merged = {
    ...(prev || {}),
    ...conv,
    has_new: conv.id === state.selectedConvId ? false : !!(prev ? prev.has_new : conv.has_new),
  };
  // 清空关联时响应里不带 source_items（omitempty），不能沿用旧值
  if (!Array.isArray(conv.source_items)) merged.source_items = [];
  if (i >= 0) list[i] = merged;
  else list.unshift(merged);
  state.allConversations = list;
  return merged;
}

// 绑定变化后，顶栏查看范围与话题归属对齐：去掉绑定就不再停在「当前项」里把话题藏起来
function syncFocusToBinding(conv) {
  const task = taskOfConv(conv);
  if (task) {
    state.selectedTaskId = task.id;
    state.selectedTask = task;
    if (state.convFilter === 'general') setConvFilter('current');
  } else if (!convIsBound(conv)) {
    state.selectedTaskId = '';
    state.selectedTask = null;
    if (state.convFilter === 'current') setConvFilter('all');
  }
  syncChatTopTaskInfo(state.selectedTask);
  persistUIState();
}

// 提交绑定（recordIds 为空 = 清空全部绑定；支持任意单个清单）
async function setTopicBinding(recordIds, listId = state.topicBindListId || DEV_LIST_ID) {
  const conv = currentConv();
  if (!conv || state.topicBindBusy) return;
  const next = [...new Set((Array.isArray(recordIds) ? recordIds : [recordIds]).map(x => String(x || '').trim()).filter(Boolean))];
  const targetListId = listId || DEV_LIST_ID;
  const curItems = convAllBoundItems(conv);
  if (next.length === 0 && !convIsBound(conv)) return;
  if (next.length && curItems.length === next.length && curItems.every((it, i) => it.list_id === targetListId && it.record_id === next[i])) {
    setTopicBindMenu(false);
    return;
  }
  state.topicBindBusy = true;
  document.querySelectorAll('[data-action="unbind-topic"], [data-action="save-topic-bind"], [data-bind-pick]').forEach(node => {
    node.disabled = true;
  });
  try {
    const { ok, json } = await apiFetch(`/api/conversations/${encodeURIComponent(conv.id)}/binding`, {
      method: 'POST',
      body: JSON.stringify({ source_items: next.map(id => ({ list_id: targetListId, record_id: id })) }),
    });
    if (!ok || json.code !== 0 || !json.data) {
      showToast(json.msg || '更新绑定失败', 'error');
      return;
    }
    const updated = rememberConversation(json.data);
    syncFocusToBinding(updated);
    refreshLocalConversationCounts();
    filterAndRenderConversations();
    renderTaskDetailSidebar({ force: true });
    const updatedSrc = convSourceItems(updated);
    const codes = convBoundCodes(updated);
    if (updatedSrc.length) {
      const names = updatedSrc.slice(0, 3).map(srcItemTitle);
      showToast(`已关联 ${listNameOf(updatedSrc[0].list_id)}：${names.join('、')}${updatedSrc.length > 3 ? ` 等 ${updatedSrc.length} 项` : ''}`, 'success');
    } else if (codes.length) {
      showToast(`已绑定到 ${codes.join('、')}`, 'success');
    } else {
      showToast('已清空绑定。话题仍可发消息，不再计入任何任务项。', 'success');
    }
    setTopicBindMenu(false);
  } catch (err) {
    showToast(err.message || '更新绑定失败', 'error');
  } finally {
    state.topicBindBusy = false;
    document.querySelectorAll('[data-action="unbind-topic"], [data-action="save-topic-bind"], [data-bind-pick]').forEach(node => {
      node.disabled = false;
    });
    renderTopicBinding();
    renderTaskDetailSidebar();
  }
}

// 输入区可用性：无会话时禁用并提示先新建会话
const CHAT_INPUT_PLACEHOLDER = el.chatInput ? el.chatInput.placeholder : '';
function setChatInputEnabled(enabled, hint) {
  if (!el.chatInput) return;
  el.chatInput.disabled = !enabled;
  el.chatInput.placeholder = enabled ? CHAT_INPUT_PLACEHOLDER : (hint || '请先新建会话');
  if (el.btnSendMessage && !state.isProcessingQueue) {
    el.btnSendMessage.disabled = !enabled;
  }
}

// 清空当前会话并显示空态（当前开发项尚无会话）
function showNoConversationState() {
  syncDraftTo('');
  state.selectedConvId = null;
  state.pendingConvRestore = false;
  closeConvContextMenu();
  clearTimeout(state.incrementalTimer);
  clearTimeout(state.incrementalTimer2);
  state.messages = [];
  state.msgRenderSig = '';
  if (el.chatConvTitle) {
    el.chatConvTitle.textContent = '暂无会话';
    el.chatConvTitle.title = '';
  }
  renderEmptyConversation();
  setChatInputEnabled(false, '当前开发项暂无会话，请先点击「新建会话」');
  renderConversationsList();
  renderTopicBinding();
  renderTaskDetailSidebar();
  if (window.ibpcMobile) window.ibpcMobile.showList();
  else document.body.classList.remove('m-conv-chat', 'm-conv-detail');
  persistUIState();
}

// 选定任务：同步顶部/详情，并切换到该任务最新会话；无会话时显示空态
function selectTask(taskId, opts = {}) {
  const task = taskId ? state.tasks.find(t => t.id === taskId) : null;
  if (taskId && !task) return;

  state.selectedTaskId = task ? task.id : '';
  state.selectedTask = task;
  syncChatTopTaskInfo(task);
  renderTaskDetailSidebar();
  filterAndRenderConversations();

  if (opts.openLatestConv !== false) {
    const latest = latestConvOf(convsOfTask(task));
    if (latest) {
      if (latest.id !== state.selectedConvId) selectConversation(latest.id);
      else if (window.ibpcMobile) window.ibpcMobile.showChat();
    } else {
      showNoConversationState();
    }
  }
  persistUIState();
}

// 同步顶部对话栏任务信息 (极简置顶 bar，避免重叠挤压)
function syncChatTopTaskInfo(task) {
  document.getElementById('chatAssigneeMeta').title = task
    ? '会话协同人员：关联开发项的负责人'
    : '会话协同人员范围：当前项目协同群的全体研发成员';
  if (task) {
    if (el.chatTaskCode) {
      el.chatTaskCode.textContent = taskNo(task) || '-';
      el.chatTaskCode.style.display = 'inline-flex';
    }
    if (el.chatTaskModule) {
      el.chatTaskModule.textContent = task.module || '通用模块';
      el.chatTaskModule.style.display = 'inline-flex';
    }
    if (el.chatTaskAssignee) {
      const rawAssignee = task.assignee || '未分配';
      const assignees = rawAssignee.split(',').map(s => s.trim()).filter(Boolean);
      if (assignees.length > 0) {
        el.chatTaskAssignee.innerHTML = assignees.map(name => {
          let avatarUrl = '';
          if (Array.isArray(task.assignee_users)) {
            const match = task.assignee_users.find(u => u.name === name);
            if (match && match.avatar_url) avatarUrl = match.avatar_url;
          }
          if (!avatarUrl) avatarUrl = getUserAvatar(name);
          return `
            <span class="chat-assignee-pill" title="${escapeHTML(name)}">
              ${avatarImgHTML(avatarUrl, name, 'chat-assignee-avatar-img', 'chat-assignee-fallback')}
              <span class="chat-assignee-name">${escapeHTML(name)}</span>
            </span>
          `;
        }).join(' ');
      } else {
        el.chatTaskAssignee.textContent = '未分配';
      }
    }
    const stText = taskStatusText(task);
    const stCls = statusCatClass(taskStatusCategory(task));
    if (el.chatTaskStatusBadge) {
      el.chatTaskStatusBadge.textContent = stText;
      el.chatTaskStatusBadge.className = `status-badge-sm ${stCls}`;
    }
    if (el.detailTaskStatusBadge) {
      el.detailTaskStatusBadge.textContent = stText;
      el.detailTaskStatusBadge.className = `status-badge-sm ${stCls}`;
    }
    if (el.chatStatusSelect) {
      el.chatStatusSelect.innerHTML = statusOptionsHTML(stText);
      el.chatStatusSelect.value = stText;
      el.chatStatusSelect.disabled = state.statusOptions.length === 0 || statusUpdating.has(task.id);
      el.chatStatusSelect.title = state.statusOptions.length === 0
        ? '未能获取多维表格「开发状态」选项，暂不可修改'
        : '修改开发状态并回写多维表格「开发清单」';
    }
  } else {
    // 通用协同模式 (无关联开发项)；只关联了可配置清单条目时按清单显示，不再标成「通用协同 / 自由问答」
    const srcItems = convSourceItems(currentConv());
    const srcLists = [...new Set(srcItems.map(it => it.list_id))];
    if (el.chatTaskCode) {
      el.chatTaskCode.textContent = !srcItems.length ? '通用协同' : srcLists.length === 1 ? listNameOf(srcLists[0]) : '清单条目';
      el.chatTaskCode.style.display = 'inline-flex';
    }
    if (el.chatTaskModule) {
      el.chatTaskModule.textContent = '自由问答';
      el.chatTaskModule.style.display = srcItems.length ? 'none' : 'inline-flex';
    }
    if (el.chatTaskAssignee) {
      el.chatTaskAssignee.textContent = '全体研发团队';
    }
    if (el.chatTaskStatusBadge) {
      el.chatTaskStatusBadge.textContent = '自由交流';
      el.chatTaskStatusBadge.className = 'status-badge-sm st-in_progress';
    }
    if (el.detailTaskStatusBadge) {
      el.detailTaskStatusBadge.textContent = '自由交流';
      el.detailTaskStatusBadge.className = 'status-badge-sm st-in_progress';
    }
    if (el.chatStatusSelect) {
      el.chatStatusSelect.innerHTML = '<option value="">—</option>';
      el.chatStatusSelect.disabled = true;
    }
  }
}

// 「切换聚焦」的候选：当前会话已绑定开发项时只在这些项之间切换；未绑定时可选全部
function focusTaskCandidates() {
  const conv = currentConv();
  const bound = conv ? boundTasksOfConv(conv) : [];
  return bound.length ? { tasks: bound, bound: true } : { tasks: state.tasks || [], bound: false };
}

function focusTaskOptionsHTML() {
  const { tasks, bound } = focusTaskCandidates();
  return `
    ${bound ? '' : '<option value="">通用协同 · 不关联条目（自由问答）</option>'}
    ${tasks.map(t => `<option value="${escapeHTML(t.id)}">[${escapeHTML(taskNo(t))}] ${escapeHTML(t.title)}</option>`).join('')}
  `;
}

function defaultDetailSelection(conv) {
  const boundItems = convAllBoundItems(conv);
  if (boundItems.length) {
    const devMatch = boundItems[0].list_id === DEV_LIST_ID && state.selectedTaskId && boundItems.some(it => it.record_id === state.selectedTaskId);
    return {
      listId: boundItems[0].list_id,
      recordId: devMatch ? state.selectedTaskId : boundItems[0].record_id,
    };
  }
  if (state.selectedTaskId) return { listId: DEV_LIST_ID, recordId: state.selectedTaskId };
  const firstListId = (dispListOptions()[0]?.id) || DEV_LIST_ID;
  const firstCand = candidatesOfList(firstListId)[0];
  return { listId: firstListId, recordId: firstCand ? firstCand.record_id : '' };
}

function ensureDetailSelection(conv) {
  const sig = conv ? `${conv.id}|${convBindSig(conv)}` : '';
  const opts = dispListOptions();
  if (sig !== state.detailBindSig) {
    state.detailConvId = conv?.id || '';
    state.detailBindSig = sig;
    const def = defaultDetailSelection(conv);
    state.detailListId = def.listId;
    state.detailRecordId = def.recordId;
  }
  if (!state.detailListId || (!opts.some(o => o.id === state.detailListId) && !glDef(state.detailListId))) {
    state.detailListId = (opts[0]?.id) || DEV_LIST_ID;
  }
  const cands = candidatesOfList(state.detailListId);
  if (state.detailRecordId && cands.length && !cands.some(c => c.record_id === state.detailRecordId)) {
    const boundMatch = convAllBoundItems(conv).find(it => it.list_id === state.detailListId && cands.some(c => c.record_id === it.record_id));
    state.detailRecordId = boundMatch ? boundMatch.record_id : cands[0].record_id;
  } else if (!state.detailRecordId && cands.length && convAllBoundItems(conv).some(it => it.list_id === state.detailListId)) {
    state.detailRecordId = convAllBoundItems(conv).find(it => it.list_id === state.detailListId).record_id;
  }
}

function focusTaskSelectHTML() {
  const conv = currentConv();
  ensureDetailSelection(conv);
  const opts = dispListOptions();
  const listId = state.detailListId || DEV_LIST_ID;
  if (!opts.some(o => o.id === listId)) opts.push({ id: listId, name: listNameOf(listId) });
  const cands = candidatesOfList(listId);
  const boundSet = new Set(convAllBoundItems(conv).filter(it => it.list_id === listId).map(it => it.record_id));
  const sorted = [...cands].sort((a, b) => (boundSet.has(b.record_id) ? 1 : 0) - (boundSet.has(a.record_id) ? 1 : 0));
  const itemOptions = sorted.length
    ? (boundSet.size ? '' : '<option value="">请选择条目查看详情…</option>') + sorted.map(c => {
        const prefix = boundSet.has(c.record_id) ? '★ ' : '';
        const code = c._code ? `[${c._code}] ` : '';
        return `<option value="${escapeHTML(c.record_id)}"${c.record_id === state.detailRecordId ? ' selected' : ''}>${escapeHTML(prefix + code + (c.title || '（无标题）'))}</option>`;
      }).join('')
    : '<option value="">当前清单暂无条目</option>';
  return `
    <div class="detail-bind-wrap detail-focus-stack">
      <div>
        <label class="detail-bind-label" for="detailListSelect">选择清单</label>
        <select id="detailListSelect" class="detail-bind-select" data-detail-list="1" title="从项目配置的清单中选择">
          ${opts.map(o => `<option value="${escapeHTML(o.id)}"${o.id === listId ? ' selected' : ''}>${escapeHTML(o.name)}</option>`).join('')}
        </select>
      </div>
      <div>
        <label class="detail-bind-label" for="detailItemSelect">选择条目</label>
        <select id="detailItemSelect" class="detail-bind-select" data-detail-item="1" title="选择后显示该清单条目全部显示字段"${sorted.length ? '' : ' disabled'}>
          ${itemOptions}
        </select>
      </div>
    </div>`;
}

function syncFocusTaskSelect() {
  const listSel = document.getElementById('detailListSelect');
  const itemSel = document.getElementById('detailItemSelect');
  if (listSel && document.activeElement !== listSel) listSel.value = state.detailListId || DEV_LIST_ID;
  if (itemSel && document.activeElement !== itemSel) itemSel.value = state.detailRecordId || '';
}

function onDetailListChange(nextListId) {
  const listId = nextListId || DEV_LIST_ID;
  state.detailListId = listId;
  const conv = currentConv();
  const boundMatch = convAllBoundItems(conv).find(it => it.list_id === listId);
  const cands = candidatesOfList(listId);
  if (boundMatch) state.detailRecordId = boundMatch.record_id;
  else state.detailRecordId = cands[0]?.record_id || '';
  renderTaskDetailSidebar({ force: true });
  if (listId !== DEV_LIST_ID && !(state.listItems || []).some(it => it.list_id === listId)) {
    void loadListItems().then(() => renderTaskDetailSidebar());
  }
}

function onDetailItemChange(nextRecordId) {
  state.detailRecordId = nextRecordId || '';
  if (state.detailListId === DEV_LIST_ID && state.detailRecordId) {
    const t = (state.tasks || []).find(x => x.id === state.detailRecordId);
    if (t) {
      state.selectedTaskId = t.id;
      state.selectedTask = t;
      syncChatTopTaskInfo(t);
    }
  }
  renderTaskDetailSidebar({ force: true });
}

// 填充新建会话弹窗与右侧「切换聚焦」下拉（首项：不关联开发项）
function populateConvTaskDropdown() {
  syncFocusTaskSelect();
  if (el.dispTaskSelect) {
    el.dispTaskSelect.innerHTML = `
      <option value="">不关联（通用协同 / 自由问答）</option>
      ${state.tasks.map(t => `<option value="${escapeHTML(t.id)}">[${escapeHTML(taskNo(t))}] ${escapeHTML(t.title)}</option>`).join('')}
    `;
    el.dispTaskSelect.value = state.selectedTaskId || '';
  }
}

// 会话是否与当前登录人相关：本人发起的
function convIsMine(conv) {
  const u = state.sessionUser;
  if (!u || !conv) return false;
  if (u.open_id && conv.creator_id) return conv.creator_id === u.open_id;
  return !!(u.name && conv.creator_name === u.name);
}

const CONV_ONLY_MINE_KEY = 'ibpc_conv_only_mine';
function loadConvOnlyMine() {
  try { state.convOnlyMine = localStorage.getItem(CONV_ONLY_MINE_KEY) === '1'; } catch (e) { state.convOnlyMine = false; }
  const cb = document.getElementById('convOnlyMine');
  if (cb) cb.checked = state.convOnlyMine;
}

// 当前筛选下这条会话会不会出现在左侧列表里
function convMatchesActiveFilter(conv) {
  if (!conv) return false;
  if (state.convOnlyMine && !convIsMine(conv)) return false;
  if (state.convFilter === 'general') return isGeneralConv(conv);
  if (state.convFilter === 'current') {
    if (!state.selectedTaskId) return false;
    return convHasTask(conv, state.selectedTask || { id: state.selectedTaskId });
  }
  return true;
}

// 加载全量群话题会话列表
async function loadAllConversations(prefetched) {
  try {
    const res = (prefetched && await prefetched) || await apiFetch('/api/conversations');
    const { json } = res;
    if (json.code === 0 && Array.isArray(json.data)) {
      state.allConversations = json.data.map(c => (c.id === state.selectedConvId ? { ...c, has_new: false } : c));
      filterAndRenderConversations();

      // 已选会话不在了：首次进入时丢掉这个 ID，按当前筛选回退到最新一条；使用中则清空对话。
      if (state.selectedConvId && !state.allConversations.some(c => c.id === state.selectedConvId)) {
        if (!state.initialConvChosen) state.selectedConvId = null;
        else showNoConversationState();
      }

      // 首次进入：有上次打开的会话就回到那条，否则选当前筛选下最新的一条（不因新消息标记优先）。
      if (!state.initialConvChosen) {
        state.initialConvChosen = true;
        if (state.selectedConvId && state.allConversations.some(c => c.id === state.selectedConvId)) {
          const opening = selectConversation(state.selectedConvId);
          // 会话还在，但当前筛选把它藏起来了（例如开发项已经没了）：改到能看见它的筛选。
          const opened = state.allConversations.find(c => c.id === state.selectedConvId);
          if (opened && !convMatchesActiveFilter(opened)) {
            setConvFilter(isGeneralConv(opened) ? 'general' : 'all');
          }
          filterAndRenderConversations();
          void opening;
        } else if (!state.selectedConvId) {
          if (state.conversations.length > 0) {
            const latest = [...state.conversations].sort((a, b) =>
              convActivityTime(b) - convActivityTime(a))[0];
            // 没有存过位置时，不要因为这次自动选中就把默认视图写进存储。
            selectConversation(latest.id, { persist: false });
          } else {
            showNoConversationState();
          }
        }
      }
    }
  } catch (err) {
    console.error('加载会话失败:', err);
    // A member removed from the Feishu group must not keep the last locally
    // rendered thread visible after the next protected API check.
    state.allConversations = [];
    state.conversations = [];
    state.selectedConvId = null;
    filterAndRenderConversations();
    showNoConversationState();
    if (err.status === 403) showToast('你不在当前项目的飞书群中，无法查看会话及附件', 'error');
    else showToast('暂时无法验证飞书群权限，请重新授权或重试', 'error');
  }
}

function convSearchTokens(raw) {
  const q = String(raw || '').trim().toLowerCase();
  if (!q) return [];
  return q.split(/\s+/).filter(Boolean).slice(0, 8);
}

function convOwnerSearchName(c) {
  if (!c) return '';
  if (convTaskIds(c).length) {
    const task = (state.tasks || []).find(t => t.id === convTaskIds(c)[0]);
    if (task && task.assignee) return String(task.assignee);
  }
  return String(c.creator_name || c.sender_name || '');
}

function convMatchesLocalQuery(c, tokens) {
  if (!tokens.length) return true;
  const parts = [
    convTitleOf(c),
    convBoundCodes(c).join(' '),
    convSourceItems(c).map(srcItemText).join(' '),
    convOwnerSearchName(c),
    c.group_name || '',
  ];
  const hay = parts.join(' ').toLowerCase();
  return tokens.every(tok => hay.includes(tok));
}

function highlightSearchHTML(text, tokens) {
  const raw = String(text || '');
  if (!raw || !tokens || !tokens.length) return escapeHTML(raw);
  const lower = raw.toLowerCase();
  const ranges = [];
  for (const tok of tokens) {
    if (!tok) continue;
    let pos = 0;
    while (pos < lower.length) {
      const idx = lower.indexOf(tok, pos);
      if (idx === -1) break;
      ranges.push([idx, idx + tok.length]);
      pos = idx + tok.length;
    }
  }
  if (!ranges.length) return escapeHTML(raw);
  ranges.sort((a, b) => a[0] - b[0] || a[1] - b[1]);
  const merged = [];
  for (const r of ranges) {
    if (!merged.length || r[0] > merged[merged.length - 1][1]) {
      merged.push([...r]);
    } else if (r[1] > merged[merged.length - 1][1]) {
      merged[merged.length - 1][1] = r[1];
    }
  }
  let out = '';
  let cursor = 0;
  for (const [s, e] of merged) {
    if (s > cursor) out += escapeHTML(raw.slice(cursor, s));
    out += `<mark class="conv-search-mark">${escapeHTML(raw.slice(s, e))}</mark>`;
    cursor = e;
  }
  if (cursor < raw.length) out += escapeHTML(raw.slice(cursor));
  return out;
}

function setConvSearchOpen(open, { focus = false } = {}) {
  const next = !!open;
  state.convSearchOpen = next;
  if (el.convSearchBox) el.convSearchBox.hidden = !next;
  if (el.btnNewConvThread) el.btnNewConvThread.hidden = next;
  if (el.btnToggleConvSearch) {
    el.btnToggleConvSearch.hidden = next;
    el.btnToggleConvSearch.setAttribute('aria-expanded', next ? 'true' : 'false');
  }
  if (next && focus && el.convSearchInput) {
    el.convSearchInput.focus();
    el.convSearchInput.select();
  }
}

function clearConvSearch({ render = true, collapse = true } = {}) {
  clearTimeout(state.convSearchTimer);
  state.convSearchTimer = null;
  state.convSearchSeq++;
  state.convSearchQuery = '';
  state.convSearchHits = {};
  if (el.convSearchInput) el.convSearchInput.value = '';
  if (collapse) setConvSearchOpen(false);
  if (render) filterAndRenderConversations();
}

function scheduleConvBodySearch(query) {
  clearTimeout(state.convSearchTimer);
  state.convSearchTimer = null;
  const trimmed = String(query || '').trim();
  const seq = ++state.convSearchSeq;
  if (!trimmed) {
    state.convSearchHits = {};
    filterAndRenderConversations();
    return;
  }
  state.convSearchTimer = setTimeout(async () => {
    try {
      const { json } = await apiFetch('/api/conversation-search?q=' + encodeURIComponent(trimmed));
      if (seq !== state.convSearchSeq) return;
      const hitMap = {};
      if (json.code === 0 && Array.isArray(json.data)) {
        for (const h of json.data) {
          if (h && h.conversation_id) hitMap[h.conversation_id] = h;
        }
      }
      state.convSearchHits = hitMap;
      filterAndRenderConversations();
    } catch (err) {
      if (seq === state.convSearchSeq) {
        console.warn('会话正文搜索失败:', err);
      }
    }
  }, 250);
}

// 根据当前 Filter Tab 与选定任务筛选会话
function filterAndRenderConversations() {
  const filter = state.convFilter || 'all';

  if (filter === 'all') {
    state.conversations = [...state.allConversations];
  } else if (filter === 'current') {
    if (state.selectedTaskId) {
      const focus = state.selectedTask || { id: state.selectedTaskId };
      state.conversations = state.allConversations.filter(c => convHasTask(c, focus));
    } else {
      state.conversations = [];
    }
  } else if (filter === 'general') {
    state.conversations = state.allConversations.filter(isGeneralConv);
  }

  if (state.convOnlyMine) state.conversations = state.conversations.filter(convIsMine);
  const searchTokens = convSearchTokens(state.convSearchQuery);
  if (searchTokens.length) {
    state.conversations = state.conversations.filter(
      c => convMatchesLocalQuery(c, searchTokens) || !!(state.convSearchHits && state.convSearchHits[c.id])
    );
  } else {
    // 主列表默认隐藏已归档；搜索时仍可命中并展示（查看不自动取消归档）
    state.conversations = state.conversations.filter(c => !c.archived);
  }
  state.conversations = sortConvsDesc(state.conversations);

  if (el.convListCountBadge) {
    el.convListCountBadge.textContent = state.conversations.length;
  }

  renderConversationsList();
  if (document.getElementById('settingsPaneArchives')?.classList.contains('active')) {
    renderArchivesPane();
  }
  const open = currentConv();
  const bindSig = convBindSig(open);
  if (bindSig !== state.openBindSig) renderTaskDetailSidebar();
  renderTopicBinding();
}

function conversationOwner(c) {
  const taskId = convTaskIds(c)[0];
  const task = taskId && (state.tasks || []).find(t => t.id === taskId);
  const assignee = String(task?.assignee || '').split(/[,，]/)[0].trim();
  const creator = String(c.creator_name || c.sender_name || '').trim();
  const firstUser = c.id === state.selectedConvId
    ? state.messages?.find(m => m.sender_type === 'user' && m.sender_name)
    : null;
  const ownerName = (assignee !== '-' && assignee) || creator || firstUser?.sender_name || '';
  let ownerAvatar = Array.isArray(task?.assignee_users)
    ? task.assignee_users.find(u => u.name === ownerName)?.avatar_url
    : '';
  if (!ownerAvatar && ownerName === creator) {
    ownerAvatar = c.creator_avatar || getUserAvatar(c.creator_id) || (c.sender_name === ownerName ? c.sender_avatar : '');
  }
  if (!ownerAvatar && ownerName === firstUser?.sender_name) ownerAvatar = firstUser.sender_avatar;
  if (!ownerAvatar && ownerName !== '我') ownerAvatar = getUserAvatar(ownerName);
  if (!ownerAvatar && ownerName && ownerName === getMyName()) {
    ownerAvatar = state.userAuth?.avatar_url || state.sessionUser?.avatar_url || '';
  }
  return { ownerName: ownerName || '未知', ownerAvatar };
}

// 渲染会话页面左侧列表 (严格对齐飞书原生群话题列表样式：头像/红点/新回复/回复数/附件/群聊标签)
function renderConversationsList(force = false) {
  const searchTokens = convSearchTokens(state.convSearchQuery);
  const hitEntries = state.conversations.map(c => {
    const h = state.convSearchHits && state.convSearchHits[c.id];
    return h ? [h.match_count, h.snippet] : null;
  });
  // 轮询时列表无变化或用户正在选择列表文字，跳过重绘
  const sig = JSON.stringify([
    state.convFilter, state.selectedConvId, state.selectedTaskId, state.tasks.length,
    state.convSearchQuery, hitEntries,
    Object.keys(state.userAvatars || {}).length, state.userAuth?.avatar_url, state.sessionUser?.avatar_url,
    state.conversations.map(c => [c.id, convTitleOf(c), (state.convPins || {})[c.id] || 0, c.message_count, c.last_message_at, !!c.has_new, !!c.archived, c.archived_at || 0, convBindSig(c), c.creator_name, c.creator_avatar]),
  ]);
  if (!force && sig === state.convListSig) return;
  if (!force && hasSelectionIn(el.convThreadsList)) return;
  state.convListSig = sig;

  if (state.conversations.length === 0) {
    const qText = String(state.convSearchQuery || '').trim();
    if (searchTokens.length) {
      el.convThreadsList.innerHTML = `
        <div class="empty-state-sm">
          ${ICONS.inbox}
          <div class="empty-title">未找到包含「${escapeHTML(qText)}」的会话</div>
          <div class="empty-desc">可换个关键词，或清空搜索查看全部话题</div>
          <button type="button" class="btn btn-secondary btn-sm conv-empty-clear-btn" data-conv-search-clear="1">清空搜索</button>
        </div>
      `;
      return;
    }
    let emptyTip = '暂无关联群话题';
    if (state.convFilter === 'current') {
      const code = taskNo(state.selectedTask) || '当前开发项';
      emptyTip = `【${code}】暂无关联群话题`;
    } else if (state.convFilter === 'general') {
      emptyTip = '暂无通用问答会话';
    }
    el.convThreadsList.innerHTML = `
      <div class="empty-state-sm">
        ${ICONS.inbox}
        <div class="empty-title">${escapeHTML(emptyTip)}</div>
        <div class="empty-desc">点击上方「新建会话」即可发起飞书协同讨论</div>
      </div>
    `;
    return;
  }

  el.convThreadsList.innerHTML = state.conversations.map(c => {
    const isActive = c.id === state.selectedConvId ? 'active' : '';
    const timeStr = escapeHTML(formatTime(c.last_message_at || c.updated_at || c.created_at));
    // 新消息标记：后端低频检查（只比对话题最新一条消息）得出；当前打开的会话不显示
    const hasNew = !!c.has_new && c.id !== state.selectedConvId;
    const pinned = !!(state.convPins && state.convPins[c.id]);
    const archived = !!c.archived;

    const { ownerName, ownerAvatar } = conversationOwner(c);
    const avatarHTML = avatarImgHTML(ownerAvatar, ownerName, 'thread-avatar-img', 'thread-avatar-fallback', 'div');

    // 第一行红点 + 第二行「新消息」徽章（仅有新消息且非当前打开的会话）
    const unreadDotHTML = hasNew ? `<span class="thread-unread-dot" title="有新消息"></span>` : '';
    const newReplyBadgeHTML = hasNew ? `<span class="pill-new-reply">新消息</span>` : '';
    const archivedMarkHTML = archived ? '<span class="thread-archived-mark" title="已归档">已归档</span>' : '';

    // 消息数（真实字段）
    const msgCount = Number(c.message_count) || 0;
    const bindCodes = convIsBound(c) ? convBoundCodes(c) : [];
    const bindPill = bindCodes.length
      ? `<span class="thread-bind-pill" title="绑定开发项 ${escapeHTML(bindCodes.join('、'))}">${escapeHTML(bindCodes.length > 1 ? `${bindCodes[0]} +${bindCodes.length - 1}` : bindCodes[0])}</span>`
      : '';

    // 附件数：仅后端提供真实字段时显示
    const attachCount = Number(c.attachment_count);
    const attachPillHTML = Number.isFinite(attachCount) && attachCount > 0
      ? `<span class="thread-attach-pill">${ICONS.clip}${attachCount}</span>`
      : '';

    // 群聊标签：仅后端提供 group_name 时显示
    const groupTagHTML = c.group_name
      ? `<div class="thread-row-bottom"><span class="thread-group-pill">${escapeHTML(c.group_name)}</span></div>`
      : '';

    const srcItems = convSourceItems(c);
    const srcAll = srcItems.map(srcItemText).join('\n');
    const srcPill = srcItems.slice(0, 2).map(it => `<span class="thread-bind-pill thread-src-pill" title="关联条目：\n${escapeHTML(srcAll)}">${escapeHTML(srcItemText(it))}</span>`).join('')
      + (srcItems.length > 2 ? `<span class="thread-bind-pill thread-src-pill" title="${escapeHTML(srcAll)}">+${srcItems.length - 2}</span>` : '');
    const rawTitle = convTitleOf(c);
    const titleHTML = searchTokens.length ? highlightSearchHTML(rawTitle, searchTokens) : escapeHTML(rawTitle);
    const bodyHit = searchTokens.length && state.convSearchHits ? state.convSearchHits[c.id] : null;
    const hitSnippetHTML = bodyHit && bodyHit.snippet
      ? `<div class="thread-search-snippet" title="${escapeHTML(bodyHit.snippet)}">命中 ${Number(bodyHit.match_count) || 1} 条消息：${highlightSearchHTML(bodyHit.snippet, searchTokens)}</div>`
      : '';
    return `
      <div class="thread-item ${isActive}${hasNew ? ' has-new' : ''}${pinned ? ' is-pinned' : ''}${archived ? ' is-archived' : ''}" data-id="${escapeHTML(c.id)}" data-conv-id="${escapeHTML(c.id)}" role="button" tabindex="0" aria-label="${escapeHTML(rawTitle)}，右键或长按显示会话操作">
        <div class="thread-avatar-box">
          ${avatarHTML}
        </div>
        <div class="thread-content">
          <div class="thread-row-top">
            <div class="thread-title-wrap">
              ${unreadDotHTML}
              ${pinned ? '<span class="thread-pinned-mark" title="已置顶">置顶</span>' : ''}
              ${archivedMarkHTML}
              <span class="thread-title" title="${escapeHTML(rawTitle)}">${titleHTML}</span>
            </div>
          </div>
          <div class="thread-row-mid">
            ${newReplyBadgeHTML}
            <span class="thread-sender-name">${escapeHTML(ownerName)}</span>
            ${bindPill}${srcPill}
            <span class="thread-reply-pill">${msgCount} 条消息</span>
            ${attachPillHTML}
            <span class="thread-time">${timeStr}</span>
          </div>
          ${groupTagHTML}
          ${hitSnippetHTML}
        </div>
      </div>
    `;
  }).join('');
}

// 选中某个会话 (支持自动同步顶部任务下拉与右侧详情面板)
function paintConversationMessages(convId) {
  const cached = state.messageCache[convId];
  if (Array.isArray(cached)) {
    state.messages = cached;
    renderMessages({ stickToBottom: true });
    return;
  }
  // 没有内存缓存时不要先画「正在读取本地消息」再换成消息，那一下空白最明显。
  state.messages = [];
  state.msgRenderSig = '';
  state.renderedConvId = '';
  state.renderedStart = 0;
  state.renderedEnd = 0;
  state.historyArmed = false;
  if (state.msgObserver) {
    state.msgObserver.disconnect();
    state.msgObserver = null;
  }
  if (el.messageStream) el.messageStream.replaceChildren();
}

// 后台增量同步完成后补拉一次本地结果。两次覆盖「飞书一页 50 条」常见耗时，不额外打飞书（4 秒节流内只读缓存）。
function scheduleIncrementalRefresh(convId) {
  clearTimeout(state.incrementalTimer);
  clearTimeout(state.incrementalTimer2);
  const fire = () => {
    if (state.selectedConvId === convId && !document.hidden) {
      loadConversationMessages(convId, true);
    }
  };
  state.incrementalTimer = setTimeout(fire, 800);
  state.incrementalTimer2 = setTimeout(fire, 2200);
}

// 输入框高度随内容自适应：最少一行，最高到屏幕 45%（超过后框内滚动），发送/清空后自动收回
// 展开模式：输入框固定为较高的编辑区（约屏幕 55%），框内滚动；Esc、再点按钮或发送后收起
function setInputExpanded(on) {
  state.inputExpanded = !!on;
  const panel = document.querySelector('.chat-input-panel');
  if (panel) panel.classList.toggle('is-expanded', state.inputExpanded);
  const btn = document.getElementById('btnExpandInput');
  if (btn) {
    btn.setAttribute('aria-pressed', String(state.inputExpanded));
    btn.title = state.inputExpanded ? '收起输入框（Esc）' : '展开输入框（Esc 收起）';
    btn.setAttribute('aria-label', btn.title);
  }
  autoGrowChatInput();
  if (el.chatInput && !el.chatInput.disabled) el.chatInput.focus();
}
function observeChatScrollbar(stream) {
  const wrapper = stream.closest('.chat-body-wrapper');
  const observer = new ResizeObserver(() => {
    if (!stream.offsetWidth) return;
    const gutter = (stream.offsetWidth - stream.clientWidth) / 2;
    wrapper.style.setProperty('--chat-scroll-gutter', gutter + 'px');
  });
  observer.observe(stream);
}

function autoGrowChatInput() {
  const ta = el.chatInput;
  if (!ta) return;
  if (state.inputExpanded) {
    ta.style.height = Math.max(200, Math.round(window.innerHeight * 0.55)) + 'px';
    ta.style.overflowY = 'auto';
    return;
  }
  ta.style.height = 'auto';
  const max = Math.min(320, Math.round(window.innerHeight * 0.45));
  const h = Math.min(ta.scrollHeight, max);
  ta.style.height = h + 'px';
  ta.style.overflowY = ta.scrollHeight > max ? 'auto' : 'hidden';
}

// ---- 输入框草稿：每个会话各一份（文字 + 待发附件），只存页面内存，关闭/刷新页面即丢 ----
// state.draftConvId = 输入框此刻显示的是哪个会话的草稿
function syncDraftTo(convId) {
  const owner = state.draftConvId || '';
  const next = convId || '';
  if (owner === next) return;
  if (!state.drafts) state.drafts = {};
  if (owner) {
    const text = el.chatInput ? el.chatInput.value : '';
    if (text || pendingFiles.length || pendingRefs.length) state.drafts[owner] = { text, files: pendingFiles.slice(), refs: pendingRefs.slice() };
    else delete state.drafts[owner];
  }
  const d = (next && state.drafts[next]) || { text: '', files: [], refs: [] };
  if (el.chatInput) { el.chatInput.value = d.text; autoGrowChatInput(); }
  pendingFiles = d.files.slice();
  pendingRefs = (d.refs || []).slice();
  renderAttachChips();
  state.draftConvId = next;
}

async function selectConversation(convId, opts = {}) {
  if (!convId) return;
  const switched = state.selectedConvId !== convId;
  syncDraftTo(convId);
  state.selectedConvId = convId;
  if (switched) closeConvContextMenu();
  if (switched) {
    clearTimeout(state.incrementalTimer);
    clearTimeout(state.incrementalTimer2);
    paintConversationMessages(convId);
  }
  setChatInputEnabled(true);
  const conv = (state.allConversations || []).find(c => c.id === convId) || (state.conversations || []).find(c => c.id === convId);
  // 打开即清除新消息标记（后端在 GET messages 时同步清除）
  if (conv) conv.has_new = false;
  (state.conversations || []).forEach(c => { if (c.id === convId) c.has_new = false; });

  if (conv) {
    if (el.chatConvTitle) {
      if (!state.titleEditing) {
        el.chatConvTitle.textContent = convTitleOf(conv);
        el.chatConvTitle.title = convTitleOf(conv) + '（点击修改）';
      }
    }

    // 自动将顶部任务切换器与右侧详情面板同步至会话关联的任务（按 task_id，退回按开发编号匹配）
    const convTask = taskOfConv(conv);
    if (convTask) {
      state.selectedTaskId = convTask.id;
      state.selectedTask = convTask;
      syncChatTopTaskInfo(convTask);
      renderTaskDetailSidebar();
    } else if (hasTaskIdConv(conv)) {
      // 关联的开发项不在当前清单里：保持原有行为，按会话的主开发项显示
      state.selectedTaskId = convTaskIds(conv)[0];
      state.selectedTask = null;
      syncChatTopTaskInfo(null);
      renderTaskDetailSidebar();
    } else {
      // 通用协同会话
      state.selectedTaskId = '';
      state.selectedTask = null;
      syncChatTopTaskInfo(null);
      renderTaskDetailSidebar();
    }
  }

  document.querySelectorAll('.thread-item').forEach(el => {
    el.classList.toggle('active', el.dataset.id === convId);
  });

  if (opts.persist !== false) persistUIState();

  if (WS.tab === 'workspace') renderWorkspace();
  renderTopicBinding();
  await loadConversationMessages(convId, false);
  if (state.selectedConvId !== convId) return;
  renderConversationsList();
  renderTopicBinding();
  // 人还停在清单或配置时，不要把手机布局切进对话层。
  if (state.currentView === 'conversations') {
    if (window.ibpcMobile) window.ibpcMobile.showChat();
    else document.body.classList.add('m-conv-chat');
  }
}
window.selectConversation = selectConversation;

// 渲染会话页面列 4: 最右侧开发项详情信息面板
function detailHasDirtyEdits() {
  if (!el.detailPanelBody || !state.detailInlineInitial?.values) return false;
  let dirty = false;
  el.detailPanelBody.querySelectorAll('[data-detail-edit-name]').forEach(inp => {
    const name = inp.dataset.detailEditName;
    if (inp.value !== (state.detailInlineInitial.values[name] ?? '')) dirty = true;
  });
  return dirty;
}

function renderTaskDetailSidebar(opts = {}) {
  if (!el.detailPanelBody) return;
  if (WS.tab === 'workspace') renderWorkspace();
  const curConv = currentConv();
  const sameConv = (curConv?.id || '') === state.detailConvId;
  const editingField = (document.activeElement?.matches?.('[data-detail-edit-name], .person-picker-search') && el.detailPanelBody.contains(document.activeElement))
    || !!el.detailPanelBody.querySelector('.person-picker-pop:not([hidden])');
  if (!opts.force && sameConv && (editingField || detailHasDirtyEdits())) return;

  const selectorHTML = focusTaskSelectHTML();
  const listId = state.detailListId || DEV_LIST_ID;
  const recordId = state.detailRecordId || '';
  if (!recordId) {
    state.detailInlineInitial = null;
    const conv = currentConv();
    const isBound = convIsBound(conv);
    el.detailPanelBody.innerHTML = selectorHTML + (isBound ? `
      <div class="detail-card"><div class="text-weak">请在上方选择需要查看或编辑的条目</div></div>
    ` : `
      <div class="detail-general-banner">
        <span class="detail-general-icon">${ICONS.spark}</span>
        <span class="detail-general-title">通用协同 / 自由问答</span>
        <p class="detail-general-desc">
          当前处于无任务绑定的通用协同模式，也可在上方选择项目清单中的任意条目查看显示字段或直接编辑。
        </p>
      </div>
    `);
    syncFocusTaskSelect();
    return;
  }

  let topicsHTML = '';
  if (listId === DEV_LIST_ID) {
    const task = (state.tasks || []).find(t => t.id === recordId);
    if (task) {
      const taskConvs = convsOfTask(task);
      const taskTopicsHTML = taskConvs.length > 0
        ? taskConvs.map(c => `
            <div class="detail-topic-pill ${c.id === state.selectedConvId ? 'active' : ''}" data-conv-id="${escapeHTML(c.id)}" title="${escapeHTML(convTitleOf(c))}">
              <span class="topic-title">${escapeHTML(convTitleOf(c))}</span>
              <span class="topic-count">${Number(c.message_count) || 0} 条</span>
            </div>
          `).join('')
        : '<div class="text-weak">暂未发起该项的群话题</div>';
      topicsHTML = `
        <div class="detail-card">
          <div class="detail-card-title">
            <span>关联群话题 (${taskConvs.length})</span>
            <button class="detail-btn-copy" type="button" data-action="open-dispatch">+ 新建会话</button>
          </div>
          <div class="detail-topics-list">${taskTopicsHTML}</div>
        </div>`;
    }
  }

  const curConvForSnap = currentConv();
  const snapBarHTML = (curConvForSnap && convIsBound(curConvForSnap))
    ? `<div class="detail-snapshot-bar"><span class="text-weak" style="font-size:12px;">发起时的条目存证</span><button type="button" class="btn-link-inline" data-action="view-conv-snapshot" data-conv-id="${escapeHTML(curConvForSnap.id)}">📋 查看发起时快照</button></div>`
    : '';
  el.detailPanelBody.innerHTML = selectorHTML + snapBarHTML + srcItemsDetailHTML([{ list_id: listId, record_id: recordId }]) + topicsHTML;
  syncFocusTaskSelect();
}

async function openConvSnapshotDialog(convId) {
  const dialog = document.getElementById('convSnapshotDialog');
  const meta = document.getElementById('convSnapshotMeta');
  const body = document.getElementById('convSnapshotBody');
  if (!dialog || !body || !convId) return;
  if (meta) meta.textContent = '正在读取发起时存证快照…';
  body.innerHTML = '<div class="text-weak">加载中…</div>';
  if (typeof dialog.showModal === 'function') dialog.showModal();
  try {
    const { json } = await apiFetch('/api/conversations/' + encodeURIComponent(convId) + '/snapshot');
    if (json.code !== 0) {
      if (meta) meta.textContent = '';
      body.innerHTML = `<div class="text-weak">${escapeHTML(json.msg || '读取快照失败')}</div>`;
      return;
    }
    const snap = json.data;
    if (!snap || !Array.isArray(snap.items) || !snap.items.length) {
      if (meta) meta.textContent = '';
      body.innerHTML = '<div class="text-weak">该会话没有保存条目快照（可能是早期会话或通用自由讨论）。</div>';
      return;
    }
    const ts = snap.created_at ? new Date(snap.created_at).toLocaleString('zh-CN', { hour12: false }) : '';
    if (meta) {
      meta.textContent = `生成于 ${ts}，为发起瞬间的固化存证，不受后续多维表格修改影响（${snap.list_name || snap.list_id} · 表 ${snap.table_id || '-'}）`;
    }
    body.innerHTML = snap.items.map(it => {
      const fields = it.fields || {};
      const links = it.links || {};
      const images = it.images || {};
      const allKeys = Array.from(new Set([...Object.keys(fields), ...Object.keys(links), ...Object.keys(images)]));
      const rows = allKeys.map(k => {
        let valHtml = '';
        if (links[k] && isSafeUrl(links[k])) {
          valHtml = `<a href="${escapeHTML(links[k])}" target="_blank" rel="noopener noreferrer">${escapeHTML(fields[k] || links[k])}</a>`;
        } else if (Array.isArray(images[k]) && images[k].length) {
          valHtml = `<div class="snap-img-row">` + images[k].map(img => {
            const name = escapeHTML(img.name || '附件');
            return img.url
              ? `<img class="snap-img-thumb" src="/api/media-proxy?url=${encodeURIComponent(img.url)}" alt="${name}" title="${name}" data-snap-img="${name}"/>`
              : `<span>${name}</span>`;
          }).join('') + `</div>`;
        } else {
          valHtml = escapeHTML(fields[k] || '');
        }
        return `<div class="snap-k">${escapeHTML(k)}</div><div class="snap-v">${valHtml || '-'}</div>`;
      }).join('');
      return `
        <div class="snap-item-card">
          <div class="snap-item-head">
            <span class="snap-item-title">${escapeHTML((it.code ? it.code + ' ' : '') + (it.title || '未命名条目'))}</span>
            <span class="snap-item-id">${escapeHTML(it.record_id)}</span>
          </div>
          <div class="snap-kv-list">${rows || '<div class="text-weak">无字段内容</div>'}</div>
        </div>
      `;
    }).join('');
  } catch (err) {
    if (meta) meta.textContent = '';
    body.innerHTML = `<div class="text-weak">${escapeHTML(err.message || '读取失败')}</div>`;
  }
}

// 当前元素内是否有用户选中的文字（有选区时跳过轮询重绘，避免打断复制）
function hasSelectionIn(container) {
  if (!container) return false;
  const sel = window.getSelection ? window.getSelection() : null;
  if (!sel || sel.isCollapsed || sel.rangeCount === 0) return false;
  const node = sel.getRangeAt(0).commonAncestorContainer;
  return container.contains(node);
}

function messagesSignature(convId, msgs) {
  const messages = msgs.map(m => [messageKey(m), m.card_template, m.content]);
  const queue = state.sendQueue.filter(q => q.convId === convId).map(q => q.id + ':' + q.status).join(',');
  return JSON.stringify([convId, messages, queue]);
}

// 消息区异常：清空并提示
function renderMessageLoadError(text) {
  state.messages = [];
  state.msgRenderSig = '';
  el.messageStream.innerHTML = `
    <div class="chat-empty">
      ${ICONS.inbox}
      <h3 class="empty-title">消息加载失败</h3>
      <p class="empty-desc">${escapeHTML(text)}</p>
    </div>
  `;
}

// 加载会话消息 (集成未读清除、无变化跳过重绘与智能滚动保护)
// 服务端先返回本地缓存；syncing 为 true 时后台正在增量同步，稍后补拉合并结果。
// 同一项目、会话的请求共用进行中标记。推送若落在请求期间，结束后立即重读。
const activeMessageLoads = new Map();

function currentEventProjectID() {
  return state.currentProject?.id || 'default';
}

function activeMessageLoadKey(projectID, convId) {
  return JSON.stringify([projectID, convId]);
}

async function loadConversationMessages(convId, isPolling = false, fromEvent = false, cacheOnly = fromEvent) {
  if (!convId) return;
  const projectID = currentEventProjectID();
  const key = activeMessageLoadKey(projectID, convId);
  const active = activeMessageLoads.get(key);
  if (active) {
    if (fromEvent) {
      active.dirty = true;
      if (!cacheOnly) active.syncAfterLoad = true;
    }
    // 打开会话等显式操作沿用原有刷新行为。
    if (isPolling) return active.promise;
    await active.promise;
    if (state.selectedConvId === convId && currentEventProjectID() === projectID) {
      return loadConversationMessages(convId);
    }
    return;
  }
  const load = { dirty: false, syncAfterLoad: false, promise: null };
  activeMessageLoads.set(key, load);
  load.promise = fetchConversationMessages(convId, isPolling, projectID, cacheOnly);
  try {
    await load.promise;
  } finally {
    activeMessageLoads.delete(key);
    if (load.dirty && state.selectedConvId === convId && currentEventProjectID() === projectID) {
      void loadConversationMessages(convId, true, true, !load.syncAfterLoad);
    }
  }
}

async function fetchConversationMessages(convId, isPolling, projectID, cacheOnly) {
  if (!convId) return;
  let resp;
  try {
    resp = await apiFetch(`/api/conversations/${encodeURIComponent(convId)}/messages${cacheOnly ? "?cached=1" : ""}`, { projectId: projectID });
  } catch (err) {
    console.error('获取消息失败:', err);
    if (!isPolling && currentEventProjectID() === projectID && state.selectedConvId === convId && state.messages.length === 0) renderMessageLoadError(err.message);
    return;
  }
  // 请求返回前用户已切换到其他会话：丢弃
  if (currentEventProjectID() !== projectID || state.selectedConvId !== convId) return;

  const { ok, status, json } = resp;
  if (status === 404) {
    delete state.messageCache[convId];
    state.allConversations = (state.allConversations || []).filter(conv => conv.id !== convId);
    state.conversations = (state.conversations || []).filter(conv => conv.id !== convId);
    try { localStorage.removeItem('selected_conv'); } catch (_) { /* 忽略 */ }
    showNoConversationState();
    showToast('该会话不存在或已被删除，请选择其他会话', 'info');
    return;
  }
  if (!ok || json.code !== 0 || !Array.isArray(json.data)) {
    const reason = json.msg || '消息数据格式异常';
    if (state.messages.length === 0) {
      renderMessageLoadError(reason);
    } else if (!isPolling) {
      showToast(reason, 'error');
    }
    return;
  }

  const msgs = json.data;
  const sig = messagesSignature(convId, msgs);

  // 用户正在选择消息文字时跳过本次重绘，下次轮询再刷新
  if (isPolling && hasSelectionIn(el.messageStream)) return;

  // 智能滚动：如果用户正在向上翻看历史，不强制打断滚动到底部
  let isNearBottom = true;
  if (el.messageStream) {
    isNearBottom = (el.messageStream.scrollHeight - el.messageStream.scrollTop - el.messageStream.clientHeight) < 100;
  }

  state.messages = msgs;
  state.messageCache[convId] = msgs;
  checkWaitReply(convId, msgs);
  // 内容没变时 renderMessages 不会重画已有气泡，避免缓存画完又整页闪一次。
  if (!(isPolling && sig === state.msgRenderSig)) {
    renderMessages({ stickToBottom: !isPolling || isNearBottom });
  }

  if (!isPolling && json.syncing) {
    scheduleIncrementalRefresh(convId);
  }
  // 文件页签：切换会话或消息有变化时刷新（计数在页签上，未切到文件页签也更新）
  if (!isPolling || sig !== CF.lastMsgSig || CF.convId !== convId) {
    CF.lastMsgSig = sig;
    loadConvFiles(convId);
  }

}

// 防御性清洗机器人内部会话与调试链路元数据（如：会话 d311fc5d-1a47-438a-b95c-58d3b55a61b2）
function sanitizeMessageContent(content) {
  if (!content) return '';
  return content.split('\n')
    .filter(line => !/^\s*(?:会话|session|session_id|uuid)[:\s]+[a-f0-9\-]{8,}\s*$/i.test(line.trim()))
    .join('\n')
    .trim();
}

// 格式化消息内容 (友好阅读器：解析结构化协同卡片、支持代码高亮与复制、系统胶囊)
function formatMessageContent(rawContent, senderType) {
  if (!rawContent) return '';
  const content = sanitizeMessageContent(rawContent);
  if (!content) return '';

  // 1. 结构化任务协同卡片识别
  if (content.includes('【开发任务协同】') || (content.includes('【') && content.includes('】') && content.includes('开发编号:'))) {
    return parseStructuredDispatchCard(content);
  }

  // 2. 系统事件消息
  if (senderType === 'system') {
    // 先整体转义，再把 **x** 转为加粗（仅作用于已转义文本，安全）
    const sysHtml = escapeHTML(content).replace(/\*\*([^*]+)\*\*/g, '<b>$1</b>');
    return `<div class="msg-system-pill">${sysHtml}</div>`;
  }

  // 3. 其余消息（本人、其他成员、呆呆鸟）一律按 Markdown 安全渲染
  return renderMarkdown(content);
}

// 消息摘要（用于引用回复）：去掉 Markdown 标记，图片/文件显示为占位文字，截断到 maxLen 个字符
function messageSummary(content, maxLen = 80) {
  let t = sanitizeMessageContent(String(content || ''));
  t = t.replace(/```[\s\S]*?```/g, '[代码]')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, '[图片]')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/^\s{0,3}(#{1,6}|>|[-*+]|\d+[.)])\s+/gm, '')
    .replace(/(\*{1,3}|__|~~|`)/g, '')
    .replace(/\s+/g, ' ')
    .trim();
  const chars = Array.from(t);
  return chars.length > maxLen ? chars.slice(0, maxLen).join('') + '…' : t;
}

// 引用回复：在消息上方显示被回复消息的摘要（本地找不到时显示「回复了一条消息」）
function replyQuoteHTML(m) {
  if (!m || !m.reply_to) return '';
  const target = state.messages.find(x => x && x.feishu_msg_id === m.reply_to);
  if (!target) {
    return '<div class="msg-quote"><span class="msg-quote-text">回复了一条消息</span></div>';
  }
  const name = target.sender_name || (target.sender_type === 'bot' ? '呆呆鸟' : '成员');
  return `<div class="msg-quote"><span class="msg-quote-name">${escapeHTML(name)}</span><span class="msg-quote-text">${escapeHTML(messageSummary(target.content) || '[消息]')}</span></div>`;
}

// Markdown 组件未加载时，在消息区顶部显示的提示条
function markedMissingBannerHTML() {
  if (markedReady) return '';
  return '<div class="md-missing-banner" role="alert">Markdown 渲染组件加载失败（/vendor/marked.min.js），消息以纯文本显示</div>';
}

// 解析并格式化结构化任务协同卡片
function parseStructuredDispatchCard(content) {
  const lines = content.split('\n');
  let title = '开发任务协同';
  const kvPairs = [];
  const extraLines = [];

  for (let i = 0; i < lines.length; i++) {
    const rawLine = lines[i];
    const line = rawLine.trim();
    if (!line) continue;

    const titleMatch = line.match(/^【(.*?)】$/);
    if (titleMatch && i === 0) {
      title = titleMatch[1];
      continue;
    }

    const kvMatch = line.match(/^([^:：]{2,10})[:：]\s*(.*)$/);
    if (kvMatch && (
      kvMatch[1].includes('编号') || 
      kvMatch[1].includes('名称') || 
      kvMatch[1].includes('描述') || 
      kvMatch[1].includes('模块') || 
      kvMatch[1].includes('负责人') || 
      kvMatch[1].includes('状态') || 
      kvMatch[1].includes('优先级') || 
      kvMatch[1].includes('日期') ||
      kvMatch[1].includes('文档') ||
      kvMatch[1].includes('交接') ||
      kvMatch[1].includes('会话') ||
      kvMatch[1].includes('FS')
    )) {
      kvPairs.push({ key: kvMatch[1].trim(), val: kvMatch[2].trim() });
    } else {
      extraLines.push(rawLine);
    }
  }

  const rowsHtml = kvPairs.map(p => {
    let valHtml = escapeHTML(p.val);
    if (/^https?:\/\/\S+$/i.test(p.val)) {
      valHtml = `<a href="${escapeHTML(p.val)}" target="_blank" rel="noopener noreferrer" class="dispatch-link">点击打开文档</a>`;
    }
    return `
      <div class="dispatch-kv-row">
        <span class="dispatch-k">${escapeHTML(p.key)}:</span>
        <span class="dispatch-v">${valHtml}</span>
      </div>
    `;
  }).join('');

  const extraText = extraLines.join('\n').trim();
  const extraHtml = extraText ? `<div class="dispatch-extra">${renderMarkdown(extraText)}</div>` : '';

  return `
    <div class="structured-dispatch-card">
      <div class="dispatch-card-title">
        ${ICONS.doc}
        <span>${escapeHTML(title)}</span>
      </div>
      <div class="dispatch-card-table">
        ${rowsHtml}
      </div>
    </div>
    ${extraHtml}
  `;
}

// 首屏只画最近一页，避免一次排版几百条时闪一下。往上滚到顶再逐页补更早的消息。
const MESSAGE_FIRST_PAGE = 30;
const MESSAGE_OLDER_PAGE = 20;

function messageKey(m) {
  if (!m) return '';
  return m.id || m.feishu_msg_id || '';
}

// 机器人「名称 · 状态」卡片：按状态给卡片标题条上色（运行结束=绿，运行中=蓝，运行出错=红，已停止=灰，排队=橙，等待后台任务=青，启动中/停止中=淡蓝/灰）
const BOT_CARD_STATUS = [
  ['运行结束', 'done'], ['运行出错', 'error'], ['运行中', 'running'], ['已停止', 'stopped'], ['停止中', 'stopping'],
  ['已收到', 'queued'], ['排队', 'queued'], ['等待后台任务', 'waiting'], ['启动中', 'starting'],
];
function botCardKind(content) {
  const m = /^\s*\*\*[^*\r\n]+[·•][^\S\r\n]*([^*\r\n]+?)\*\*/.exec(sanitizeMessageContent(content || ''));
  if (!m) return '';
  const hit = BOT_CARD_STATUS.find(([k]) => m[1].includes(k));
  return hit ? hit[1] : '';
}
function hasActiveBotCard(msgs = []) {
  const now = Date.now();
  return msgs.slice(-10).some(m => {
    if (m.sender_type !== 'bot') return false;
    const age = now - Date.parse(m.created_at);
    return age >= -60000 && age <= 15 * 60 * 1000 &&
      ['running', 'queued', 'starting', 'stopping', 'waiting'].includes(botCardKind(m.content));
  });
}
function botCardHTML(html, kind) {
  return html.replace(/^\s*<p>\s*<strong>([\s\S]*?)<\/strong>\s*<\/p>/, `<div class="bot-card-head card-${kind}">$1</div>`);
}

function messageRowHTML(m) {
  const timeStr = escapeHTML(formatTime(m.created_at));
  if (m.sender_type === 'system') {
    return `
      <div class="msg-row msg-system" data-mkey="${escapeHTML(messageKey(m))}">
        <div class="msg-bubble">
          ${formatMessageContent(m.content, 'system')}
        </div>
      </div>
    `;
  }
  if (m.sender_type === 'user') {
    const myName = getMyName();
    const senderName = m.sender_name || '未知';
    const avatarUrl = m.sender_avatar || getUserAvatar(senderName) ||
      (senderName === myName ? (state.userAuth?.avatar_url || state.sessionUser?.avatar_url || '') : '');
    return `
      <div class="msg-row msg-user" data-mkey="${escapeHTML(messageKey(m))}">
        ${avatarImgHTML(avatarUrl, senderName, 'msg-avatar-img', 'msg-avatar avatar-user', 'div')}
        <div class="msg-body">
          <div class="msg-meta">
            <span>${escapeHTML(senderName)}</span>
            <span>${timeStr}</span>
          </div>
          <div class="msg-bubble">
            ${replyQuoteHTML(m)}
            ${formatMessageContent(m.content, 'user')}
          </div>
        </div>
      </div>
    `;
  }
  let thinkingHTML = '';
  if (m.thinking) {
    thinkingHTML = `
      <div class="thinking-box">
        <div class="thinking-title">呆呆鸟思考过程</div>
        <div class="thinking-content">${escapeHTML(m.thinking)}</div>
      </div>
    `;
  }
  const botName = m.sender_name || '呆呆鸟';
  const botAvatar = m.sender_avatar || getUserAvatar('呆呆鸟');
  const cardKind = botCardKind(m.content);
  const bodyHTML = cardKind ? botCardHTML(formatMessageContent(m.content, 'bot'), cardKind) : formatMessageContent(m.content, 'bot');
  return `
    <div class="msg-row msg-bot" data-mkey="${escapeHTML(messageKey(m))}">
      ${avatarImgHTML(botAvatar, botName, 'msg-avatar-img', 'msg-avatar avatar-bot', 'div', '呆')}
      <div class="msg-body">
        <div class="msg-meta">
          <span>${escapeHTML(botName)}</span>
          <span>${timeStr}</span>
        </div>
        <div class="msg-bubble${cardKind ? ' bot-card card-' + cardKind : ''}">
          ${replyQuoteHTML(m)}
          ${thinkingHTML}
          ${bodyHTML}
        </div>
      </div>
    </div>
  `;
}

function rowsHTML(messages) {
  return messages.map(messageRowHTML).join('');
}

function snapshotRendered() {
  const slice = state.messages.slice(state.renderedStart, state.renderedEnd);
  state.renderedIds = slice.map(messageKey);
  state.renderedContent = slice.map(m => [m.card_template, m.content]);
}

function renderedRangeStable() {
  const start = state.renderedStart;
  const end = state.renderedEnd;
  if (!Array.isArray(state.renderedIds) || state.renderedIds.length !== end - start) return false;
  for (let i = 0; i < state.renderedIds.length; i++) {
    const m = state.messages[start + i];
    if (!m || messageKey(m) !== state.renderedIds[i]) return false;
    const [cardTemplate, content] = state.renderedContent[i];
    if (m.card_template !== cardTemplate || m.content !== content) return false;
  }
  return true;
}

function bindHistoryObserver(stream, sentinel) {
  if (state.msgObserver) {
    state.msgObserver.disconnect();
    state.msgObserver = null;
  }
  if (!stream || !sentinel || typeof IntersectionObserver !== 'function') return;
  state.msgObserver = new IntersectionObserver((entries) => {
    if (!entries.some(e => e.isIntersecting)) return;
    prependOlderPage();
  }, { root: stream, rootMargin: '80px 0px 0px 0px', threshold: 0 });
  state.msgObserver.observe(sentinel);
}

function ensureMessageShell() {
  const stream = el.messageStream;
  if (!stream) return null;
  let list = stream.querySelector('#msgList');
  if (!list) {
    if (state.msgObserver) {
      state.msgObserver.disconnect();
      state.msgObserver = null;
    }
    stream.innerHTML = markedMissingBannerHTML()
      + '<div id="msgSentinel" class="msg-sentinel" aria-hidden="true"></div>'
      + '<div id="msgList"></div><div id="msgQueue"></div><div id="msgWait"></div>';
    list = stream.querySelector('#msgList');
    bindHistoryObserver(stream, stream.querySelector('#msgSentinel'));
  }
  return {
    stream,
    sentinel: stream.querySelector('#msgSentinel'),
    list,
    queue: stream.querySelector('#msgQueue'),
  };
}

function syncSentinel(shell) {
  if (!shell || !shell.sentinel) return;
  shell.sentinel.style.display = state.renderedStart > 0 ? 'block' : 'none';
}

function renderQueue(queueEl, convId) {
  if (!queueEl) return;
  const queue = state.sendQueue.filter(q => q.convId === convId);
  if (queue.length === 0) {
    queueEl.innerHTML = '';
    return;
  }
  const myAvatar = state.userAuth?.avatar_url || '';
  const queueHTML = queue.map((q, idx) => {
    const statusText = q.status === 'sending' ? '正在发送至飞书群...' : `排队中（第 ${idx + 1} 位）`;
    const senderName = q.senderName || '我';
    return `
      <div class="msg-row msg-user is-queued">
        ${avatarImgHTML(myAvatar, senderName, 'msg-avatar-img', 'msg-avatar avatar-user', 'div')}
        <div class="msg-body">
          <div class="msg-meta">
            <span>${escapeHTML(senderName)}</span>
            <span>刚刚</span>
          </div>
          <div class="msg-bubble">
            ${formatMessageContent(q.content, 'user')}
            <div class="msg-queue-badge">${statusText}</div>
          </div>
        </div>
      </div>
    `;
  }).join('');
  queueEl.innerHTML = queueHTML + `
    <div class="queue-status-card" id="chatQueueStatusCard">
      <div class="queue-spinner"></div>
      <div class="queue-text">
        <span class="queue-title">正在按顺序以你本人身份发送到飞书群话题...</span>
        <span class="queue-sub">当前等待队列：${queue.length} 条消息待发送</span>
      </div>
    </div>
  `;
}

function paintWindow(shell, count, stick) {
  const len = state.messages.length;
  const n = Math.min(len, Math.max(0, count));
  const start = len - n;
  codeSnippets = {};
  state.historyArmed = false;
  shell.list.innerHTML = rowsHTML(state.messages.slice(start));
  state.renderedConvId = state.selectedConvId;
  state.renderedStart = start;
  state.renderedEnd = len;
  snapshotRendered();
  syncSentinel(shell);
  if (stick) shell.stream.scrollTop = shell.stream.scrollHeight;
  state.historyArmed = true;
}

// 向上滚到顶部时，只往前补一页，并用高度差把视口锚住，避免整页重绘和跳动。
function prependOlderPage() {
  if (state.msgPrependLock || !state.historyArmed) return;
  if (state.renderedConvId !== state.selectedConvId || state.renderedStart <= 0) return;
  const shell = ensureMessageShell();
  if (!shell) return;
  const stream = shell.stream;
  if (stream.scrollHeight <= stream.clientHeight + 8) return;
  if (stream.scrollTop > 96) return;
  const newStart = Math.max(0, state.renderedStart - MESSAGE_OLDER_PAGE);
  if (newStart === state.renderedStart) return;
  state.msgPrependLock = true;
  const prevHeight = stream.scrollHeight;
  const prevTop = stream.scrollTop;
  shell.list.insertAdjacentHTML('afterbegin', rowsHTML(state.messages.slice(newStart, state.renderedStart)));
  state.renderedStart = newStart;
  snapshotRendered();
  syncSentinel(shell);
  stream.scrollTop = prevTop + (stream.scrollHeight - prevHeight);
  requestAnimationFrame(() => { state.msgPrependLock = false; });
}

// 渲染对话流。已在屏幕上的消息不整页重画：新消息接到末尾，更早的消息只在向上滚动时逐页插入。
function renderMessages(opts) {
  const stick = !opts || opts.stickToBottom !== false;
  const convId = state.selectedConvId;
  const queue = state.sendQueue.filter(q => q.convId === convId);
  state.msgRenderSig = messagesSignature(convId, state.messages);

  if (!el.messageStream) return;
  if (state.messages.length === 0 && queue.length === 0) {
    if (state.msgObserver) {
      state.msgObserver.disconnect();
      state.msgObserver = null;
    }
    state.renderedConvId = '';
    state.renderedStart = 0;
    state.renderedEnd = 0;
    state.renderedIds = [];
    state.renderedContent = [];
    state.historyArmed = false;
    el.messageStream.innerHTML = `
      <div class="chat-empty">
        <p class="empty-desc">会话已连接。在下方输入消息，将以你本人身份发送到飞书群话题。</p>
      </div>
      <div id="msgWait"></div>
    `;
    renderWaitCard();
    return;
  }

  const shell = ensureMessageShell();
  if (!shell) return;
  renderQueue(shell.queue, convId);

  const len = state.messages.length;
  const sameConv = state.renderedConvId === convId && shell.list.childElementCount > 0;
  if (!sameConv) {
    paintWindow(shell, Math.min(len, MESSAGE_FIRST_PAGE), stick);
    renderWaitCard();
    return;
  }
  if (!renderedRangeStable() || state.renderedEnd > len) {
    const keep = Math.min(len, Math.max(MESSAGE_FIRST_PAGE, state.renderedEnd - state.renderedStart));
    const prevHeight = shell.stream.scrollHeight;
    const prevTop = shell.stream.scrollTop;
    paintWindow(shell, keep, false);
    if (stick) shell.stream.scrollTop = shell.stream.scrollHeight;
    else shell.stream.scrollTop = prevTop + (shell.stream.scrollHeight - prevHeight);
    renderWaitCard();
    return;
  }
  const prevEnd = state.renderedEnd;
  if (len > prevEnd) {
    shell.list.insertAdjacentHTML('beforeend', rowsHTML(state.messages.slice(prevEnd)));
    state.renderedEnd = len;
    snapshotRendered();
    if (stick) shell.stream.scrollTop = shell.stream.scrollHeight;
  } else if (stick && queue.length > 0) {
    shell.stream.scrollTop = shell.stream.scrollHeight;
  }
  renderWaitCard();
}

function renderEmptyConversation() {
  const hasTask = !!state.selectedTask;
  el.messageStream.innerHTML = `
    <div class="chat-empty">
      ${ICONS.chat}
      <h3 class="empty-title">${hasTask ? '当前开发项暂无会话' : '暂无会话'}</h3>
      <p class="empty-desc">点击「新建会话」，将任务编号与需求发至飞书群话题，开启智能协同。</p>
      <button class="btn btn-primary" type="button" data-action="open-dispatch">
        <span>新建会话</span>
      </button>
    </div>
  `;
}


// ================= 工作区 =================
const WS = { kids: {}, open: {}, links: {}, linkRequests: {}, nodes: {}, busy: {}, picker: null, tab: 'detail', errMsg: '' };

function wsCurrentProjectId() { return state.currentProject?.id || 'default'; }

function wsResetProject() {
  resetCommChats();
  closeWsPicker();
  Object.assign(WS, { kids: {}, open: {}, links: {}, linkRequests: {}, nodes: {}, busy: {} });
}

function wsIcon(n) {
  if (n.kind === 'space') return '📚';
  if (n.kind === 'folder') return '📁';
  const t = n.obj_type || '';
  if (t === 'sheet') return '📊';
  if (t === 'bitable') return '🗂';
  if (t === 'file') return '📎';
  return '📄';
}
function wsNodeKey(ctx, n) { return [ctx, n.source, n.space_id || '', n.kind === 'root' ? 'root' : (n.token || '')].join('|'); }
function wsScopes() {
  const out = [];
  if (state.currentProject?.global_links?.length) out.push({ scope: 'global', title: '项目默认工作区' });
  if (state.currentProject || state.selectedConvId || state.selectedTask) {
    out.push({ scope: 'project', title: '我的项目工作区', hint: '本项目所有会话共享' });
  }
  if (state.selectedConvId) out.push({ scope: 'conv:' + state.selectedConvId, title: '本会话' });
  const conv = currentConv();
  const items = [...(conv?.source_items || []).filter(item => item.list_id === DEV_LIST_ID), ...convSourceItems(conv)];
  if (state.selectedTask?.id) items.unshift(devItemOf(state.selectedTask));
  const seen = new Set();
  for (const item of items) {
    if (!item.list_id || !item.record_id) continue;
    const scope = 'item:' + item.list_id + ':' + item.record_id;
    if (seen.has(scope)) continue;
    seen.add(scope);
    out.push({ scope, title: item.title || listNameOf(item.list_id) });
  }
  return out;
}

function wsSectionLinks(scope) {
  return (scope === 'global' ? state.currentProject?.global_links : WS.links[scope]) || [];
}

const DETAIL_TAB_KEY = 'ibpc_detail_tab';
function applyDetailTab(tab) {
  if (tab && ['detail', 'workspace', 'files', 'comm'].includes(tab)) {
    WS.tab = tab;
    try { localStorage.setItem(DETAIL_TAB_KEY, tab); } catch (e) { /* 忽略 */ }
  }
  const ws = WS.tab === 'workspace';
  const files = WS.tab === 'files';
  document.querySelectorAll('#detailTabs .detail-tab').forEach(b => b.classList.toggle('active', b.dataset.dtab === WS.tab));
  const comm = WS.tab === 'comm';
  if (el.detailPanelBody) el.detailPanelBody.hidden = ws || files || comm;
  const panel = document.getElementById('workspacePanel');
  if (panel) panel.hidden = !ws;
  const fp = document.getElementById('filesPanel');
  if (fp) fp.hidden = !files;
  if (ws) renderWorkspace();
  if (files) renderConvFiles();
  const cp = document.getElementById('commPanel');
  if (cp) cp.hidden = !comm;
  if (comm) void loadCommChats();
}
function restoreDetailTab() {
  let t = '';
  try { t = localStorage.getItem(DETAIL_TAB_KEY) || ''; } catch (e) { t = ''; }
  if (['detail', 'workspace', 'files', 'comm'].includes(t)) WS.tab = t;
  applyDetailTab();
}

// ================= 沟通群 =================
const COMM_FILES_ONLY_KEY = 'ibpc_comm_files_only';
const COMM_CHECK = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="20 6 9 17 4 12"/></svg>';
const COMM_DOC = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/></svg>';
const COMM_REFRESH = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="23 4 23 10 17 10"/><polyline points="1 20 1 14 7 14"/><path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15"/></svg>';
const COMM_CARET = '<svg class="comm-caret" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="6 9 12 15 18 9"/></svg>';
const commChat = { filesOnly: false, request: 0, listRequest: 0, chats: [], menu: '', forceTop: false, pinnedTop: false };
try { commChat.filesOnly = localStorage.getItem(COMM_FILES_ONLY_KEY) === '1'; } catch (e) { /* 忽略 */ }

function commUnreadLabel(n) {
  n = Number(n) || 0;
  if (n <= 0) return '';
  return n > 99 ? '99+' : String(n);
}
function commUnreadTotal() {
  return (commChat.chats || []).reduce((sum, chat) => chat.in_chat === false ? sum : sum + (Number(chat.unread) || 0), 0);
}
function commOtherUnread() {
  if (!commChat.chatId) return 0;
  return (commChat.chats || []).reduce((sum, chat) => {
    if (chat.chat_id === commChat.chatId || chat.in_chat === false) return sum;
    return sum + (Number(chat.unread) || 0);
  }, 0);
}
function renderCommUnreadBadge() {
  const badge = document.getElementById('commTabUnread');
  if (!badge) return;
  const label = commUnreadLabel(commUnreadTotal());
  badge.hidden = !label;
  badge.textContent = label;
}
function commIsSystem(msg) {
  return msg?.sender_type === 'system' || msg?.msg_type === 'system';
}
function commDisplayText(msg) {
  let text = String(msg?.content || '').trim();
  if (/^<p(?:\s[^<>]*)?>[\s\S]*<\/p>$/i.test(text)) {
    text = text.replace(/^<p(?:\s[^<>]*)?>|<\/p>$/gi, '')
      .replace(/<\/p>\s*<p(?:\s[^<>]*)?>/gi, '\n\n')
      .replace(/<br\s*\/?>/gi, '\n').trim();
  }
  const rich = msg && msg.msg_type && msg.msg_type !== 'text' && msg.msg_type !== 'system';
  return rich && text === '1' ? '' : text;
}
function commTextWithoutFiles(text, files) {
  const urls = new Set((files || []).map(file => file.url));
  return text.replace(/!?\[[^\]]*\]\(([^)]*)\)/g, (link, url) => urls.has(url) ? '' : link).trim();
}
function decorateCommMentions(html) {
  let codeDepth = 0;
  return String(html).split(/(<(?:[^>"']|"[^"]*"|'[^']*')+>)/g).map((part, index) => {
    if (index % 2) {
      if (/^<(?:code|pre)\b/i.test(part)) codeDepth++;
      if (/^<\/(?:code|pre)\b/i.test(part)) codeDepth = Math.max(0, codeDepth - 1);
      return part;
    }
    return codeDepth ? part : part.replace(/(?<![A-Za-z0-9._%+-])@(?:(?!&(?:lt|gt|quot|apos|#39|#x27|nbsp);)[^\s@<>，。！？；：、,.!?;:()（）\[\]【】"'“”‘’])+/gi,
      name => '<span class="comm-at">' + name + '</span>');
  }).join('');
}
function commNewestFirst(messages) {
  return (messages || []).slice().sort((a, b) => {
    const delta = (Date.parse(b.created_at) || 0) - (Date.parse(a.created_at) || 0);
    if (delta) return delta;
    return String(b.message_id || '').localeCompare(String(a.message_id || ''));
  });
}
function commFileTone(type) {
  if (type === 'pdf') return 'pdf';
  if (type === 'excel' || type === 'sheet') return 'sheet';
  if (type === 'word' || type === 'doc' || type === 'docx') return 'doc';
  if (type === 'ppt' || type === 'slides') return 'ppt';
  if (type === 'image') return 'image';
  return 'file';
}

function resetCommChats() {
  commChat.listRequest++;
  commChat.projectId = '';
  commChat.chats = [];
  commChat.search = null;
  commChat.menu = '';
  commChat.listLoading = false;
  commChat.listPending = false;
  selectCommChat('');
}

function selectCommChat(chatId) {
  Object.assign(commChat, {
    request: commChat.request + 1, chatId, messages: [], attachments: [], cursor: '',
    hasMore: false, loading: false, eventPending: false, error: '', forceTop: true, hasNew: false, readMessageID: '', readPending: null,
  });
  renderCommChats();
}

function applyCommChatList(chats) {
  commChat.chats = chats;
  const available = chats.filter(chat => chat.in_chat !== false);
  if (available.some(chat => chat.chat_id === commChat.chatId)) return false;
  const next = available[0]?.chat_id || '';
  if (next === commChat.chatId) return false;
  selectCommChat(next);
  return true;
}

function commTabActive() {
  return state.currentView === 'conversations' && WS.tab === 'comm';
}

function commIsOpen() {
  const panel = document.getElementById('commPanel');
  return commTabActive() && !document.hidden &&
    !!panel && !panel.hidden && (!panel.getClientRects || panel.getClientRects().length > 0);
}

async function loadCommChats(refresh = false, background = false, resetScroll = refresh && !background) {
  if (!state.sessionUser || !state.currentProject) return;
  const projectId = currentEventProjectID();
  if (commChat.projectId !== projectId) resetCommChats();
  commChat.projectId = projectId;
  if (background && commChat.listLoading) return;
  const request = ++commChat.listRequest;
  commChat.listLoading = true;
  if (!background) {
    commChat.error = '';
    renderCommChats();
  }
  const active = () => request === commChat.listRequest && projectId === currentEventProjectID();
  try {
    const query = refresh ? '?sync=force' : (background ? '?sync=stale' : '');
    const { json } = await apiFetch('/api/comm-chats' + query, { projectId, timeout: 110000 });
    if (!active()) return;
    if (json.code !== 0) throw commRequestError(json, '读取沟通群失败');
    applyCommChatList(json.data || []);
    commChat.listLoading = false;
    if (commTabActive() && commChat.chatId) {
      await loadCommChatMessages({ replace: resetScroll || (!background && !refresh) });
    }
  } catch (err) {
    if (!active() || (background && (!err.needAuth || !commTabActive()))) return;
    if (!background) {
      commChat.chats = [];
      selectCommChat('');
    }
    commChat.error = err.message;
    commChat.needAuth = err.needAuth;
  } finally {
    if (active()) {
      commChat.listLoading = false;
      renderCommChats();
      if (commChat.listPending) {
        commChat.listPending = false;
        void loadCommChats(false, true);
      }
    }
  }
}

async function loadCommChatMessages({ cursor = '', refresh = false, replace = false } = {}) {
  const { projectId, chatId, filesOnly } = commChat;
  const current = (commChat.chats || []).find(c => c.chat_id === chatId);
  if (!chatId || current?.in_chat === false || projectId !== currentEventProjectID() || (commChat.loading && !replace)) return;
  const older = Boolean(cursor) && !replace;
  if (replace) commChat.forceTop = true;
  const knownIDs = new Set((commChat.messages || []).map(msg => msg.message_id));
  const request = ++commChat.request;
  const active = () => request === commChat.request && projectId === currentEventProjectID() && chatId === commChat.chatId;
  commChat.loading = true;
  commChat.error = '';
  commChat.needAuth = false;
  renderCommChats();
  try {
    const q = new URLSearchParams({ files_only: filesOnly ? '1' : '0', cursor, refresh: refresh ? '1' : '0' });
    const { json, status } = await apiFetch('/api/comm-chats/' + encodeURIComponent(chatId) + '/messages?' + q, { projectId, timeout: 110000 });
    if (!active()) return;
    if (status === 403 || status === 404 || status === 503) {
      commChat.messages = [];
      commChat.hasNew = false;
      commChat.cursor = '';
      commChat.hasMore = false;
      commChat.eventPending = false;
      const chat = (commChat.chats || []).find(c => c.chat_id === chatId);
      if (status === 403 && chat) {
        chat.in_chat = false;
        chat.unread = 0;
      } else if (status === 404) {
        commChat.chats = (commChat.chats || []).filter(c => c.chat_id !== chatId);
      } else commChat.error = json?.msg || '暂时无法读取沟通群';
      if (status !== 503 && applyCommChatList(commChat.chats) && commChat.chatId && commTabActive()) void loadCommChatMessages();
      return;
    }
    if (json.code !== 0) throw commRequestError(json, '读取沟通群消息失败');
    const chat = commChat.chats.find(item => item.chat_id === chatId);
    if (chat && Number.isFinite(json.data.unread)) chat.unread = json.data.unread;
    const messages = json.data.messages || [];
    if (replace) commChat.forceTop = true;
    if (!replace && !older && knownIDs.size &&
        messages.some(msg => msg.message_id && !knownIDs.has(msg.message_id) && (!filesOnly || msg.files?.length))) {
      commChat.hasNew = true;
    }
    commChat.messages = messages;
    commChat.cursor = json.data.next_cursor || '';
    commChat.hasMore = !!json.data.has_more;
  } catch (err) {
    if (active()) {
      commChat.error = err.message;
      commChat.needAuth = err.needAuth;
    }
  } finally {
    if (active()) {
      commChat.loading = false;
      renderCommChats();
      if (!commChat.error) void markCommChatRead();
      if (commChat.eventPending) {
        commChat.eventPending = false;
        void loadCommChatMessages({ refresh: true });
      }
    }
  }
}

async function markCommChatRead() {
  if (!commIsOpen() || !commChat.pinnedTop || commChat.filesOnly || commChat.loading) return;
  const { projectId, chatId } = commChat;
  const chat = commChat.chats.find(c => c.chat_id === chatId);
  if (!chat || chat.in_chat === false) return;
  const id = commNewestFirst(commChat.messages)[0]?.message_id;
  if (!id || commChat.readPending?.id === id || (commChat.readMessageID === id && !chat.unread)) return;
  const pending = { id };
  commChat.readPending = pending;
  try {
    const { json } = await apiFetch('/api/comm-chats/' + encodeURIComponent(chatId) + '/read', {
      method: 'POST', projectId, body: JSON.stringify({ message_id: id }),
    });
    if (json.code !== 0 || commChat.readPending !== pending || commChat.projectId !== projectId || commChat.chatId !== chatId) return;
    const current = commChat.chats.find(c => c.chat_id === chatId);
    if (current && commNewestFirst(commChat.messages)[0]?.message_id === id) {
      commChat.readMessageID = id;
      current.unread = json.data.unread;
      renderCommChats();
    }
  } catch (e) { /* 下次停在最新一条时重试 */ }
  finally {
    if (commChat.readPending === pending) commChat.readPending = null;
  }
}

async function saveCommPins(chats, projectId = commChat.projectId) {
  if (commChat.saving) return;
  commChat.saving = true;
  try {
    const { json } = await apiFetch('/api/comm-chats', {
      method: 'PUT', projectId,
      body: JSON.stringify({ chats: chats.map(chat => ({ chat_id: chat.chat_id, name: chat.name || '' })) }),
    });
    if (json.code !== 0) throw new Error(json.msg || '保存沟通群失败');
    const saved = json.data || [];
    if (projectId === currentEventProjectID()) {
      if (projectId !== commChat.projectId) resetCommChats();
      commChat.projectId = projectId;
      commChat.listRequest++;
      commChat.listLoading = false;
      commChat.error = '';
      const changed = applyCommChatList(saved);
      renderCommChats();
      if (changed && commChat.chatId && commTabActive()) void loadCommChatMessages();
    }
    return saved;
  } catch (err) {
    showToast(err.message, 'error');
  } finally {
    commChat.saving = false;
  }
}

function commRequestError(json, fallback) {
  return Object.assign(new Error(json.msg || fallback), { needAuth: json.need_auth === true });
}

function createCommSearch(projectId, active, render) {
  let version = 0;
  let timer;
  const search = { query: '', candidates: [], error: '', loading: false };
  search.run = query => {
    const request = ++version;
    if (timer !== undefined) {
      clearTimeout(timer);
      timer = undefined;
    }
    const q = query.trim();
    Object.assign(search, { query, candidates: [], error: '', loading: q !== '' });
    render();
    if (!q) return;
    timer = setTimeout(async () => {
      timer = undefined;
      if (!active() || request !== version) return;
      try {
        const url = '/api/comm-chats/candidates?q=' + encodeURIComponent(q);
        const { json } = await apiFetch(url, { projectId });
        if (json.code !== 0) throw commRequestError(json, '读取群列表失败');
        if (active() && request === version) search.candidates = json.data || [];
      } catch (err) {
        if (active() && request === version) search.error = err.message;
      } finally {
        if (active() && request === version) {
          search.loading = false;
          render();
        }
      }
    }, 300);
  };
  return search;
}

function commSearchInput(search) {
  return '<input type="search" class="comm-search" data-comm-search aria-label="搜索我参与的飞书群" placeholder="搜索我参与的飞书群…" value="' +
    escapeHTML(search?.query || '') + '">';
}

function commSearchResults(chats, search) {
  if (!search?.query.trim()) {
    return '<div class="comm-manage-label">输入群名关键词搜索你参与的飞书群</div>';
  }
  if (search.error) return commCandidateErrorHTML(search.error);
  if (search?.loading) return '<div class="comm-manage-label" role="status">加载中…</div>';
  return commCandidateRows(chats, search?.candidates || []) ||
    '<div class="comm-manage-label">没有其他可添加的群</div>';
}

function openCommManage() {
  const projectId = commChat.projectId;
  commChat.menu = 'manage';
  const active = () => commChat.menu === 'manage' && projectId === commChat.projectId && commChat.search === search;
  const search = createCommSearch(projectId, active, () => {
    const results = document.getElementById('commPanel')?.querySelector?.('[data-comm-results]');
    if (results) results.innerHTML = commSearchResults(commChat.chats, search);
    else renderCommChats();
  });
  commChat.search = search;
  renderCommChats();
}

function commCandidateErrorHTML(error) {
  return '<div class="ws-hint" role="status">' + escapeHTML(error) +
    '。请前往个人中心的<button type="button" class="btn btn-sm btn-secondary" data-comm-auth>飞书个人授权</button>检查授权。</div>';
}

function commPinEdit(target, chats, candidates) {
  const action = commClosest(target, '[data-comm-edit]');
  if (!action) return;
  const { commEdit, chatId } = action.dataset;
  const i = chats.findIndex(chat => chat.chat_id === chatId);
  if (commEdit === 'add') {
    const chat = candidates.find(candidate => candidate.chat_id === chatId);
    if (chat && i < 0) return [...chats, chat];
    return;
  }
  if (i < 0) return;
  if (commEdit === 'remove') return chats.filter(chat => chat.chat_id !== chatId);
  const next = i + (commEdit === 'up' ? -1 : 1);
  if (next < 0 || next >= chats.length) return;
  const ordered = chats.slice();
  [ordered[i], ordered[next]] = [ordered[next], ordered[i]];
  return ordered;
}

function commEditButton(chat, action, label, disabled = false) {
  return '<button type="button" class="btn btn-sm btn-secondary" data-comm-edit="' + action +
    '" data-chat-id="' + escapeHTML(chat.chat_id) + '"' + (disabled ? ' disabled' : '') + '>' + label + '</button>';
}

function commPinRows(chats, draggable = false) {
  return chats.map((chat, i) => '<div class="comm-pin"' +
    (draggable ? ' draggable="true" data-comm-pin="' + escapeHTML(chat.chat_id) + '"' : '') +
    '><span class="comm-menu-name"><span>' + escapeHTML(chat.name || chat.chat_id) + '</span></span>' +
    (chat.in_chat === false ? '<span class="comm-left">你已不在该群</span>' : '') +
    (draggable ? '' : commEditButton(chat, 'up', '上移', i === 0) + commEditButton(chat, 'down', '下移', i === chats.length - 1)) +
    commEditButton(chat, 'remove', '移除') + '</div>').join('');
}

function commCandidateRows(chats, candidates) {
  const shown = new Set(chats.map(chat => chat.chat_id));
  return candidates.filter(chat => !shown.has(chat.chat_id)).map(chat =>
    '<div class="comm-pin"><span class="comm-menu-name"><span>' + escapeHTML(chat.name || chat.chat_id) +
    '</span></span>' + commEditButton(chat, 'add', '添加') + '</div>').join('');
}

function commResourceURL(url) {
  if (!url.startsWith('/api/comm-chats/')) return url;
  const [path, query] = url.split('?');
  const q = new URLSearchParams(query);
  q.set('project_id', commChat.projectId);
  return path + '?' + q;
}

function commAttachmentHTML(file) {
  if (!isSafeUrl(file.url)) return '';
  const name = file.name || '附件';
  const item = { ...file, name, url: commResourceURL(file.url) };
  const index = commChat.attachments.push(item) - 1;
  const [icon] = cfIcon(item);
  const kind = filePreviewKind(item);
  const href = escapeHTML(kind ? item.url : feishuOpenURL(item.url));
  if (file.kind === 'image') {
    return `<li class="comm-shot-wrap" draggable="true" data-comm-file="${index}">
      <a class="comm-shot" href="${href}" data-comm-preview="${kind || 'image'}" target="_blank" rel="noopener noreferrer" draggable="false"><img src="${escapeHTML(item.url)}" alt="${escapeHTML(name)}" loading="lazy" draggable="false"></a>
      <button type="button" class="comm-file-add" data-comm-add aria-label="添加 ${escapeHTML(name)} 到会话附件" title="添加到会话附件">+</button>
    </li>`;
  }
  return `<li class="comm-file" draggable="true" data-comm-file="${index}">
    <a href="${href}" data-comm-preview="${kind}" target="_blank" rel="noopener noreferrer" draggable="false"><span class="comm-file-ico tone-${commFileTone(file.type)}" aria-hidden="true">${icon}</span><span class="comm-file-name">${escapeHTML(name)}</span></a>
    <button type="button" class="comm-file-add" data-comm-add aria-label="添加 ${escapeHTML(name)} 到会话附件" title="添加到会话附件">+</button>
  </li>`;
}

function commAvatarHTML(msg) {
  const name = msg.sender_name || '飞书成员';
  const avatar = msg.sender_avatar || state.userAvatars?.[msg.sender_id];
  if (avatar && isSafeUrl(avatar)) return `<img class="comm-avatar" src="${escapeHTML(avatar)}" alt="">`;
  return `<span class="comm-avatar comm-avatar-fallback" aria-hidden="true">${escapeHTML(Array.from(name)[0] || '群')}</span>`;
}

function commMessageHTML(msg) {
  const id = escapeHTML(msg.message_id || '');
  if (commIsSystem(msg)) return `<div class="comm-system" data-comm-message-id="${id}">${escapeHTML(commDisplayText(msg)).replace(/\n/g, '<br>')}</div>`;
  const name = msg.sender_name || '飞书成员';
  let text = commTextWithoutFiles(commDisplayText(msg), msg.files);
  if (commChat.filesOnly) text = '';
  const parent = msg.reply_to && commChat.messages?.find(item => item.message_id === msg.reply_to);
  const summary = parent && (commTextWithoutFiles(commDisplayText(parent), parent.files).replace(/\s+/g, ' ').slice(0, 100) || parent.files?.[0]?.name);
  const quote = msg.reply_to && !commChat.filesOnly ? '<div class="comm-quote">' +
    escapeHTML(parent ? (parent.sender_name || '飞书成员') + ': ' + (summary || '消息') : '回复了一条消息') + '</div>' : '';
  const body = text ? `<div class="comm-text">${decorateCommMentions(renderMarkdown(text))}</div>` : '';
  const files = msg.files?.length ? `<ul class="comm-files">${msg.files.map(commAttachmentHTML).join('')}</ul>` : '';
  const head = `<div class="comm-meta"><span class="comm-name">${escapeHTML(name)}</span><time datetime="${escapeHTML(msg.created_at || '')}">${escapeHTML(formatTime(msg.created_at))}</time></div>`;
  return `<article class="comm-row" data-comm-message-id="${id}">${commAvatarHTML(msg)}<div class="comm-main">${head}${quote}${body}${files}</div></article>`;
}

function commMenuHTML(chats, chatId) {
  if (commChat.menu === 'manage') {
    const pins = commPinRows(chats, true);
    return '<div class="comm-menu" role="dialog" aria-label="管理显示的群"><div class="comm-manage-label">已显示</div>' +
      (pins || '<div class="comm-manage-label">还没有显示的群</div>') + '<div class="comm-manage-label">可添加</div>' +
      commSearchInput(commChat.search) + '<div data-comm-results aria-live="polite">' +
      commSearchResults(chats, commChat.search) + '</div>' +
      '<div class="comm-manage-actions"><button type="button" class="btn btn-sm btn-secondary" data-comm-done>完成</button></div></div>';
  }
  if (commChat.menu !== 'switch') return '';
  const rows = chats.map(chat => {
    const unread = chat.in_chat === false ? '' : commUnreadLabel(chat.unread);
    const side = chat.in_chat === false ? '<span class="comm-left">你已不在该群</span>' : (unread ? `<span class="comm-unread-num">${unread}</span>` : '');
    const check = chat.chat_id === chatId ? `<span class="comm-check">${COMM_CHECK}</span>` : '';
    return `<button type="button" class="comm-menu-item" role="menuitem" data-comm-pick="${escapeHTML(chat.chat_id)}"><span class="comm-menu-name"><span>${escapeHTML(chat.name || chat.chat_id)}</span>${check}</span>${side}</button>`;
  }).join('');
  return `<div class="comm-menu" role="menu">${rows}<button type="button" class="comm-menu-manage" data-comm-manage>管理显示的群</button></div>`;
}

function renderCommChats() {
  const panel = document.getElementById('commPanel');
  if (!panel) return;
  const { chats = [], chatId, filesOnly, loading, listLoading, error } = commChat;
  const current = chats.find(chat => chat.chat_id === chatId);
  const visible = commNewestFirst(filesOnly ? (commChat.messages || []).filter(msg => msg.files?.length) : commChat.messages);
  const previous = panel.querySelector?.('.comm-stream');
  const top = previous?.scrollTop || 0;
  const stick = commChat.forceTop || top <= 2;
  const anchor = stick || !previous?.querySelectorAll ? null : Array.from(previous.querySelectorAll('[data-comm-message-id]'))
    .find(row => row.dataset.commMessageId && row.offsetTop + row.offsetHeight > top);
  const anchorOffset = anchor ? anchor.offsetTop - top : 0;
  if (stick) commChat.hasNew = false;
  const title = current ? (current.name || current.chat_id) : (chats.length ? '选择沟通群' : '沟通群');
  const other = commUnreadLabel(commOtherUnread());
  const head = `<div class="comm-head"><button type="button" class="comm-switch" data-comm-switch aria-haspopup="menu" aria-expanded="${commChat.menu === 'switch'}"><span class="comm-switch-name">${escapeHTML(title)}</span>${COMM_CARET}</button>${other ? `<span class="comm-other-unread">${other}</span>` : ''}<button type="button" class="comm-icon-btn${filesOnly ? ' is-on' : ''}" data-comm-files aria-pressed="${filesOnly ? 'true' : 'false'}" aria-label="仅查看文件" title="仅查看文件">${COMM_DOC}</button><button type="button" class="comm-icon-btn${listLoading || loading ? ' is-spin' : ''}" data-comm-refresh ${listLoading ? 'disabled' : ''} aria-label="刷新" title="刷新">${COMM_REFRESH}</button></div>`;
  commChat.attachments = [];
  let body = '';
  if (error) body = commChat.needAuth ? commCandidateErrorHTML(error) : `<div class="cf-empty" role="status">${escapeHTML(error)}</div>`;
  else if ((listLoading || loading) && !visible.length) body = '<div class="cf-empty" role="status">加载中…</div>';
  else if (!chats.length) body = '<div class="comm-empty"><button type="button" class="comm-empty-pick" data-comm-manage>选择要显示的群</button></div>';
  else if (!chatId) body = '<div class="cf-empty">从上方选择一个沟通群</div>';
  else if (current && current.in_chat === false) body = '<div class="cf-empty">你已不在该群</div>';
  else if (!visible.length) body = `<div class="cf-empty">${filesOnly ? '已加载的消息中暂无文件' : '这个沟通群还没有消息'}</div>`;
  else body = visible.map(commMessageHTML).join('');
  const older = commChat.hasMore && chatId && current?.in_chat !== false
    ? '<button class="comm-more" type="button" data-comm-more>加载更早消息</button>' : '';
  const notice = '<button class="comm-new" type="button" data-comm-new' +
    (commChat.hasNew ? '' : ' hidden') + '>有新消息 · 回到顶部</button>';
  const searchInput = panel.querySelector?.('[data-comm-search]');
  const searchFocused = searchInput && document.activeElement === searchInput;
  const selection = searchFocused ? [searchInput.selectionStart, searchInput.selectionEnd] : null;
  panel.innerHTML = head + commMenuHTML(chats, chatId) + notice + `<div class="comm-stream" id="commStream">${body}${older}</div>`;
  const newSearchInput = panel.querySelector?.('[data-comm-search]');
  if (searchInput && newSearchInput) {
    newSearchInput.replaceWith(searchInput);
    if (searchFocused) {
      searchInput.focus({ preventScroll: true });
      searchInput.setSelectionRange(...selection);
    }
  }
  const next = panel.querySelector?.('.comm-stream');
  commChat.pinnedTop = false;
  if (next) {
    const restored = anchor && Array.from(next.querySelectorAll('[data-comm-message-id]'))
      .find(row => row.dataset.commMessageId === anchor.dataset.commMessageId);
    next.scrollTop = stick ? 0 : (restored ? restored.offsetTop - anchorOffset : top);
    commChat.pinnedTop = next.scrollTop <= 2;
    let lastTop = next.scrollTop;
    next.addEventListener('scroll', event => {
      if (next.scrollTop === lastTop) return;
      lastTop = next.scrollTop;
      onCommScroll(event);
    });
  }
  commChat.forceTop = false;
  renderCommUnreadBadge();
}

function clearCommNewMessages() {
  commChat.hasNew = false;
  const notice = document.getElementById('commPanel')?.querySelector?.('[data-comm-new]');
  if (notice) notice.hidden = true;
}

function onCommScroll(event) {
  const stream = event.currentTarget;
  commChat.pinnedTop = stream.scrollTop <= 2;
  if (commChat.pinnedTop) {
    clearCommNewMessages();
    void markCommChatRead();
  }
  if (stream.scrollTop > 0 && stream.scrollHeight - stream.scrollTop - stream.clientHeight <= 48 &&
      commChat.hasMore && commChat.cursor && !commChat.loading && !commChat.error) {
    void loadCommChatMessages({ cursor: commChat.cursor });
  }
}

async function addCommChatAttachment(file) {
  if (!file) return;
  const convId = state.selectedConvId;
  const projectId = currentEventProjectID();
  if (!convId || !el.chatInput || el.chatInput.disabled) {
    showToast('请先打开一个可发送消息的会话', 'info');
    return;
  }
  if (file.kind === 'link') {
    if (!pendingRefs.some(r => r.url === file.url)) pendingRefs.push({ name: file.name, url: file.url });
    renderAttachChips();
    return;
  }
  try {
    const response = await fetch(file.url);
    if (!response.ok) {
      const error = await response.json().catch(() => ({}));
      throw commRequestError(error, `HTTP ${response.status}`);
    }
    const blob = await response.blob();
    if (state.selectedConvId !== convId || currentEventProjectID() !== projectId || el.chatInput.disabled) {
      showToast('会话已切换，请重新添加附件', 'info');
      return;
    }
    addPendingFiles([new File([blob], file.name, { type: blob.type })]);
  } catch (err) {
    if (err.needAuth && currentEventProjectID() === projectId) {
      commChat.error = err.message;
      commChat.needAuth = true;
      renderCommChats();
    } else {
      showToast('添加沟通群附件失败：' + err.message, 'error');
    }
  }
}

function commClosest(target, selector) {
  return target && typeof target.closest === 'function' ? target.closest(selector) : null;
}

function installCommChatHandlers() {
  const panel = document.getElementById('commPanel');
  const fileFor = target => {
    const row = commClosest(target, '[data-comm-file]');
    return row && commChat.attachments[Number(row.dataset.commFile)];
  };
  panel.addEventListener('input', event => {
    const input = commClosest(event.target, '[data-comm-search]');
    if (input && commChat.menu === 'manage') commChat.search?.run(input.value);
  });
  panel.addEventListener('click', event => {
    // 重绘会卸掉被点的按钮；若继续冒泡，文档监听会把它当成点到面板外而立刻关掉菜单。
    if (typeof event.stopPropagation === 'function') event.stopPropagation();
    if (commClosest(event.target, '[data-comm-switch]')) {
      commChat.menu = commChat.menu === 'switch' ? '' : 'switch';
      renderCommChats();
      return;
    }
    const pick = commClosest(event.target, '[data-comm-pick]');
    if (pick) {
      const chat = (commChat.chats || []).find(item => item.chat_id === pick.dataset.commPick);
      if (!chat || chat.in_chat === false) return;
      commChat.menu = '';
      selectCommChat(chat.chat_id);
      void loadCommChatMessages();
      return;
    }
    if (commClosest(event.target, '[data-comm-manage]')) {
      void openCommManage();
      return;
    }
    const auth = commClosest(event.target, '[data-comm-auth]');
    if (auth || commClosest(event.target, '[data-comm-done]')) {
      commChat.menu = '';
      renderCommChats();
      if (auth) ccGoSettings('personal:feishuAuth');
      return;
    }
    const edited = commPinEdit(event.target, commChat.chats, commChat.search?.candidates || []);
    if (edited) {
      void saveCommPins(edited);
      return;
    }
    if (commClosest(event.target, '[data-comm-files]')) {
      commChat.filesOnly = !commChat.filesOnly;
      try { localStorage.setItem(COMM_FILES_ONLY_KEY, commChat.filesOnly ? '1' : '0'); } catch (e) { /* 忽略 */ }
      commChat.forceTop = true;
      void loadCommChatMessages({ replace: true });
      return;
    }
    if (commClosest(event.target, '[data-comm-new]')) {
      const stream = panel.querySelector('.comm-stream');
      stream.scrollTop = 0;
      commChat.pinnedTop = true;
      clearCommNewMessages();
      void markCommChatRead();
      return;
    }
    const file = fileFor(event.target);
    const preview = commClosest(event.target, '[data-comm-preview]');
    if (commClosest(event.target, '[data-comm-add]')) void addCommChatAttachment(file);
    else if (file && preview?.dataset.commPreview) {
      event.preventDefault();
      void openFilePreview(file, preview.dataset.commPreview);
    } else if (commClosest(event.target, '[data-comm-refresh]')) void loadCommChats(true);
    else if (commClosest(event.target, '[data-comm-more]')) void loadCommChatMessages({ cursor: commChat.cursor });
  });
  panel.addEventListener('dragstart', event => {
    const pin = commClosest(event.target, '[data-comm-pin]');
    if (pin && event.dataTransfer) {
      commChat.dragPin = pin.dataset.commPin;
      event.dataTransfer.setData('text/plain', pin.dataset.commPin);
      event.dataTransfer.effectAllowed = 'move';
      return;
    }
    const file = fileFor(event.target);
    if (!file || !event.dataTransfer) return;
    event.dataTransfer.setData(WS_DRAG_MIME, JSON.stringify({
      from: 'comm', url: file.url, projectId: commChat.projectId, chatId: commChat.chatId,
    }));
    event.dataTransfer.effectAllowed = 'copy';
  });
  panel.addEventListener('dragover', event => {
    if (commClosest(event.target, '[data-comm-pin]')) event.preventDefault();
  });
  panel.addEventListener('drop', event => {
    const row = commClosest(event.target, '[data-comm-pin]');
    const fromId = commChat.dragPin;
    commChat.dragPin = '';
    if (!row || !fromId) return;
    event.preventDefault();
    const chats = (commChat.chats || []).slice();
    const from = chats.findIndex(chat => chat.chat_id === fromId);
    const to = chats.findIndex(chat => chat.chat_id === row.dataset.commPin);
    if (from < 0 || to < 0 || from === to) return;
    const [item] = chats.splice(from, 1);
    chats.splice(to, 0, item);
    void saveCommPins(chats);
  });
  if (typeof document.addEventListener === 'function') {
    document.addEventListener('click', event => {
      const root = document.getElementById('commPanel');
      if (!commChat.menu || !root || (typeof root.contains === 'function' && root.contains(event.target))) return;
      commChat.menu = '';
      renderCommChats();
    });
  }
}
// ================= 文件页签：本会话消息里出现过的飞书云文档链接与附件（数据来自工作台已同步的消息） =================
const CF = { convId: '', items: [], sig: '', loading: false, hideImages: false };
const CF_HIDE_IMG_KEY = 'ibpc_files_hide_images';
try { CF.hideImages = localStorage.getItem(CF_HIDE_IMG_KEY) === '1'; } catch (e) { CF.hideImages = false; }

const CF_ICONS = {
  docx: ['📄', '文档'], doc: ['📄', '文档'], sheet: ['📊', '电子表格'], bitable: ['🗂', '多维表格'], wiki: ['📚', '知识库'],
  slides: ['📽', '幻灯片'], mindnote: ['🧠', '思维笔记'], folder: ['📁', '文件夹'], file: ['📎', '文件'],
  image: ['🖼', '图片'], pdf: ['📕', 'PDF'], excel: ['📊', 'Excel'], word: ['📝', 'Word'], ppt: ['📽', 'PPT'],
  zip: ['🗜', '压缩包'], text: ['📃', '文本'], video: ['🎬', '视频'], audio: ['🎵', '音频'],
};
function cfIcon(f) {
  if (f.kind === 'link' && f.type === 'file') return ['☁️', '云盘文件'];
  return CF_ICONS[f.type] || CF_ICONS.file;
}
// 链接取不到标题时显示路径缩写：/docx/PKPg…n7d
function cfShortPath(u) {
  try {
    const x = new URL(u);
    const seg = x.pathname.split('/').filter(Boolean);
    const tok = seg[seg.length - 1] || '';
    const short = tok.length > 10 ? tok.slice(0, 4) + '…' + tok.slice(-4) : tok;
    return '/' + seg.slice(0, -1).concat(short).join('/');
  } catch (e) { return u; }
}
function cfName(f) {
  if (f.kind === 'link') {
    const t = (state.linkTitles || {})[f.url];
    return t || f.name || cfShortPath(f.url);
  }
  return f.name || (f.kind === 'image' ? '图片' : '文件');
}
function cfVisible() {
  return CF.items.filter(f => !(CF.hideImages && (f.kind === 'image' || f.type === 'image')));
}
function updateFilesTabCount() {
  const c = document.getElementById('filesTabCount');
  if (c) c.textContent = `(${cfVisible().length})`;
}

async function loadConvFiles(convId) {
  if (!convId) { CF.convId = ''; CF.items = []; CF.sig = ''; updateFilesTabCount(); if (WS.tab === 'files') renderConvFiles(); return; }
  if (CF.convId !== convId) { CF.convId = convId; CF.items = []; CF.sig = ''; CF.loading = true; updateFilesTabCount(); if (WS.tab === 'files') renderConvFiles(); }
  let json;
  try {
    ({ json } = await apiFetch(`/api/conversations/${encodeURIComponent(convId)}/files`));
  } catch (e) {
    json = null;
  }
  if (state.selectedConvId !== convId || CF.convId !== convId) return;
  CF.loading = false;
  if (!json || json.code !== 0 || !Array.isArray(json.data)) { if (WS.tab === 'files') renderConvFiles(); return; }
  const sig = JSON.stringify(json.data.map(f => [f.kind, f.url, f.message_id, f.created_at, f.name]));
  if (sig !== CF.sig) {
    CF.sig = sig;
    CF.items = json.data;
    updateFilesTabCount();
    if (WS.tab === 'files') renderConvFiles();
  }
  resolveFileLinkTitles();
}

function resolveFileLinkTitles() {
  return requestLinkTitles(CF.items.filter(f => f.kind === 'link').map(f => f.url));
}

function renderConvFiles() {
  const panel = document.getElementById('filesPanel');
  if (!panel) return;
  updateFilesTabCount();
  const head = `
    <div class="cf-toolbar">
      <label class="cf-hide-img"><input type="checkbox" data-cf-hide-img ${CF.hideImages ? 'checked' : ''}/> 隐藏图片</label>
      <span class="cf-hint">来自本会话已同步的消息</span>
    </div>`;
  if (!state.selectedConvId) { panel.innerHTML = head + '<div class="cf-empty">请选择一个会话</div>'; return; }
  if (CF.loading && !CF.items.length) { panel.innerHTML = head + '<div class="cf-empty">加载中…</div>'; return; }
  const list = cfVisible();
  if (!list.length) {
    panel.innerHTML = head + `<div class="cf-empty">${CF.items.length ? '只有图片，已隐藏' : '本会话还没有飞书文档链接或附件'}</div>`;
    return;
  }
  panel.innerHTML = head + '<ul class="cf-list">' + list.map((f, index) => {
    const [ico, label] = cfIcon(f);
    const name = cfName(f);
    const safe = isSafeUrl(f.url);
    const kind = filePreviewKind({...f, name});
    const rawHref = safe ? f.url : '#';
    const openUrl = (safe && f.kind === 'file' && !kind && typeof feishuOpenURL === 'function')
      ? feishuOpenURL(rawHref)
      : rawHref;
    const href = escapeHTML(openUrl);
    const attrs = safe && kind
      ? `data-cf-preview="${index}"`
      : 'target="_blank" rel="noopener noreferrer"';
    const who = f.sender_name || (f.sender_type === 'bot' ? '呆呆鸟' : (f.sender_type === 'user' ? getMyName() || '我' : ''));
    const times = f.occurrences > 1 ? ` · 出现 ${f.occurrences} 次` : '';
    return `
      <li class="cf-item" draggable="true" data-cf-index="${index}" data-cf-kind="${escapeHTML(f.kind)}">
        <span class="cf-ico" title="${escapeHTML(label)}">${ico}</span>
        <div class="cf-main">
          <a class="cf-name" href="${href}" ${attrs} title="${escapeHTML(name)}">${escapeHTML(name)}</a>
          <div class="cf-meta">${escapeHTML(label)} · ${escapeHTML(who)} · ${escapeHTML(formatTime(f.created_at))}${times}</div>
        </div>
        <button type="button" class="cf-locate" data-cf-locate="${escapeHTML(f.message_id || '')}" title="定位到原消息">定位</button>
      </li>`;
  }).join('') + '</ul>';
}

// 滚动到并高亮某条消息；尚未画出的更早消息先把渲染窗口扩到它
function locateMessage(key) {
  if (!key) return;
  const idx = state.messages.findIndex(m => messageKey(m) === key || (m && m.feishu_msg_id === key));
  if (idx < 0) { showToast('原消息不在当前已加载的消息里', 'error'); return; }
  const shell = ensureMessageShell();
  if (!shell) return;
  if (state.renderedConvId !== state.selectedConvId || idx < state.renderedStart) {
    paintWindow(shell, state.messages.length - idx, false);
  }
  const k = messageKey(state.messages[idx]);
  const row = Array.from(shell.list.querySelectorAll('[data-mkey]')).find(r => r.dataset.mkey === k);
  if (!row) return;
  if (window.ibpcMobile && document.body.classList.contains('m-conv-detail')) { try { document.getElementById('mCloseDetail').click(); } catch (e) { /* 忽略 */ } }
  row.scrollIntoView({ block: 'center', behavior: 'smooth' });
  row.classList.remove('msg-flash');
  void row.offsetWidth;
  row.classList.add('msg-flash');
  setTimeout(() => row.classList.remove('msg-flash'), 2400);
}

function installFilesHandlers() {
  document.addEventListener('click', (e) => {
    const loc = e.target.closest('[data-cf-locate]');
    if (loc) { locateMessage(loc.dataset.cfLocate); return; }
    const a = e.target.closest('#filesPanel a.cf-name');
    if (!a) return;
    if (a.getAttribute('href') === '#') {
      e.preventDefault();
      return;
    }
    if (a.dataset.cfPreview !== undefined) {
      e.preventDefault();
      const item = cfVisible()[Number(a.dataset.cfPreview)];
      if (item) {
        const file = {...item, name: cfName(item)};
        void openFilePreview(file, filePreviewKind(file));
      }
    }
  });
  document.addEventListener('change', (e) => {
    const cb = e.target.closest('[data-cf-hide-img]');
    if (!cb) return;
    CF.hideImages = cb.checked;
    try { localStorage.setItem(CF_HIDE_IMG_KEY, CF.hideImages ? '1' : '0'); } catch (err) { /* 忽略 */ }
    renderConvFiles();
  });
}

async function wsLoadLinks(scope, projectId = wsCurrentProjectId()) {
  if (projectId !== wsCurrentProjectId()) return;
  const request = Symbol();
  WS.linkRequests[scope] = request;
  let links;
  try {
    const { json } = await apiFetch('/api/workspace/links?scope=' + encodeURIComponent(scope) + '&include_global=0', { projectId });
    if (json.code === 0) links = json.data || [];
  } catch (e) { /* 保留上次读取的关联 */ }
  if (WS.linkRequests[scope] === request && projectId === wsCurrentProjectId()) {
    WS.links[scope] = links ?? WS.links[scope] ?? (scope === 'project' ? false : []);
    delete WS.linkRequests[scope];
  }
}

// 取某节点的下一层（首页或更多）；结果存在 WS.kids[key]
async function wsLoadKids(key, n, more, refresh = false) {
  const cur = WS.kids[key] || { items: [], next: '' };
  if (cur.loading) return;
  WS.kids[key] = { ...cur, loading: true, err: '' };
  wsRefresh();
  const q = new URLSearchParams({ source: n.source, async: '1' });
  if (n.source === 'wiki') {
    if (n.kind === 'root') { q.set('space', ''); q.set('parent', ''); }
    else if (n.kind === 'space') { q.set('space', n.space_id); q.set('parent', ''); }
    else { q.set('space', n.space_id); q.set('parent', n.token); }
  } else {
    q.set('parent', n.token || '');
  }
  if (more && cur.next) q.set('page', cur.next);
  if (refresh) q.set('refresh', 'true');
  const kids = WS.kids;
  const projectId = key.startsWith('picker:') ? key.split('|')[0].slice('picker:'.length) : wsCurrentProjectId();
  try {
    let json;
    const deadline = Date.now() + 120000;
    for (let attempt = 0; ; attempt++) {
      const remaining = deadline - Date.now();
      if (remaining <= 0) break;
      const timeout = Math.min(15000, remaining);
      ({ json } = await apiFetch('/api/workspace/browse?' + q, { timeout, projectId }));
      if (kids !== WS.kids) return;
      if (!json.loading) break;
      // Only start the refresh once. Polls retrieve its result without queueing another refresh.
      q.delete('refresh');
      await new Promise(resolve => setTimeout(resolve, attempt < 3 ? 500 : 1500));
    }
    if (!json || json.loading) throw new Error('目录仍在同步，请稍后重试');
    if (json.code === 0) {
      const items = (json.data || []);
      if (items.length > 0) n.expandable = true;
      items.forEach(c => { WS.nodes[wsNodeKey(key.split('|')[0], c)] = c; });
      WS.kids[key] = { items: (more ? cur.items : []).concat(items), next: json.next_page || '', updatedAt: more ? cur.updatedAt : json.updated_at };
    } else {
      const denied = json.need_auth || json.need_scope;
      WS.kids[key] = {
        ...cur, loading: false,
        items: denied ? [] : cur.items,
        next: denied ? '' : cur.next,
        retryMore: !denied && more,
        err: json.msg || '暂时无法读取飞书目录',
      };
    }
  } catch (e) {
    if (kids !== WS.kids) return;
    const message = [502, 503, 504].includes(e.status) ? '工作台网关暂时无法读取飞书目录' : e.message;
    WS.kids[key] = { ...cur, loading: false, retryMore: more, err: message };
  }
  wsRefresh();
}

function wsRetryHTML(key, message, depth = 0) {
  return `<div class="ws-hint ws-err" role="status" style="padding-left:${24 + depth * 14}px">${escapeHTML(message)}
    <button type="button" class="ws-add" data-ws-retry="${escapeHTML(key)}">重试</button></div>`;
}

function wsRefresh() {
  if (WS.tab === 'workspace') renderWorkspace();
  if (WS.picker) renderWsPicker();
}

function wsLinkLabel(n) {
  const name = escapeHTML(n.name);
  return n.url && isSafeUrl(n.url)
    ? `<a class="ws-name" href="${escapeHTML(n.url)}" target="_blank" rel="noopener noreferrer" title="${name}">${name}</a>`
    : `<span class="ws-name" title="${name}">${name}</span>`;
}

function wsCloudTag() {
  return '<span class="ws-loc-tag ws-loc-cloud">云端</span>';
}

function wsGlobalTag() {
  return '<span class="ws-global-tag" title="项目默认全局资料">项目</span>';
}

// ctx：同一棵树的前缀（scope 或 picker），保证展开状态互不影响
function wsRowsHTML(ctx, nodes, depth, opts) {
  return nodes.map(n => {
    const key = wsNodeKey(ctx, n);
    WS.nodes[key] = n;
    const open = !!WS.open[key];
    const isExpandable = !!(n.expandable || WS.kids[key]?.items?.length || (open && WS.kids[key]));
    const arrow = isExpandable
      ? `<span class="ws-arrow" data-ws-toggle="${escapeHTML(key)}">${open ? '▾' : '▸'}</span>`
      : '<span class="ws-arrow ws-arrow-empty"></span>';
    const name = escapeHTML(n.name);
    const ico = isExpandable
      ? `<span class="ws-ico" data-ws-toggle="${escapeHTML(key)}">${wsIcon(n)}</span>`
      : `<span class="ws-ico">${wsIcon(n)}</span>`;
    const label = isExpandable
      ? `<span class="ws-name ws-name-toggle" role="button" tabindex="0" data-ws-toggle="${escapeHTML(key)}" title="${name}">${name}</span>`
      : wsLinkLabel(n);
    const ext = (!opts.pick && isExpandable && n.url && isSafeUrl(n.url))
      ? `<a class="ws-act ws-ext" href="${escapeHTML(n.url)}" target="_blank" rel="noopener noreferrer" aria-label="在飞书打开 ${name}" title="在飞书打开">↗</a>`
      : '';
    const act = opts.pick
      ? `<button type="button" class="ws-act" data-ws-pick="${escapeHTML(key)}"${opts.saving ? ' disabled' : ''}>选择</button>`
      : (opts.removeId ? `<button type="button" class="ws-act ws-del" data-ws-del="${escapeHTML(opts.removeId)}" data-ws-del-scope="${escapeHTML(opts.scope)}" aria-label="取消关联 ${escapeHTML(n.name)}" title="取消关联">×</button>` : (opts.isGlobal ? wsGlobalTag() : ''));
    const dragAttr = (!opts.pick && ((n.source === 'wiki' && n.kind === 'node' && n.token) || (n.url && n.kind !== 'space'))) ? ' draggable="true"' : '';
    const busyInfo = !opts.pick ? WS.busy?.[key] : null;
    const busyBadge = busyInfo?.count > 0
      ? `<span class="ws-row-status" role="status"><span class="ws-mini-spin" aria-hidden="true"></span><span>${escapeHTML(busyInfo.label || '放入中…')}</span></span>`
      : '';
    let html = `<div class="ws-row${busyInfo?.count > 0 ? ' is-busy' : ''}"${dragAttr} style="padding-left:${6 + depth * 14}px" data-ws-node="${escapeHTML(key)}">${arrow}${ico}${label}${busyBadge}${ext}${depth === 0 && opts.scope === 'project' ? wsCloudTag() : ''}${act}</div>`;
    if (open && isExpandable) {
      const k = WS.kids[key];
      if (!k || k.loading && !k.items.length) html += `<div class="ws-hint" style="padding-left:${24 + depth * 14}px">加载中…</div>`;
      else {
        if (k.err) html += wsRetryHTML(key, k.err, depth);
        else if (!k.items.length) html += `<div class="ws-hint" style="padding-left:${24 + depth * 14}px">（空）</div>`;
        html += wsRowsHTML(ctx, k.items, depth + 1, { pick: opts.pick, saving: opts.saving });
        if (k.next) html += `<div class="ws-hint ws-more" style="padding-left:${24 + depth * 14}px" data-ws-more="${escapeHTML(key)}">${k.loading ? '加载中…' : '加载更多…'}</div>`;
      }
    }
    return html;
  }).join('');
}

function workspaceSyncLabel(value) {
  if (!value) return '';
  const minutes = Math.max(0, Math.floor((Date.now() - new Date(value).getTime()) / 60000));
  return minutes ? '上次同步：' + minutes + ' 分钟前' : '上次同步：刚刚';
}

function renderWorkspace() {
  const panel = document.getElementById('workspacePanel');
  if (!panel) return;
  const scopes = wsScopes();
  if (!scopes.length) { panel.innerHTML = '<div class="ws-hint">请先选择一个项目或会话</div>'; return; }
  const sections = scopes.map(sc => {
    const global = sc.scope === 'global';
    const project = sc.scope === 'project';
    const conversation = sc.scope.startsWith('conv:');
    if (!global && WS.links[sc.scope] === undefined) { WS.links[sc.scope] = null; wsLoadLinks(sc.scope).then(wsRefresh); }
    const list = wsSectionLinks(sc.scope);
    let body;
    if (!global && WS.links[sc.scope] === null) {
      body = '<div class="ws-hint">加载中…</div>';
    } else if (project && WS.links[sc.scope] === false) {
      body = '<div class="ws-hint ws-err">读取工作区失败</div>';
    } else if (list.length) {
      body = list.map(l => {
        const n = { ...l, expandable: ['folder', 'space', 'node'].includes(l.kind) };
        return wsRowsHTML(sc.scope + '#' + l.id, [n], 0, { removeId: conversation ? l.id : null, isGlobal: global, scope: sc.scope });
      }).join('');
    } else {
      body = project
        ? '<div id="projectWorkspaceEmpty" class="ws-hint" hidden>还没有关联。可在「个人中心 → 项目配置 → 我的工作区」添加。</div>'
        : '<div class="ws-hint">还没有关联。点「＋ 关联」选择飞书里的文件夹、文件或知识库。</div>';
    }
    const add = conversation || sc.scope.startsWith('item:') ? `<button type="button" class="ws-add" data-ws-add="${escapeHTML(sc.scope)}">＋ 关联</button>` : '';
    const hint = sc.hint ? `<div class="ws-hint">${sc.hint}</div>` : '';
    return `<div class="ws-section"><div class="ws-section-head"><span class="ws-section-title">${escapeHTML(sc.title)}</span>${add}</div>${hint}${body}${project ? '<div id="projectLocalWorkspace"></div>' : ''}</div>`;
  }).join('');
  const keys = wsOpenDirectoryKeys(scopes);
  const pages = keys.map(key => WS.kids[key]).filter(Boolean);
  const updated = pages.map(page => page.updatedAt || '').sort().pop();
  const loading = pages.some(page => page.loading);
  panel.innerHTML = `<div class="ws-section-head ws-refresh-bar"><span role="status">${workspaceSyncLabel(updated)}</span><button type="button" class="ws-add" data-ws-refresh${loading ? ' disabled' : ''}>刷新目录</button></div>${sections}`;
  const empty = document.getElementById('projectWorkspaceEmpty');
  localWorkspace.mount(document.getElementById('projectLocalWorkspace'), wsCurrentProjectId(), {
    mode: 'session',
    onStateChange(localEmpty) { if (empty) empty.hidden = !localEmpty; },
  });
}

function wsOpenDirectoryKeys(scopes) {
  const roots = new Set(scopes.flatMap(({ scope }) => wsSectionLinks(scope).map(link => scope + '#' + link.id)));
  return Object.keys(WS.nodes).filter(key => WS.open[key] && roots.has(key.split('|')[0]));
}

// ---- 选择框 ----
function openWsPicker(scope) {
  const projectId = /^(?:pc-project|project):(.+)$/.exec(scope)?.[1] || wsCurrentProjectId();
  WS.picker = { scope, projectId, src: 'drive', saving: false };
  let box = document.getElementById('wsPicker');
  if (!box) {
    box = document.createElement('div');
    box.id = 'wsPicker';
    box.className = 'ws-picker-mask';
    document.body.appendChild(box);
  }
  box.hidden = false;
  renderWsPicker();
  wsEnsurePickerRoot();
}
function closeWsPicker() {
  WS.picker = null;
  const box = document.getElementById('wsPicker');
  if (box) box.hidden = true;
}
function wsPickerRootNode(src) {
  return src === 'drive'
    ? { source: 'drive', kind: 'folder', token: '', name: '我的空间' }
    : { source: 'wiki', kind: 'root', token: '', name: '知识库' };
}
function wsEnsurePickerRoot() {
  const root = wsPickerRootNode(WS.picker.src);
  const key = wsNodeKey('picker:' + WS.picker.projectId, root);
  if (!WS.kids[key] || WS.kids[key].err || Date.now() - new Date(WS.kids[key].updatedAt).getTime() >= 15 * 60000) {
    wsLoadKids(key, root, false, !!WS.kids[key]?.err);
  }
}
function renderWsPicker() {
  const box = document.getElementById('wsPicker');
  if (!box || !WS.picker) return;
  const picker = WS.picker;
  const src = picker.src;
  const root = wsPickerRootNode(src);
  const ctx = 'picker:' + WS.picker.projectId;
  const key = wsNodeKey(ctx, root);
  const k = WS.kids[key];
  let body;
  if (!k || (k.loading && !k.items.length)) body = '<div class="ws-hint">加载中…</div>';
  else {
    body = k.err ? wsRetryHTML(key, k.err) : '';
    if (k.items.length) body += wsRowsHTML(ctx, k.items, 0, { pick: true, saving: WS.picker.saving });
    else if (!k.err) body += '<div class="ws-hint">（空）</div>';
    if (k.next) body += `<div class="ws-hint ws-more" data-ws-more="${escapeHTML(key)}">${k.loading ? '加载中…' : '加载更多…'}</div>`;
  }
  const scroll = box.querySelector('.ws-picker-body');
  const top = scroll ? scroll.scrollTop : 0;
  const previousInput = box.querySelector('[data-ws-link-url]');
  const focused = previousInput && document.activeElement === previousInput;
  box.innerHTML = `<div class="ws-picker" role="dialog" aria-label="选择要关联的飞书内容">
    <div class="ws-picker-head"><span>选择要关联的飞书内容</span><button type="button" class="ws-close" data-ws-close="1">×</button></div>
    <div class="ws-picker-tabs">
      <button type="button" class="${src === 'drive' ? 'active' : ''}" data-ws-src="drive">云盘</button>
      <button type="button" class="${src === 'wiki' ? 'active' : ''}" data-ws-src="wiki">知识库</button>
    </div>
    <form class="ws-picker-link" data-ws-link-form>
      <div class="ws-picker-link-row">
        <input type="text" inputmode="url" name="url" data-ws-link-url required
          aria-label="飞书链接" aria-describedby="wsPickerLinkStatus"
          placeholder="粘贴飞书云盘 / 外部文件夹 / 知识库链接" value="${escapeHTML(picker.linkURL || '')}"${picker.saving ? ' readonly' : ''}>
        <button type="submit" class="ws-add"${picker.saving ? ' disabled' : ''}>关联</button>
      </div>
      <div id="wsPickerLinkStatus" class="${picker.linkBusy ? '' : 'ws-err'}" role="status">${escapeHTML(picker.linkBusy ? '正在解析并关联…' : picker.linkError || '')}${picker.linkNeedAuth ? ' <button type="button" class="ws-add" data-ws-link-auth>去授权</button>' : ''}</div>
    </form>
    <div class="ws-picker-body">${body}</div>
    <div class="ws-picker-foot">展开逐层查找；文件夹、文件、知识库空间或节点都可以点「选择」${WS.picker.scope.startsWith('pc-project:') ? '，可继续选择更多' : ''}</div>
  </div>`;
  const nb = box.querySelector('.ws-picker-body');
  if (nb) nb.scrollTop = top;
  const form = box.querySelector('[data-ws-link-form]');
  const input = form.elements.url;
  input.oninput = () => { picker.linkURL = input.value; };
  form.onsubmit = (event) => {
    event.preventDefault();
    return wsPick('', input.value.trim());
  };
  form.querySelector('[data-ws-link-auth]')?.addEventListener('click', event => startFeishuOAuth(event.currentTarget, { workspace: true }));
  if (focused) {
    input.focus({ preventScroll: true });
    input.setSelectionRange(previousInput.selectionStart, previousInput.selectionEnd, previousInput.selectionDirection);
  }
}

async function wsPick(key, pastedURL) {
  let n = WS.nodes[key];
  const picker = WS.picker;
  if ((!n && !pastedURL) || !picker || picker.saving) return;
  const { projectId } = picker;
  const global = picker.scope.startsWith('project:');
  const personalCenter = picker.scope.startsWith('pc-project:');
  const scope = personalCenter ? 'project' : picker.scope;
  picker.saving = true;
  if (pastedURL) {
    picker.linkBusy = true;
    picker.linkError = '';
    picker.linkNeedAuth = false;
  }
  renderWsPicker();
  try {
    if (pastedURL) {
      const { json } = await apiFetch('/api/workspace/resolve', {
        method: 'POST', projectId, body: JSON.stringify({ url: pastedURL }),
      });
      if (WS.picker !== picker) return;
      if (json.code !== 0 || !json.data) {
        picker.linkNeedAuth = !!(json.need_auth || json.need_scope);
        throw new Error(json.msg || '无法解析飞书链接');
      }
      n = json.data;
    }
    const link = { source: n.source, kind: n.kind, token: n.token || '', space_id: n.space_id || '', obj_type: n.obj_type || '', name: n.name, url: n.url || '' };
    const url = global ? '/api/projects/global-links' : '/api/workspace/links';
    const body = global ? { project_id: projectId, link } : { scope, link };
    const { json } = await apiFetch(url, { method: 'POST', projectId, body: JSON.stringify(body) });
    if (json.code !== 0) throw new Error(json.msg || '请重试');
    if (pastedURL) picker.linkURL = '';
    if (!personalCenter && WS.picker === picker) closeWsPicker();
    if (global) {
      showToast('已添加到项目默认工作区', 'success');
      await loadProjects();
    } else {
      if (personalCenter) showToast('已关联「' + link.name + '」', 'success');
      await wsLinksChanged(scope, projectId);
    }
  } catch (e) {
    if (pastedURL && WS.picker === picker) picker.linkError = e.message;
    else showToast('关联失败: ' + e.message, 'error');
  } finally {
    picker.linkBusy = false;
    picker.saving = false;
    if (WS.picker === picker) renderWsPicker();
  }
}

async function wsLinksChanged(scope, projectId) {
  const tasks = [];
  if (projectId === wsCurrentProjectId()) tasks.push(wsLoadLinks(scope, projectId).then(wsRefresh));
  if (scope === 'project' && projectId === pcProjectId() && pc.sub === 'workspace' && pcSettingsTabActive()) {
    tasks.push(pcLoadWorkspace());
  }
  await Promise.all(tasks);
}


// ---- 工作区拖拽：会话里的文件 → 工作区文件夹（复制一份）；工作区文件 → 输入框（引用链接）----
const WS_DRAG_MIME = 'application/x-ibpc-drag';

function installWorkspaceDrag() {
  // 来源 1：工作区节点、会话文件页签、会话消息里的飞书文档链接 / 图片 / 文件
  document.addEventListener('dragstart', (e) => {
    const dt = e.dataTransfer;
    if (!dt) return;
    const tgt = e.target && e.target.nodeType === 3 ? e.target.parentElement : e.target;
    if (!tgt || !tgt.closest) return;

    const row = tgt.closest('.ws-row[data-ws-node]');
    if (row && !row.closest('.ws-picker')) {
      const n = WS.nodes[row.dataset.wsNode];
      if (n && n.kind === 'node' && n.source === 'wiki' && n.token) {
        dt.setData(WS_DRAG_MIME, JSON.stringify({
          from: 'ws', kind: 'wiki_node', name: n.name,
          url: n.url || ('https://www.feishu.cn/wiki/' + n.token),
          source_wiki_node: n.token
        }));
        dt.effectAllowed = 'copy';
      } else if (n && n.url && n.kind !== 'space') {
        dt.setData(WS_DRAG_MIME, JSON.stringify({ from: 'ws', kind: 'link', name: n.name, url: n.url }));
        dt.effectAllowed = 'copy';
      }
      return;
    }

    const cfItem = tgt.closest('.cf-item[data-cf-index]');
    if (cfItem) {
      const f = cfVisible()[Number(cfItem.dataset.cfIndex)];
      if (!f || !f.url) return;
      const m = String(f.url).match(/\/api\/conversations\/([^/]+)\/messages\/([^/]+)\/resources\/([^?]+)(?:\?(.*))?/);
      let payload = null;
      if (m) {
        const qs = new URLSearchParams(m[4] || '');
        payload = {
          from: 'chat', kind: 'im',
          conv_id: decodeURIComponent(m[1]), msg_id: decodeURIComponent(m[2]),
          key: decodeURIComponent(m[3]), res_type: qs.get('type') || f.kind || 'file',
          name: cfName(f)
        };
      } else if (isFeishuDocLink(f.url)) {
        payload = { from: 'chat', kind: 'link', url: f.url, name: cfName(f) };
      }
      if (payload) { dt.setData(WS_DRAG_MIME, JSON.stringify(payload)); dt.effectAllowed = 'copy'; }
      return;
    }

    const inStream = tgt.closest('#messageStream');
    if (!inStream) return;
    const a = tgt.closest('a[href]');
    const img = tgt.closest('img.md-img');
    const href = a ? a.getAttribute('href') : (img ? img.getAttribute('src') : '');
    if (!href) return;
    let payload = null;
    const m = href.match(/\/api\/conversations\/([^/]+)\/messages\/([^/]+)\/resources\/([^?]+)(?:\?(.*))?/);
    if (m) {
      const qs = new URLSearchParams(m[4] || '');
      payload = { from: 'chat', kind: 'im', conv_id: decodeURIComponent(m[1]), msg_id: decodeURIComponent(m[2]), key: decodeURIComponent(m[3]), res_type: qs.get('type') || 'image', name: qs.get('name') || (a ? a.textContent.replace(/^[^\w一-龥]+/, '').trim() : '') };
    } else if (a && isFeishuDocLink(href)) {
      const t = a.textContent.replace(/^\s*(📄|📎|🔗)\s*/, '').trim();
      payload = { from: 'chat', kind: 'link', url: href, name: (t === '飞书文档' || t === '飞书链接' || /^https?:/.test(t)) ? '' : t };
    }
    if (payload) { dt.setData(WS_DRAG_MIME, JSON.stringify(payload)); dt.effectAllowed = 'copy'; }
  });

  // 目标：工作区里的云盘文件夹
  const folderRow = (e) => {
    const row = e.target.closest && e.target.closest('.ws-row[data-ws-node]');
    if (!row || row.closest('.ws-picker')) return null;
    const n = WS.nodes[row.dataset.wsNode];
    return n ? { row, n } : null;
  };
  document.addEventListener('dragover', (e) => {
    if (!Array.from((e.dataTransfer && e.dataTransfer.types) || []).includes(WS_DRAG_MIME)) return;
    const t = folderRow(e);
    document.querySelectorAll('.ws-row.ws-drop').forEach(r => { if (!t || r !== t.row) r.classList.remove('ws-drop'); });
    if (t && ((t.n.source === 'drive' && t.n.kind === 'folder') ||
      (t.n.source === 'wiki' && ['space','node'].includes(t.n.kind)))) {
      e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; t.row.classList.add('ws-drop');
    }
  });
  document.addEventListener('drop', async (e) => {
    document.querySelectorAll('.ws-row.ws-drop').forEach(r => r.classList.remove('ws-drop'));
    const raw = e.dataTransfer && e.dataTransfer.getData(WS_DRAG_MIME);
    if (!raw) return;
    const t = folderRow(e);
    if (!t) return;
    e.preventDefault();
    let it = null;
    try { it = JSON.parse(raw); } catch (x) { return; }
    if (!it || !['chat', 'ws'].includes(it.from)) return;
    const destWiki = t.n.source === 'wiki' && ['space', 'node'].includes(t.n.kind);
    const destDrive = t.n.source === 'drive' && t.n.kind === 'folder';
    if (!destWiki && !destDrive) {
      showToast('请拖到云盘文件夹或知识库页面下', 'info'); return;
    }
    if (destWiki && it.kind === 'link' && /\/drive\/folder\//.test(it.url || '')) {
      showToast('文件夹暂不支持直接移入知识库，请拖入具体文件或文档', 'info'); return;
    }
    if (destWiki && it.kind === 'wiki_node' && it.source_wiki_node === t.n.token) {
      showToast('不能把页面复制到自身下', 'info'); return;
    }
    if (destWiki) {
      const itemLabel = it.name || '飞书文件';
      const isWikiSrc = it.kind === 'wiki_node' || (it.kind === 'link' && (it.url || '').includes('/wiki/'));
      const promptMsg = isWikiSrc
        ? `复制「${itemLabel}」到知识库「${t.n.name}」？这将创建副本，原文件不移动，副本可能继承目标知识库的权限。`
        : (it.kind === 'im'
          ? `上传并放入「${itemLabel}」到知识库「${t.n.name}」？系统会先暂存到你的飞书云盘再移入该知识库，新节点将继承目标知识库的权限。`
          : `复制并放入「${itemLabel}」到知识库「${t.n.name}」？系统会先生成副本暂存云盘再移入该知识库，原文件不移动，新节点将继承目标知识库的权限。`);
      if (!confirm(promptMsg)) return;
    }
    const key = t.row.dataset.wsNode;
    const projectId = wsCurrentProjectId();
    const busy = WS.busy;
    const setBusy = (active, labelText = '放入中…') => {
      if (busy !== WS.busy) return;
      const cur = busy[key] || { count: 0, label: labelText };
      if (active) {
        busy[key] = { count: cur.count + 1, label: labelText };
      } else {
        if (cur.count <= 1) delete busy[key];
        else busy[key] = { count: cur.count - 1, label: cur.label };
      }
      renderWorkspace();
    };
    const busyText = destWiki ? (it.kind === 'im' ? '上传放入中…' : '移入中…') : '上传中…';
    setBusy(true, busyText);
    try {
      const req = { ...it, folder_token: destDrive ? t.n.token : '',
        dest_source: destWiki ? 'wiki' : 'drive',
        dest_space_id: destWiki ? t.n.space_id : '',
        dest_parent_token: destWiki && t.n.kind === 'node' ? t.n.token : '' };
      const { json } = await apiFetch('/api/workspace/copy', { method: 'POST', projectId, timeout: 180000, body: JSON.stringify(req) });
      if (busy !== WS.busy) return;
      if (json.code !== 0) {
        if (json.need_scope && confirm((json.msg || '当前飞书授权缺少云盘或知识库写入权限') + '\n\n是否立即前往飞书重新授权？')) {
          startFeishuOAuth(el.btnStartOAuth, { workspace: true });
          return;
        }
        showToast('操作失败: ' + (json.msg || ''), 'error'); return;
      }
      showToast('已放入「' + ((json.data && json.data.name) || '文件') + '」到「' + t.n.name + '」', 'success');
      t.n.expandable = true;
      delete WS.kids[key];
      WS.open[key] = true;
      await wsLoadKids(key, t.n, false, true);
      const createdName = json.data?.name;
      const createdUrl = json.data?.url;
      if ((createdName || createdUrl) && !WS.kids[key]?.items?.some(x => (createdUrl && x.url === createdUrl) || (createdName && x.name === createdName))) {
        setTimeout(() => {
          if (busy !== WS.busy) return;
          delete WS.kids[key];
          wsLoadKids(key, t.n, false, true);
        }, 900);
      }
    } catch (err) {
      showToast('操作失败: ' + err.message, 'error');
    } finally {
      setBusy(false);
    }
  });
}

function installWorkspaceHandlers() {
  document.addEventListener('click', async (e) => {
    const tab = e.target.closest('[data-dtab]');
    if (tab) { applyDetailTab(tab.dataset.dtab); return; }
    if (e.target.closest('[data-ws-refresh]')) {
      const nodes = WS.nodes;
      const scopes = wsScopes();
      const roots = scopes.flatMap(({ scope }) => wsSectionLinks(scope).map(link => wsNodeKey(scope + '#' + link.id, link)));
      const keys = new Set([...roots.filter(key => nodes[key]?.expandable), ...wsOpenDirectoryKeys(scopes)]);
      for (const key of keys) {
        if (nodes !== WS.nodes) break;
        WS.open[key] = true;
        await wsLoadKids(key, nodes[key], false, true);
      }
      return;
    }
    const add = e.target.closest('[data-ws-add]');
    if (add) { openWsPicker(add.dataset.wsAdd); return; }
    if (e.target.closest('[data-ws-close]') || e.target.classList.contains('ws-picker-mask')) { closeWsPicker(); return; }
    const src = e.target.closest('[data-ws-src]');
    if (src && WS.picker) { WS.picker.src = src.dataset.wsSrc; renderWsPicker(); wsEnsurePickerRoot(); return; }
    const pick = e.target.closest('[data-ws-pick]');
    if (pick) { wsPick(pick.dataset.wsPick); return; }
    const del = e.target.closest('[data-ws-del]');
    if (del) {
      const scope = del.dataset.wsDelScope;
      const projectId = del.dataset.wsProject || wsCurrentProjectId();
      try {
        const { json } = await apiFetch('/api/workspace/links/remove', { method: 'POST', projectId, body: JSON.stringify({ scope, id: del.dataset.wsDel }) });
        if (json.code !== 0) throw new Error(json.msg || '请重试');
        await wsLinksChanged(scope, projectId);
      } catch (err) { showToast('取消关联失败: ' + err.message, 'error'); }
      return;
    }
    const retry = e.target.closest('[data-ws-retry]');
    if (retry) {
      const key = retry.dataset.wsRetry;
      const node = WS.nodes[key] || (WS.picker ? wsPickerRootNode(WS.picker.src) : null);
      if (node) await wsLoadKids(key, node, !!WS.kids[key]?.retryMore, true);
      return;
    }
    const more = e.target.closest('[data-ws-more]');
    if (more) { const key = more.dataset.wsMore; const n = WS.nodes[key] || (WS.picker ? wsPickerRootNode(WS.picker.src) : null); if (n) wsLoadKids(key, n, true); return; }
    if (e.target.closest('a')) return;
    const tg = e.target.closest('[data-ws-toggle]');
    if (tg) {
      const key = tg.dataset.wsToggle;
      const n = WS.nodes[key];
      if (!n) return;
      WS.open[key] = !WS.open[key];
      const page = WS.kids[key];
      if (WS.open[key] && (!page || page.err || Date.now() - new Date(page.updatedAt).getTime() >= 15 * 60000)) {
        wsLoadKids(key, n, false, !!page?.err);
      } else wsRefresh();
    }
  });
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    if (e.target.closest('a')) return;
    const btn = e.target.closest('[role="button"][data-ws-toggle]');
    if (!btn) return;
    e.preventDefault();
    btn.click();
  });
}

// ---- 会话标题自定义（点击标题进入编辑，≤20 字，回车/失焦保存，Esc 取消）----
function startTitleEdit() {
  const conv = currentConv();
  if (!conv || !el.chatConvTitle || state.titleEditing) return;
  state.titleEditing = true;
  const h = el.chatConvTitle;
  const input = document.createElement('input');
  input.type = 'text';
  input.className = 'chat-topic-title-input';
  input.maxLength = 20;
  input.value = convTitleOf(conv);
  input.placeholder = conv.title || '会话标题';
  h.textContent = '';
  h.appendChild(input);
  input.focus();
  input.select();
  let done = false;
  const finish = async (save) => {
    if (done) return;
    done = true;
    state.titleEditing = false;
    const next = input.value.trim();
    const before = conv.custom_title || '';
    // 与默认标题相同 = 没自定义（清除映射）
    const store = next === (conv.title || '') ? '' : next;
    if (save && store !== before) {
      try {
        const { json } = await apiFetch(`/api/conversations/${encodeURIComponent(conv.id)}/title`, { method: 'PUT', body: JSON.stringify({ title: store }) });
        if (json.code === 0) {
          const t = (json.data && json.data.custom_title) || '';
          [state.allConversations, state.conversations].forEach(list => (list || []).forEach(c => { if (c.id === conv.id) c.custom_title = t; }));
          conv.custom_title = t;
        } else {
          showToast('修改标题失败: ' + (json.msg || ''), 'error');
        }
      } catch (err) {
        showToast('修改标题失败: ' + err.message, 'error');
      }
    }
    h.textContent = convTitleOf(currentConv());
    h.title = h.textContent + '（点击修改）';
    filterAndRenderConversations();
  };
  input.addEventListener('keydown', (ev) => {
    if (ev.key === 'Enter') { ev.preventDefault(); finish(true); }
    else if (ev.key === 'Escape') { ev.preventDefault(); finish(false); }
  });
  input.addEventListener('blur', () => finish(true));
}

// 发送消息与排队机制
async function sendMessage() {
  const content = el.chatInput.value.trim();
  const files = pendingFiles.slice();
  const refs = pendingRefs.slice();
  if (!content && !files.length && !refs.length) return;

  if (!state.selectedConvId) {
    showToast('当前开发项暂无会话，请先点击「新建会话」', 'info');
    return;
  }

  el.chatInput.value = '';
  state.inputExpanded = false;
  document.querySelector('.chat-input-panel')?.classList.remove('is-expanded');
  document.getElementById('btnExpandInput')?.setAttribute('aria-pressed', 'false');
  autoGrowChatInput();
  el.chatInput.focus();
  pendingFiles = [];
  pendingRefs = [];
  renderAttachChips();
  if (state.drafts) delete state.drafts[state.selectedConvId];

  const mk = (extra) => Object.assign({
    id: 'queue_' + Date.now() + '_' + Math.random().toString(36).substr(2, 4),
    convId: state.selectedConvId,
    senderName: getMyName() || '我',
    createdAt: new Date().toISOString(),
    status: 'queued'
  }, extra);
  // 加入发送排队队列：先文字，再逐个附件
  // 文字 + 附件合并成一条消息（没写文字就不带文字，不替用户补话）
  const shown = [content, ...refs.map(r => '🔗 ' + r.name), ...files.map(f => '📎 ' + f.name)].filter(Boolean).join('\n');
  state.sendQueue.push(mk(files.length || refs.length ? { content: shown, text: content, files, refs } : { content, text: content }));
  renderMessages();
  el.messageStream.scrollTop = el.messageStream.scrollHeight;

  // 触发队列异步顺序消费
  processSendQueue();
}

// ---- 等待呆呆鸟首次回复的状态提示 ----
// state.waitReply = { convId, since(ms，服务端消息时间) }；出现晚于 since 的非本人消息即视为已回复。
function markWaitReply(convId, createdAt) {
  let since = Date.parse(createdAt || '');
  if (!since || isNaN(since)) since = Date.now();
  state.waitReply = { convId, since, startedAt: Date.now() };
  lastMsgPollAt = 0; // 让下一个节拍立刻拉一次
  renderWaitCard();
}

function checkWaitReply(convId, msgs) {
  const w = state.waitReply;
  if (!w || w.convId !== convId) return;
  const replied = (msgs || []).some(m => m.sender_type !== 'user' && Date.parse(m.created_at || '') >= w.since - 1000);
  if (replied || Date.now() - w.startedAt > REPLY_WAIT_MAX_MS) {
    state.waitReply = null;
    renderWaitCard();
  }
}

function renderWaitCard() {
  const box = document.getElementById('msgWait');
  if (!box) return;
  const w = state.waitReply;
  if (!w || w.convId !== state.selectedConvId) {
    if (box.innerHTML) box.innerHTML = '';
    return;
  }
  const sec = Math.max(0, Math.floor((Date.now() - w.startedAt) / 1000));
  const t = sec < 60 ? `已等待 ${sec} 秒` : `已等待 ${Math.floor(sec / 60)} 分 ${sec % 60} 秒`;
  const text = sec < 60 ? '已发送，等待呆呆鸟回复…' : '呆呆鸟还在处理中，请稍候…';
  const html = `<div class="reply-wait"><span class="reply-wait-dots"><i></i><i></i><i></i></span><span>${text}</span><span class="reply-wait-t">${t}</span></div>`;
  const first = !box.innerHTML;
  box.innerHTML = html;
  if (first && el.messageStream) el.messageStream.scrollTop = el.messageStream.scrollHeight;
}
setInterval(() => { if (state.waitReply) { checkWaitReply(state.waitReply.convId, state.messageCache[state.waitReply.convId]); renderWaitCard(); } }, 1000);

// ---- 聊天附件（方案一：上传到飞书并以话题回复发出）----
const ATTACH_MAX_IMAGE = 10 * 1024 * 1024;
const ATTACH_MAX_FILE = 20 * 1024 * 1024;
let pendingFiles = [];
let pendingRefs = []; // 从工作区拖进输入框的飞书文件（只带链接，随消息发出）

function isImageFile(f) {
  return /\.(jpe?g|png|gif|bmp|webp|tiff|ico|heic)$/i.test(f.name) || (f.type || '').startsWith('image/');
}

function addPendingFiles(list) {
  Array.from(list || []).forEach((f) => {
    if (!f || !f.size) { showToast(`「${f ? f.name : '文件'}」为空文件，已忽略`, 'info'); return; }
    const img = isImageFile(f);
    const limit = img ? ATTACH_MAX_IMAGE : ATTACH_MAX_FILE;
    if (f.size > limit) { showToast(`「${f.name}」超过飞书限制（${img ? '图片 10MB' : '文件 20MB'}）`, 'error'); return; }
    pendingFiles.push(f);
  });
  renderAttachChips();
}

function renderAttachChips() {
  const box = document.getElementById('attachChips');
  if (!box) return;
  box.hidden = pendingFiles.length === 0 && pendingRefs.length === 0;
  const refChips = pendingRefs.map((r, i) => `<span class="attach-chip attach-ref" title="${escapeHTML(r.url)}">🔗<span class="nm">${escapeHTML(r.name)}</span><button type="button" class="x" data-ref-rm="${i}" title="移除">×</button></span>`).join('');
  box.innerHTML = refChips + pendingFiles.map((f, i) => {
    const thumb = isImageFile(f) ? `<img src="${URL.createObjectURL(f)}" alt="">` : '📎';
    return `<span class="attach-chip">${thumb}<span class="nm" title="${escapeHTML(f.name)}">${escapeHTML(f.name)}</span><button type="button" class="x" data-attach-rm="${i}" title="移除">×</button></span>`;
  }).join('');
}

function initAttachments() {
  const btn = document.getElementById('btnAttach');
  const input = document.getElementById('attachInput');
  const chips = document.getElementById('attachChips');
  const form = el.chatInput && el.chatInput.closest('.input-form');
  if (!btn || !input || !form) return;
  btn.addEventListener('click', () => { if (!el.chatInput.disabled) input.click(); });
  input.addEventListener('change', () => { addPendingFiles(input.files); input.value = ''; });
  chips.addEventListener('click', (e) => {
    const rr = e.target.closest('[data-ref-rm]');
    if (rr) { pendingRefs.splice(Number(rr.dataset.refRm), 1); renderAttachChips(); return; }
    const rm = e.target.closest('[data-attach-rm]');
    if (!rm) return;
    pendingFiles.splice(Number(rm.dataset.attachRm), 1);
    renderAttachChips();
  });
  el.chatInput.addEventListener('paste', (e) => {
    const files = Array.from((e.clipboardData && e.clipboardData.files) || []);
    if (!files.length) return;
    e.preventDefault();
    addPendingFiles(files.map((f, i) => (f.name && f.name !== 'image.png') ? f : new File([f], `截图-${Date.now()}-${i + 1}.${(f.type.split('/')[1] || 'png')}`, { type: f.type })));
  });
  ['dragenter', 'dragover'].forEach(ev => form.addEventListener(ev, (e) => {
    const types = Array.from((e.dataTransfer && e.dataTransfer.types) || []);
    if (types.includes('Files') || types.includes(WS_DRAG_MIME)) { e.preventDefault(); form.classList.add('drag-over'); }
  }));
  ['dragleave', 'drop'].forEach(ev => form.addEventListener(ev, (e) => {
    if (ev === 'dragleave' && form.contains(e.relatedTarget)) return;
    form.classList.remove('drag-over');
  }));
  form.addEventListener('drop', (e) => {
    const raw = e.dataTransfer && e.dataTransfer.getData(WS_DRAG_MIME);
    if (raw) {
      e.preventDefault();
      let it = null;
      try { it = JSON.parse(raw); } catch (x) { /* ignore */ }
      if (it?.from === 'local') { void localWorkspace.attach(it); return; }
      if (it?.from === 'comm') {
        if (it.projectId === commChat.projectId && it.chatId === commChat.chatId) {
          void addCommChatAttachment(commChat.attachments.find(file => file.url === it.url));
        }
        return;
      }
      if (it && it.url && isSafeUrl(it.url) && (it.from === 'ws' || (it.from === 'chat' && it.kind === 'link')) && !el.chatInput.disabled) {
        if (!pendingRefs.some(r => r.url === it.url)) pendingRefs.push({ name: it.name || '飞书文件', url: it.url });
        renderAttachChips();
      }
      return;
    }
    if (!e.dataTransfer || !e.dataTransfer.files.length) return;
    e.preventDefault();
    if (!el.chatInput.disabled) addPendingFiles(e.dataTransfer.files);
  });
}

// 发送失败：内容回填输入框（输入框为空且仍在该会话时）
function restoreFailedContent(item) {
  const txt = (item.files || item.refs) ? (item.text || '') : item.content;
  const files = Array.isArray(item.files) ? item.files : [];
  const refs = Array.isArray(item.refs) ? item.refs : [];
  if (state.selectedConvId !== item.convId) {
    // 人已经切到别的会话：退回到原会话的草稿，不打扰当前输入
    if (!state.drafts) state.drafts = {};
    const d = state.drafts[item.convId] || { text: '', files: [], refs: [] };
    if (txt && !d.text.trim()) d.text = txt;
    d.files = d.files.concat(files);
    d.refs = (d.refs || []).concat(refs);
    if (d.text || d.files.length || d.refs.length) state.drafts[item.convId] = d;
    return;
  }
  if (files.length || refs.length) { pendingFiles.push(...files); pendingRefs.push(...refs); renderAttachChips(); }
  if (txt && el.chatInput) {
    if (!el.chatInput.value.trim()) {
      el.chatInput.value = txt;
    } else if (el.chatInput.value.indexOf(txt) === -1) {
      el.chatInput.value = el.chatInput.value + "\n\n" + txt;
    }
    autoGrowChatInput();
    el.chatInput.focus();
  }
}

function friendlySendError(msg) {
  let errorMsg = msg || '未知错误';
  if (errorMsg.includes('99992354') || errorMsg.includes('not exist')) {
    errorMsg = '该会话对应的飞书群话题在飞书中不存在或已被删除。';
  } else if (errorMsg.includes('99991677') || errorMsg.includes('token expired')) {
    errorMsg = '飞书个人授权已失效，请在「个人配置 → 飞书个人授权」重新授权。';
  }
  return errorMsg;
}

async function processSendQueue() {
  if (state.isProcessingQueue) return;
  state.isProcessingQueue = true;

  while (state.sendQueue.length > 0) {
    const current = state.sendQueue[0];
    current.status = 'sending';
    if (state.selectedConvId === current.convId) renderMessages();

    if (el.btnSendMessage) {
      el.btnSendMessage.disabled = true;
      el.btnSendMessage.innerHTML = `${SPINNER}<span>处理中 (${state.sendQueue.length})</span>`;
    }

    try {
      let reqUrl = `/api/conversations/${encodeURIComponent(current.convId)}/messages`;
      let reqOpts = { method: 'POST', timeout: 60000, body: JSON.stringify({ content: current.content }) };
      if ((current.files && current.files.length) || (current.refs && current.refs.length)) {
        const fd = new FormData();
        fd.append('content', current.text || '');
        (current.files || []).forEach(f => fd.append('file', f, f.name));
        if (current.refs && current.refs.length) fd.append('links', JSON.stringify(current.refs));
        reqUrl = `/api/conversations/${encodeURIComponent(current.convId)}/send`;
        reqOpts = { method: 'POST', timeout: 180000, body: fd };
      }
      const { status, json } = await apiFetch(reqUrl, reqOpts);
      state.sendQueue.shift(); // 无论成败均出队
      if (json.code === 0) {
        markWaitReply(current.convId, json.data && json.data.user_msg && json.data.user_msg.created_at);
        if (state.selectedConvId === current.convId) {
          await loadConversationMessages(current.convId);
        }
      } else if (handleNeedAuth(status, json, '发送消息')) {
        // 未授权 / 授权失效：后续排队消息同样会失败，一并退回
        const rest = state.sendQueue.filter(q => q.convId === current.convId);
        state.sendQueue = state.sendQueue.filter(q => q.convId !== current.convId);
        restoreFailedContent({ ...current, text: [current.text, ...rest.map(q => q.text)].filter(Boolean).join('\n\n'), content: [current.content, ...rest.map(q => q.content)].join('\n\n') });
        if (state.selectedConvId === current.convId) renderMessages();
      } else {
        showToast('发送失败: ' + friendlySendError(json.msg), 'error');
        restoreFailedContent(current);
        if (state.selectedConvId === current.convId) renderMessages();
      }
    } catch (err) {
      console.error('发送消息异常:', err);
      state.sendQueue.shift();
      showToast('发送失败: ' + err.message, 'error');
      restoreFailedContent(current);
      if (state.selectedConvId === current.convId) renderMessages();
    }
  }

  if (el.btnSendMessage) {
    el.btnSendMessage.disabled = !!(el.chatInput && el.chatInput.disabled);
    el.btnSendMessage.innerHTML = `<span>发送</span><span class="send-icon">${ICONS.send}</span>`;
  }
  state.isProcessingQueue = false;
  if (state.selectedConvId) renderMessages();
}

function connectWorkbenchEvents() {
  if (typeof EventSource !== 'function' || state.eventSource) return;
  const source = new EventSource('/api/events');
  state.eventSource = source;
  let ready = null;
  const align = () => {
    void loadConversationMessages(state.selectedConvId, true, true, false);
    void pollConversationList(true);
    if (state.currentView === 'conversations' && WS.tab === 'comm') void loadCommChats(true, true);
  };
  source.onopen = align;
  source.onerror = () => {
    ready = null;
    state.eventWSReady = false;
  };
  source.addEventListener('status', event => {
    const status = JSON.parse(event.data);
    if (status.ready && ready === false) align();
    ready = state.eventWSReady = status.ready === true;
  });
  const onChange = event => {
    const data = JSON.parse(event.data);
    if (data.project_id !== currentEventProjectID()) return;
    if (event.type === 'message' && data.conv_id === state.selectedConvId) {
      void loadConversationMessages(state.selectedConvId, true, true);
    } else {
      void pollConversationList(true);
    }
  };
  source.addEventListener('message', onChange);
  source.addEventListener('conv_list', onChange);
  source.addEventListener('comm_message', event => {
    const data = JSON.parse(event.data);
    if (data.project_id !== currentEventProjectID()) return;
    const chat = (commChat.chats || []).find(item => item.chat_id === data.chat_id);
    if (!chat || chat.in_chat === false) return;
    const viewing = state.currentView === 'conversations' && WS.tab === 'comm' && data.chat_id === commChat.chatId;
    if (viewing) {
      if (commChat.loading) commChat.eventPending = true;
      else void loadCommChatMessages({ refresh: true });
      return;
    }
    if (commChat.listLoading) commChat.listPending = true;
    else void loadCommChats(false, true);
  });
}

// 只轮询当前打开的会话，页面隐藏时暂停。
let lastMsgPollAt = 0;
async function pollActiveConversation() {
  if (document.hidden || state.currentView !== 'conversations' || !state.selectedConvId) return;
  if (activeMessageLoads.has(activeMessageLoadKey(currentEventProjectID(), state.selectedConvId))) return;
  const waiting = state.waitReply && state.waitReply.convId === state.selectedConvId;
  const interval = state.eventWSReady
    ? (hasActiveBotCard(state.messages) ? MSG_POLL_FAST_INTERVAL : MSG_POLL_SSE_INTERVAL)
    : (waiting ? MSG_POLL_FAST_INTERVAL : MSG_POLL_INTERVAL);
  if (Date.now() - lastMsgPollAt < interval - 150) return;
  lastMsgPollAt = Date.now();
  await loadConversationMessages(state.selectedConvId, true);
}

// 每 30 秒拉一次会话列表（只含新消息标记等元数据，不拉任何会话内容）
let convListPollBusy = false;
let convListPollDirty = false;
async function pollConversationList(fromEvent = false) {
  if (convListPollBusy) {
    if (fromEvent) convListPollDirty = true;
    return;
  }
  if (!fromEvent && document.hidden) return;
  if (!fromEvent && state.currentView === 'conversations') void loadCommChats(false, true);
  const projectID = currentEventProjectID();
  convListPollBusy = true;
  try {
    const { json } = await apiFetch('/api/conversations');
    if (currentEventProjectID() === projectID && json.code === 0 && Array.isArray(json.data)) {
      // 当前打开的会话以本地「已读」为准，避免列表返回早于清除标记时闪红点
      state.allConversations = json.data.map(c => (c.id === state.selectedConvId ? { ...c, has_new: false } : c));
      filterAndRenderConversations();
    }
  } catch (e) {
    // 容错忽略轮询波动
  } finally {
    convListPollBusy = false;
    if (convListPollDirty) {
      convListPollDirty = false;
      void pollConversationList(true);
    }
  }
}

function updateDispTitleCounter() {
  if (!el.dispConvTitle || !el.dispTitleCounter) return;
  const len = Array.from(el.dispConvTitle.value).length;
  el.dispTitleCounter.textContent = `${len}/20 字`;
  el.dispTitleCounter.classList.toggle('is-over', len > 20);
}

// 从任务中智能提取 FS 功能文档链接
function getTaskFSDoc(task) {
  if (!task) return { url: '', name: '' };
  if (task.fs_doc_url) {
    return { url: task.fs_doc_url, name: task.fs_doc_name || 'FS功能规格文档' };
  }
  if (task.fields) {
    for (const [k, v] of Object.entries(task.fields)) {
      if (k.includes('FS') || k.includes('方案') || k.includes('文档') || k.includes('规格') || k.includes('说明书')) {
        const found = extractDocURLFromValue(v);
        if (found.url) return found;
      }
    }
    if (task.fields['备注']) {
      const found = extractDocURLFromValue(task.fields['备注']);
      if (found.url) return found;
    }
  }
  return { url: '', name: '' };
}

function extractDocURLFromValue(v) {
  if (!v) return { url: '', name: '' };
  if (typeof v === 'string') {
    const m = v.match(/https?:\/\/[^\s"'<>]+/);
    if (m) return { url: m[0], name: 'FS功能规格文档' };
  } else if (typeof v === 'object') {
    if (v.link && typeof v.link === 'string') return { url: v.link, name: v.text || 'FS功能规格文档' };
    if (v.url && typeof v.url === 'string') return { url: v.url, name: v.name || v.title || 'FS功能规格文档' };
    if (Array.isArray(v)) {
      for (const item of v) {
        const res = extractDocURLFromValue(item);
        if (res.url) return res;
      }
    }
  }
  return { url: '', name: '' };
}

// ---------- 会话 ↔ 条目（多对多） ----------
// 条目 = { list_id, record_id, title }；开发清单条目 list_id 固定为 'dev'，record_id 为开发项 ID（提交时走 task_ids）
const DEV_LIST_ID = 'dev';
function dispItemKey(it) { return `${it.list_id}|${it.record_id}`; }
function listNameOf(id) {
  if (id === DEV_LIST_ID) return '开发清单';
  const l = (state.lists || []).find(x => x.id === id);
  return l ? l.name : '已删除的清单';
}
function devItemOf(task) { return { list_id: DEV_LIST_ID, record_id: task.id, title: task.title || taskNo(task) }; }
// 弹窗内已选标签：弹窗限定同一清单，标签不再带清单名前缀
function dispItemLabel(it) {
  if (it.list_id === DEV_LIST_ID) {
    const t = (state.tasks || []).find(x => x.id === it.record_id);
    return t ? `[${taskNo(t)}] ${t.title || ''}`.trim() : (it.title || it.record_id);
  }
  return it.title || '（无标题）';
}
// 会话关联的可配置清单条目（兼容旧的单来源字段）
function convSourceItems(c) {
  if (!c) return [];
  // 开发清单条目（list_id=dev）过渡期仍按 task_ids 展示，这里排除，避免重复
  const items = Array.isArray(c.source_items) ? c.source_items.filter(it => it.list_id !== DEV_LIST_ID) : [];
  if (c.source_list_id && c.source_record_id && !items.some(it => it.list_id === c.source_list_id && it.record_id === c.source_record_id)) {
    items.unshift({ list_id: c.source_list_id, record_id: c.source_record_id, title: '' });
  }
  return items;
}
function srcItemText(it) {
  let t = it.title;
  if (!t) t = (state.listItems || []).find(x => x.list_id === it.list_id && x.record_id === it.record_id)?.title; // 老会话没有标题快照
  return `${listNameOf(it.list_id)} · ${t || '（无标题）'}`;
}

let listItemsInFlight = null;
async function loadListItems() {
  if (listItemsInFlight) return listItemsInFlight;
  listItemsInFlight = (async () => {
    try {
      const { json } = await apiFetch('/api/list-items', { timeout: 30000 });
      if (json.code === 0) state.listItems = json.data?.items || [];
    } catch (e) { /* 保留旧候选 */ }
    finally { listItemsInFlight = null; }
  })();
  return listItemsInFlight;
}

function truncRunes(str, n) { return Array.from(String(str || '')).slice(0, n).join(''); }
function multiItemTitle(first, n) {
  const suffix = `等${n}项`;
  return truncRunes(String(first || '').trim(), 20 - Array.from(suffix).length) + suffix;
}

// 新建会话可选的清单：开发清单 + 各可配置清单（问题45：一个会话只能关联同一清单的条目）
function dispListOptions() {
  const out = [{ id: DEV_LIST_ID, name: '开发清单' }];
  (state.lists || []).forEach(l => { if (l.kind !== 'development') out.push({ id: l.id, name: l.name }); });
  return out;
}

function renderDispListSelect() {
  const sel = document.getElementById('dispListSelect');
  if (!sel) return;
  const opts = dispListOptions();
  if (!opts.some(o => o.id === state.dispListId)) opts.push({ id: state.dispListId, name: listNameOf(state.dispListId) });
  sel.innerHTML = opts.map(o => `<option value="${escapeHTML(o.id)}">${escapeHTML(o.name)}</option>`).join('');
  sel.value = state.dispListId;
}

// 打开“新建会话”弹窗。opts.items 预选条目（须同一清单）；opts.listId 指定清单；
// 都不传时：在可配置清单页默认该清单，否则默认开发清单并带入当前聚焦的开发项
function openDispatchModal(opts = {}) {
  populateConvTaskDropdown();
  let items = Array.isArray(opts.items) ? opts.items : null;
  if (!items && opts.source) items = [{ list_id: opts.source.list_id, record_id: opts.source.record_id, title: opts.title || '', prompt: opts.prompt }];
  const view = String(state.currentView || '');
  let listId = opts.listId || items?.[0]?.list_id || (view.startsWith('list:') ? view.slice(5) : DEV_LIST_ID);
  if (!items) {
    const t = listId === DEV_LIST_ID && state.selectedTaskId ? (state.tasks || []).find(x => x.id === state.selectedTaskId) : null;
    items = t ? [devItemOf(t)] : [];
  }
  state.dispListId = listId;
  state.dispItems = items.filter(it => it && it.list_id === listId).map(it => ({ ...it }));
  renderDispListSelect();
  state.dispTitleTouched = false;
  state.dispPromptTouched = false;
  state.dispStructIgnored = false;
  state.dispDraftAIState = '';
  state.dispDraftSeq = (state.dispDraftSeq || 0) + 1;
  const search = document.getElementById('dispPickSearch');
  if (search) search.value = '';
  setDispPickMenuOpen(false);
  applyDispatchDefaults();
  renderDispPicker();
  loadListItems().then(() => {
    const menu = document.getElementById('dispPickMenu');
    if (menu && !menu.hidden) renderDispPicker();
  });
  renderDispatchRepos();
  syncDispatchRepoVisibility();
  renderDevDocStatus();
  loadDevDoc();
  state.dispSkillsTouched = false;
  loadMyPrompts().then(changed => { if (changed && el.dispatchModal.style.display === 'flex') applyDispatchDefaults(); });
  const project = state.currentProject;
  document.getElementById('dispBackgroundGroup').hidden = !(project?.background_files?.length || project?.description);
  const bgChk = document.getElementById('dispIncludeBg');
  if (bgChk) bgChk.checked = false;
  state.dispBgAppendedText = '';
  state.dispBackgroundRequest = (state.dispBackgroundRequest || 0) + 1;
  el.dispatchModal.style.display = 'flex';
  checkDispPromptStructure();
  setTimeout(() => {
    if (el.dispConvTitle && el.dispConvTitle.value) {
      el.dispConvTitle.focus();
      el.dispConvTitle.select();
    }
  }, 0);
}

// 兼容旧调用：来源模式已改为预选标签
function setDispatchSourceMode() {}

function buildLocalUnstructuredPrompt(items) {
  if (!items || !items.length) return '';
  if (items.length === 1) {
    const it = items[0];
    if (it.list_id === DEV_LIST_ID) {
      const task = (state.tasks || []).find(t => t.id === it.record_id);
      if (task) {
        const taskConvs = convsOfTask(task);
        const existingCount = Math.max(taskConvs.length, task.conversation_count || 0);
        const fsDoc = getTaskFSDoc(task);
        const recId = task.bitable_record_id || task.id || it.record_id;
        const name = (!task.code_hidden && task.code) ? `${task.code}「${task.title}」` : `「${task.title}」`;
        const idTag = recId ? `（${recId}）` : '';
        if (existingCount > 0) {
          const prevTitle = taskConvs[0]?.title || '';
          const parts = [`这是 ${name}${idTag} 的第 ${existingCount + 1} 轮跟进`];
          if (prevTitle) parts[0] += `（上一轮讨论「${prevTitle}」）`;
          if (task.handover_doc_url) parts.push(`交接文档见 ${task.handover_doc_url}`);
          if (fsDoc.url) parts.push(`功能文档见 ${fsDoc.url}`);
          parts.push('请接着上次的结果继续往下推进实现。');
          return parts.join('，');
        }
        const desc = (task.description && task.description !== task.title) ? `，主要涉及 ${task.description}` : '';
        const fsText = fsDoc.url ? `，功能文档在这里：${fsDoc.url}` : '';
        return `请帮我推进 ${name}${idTag}${desc}${fsText}，先帮我结合代码梳理下实现思路和要改的地方。`;
      }
    }
    const label = it.title || listNameOf(it.list_id);
    const idTag = it.record_id ? `（${it.record_id}）` : '';
    return `请帮我处理${listNameOf(it.list_id)}中的「${label}」${idTag}，先结合相关代码看下原因和改动方案。`;
  }
  const labels = items.map(it => {
    const title = it.list_id === DEV_LIST_ID
      ? ((state.tasks || []).find(x => x.id === it.record_id)?.title || it.title || it.record_id)
      : (it.title || it.record_id);
    return it.record_id ? `「${title}」（${it.record_id}）` : `「${title}」`;
  });
  return `请帮我一起处理${listNameOf(items[0].list_id)}里的这 ${items.length} 项：${labels.join('、')}。先结合对应代码看下具体情况和修改方案。`;
}

function setDispAILoading(on, text) {
  const wrap = document.getElementById('dispPromptWrap');
  const box = document.getElementById('dispAiLoading');
  const label = document.getElementById('dispAiLoadingText');
  if (wrap) wrap.classList.toggle('is-ai-loading', !!on);
  if (box) box.hidden = !on;
  if (label && text) label.textContent = text;
  if (el.dispPrompt) el.dispPrompt.readOnly = !!on;
  if (!on && el.dispConvTitle) {
    el.dispConvTitle.placeholder = '简短标题（≤20 字）';
  }
}

// 触发后端 AI 总结生成/润色（仅在未配置「我的提示词」或用户主动点击「重新生成」时使用）
async function requestDispAIDraft(items, userNote, mode, seq) {
  const includeBg = !!document.getElementById('dispIncludeBg')?.checked;
  if (!items.length && !userNote && !includeBg) {
    setDispAILoading(false);
    return;
  }
  const aiBtn = document.getElementById('dispAiDraftBtn');
  if (aiBtn) aiBtn.disabled = true;
  state.dispDraftAIState = 'loading';
  setDispAILoading(true, mode === 'polish' ? 'AI 正在润色为自然口语…' : 'AI 正在总结生成…');
  renderDispPromptSource();
  try {
    const { json } = await apiFetch('/api/dispatch-prompt-draft', {
      method: 'POST',
      timeout: 22000,
      body: JSON.stringify({
        source_items: items.map(it => ({ list_id: it.list_id, record_id: it.record_id, title: it.title || '' })),
        user_note: userNote || '',
        mode: mode || 'generate',
        include_background: includeBg,
      }),
    });
    if (el.dispatchModal.style.display !== 'flex') return;
    if (seq && seq !== state.dispDraftSeq) return;
    if (mode === 'generate' && state.dispPromptTouched) return;
    setDispAILoading(false);
    if (json.code !== 0) {
      if (mode === 'polish') showToast(json.msg || 'AI 整理失败', 'error');
      state.dispDraftAIState = 'fallback';
      if (mode === 'generate' && !el.dispPrompt.value && items.length) {
        el.dispPrompt.value = buildLocalUnstructuredPrompt(items);
      }
      renderDispPromptSource();
      return;
    }
    const d = json.data || {};
    if (d.title && !state.dispTitleTouched) {
      el.dispConvTitle.value = truncRunes(d.title, 20);
      updateDispTitleCounter();
    } else if (!state.dispTitleTouched && !el.dispConvTitle.value && items.length) {
      const firstTitle = items[0].title || listNameOf(items[0].list_id);
      el.dispConvTitle.value = items.length > 1 ? multiItemTitle(firstTitle, items.length) : truncRunes(firstTitle, 20);
      updateDispTitleCounter();
    }
    if (d.prompt) {
      el.dispPrompt.value = d.prompt;
      state.dispStructIgnored = false;
      if (mode === 'polish') state.dispPromptTouched = true;
      state.dispDraftAIState = d.ai_used ? 'ai' : 'fallback';
      renderDispPromptSource();
      checkDispPromptStructure();
      if (mode === 'polish' && !d.ai_used && d.fallback_reason) {
        showToast(d.fallback_reason, 'info');
      }
    }
  } catch (err) {
    if (mode === 'polish') showToast(err.message || 'AI 整理失败', 'error');
    if (!seq || seq === state.dispDraftSeq) {
      setDispAILoading(false);
      state.dispDraftAIState = 'fallback';
      if (mode === 'generate' && !state.dispPromptTouched && items.length) {
        el.dispPrompt.value = buildLocalUnstructuredPrompt(items);
        if (!state.dispTitleTouched && !el.dispConvTitle.value) {
          const firstTitle = items[0].title || listNameOf(items[0].list_id);
          el.dispConvTitle.value = items.length > 1 ? multiItemTitle(firstTitle, items.length) : truncRunes(firstTitle, 20);
          updateDispTitleCounter();
        }
      }
      renderDispPromptSource();
    }
  } finally {
    if (aiBtn) aiBtn.disabled = false;
    if (!seq || seq === state.dispDraftSeq) {
      setDispAILoading(false);
    }
  }
}

// 按已选条目生成默认标题与首条指令：有「我的提示词」按个人配置；否则留空正文并显示 AI 生成动效
function applyDispatchDefaults() {
  const items = state.dispItems || [];
  const keepTitle = state.dispTitleTouched ? el.dispConvTitle.value : null;
  const keepPrompt = state.dispPromptTouched ? el.dispPrompt.value : null;
  const seq = (state.dispDraftSeq = (state.dispDraftSeq || 0) + 1);
  state.dispDraftAIState = '';
  setDispAILoading(false);

  if (!items.length) {
    updateModalPromptForTask('');
    const gen = effectivePromptTpl(GENERAL_MENU_ID);
    el.dispPrompt.value = (gen.source === 'mine' && gen.tpl)
      ? renderPromptFromTemplate(gen.tpl, { fields: {} }, [], '通用协同')
      : '';
  } else {
    const first = items[0];
    const eff = effectivePromptTpl(first.list_id);
    const hasPersonal = eff.source === 'mine' && !!eff.tpl;

    if (items.length === 1 && first.list_id === DEV_LIST_ID) {
      updateModalPromptForTask(first.record_id);
    } else if (items.length === 1) {
      if (el.dispPromptLabel) el.dispPromptLabel.textContent = '想让我做什么';
      if (hasPersonal) {
        el.dispConvTitle.value = truncRunes(first.title || listNameOf(first.list_id), 20);
        el.dispPrompt.value = first.prompt || renderPromptFromTemplate(eff.tpl, cachedRecordOf(first), cachedFieldsOf(first.list_id), listNameOf(first.list_id));
      } else if (!state.dispPromptTouched) {
        if (!state.dispTitleTouched) {
          el.dispConvTitle.value = '';
          el.dispConvTitle.placeholder = 'AI 正在提炼标题…';
        }
        el.dispPrompt.value = '';
      }
    } else {
      if (el.dispPromptLabel) el.dispPromptLabel.textContent = `想让我做什么（已选 ${items.length} 项）`;
      if (hasPersonal) {
        const firstTitle = first.list_id === DEV_LIST_ID ? ((state.tasks || []).find(t => t.id === first.record_id)?.title || first.title) : first.title;
        el.dispConvTitle.value = multiItemTitle(firstTitle, items.length);
        const parts = items.map(it => {
          if (it.list_id === DEV_LIST_ID) {
            const t = (state.tasks || []).find(x => x.id === it.record_id);
            return t ? renderDevTemplate(eff.tpl, t, { round: 1, fs: getTaskFSDoc(t).url || '' }) : srcItemText(it);
          }
          return it.prompt || renderPromptFromTemplate(eff.tpl, cachedRecordOf(it), cachedFieldsOf(it.list_id), listNameOf(it.list_id));
        });
        el.dispPrompt.value = parts.join('\n\n');
      } else if (!state.dispPromptTouched) {
        if (!state.dispTitleTouched) {
          el.dispConvTitle.value = '';
          el.dispConvTitle.placeholder = 'AI 正在提炼标题…';
        }
        el.dispPrompt.value = '';
      }
    }
    if (!state.dispPromptTouched && !hasPersonal) {
      void requestDispAIDraft(items, '', 'generate', seq);
    }
  }
  if (keepTitle !== null) el.dispConvTitle.value = keepTitle;
  if (keepPrompt !== null) el.dispPrompt.value = keepPrompt;
  updateDispTitleCounter();
  renderDispPromptSource();
  renderDispatchSkills();
  checkDispPromptStructure();
}

function cachedFieldsOf(listId) {
  return SRC_DETAIL.data?.[listId]?.fields || [];
}
function cachedRecordOf(it) {
  const recs = SRC_DETAIL.data?.[it.list_id]?.records || [];
  return recs.find(r => r.record_id === it.record_id) || { fields: {} };
}

// 候选：只取指定清单的条目（开发清单=全部开发项；其他=该清单本地缓存条目，兜底已拉取的清单详情缓存）
function candidatesOfList(listId) {
  const id = listId || DEV_LIST_ID;
  if (id === DEV_LIST_ID) {
    const base = (state.tasks && state.tasks.length)
      ? state.tasks
      : (SRC_DETAIL.data[DEV_LIST_ID] ? devItemsFromListData(SRC_DETAIL.data[DEV_LIST_ID]) : []);
    return base.map(t => ({ list_id: DEV_LIST_ID, record_id: t.id, title: t.title || '', title_field: fieldMappingCfg().title || '标题', _code: taskNo(t), _seq: String(t.seq_no || '') }));
  }
  const fromItems = (state.listItems || []).filter(it => it.list_id === id)
    .map(it => ({ list_id: it.list_id, record_id: it.record_id, title: it.title, title_field: it.title_field || glDef(id)?.title_field, _code: it.seq ? '#' + it.seq : '', _seq: String(it.seq || '') }));
  if (fromItems.length) return fromItems;
  const cached = SRC_DETAIL.data[id];
  if (!cached || !Array.isArray(cached.records)) return [];
  const def = glDef(id);
  const fields = Array.isArray(cached.fields) ? cached.fields : [];
  const tf = glTitleField(def, fields);
  return cached.records.map((r, i) => ({
    list_id: id,
    record_id: r.record_id,
    title: String(r.fields?.[tf] || '').trim() || `${listNameOf(id)} #${i + 1}`,
    title_field: tf,
    _code: `#${i + 1}`,
    _seq: String(i + 1),
  }));
}

function dispCandidates(listId) {
  return candidatesOfList(listId || state.dispListId || DEV_LIST_ID);
}

function setDispPickMenuOpen(open) {
  const menu = document.getElementById('dispPickMenu');
  const trigger = document.getElementById('dispPickTrigger');
  const search = document.getElementById('dispPickSearch');
  if (!menu) return;
  const wasOpen = !menu.hidden;
  if (open && !wasOpen) {
    const items = state.dispItems || [];
    const listId = state.dispListId || items[0]?.list_id || DEV_LIST_ID;
    state.dispPendingListId = listId;
    state.dispPendingByList = {};
    if (items.length) {
      state.dispPendingByList[listId] = items.map(it => it.record_id);
    }
    state.dispPending = [...(state.dispPendingByList[listId] || [])];
    if (search) search.value = '';
    if (listId !== DEV_LIST_ID || !(state.listItems || []).length) {
      void loadListItems().then(() => {
        if (!menu.hidden) renderDispPicker();
      });
    }
  }
  menu.hidden = !open;
  if (trigger) trigger.setAttribute('aria-expanded', open ? 'true' : 'false');
  if (open) {
    renderDispPicker();
    if (!wasOpen && search && !window.matchMedia('(max-width: 768px)').matches) {
      setTimeout(() => search.focus(), 0);
    }
  }
}

function renderDispPicker() {
  const trigger = document.getElementById('dispPickTrigger');
  const summaryEl = document.getElementById('dispPickSummary');
  const menu = document.getElementById('dispPickMenu');
  const listSel = document.getElementById('dispListSelect');
  const clearBtn = document.getElementById('dispPickClear');
  const saveBtn = document.getElementById('dispPickSave');
  const countEl = document.getElementById('dispPickCount');
  const tagsEl = document.getElementById('dispPickTags');
  const listEl = document.getElementById('dispPickList');
  const search = document.getElementById('dispPickSearch');

  // 1. 胶囊始终显示已确认的绑定摘要，与对话顶部「未绑定 / 清单 · N 项」完全一致
  const committed = state.dispItems || [];
  const committedListId = committed[0]?.list_id || state.dispListId || DEV_LIST_ID;
  const committedName = listNameOf(committedListId);
  if (trigger) {
    trigger.classList.toggle('is-bound', committed.length > 0);
    trigger.title = committed.length
      ? `已关联 ${committed.length} 个条目：\n${committed.map(dispItemLabel).join('\n')}\n点击可切换清单、增删或清空`
      : '未关联条目（自由讨论）。点击可选择清单并关联（可多选）';
  }
  if (summaryEl) {
    if (!committed.length) {
      summaryEl.textContent = '未绑定';
    } else if (committed.length === 1) {
      summaryEl.textContent = `${committedName} · ${dispItemLabel(committed[0])}`;
    } else {
      summaryEl.textContent = `${committedName} · ${committed.length} 项`;
    }
  }
  if (!menu || menu.hidden || !listEl) return;

  // 2. 下拉浮层内部按会话绑定同款样式渲染（清单下拉 + 标签/提示 + 搜索 + 已选置顶列表 + 清空/保存）
  const opts = dispListOptions();
  let listId = state.dispPendingListId || committedListId;
  if (!opts.some(o => o.id === listId)) opts.push({ id: listId, name: listNameOf(listId) });
  state.dispPendingListId = listId;
  if (listSel) {
    listSel.innerHTML = opts.map(o => `<option value="${escapeHTML(o.id)}">${escapeHTML(o.name)}</option>`).join('');
    listSel.value = listId;
  }

  const pending = state.dispPending || [];
  if (!state.dispPendingByList) state.dispPendingByList = {};
  state.dispPendingByList[listId] = [...pending];

  const cands = dispCandidates(listId);
  const byId = new Map(cands.map(c => [c.record_id, c]));
  if (tagsEl) {
    if (pending.length) {
      tagsEl.innerHTML = pending.map(id => {
        const c = byId.get(id) || committed.find(it => it.list_id === listId && it.record_id === id);
        const label = listId === DEV_LIST_ID ? (c?._code || id) : `${listNameOf(listId)} · ${c?.title || id}`;
        const fullTitle = c ? `${c._code ? `[${c._code}] ` : ''}${c.title || ''}`.trim() : id;
        return `<span class="topic-bind-tag${listId === DEV_LIST_ID ? '' : ' is-src'}" title="${escapeHTML(fullTitle)}"><span class="topic-bind-tag-label">${escapeHTML(label)}</span><button type="button" class="topic-bind-tag-x" data-disp-remove="${escapeHTML(id)}" aria-label="移除 ${escapeHTML(label)}">×</button></span>`;
      }).join('');
    } else if (committed.length && committed[0].list_id !== listId) {
      tagsEl.innerHTML = `<span class="topic-bind-empty">当前已关联「${escapeHTML(listNameOf(committed[0].list_id))}」(${committed.length} 项)，在当前清单勾选并保存将切换关联</span>`;
    } else {
      tagsEl.innerHTML = `<span class="topic-bind-empty">未选择「${escapeHTML(listNameOf(listId))}」条目</span>`;
    }
  }

  const q = String(search ? search.value : '').trim().toLowerCase();
  const qNoHash = q.replace(/^#/, '');
  const list = cands.filter(c => !q
    || String(c.title || '').toLowerCase().includes(q)
    || String(c._code || '').toLowerCase().includes(q)
    || (c._seq && c._seq === qNoHash));
  const sel = new Set(pending);
  list.sort((a, b) => (sel.has(b.record_id) ? 1 : 0) - (sel.has(a.record_id) ? 1 : 0));

  const scrollTop = listEl.scrollTop;
  const shown = list.slice(0, 120);
  listEl.innerHTML = shown.length
    ? shown.map(c => {
        const titleText = `${c.title_field || '标题'}：${c.title || '（无标题）'}`;
        return `
        <label class="topic-bind-opt${sel.has(c.record_id) ? ' is-on' : ''}" title="${escapeHTML(titleText)}">
          <input type="checkbox" data-disp-pick="${escapeHTML(c.record_id)}"${sel.has(c.record_id) ? ' checked' : ''}>
          ${c._code ? `<span class="topic-bind-opt-code">${escapeHTML(c._code)}</span>` : ''}
          <span class="topic-bind-opt-title">${escapeHTML(titleText)}</span>
        </label>`;
      }).join('') + (list.length > shown.length ? `<div class="topic-bind-empty">还有 ${list.length - shown.length} 项，请输入关键词缩小范围</div>` : '')
    : `<div class="topic-bind-empty">${q ? '没有匹配的条目' : `「${escapeHTML(listNameOf(listId))}」暂无条目`}</div>`;
  listEl.scrollTop = scrollTop;

  const sameList = committed.length > 0 ? committed[0].list_id === listId : true;
  const curIds = sameList ? committed.map(it => it.record_id) : [];
  const changed = sameList
    ? (curIds.length !== pending.length || curIds.some((id, i) => id !== pending[i]))
    : pending.length > 0;
  if (saveBtn) saveBtn.disabled = !changed;
  if (clearBtn) clearBtn.hidden = committed.length === 0 && pending.length === 0;
  if (countEl) countEl.textContent = pending.length ? `已选 ${pending.length} 项` : '';
}

function toggleDispPendingPick(recordId, on) {
  const pending = state.dispPending || [];
  const i = pending.indexOf(recordId);
  if (on && i < 0) pending.push(recordId);
  if (!on && i >= 0) pending.splice(i, 1);
  state.dispPending = pending;
  if (!state.dispPendingByList) state.dispPendingByList = {};
  state.dispPendingByList[state.dispPendingListId || DEV_LIST_ID] = [...pending];
  renderDispPicker();
}

function commitDispPending() {
  const listId = state.dispPendingListId || state.dispListId || DEV_LIST_ID;
  const pending = state.dispPending || [];
  const cands = dispCandidates(listId);
  const prevById = new Map((state.dispItems || []).filter(it => it.list_id === listId).map(it => [it.record_id, it]));
  const nextItems = pending.map(id => {
    const c = cands.find(x => x.record_id === id);
    const prev = prevById.get(id);
    return {
      list_id: listId,
      record_id: id,
      title: c?.title || prev?.title || '',
      prompt: prev?.prompt,
    };
  });
  state.dispListId = listId;
  setDispPickMenuOpen(false);
  setDispItems(nextItems);
}

function setDispItems(items) {
  state.dispItems = items;
  applyDispatchDefaults();
  renderDispPicker();
}

function bindDispPicker() {
  const trigger = document.getElementById('dispPickTrigger');
  const menu = document.getElementById('dispPickMenu');
  const search = document.getElementById('dispPickSearch');
  const listEl = document.getElementById('dispPickList');
  const tagsEl = document.getElementById('dispPickTags');
  const listSel = document.getElementById('dispListSelect');
  const pickBox = document.getElementById('dispPick');
  if (!search || !listEl || !menu || !trigger) return;

  trigger.addEventListener('click', (e) => {
    e.stopPropagation();
    setDispPickMenuOpen(menu.hidden);
  });
  listSel?.addEventListener('change', e => {
    const nextListId = e.target.value || DEV_LIST_ID;
    if (!state.dispPendingByList) state.dispPendingByList = {};
    state.dispPendingByList[state.dispPendingListId || DEV_LIST_ID] = [...(state.dispPending || [])];
    state.dispPendingListId = nextListId;
    state.dispPending = [...(state.dispPendingByList[nextListId] || [])];
    search.value = '';
    renderDispPicker();
    if (nextListId !== DEV_LIST_ID) {
      void loadListItems().then(() => {
        if (!menu.hidden && state.dispPendingListId === nextListId) renderDispPicker();
      });
    }
  });
  search.addEventListener('input', () => renderDispPicker());
  document.getElementById('dispPickSave')?.addEventListener('click', () => commitDispPending());
  document.getElementById('dispPickClear')?.addEventListener('click', () => {
    state.dispPending = [];
    if (state.dispPendingByList) state.dispPendingByList[state.dispPendingListId || DEV_LIST_ID] = [];
    state.dispListId = state.dispPendingListId || state.dispListId || DEV_LIST_ID;
    setDispPickMenuOpen(false);
    setDispItems([]);
  });

  document.addEventListener('click', e => {
    if (menu.hidden || !e.target.isConnected) return;
    if (pickBox && pickBox.contains(e.target)) return;
    setDispPickMenuOpen(false);
  });
  listEl.addEventListener('change', e => {
    const cb = e.target.closest('input[data-disp-pick]');
    if (!cb) return;
    toggleDispPendingPick(cb.dataset.dispPick, cb.checked);
  });
  tagsEl?.addEventListener('click', e => {
    const b = e.target.closest('[data-disp-remove]');
    if (!b) return;
    e.stopPropagation();
    toggleDispPendingPick(b.dataset.dispRemove, false);
  });
  el.dispConvTitle?.addEventListener('input', () => { state.dispTitleTouched = true; });
  let structTimer = null;
  el.dispPrompt?.addEventListener('input', () => {
    state.dispPromptTouched = true;
    state.dispDraftAIState = '';
    clearTimeout(structTimer);
    structTimer = setTimeout(checkDispPromptStructure, 260);
  });
  document.getElementById('dispAiDraftBtn')?.addEventListener('click', () => {
    const items = state.dispItems || [];
    const cur = (el.dispPrompt?.value || '').trim();
    const usePolish = !!state.dispPromptTouched && !!cur;
    const includeBg = !!document.getElementById('dispIncludeBg')?.checked;
    if (!items.length && !cur && !includeBg) {
      showToast('请先选择条目、勾选带上项目背景，或先写几句想法', 'info');
      return;
    }
    void requestDispAIDraft(items, usePolish ? cur : '', usePolish ? 'polish' : 'generate', (state.dispDraftSeq = (state.dispDraftSeq || 0) + 1));
  });
  document.getElementById('dispStructToNatural')?.addEventListener('click', () => {
    const items = state.dispItems || [];
    const cur = (el.dispPrompt?.value || '').trim();
    if (!cur) return;
    void requestDispAIDraft(items, cur, 'polish', (state.dispDraftSeq = (state.dispDraftSeq || 0) + 1));
  });
  document.getElementById('dispStructIgnore')?.addEventListener('click', () => {
    state.dispStructIgnored = true;
    const w = document.getElementById('dispPromptStructWarn');
    if (w) w.hidden = true;
  });
  document.getElementById('dispAiSkipBtn')?.addEventListener('click', () => {
    state.dispDraftSeq = (state.dispDraftSeq || 0) + 1;
    state.dispPromptTouched = true;
    state.dispDraftAIState = '';
    setDispAILoading(false);
    renderDispPromptSource();
    el.dispPrompt?.focus();
  });
}

// 检测输入是否过于模板化/AI 结构化（剥离代码块/URL/报错堆栈，避免误报）
function detectStructuredPrompt(raw) {
  let s = String(raw || '').trim();
  if (!s) return { structured: false, reasons: [] };
  s = s.replace(/```[\s\S]*?```/g, ' ')
    .replace(/`[^`\n]+`/g, ' ')
    .replace(/https?:\/\/\S+/g, ' ');
  const lines = s.split('\n').filter(line => !/^\s*(?:at\s+\S+|Error:|Exception|panic:|goroutine\s+\d+)/i.test(line));
  const clean = lines.join('\n').trim();
  if (!clean) return { structured: false, reasons: [] };

  const reasons = [];
  if (/【[^】\r\n]{2,16}】/.test(clean)) {
    reasons.push('【标签】');
  }
  const kvLines = lines.filter(l => /^\s*(?:角色|身份|背景|目标|任务|需求描述|开发编号|任务名称|会话类型|会话主题|发起人|约束|限制|要求|步骤|输出格式|注意事项|验收标准|协同目标与指令)\s*[：:]/.test(l));
  if (kvLines.length >= 2) {
    reasons.push('字段式键值罗列');
  }
  if (/[📌🏷️🧩⚡👤💬📑📝🎯🔒📦]/u.test(clean)) {
    reasons.push('表单 Emoji 前缀');
  }
  const mdHeadings = lines.filter(l => /^\s*#{1,4}\s+\S/.test(l));
  const cnOutline = lines.filter(l => /^\s*[一二三四五六七八九十]+[、.．]\s*\S/.test(l));
  const listItems = lines.filter(l => /^\s*(?:[-*+]|\d+[.)])\s+\S/.test(l));
  if (mdHeadings.length >= 2 || cnOutline.length >= 2 || (mdHeadings.length >= 1 && listItems.length >= 4) || listItems.length >= 6) {
    reasons.push('多级大纲/分点框架');
  }
  const structured = reasons.includes('【标签】') || reasons.includes('表单 Emoji 前缀') || reasons.length >= 2;
  return { structured, reasons };
}

function checkDispPromptStructure() {
  const warnEl = document.getElementById('dispPromptStructWarn');
  const textEl = document.getElementById('dispPromptStructWarnText');
  if (!warnEl || !el.dispPrompt) return;
  if (state.dispStructIgnored) {
    warnEl.hidden = true;
    return;
  }
  const { structured, reasons } = detectStructuredPrompt(el.dispPrompt.value);
  warnEl.hidden = !structured;
  if (structured && textEl) {
    textEl.textContent = `当前内容偏模板化/结构化（检测到：${reasons.join('、')}），建议用平时跟同事说话的自然口语直接描述诉求，协同效果更好。`;
  }
}

// 动态根据弹窗选中的开发项切换标题前缀与首条指令模板
function updateModalPromptForTask(taskId) {
  if (!taskId) {
    if (el.dispTaskCode) el.dispTaskCode.value = '';
    if (el.dispBindHint) el.dispBindHint.textContent = '未选择条目，新建后不绑定。之后可以在会话里再绑定。';
    el.dispConvTitle.value = '研发讨论';
    updateDispTitleCounter();

    if (el.dispPromptLabel) {
      el.dispPromptLabel.textContent = '想让我做什么：';
    }
    el.dispPrompt.value = '';
    return;
  }

  const task = state.tasks.find(t => t.id === taskId);
  if (!task) return;

  if (el.dispTaskCode) el.dispTaskCode.value = taskNo(task);
  if (el.dispBindHint) el.dispBindHint.textContent = `新建后默认绑定到 ${taskNo(task)}，条目快照将存库留存。`;

  // 检测当前开发任务已有的会话数量，多个时默认带上序号
  const taskConvs = convsOfTask(task);
  const existingCount = Math.max(taskConvs.length, task.conversation_count || 0);

  let baseTitle = `${taskRef(task)} 讨论`;
  if (task.title) {
    baseTitle = task.code_hidden ? task.title : `${task.code} ${task.title}`.trim();
  }

  let defaultTitle = baseTitle;
  let nextSeq = 1;
  if (existingCount >= 1) {
    let maxSeq = existingCount;
    taskConvs.forEach(c => {
      const m = (c.title || '').match(/[-_\s#](\d+)$/);
      if (m) {
        const num = parseInt(m[1], 10);
        if (num > maxSeq) maxSeq = num;
      }
    });
    nextSeq = maxSeq + 1;
    const suffix = `-${nextSeq}`;
    const maxBaseLen = 20 - Array.from(suffix).length;
    const truncatedBase = Array.from(baseTitle).length <= maxBaseLen
      ? baseTitle
      : Array.from(baseTitle).slice(0, maxBaseLen).join('');
    defaultTitle = `${truncatedBase}${suffix}`;
  } else {
    defaultTitle = Array.from(baseTitle).length <= 20
      ? baseTitle
      : Array.from(baseTitle).slice(0, 20).join('');
  }

  el.dispConvTitle.value = defaultTitle;
  updateDispTitleCounter();

  const fsDoc = getTaskFSDoc(task);
  const isFirstRound = (existingCount === 0);
  if (el.dispPromptLabel) {
    el.dispPromptLabel.textContent = isFirstRound ? '想让我做什么：' : `想让我做什么（第 ${nextSeq} 轮）：`;
  }

  // 我的提示词优先；未配置个人提示词时留空等待 AI 总结（不闪默认值）
  const eff = effectivePromptTpl(DEV_LIST_ID);
  if (eff.source === 'mine' && eff.tpl) {
    el.dispPrompt.value = renderDevTemplate(eff.tpl, task, {
      round: nextSeq, prevConv: taskConvs[0]?.title || '', handover: task.handover_doc_url || '', fs: fsDoc.url || '',
    });
  } else if (!state.dispPromptTouched) {
    if (!state.dispTitleTouched) {
      el.dispConvTitle.value = '';
      el.dispConvTitle.placeholder = 'AI 正在提炼标题…';
    }
    el.dispPrompt.value = '';
  }
}

function closeDispatchModal() {
  state.dispDraftSeq = (state.dispDraftSeq || 0) + 1;
  setDispAILoading(false);
  setDispPickMenuOpen(false);
  el.dispatchModal.style.display = 'none';
}

async function onDispIncludeBgChange(event) {
  const chk = event.currentTarget;
  const items = state.dispItems || [];
  const eff = effectivePromptTpl(dispMenuId());
  const useAIAuto = !state.dispPromptTouched && eff.source !== 'mine';
  if (useAIAuto) {
    const seq = (state.dispDraftSeq = (state.dispDraftSeq || 0) + 1);
    if (items.length > 0 || chk.checked) {
      void requestDispAIDraft(items, '', 'generate', seq);
    } else {
      setDispAILoading(false);
      el.dispPrompt.value = '';
      renderDispPromptSource();
    }
    return;
  }
  if (!chk.checked) {
    if (state.dispBgAppendedText && el.dispPrompt?.value.includes(state.dispBgAppendedText)) {
      el.dispPrompt.value = el.dispPrompt.value.replace(state.dispBgAppendedText, '').trim();
      state.dispBgAppendedText = '';
    }
    return;
  }
  const request = (state.dispBackgroundRequest = (state.dispBackgroundRequest || 0) + 1);
  chk.disabled = true;
  try {
    const { json } = await apiFetch('/api/project-background-brief', { method: 'POST', timeout: 34000 });
    if (request !== state.dispBackgroundRequest || el.dispatchModal.style.display !== 'flex') return;
    if (json.code !== 0) throw new Error(json.msg || '无法整理项目背景');
    if (json.data?.brief && chk.checked) {
      const prefix = el.dispPrompt.value.trim() ? '\n\n参考背景：' : '参考背景：';
      const seg = prefix + json.data.brief;
      state.dispBgAppendedText = seg;
      el.dispPrompt.value += seg;
      state.dispPromptTouched = true;
      checkDispPromptStructure();
    }
  } catch (err) {
    if (request === state.dispBackgroundRequest && el.dispatchModal.style.display === 'flex') {
      chk.checked = false;
      showToast(err.message, 'error');
    }
  } finally {
    if (request === state.dispBackgroundRequest) chk.disabled = false;
  }
}

async function handleConfirmDispatch() {
  const items = state.dispItems || [];
  const srcItems = items.map(it => ({ list_id: it.list_id, record_id: it.record_id, title: it.title || '' }));
  const convTitle = el.dispConvTitle.value.trim();
  const prompt = el.dispPrompt.value.trim();

  if (!convTitle) {
    showToast('请输入会话主题', 'info');
    return;
  }
  if (Array.from(convTitle).length > 20) {
    showToast('会话主题不能超过 20 个字', 'error');
    return;
  }

  el.btnConfirmDispatch.disabled = true;
  el.btnConfirmDispatch.innerHTML = `${SPINNER}<span>正在创建...</span>`;

  try {
    const { status, json } = await apiFetch('/api/tasks-dispatch', {
      method: 'POST',
      timeout: 60000,
      body: JSON.stringify({
        source_items: srcItems,
        conversation_title: convTitle,
        initial_prompt: prompt,
        attach_dev_profile: el.dispAttachProfile ? el.dispAttachProfile.checked : true,
        skill_ids: selectedDispatchSkillIds(),
        repo_ids: selectedDispatchRepoIds(),
      })
    });
    if (json.code === 0) {
      closeDispatchModal();
      clearDevSel();
      gl.sel.clear();
      loadDevDoc();
      const conv = json.data?.conversation;
      await loadTasks();
      await loadAllConversations();
      switchView('conversations');
      if (conv?.id) {
        await selectConversation(conv.id);
        const msgs = state.messageCache[conv.id] || state.messages || [];
        const hasBotReply = msgs.some(m => m.sender_type && m.sender_type !== 'user');
        if (!hasBotReply) {
          const since = (msgs.length && msgs[msgs.length - 1]?.created_at) || conv.created_at || conv.updated_at || new Date().toISOString();
          markWaitReply(conv.id, since);
        }
      }
      showToast(`会话「${conv?.title || convTitle}」已创建`, 'success');
    } else if (handleNeedAuth(status, json, '发起话题')) {
      // 已提示去授权，弹窗保留以便授权后直接重试
    } else {
      showToast('发起失败: ' + json.msg, 'error');
    }
  } catch (err) {
    showToast('网络异常: ' + err.message, 'error');
  } finally {
    el.btnConfirmDispatch.disabled = false;
    el.btnConfirmDispatch.textContent = '新建会话';
  }
}

// ---------- 多仓库（个人配置 · Git 代码仓） ----------
// 画像里的仓库列表；旧版只有单个 git 时当作一个默认仓库
function getProfileRepos(dev) {
  if (!dev) return [];
  if (Array.isArray(dev.repos) && dev.repos.length) return dev.repos;
  const g = dev.git || {};
  if (g.repo_url || g.username || g.branch) return [{ ...g, default: true }];
  return [];
}

function repoDisplayName(r) {
  const n = String(r.name || '').trim();
  if (n) return n;
  const u = String(r.repo_url || '').trim().replace(/\/+$/, '').replace(/\.git$/, '');
  const last = u.split(/[\/:]/).pop();
  return last || '未命名仓库';
}

function repoCardHTML(r, group) {
  const hasToken = !!r.token;
  return `
    <div class="repo-card" data-repo-id="${escapeHTML(r.id || '')}">
      <div class="repo-card-head">
        <input type="text" class="repo-name" placeholder="仓库名称，如：后端 / 前端" value="${escapeHTML(r.name || '')}" />
        <label class="repo-default"><input type="radio" name="${group}" ${r.default ? 'checked' : ''} /> 默认</label>
        <button type="button" class="btn btn-sm btn-text repo-remove" data-repo-remove title="删除该仓库">删除</button>
      </div>
      <div class="form-grid-2">
        <div class="form-group">
          <label>Git 仓库地址（HTTPS 或 SSH）</label>
          <input type="text" class="repo-url" placeholder="例如: https://gitlab.example.com/ibpc/ibpc-core.git" value="${escapeHTML(r.repo_url || '')}" />
        </div>
        <div class="form-group">
          <label>协同开发分支</label>
          <input type="text" class="repo-branch" placeholder="例如: feature/DEV-2026" value="${escapeHTML(r.branch || '')}" />
        </div>
        <div class="form-group">
          <label>Git 账号</label>
          <input type="text" class="repo-username" placeholder="例如: litaotao" value="${escapeHTML(r.username || '')}" />
        </div>
        <div class="form-group">
          <label>Git 访问 Token / 密码</label>
          <input type="password" class="repo-token" autocomplete="new-password" placeholder="${hasToken ? '已设置，保持不变请留空' : '未设置'}" />
        </div>
      </div>
    </div>`;
}

function renderRepoEditor(repos, box = el.cfgRepoList) {
  if (!box) return;
  const list = repos && repos.length ? repos : [{ default: true }];
  box.innerHTML = list.map(repo => repoCardHTML(repo, box.id + 'Default')).join('');
  syncRepoRemoveButtons(box);
}

function syncRepoRemoveButtons(box) {
  const cards = box.querySelectorAll('.repo-card');
  cards.forEach(c => { const b = c.querySelector('[data-repo-remove]'); if (b) b.hidden = cards.length <= 1; });
  if (!box.querySelector('input[type="radio"]:checked') && cards[0]) {
    cards[0].querySelector('input[type="radio"]').checked = true;
  }
}

function addRepoCard(box) {
  if (!box) return;
  box.insertAdjacentHTML('beforeend', repoCardHTML({}, box.id + 'Default'));
  syncRepoRemoveButtons(box);
  const cards = box.querySelectorAll('.repo-card');
  cards[cards.length - 1].querySelector('.repo-name').focus();
}

function removeRepoCard(btn) {
  const card = btn.closest('.repo-card');
  if (!card) return;
  const name = card.querySelector('.repo-name').value.trim() || card.querySelector('.repo-url').value.trim();
  if (name && !confirm(`确定删除仓库「${name}」吗？保存后生效。`)) return;
  const box = card.parentElement;
  card.remove();
  syncRepoRemoveButtons(box);
}

// 读出页面上的仓库列表；Token 留空表示保持不变（服务端按 id 取回原值）。校验失败返回 null。
function collectRepoEditor(box = el.cfgRepoList) {
  if (!box) return [];
  const out = [];
  const seen = new Set();
  for (const card of box.querySelectorAll('.repo-card')) {
    const v = (sel) => card.querySelector(sel).value.trim();
    const r = {
      id: card.dataset.repoId || '',
      name: v('.repo-name'),
      repo_url: v('.repo-url'),
      branch: v('.repo-branch'),
      username: v('.repo-username'),
      default: card.querySelector('input[type="radio"]').checked,
    };
    const token = card.querySelector('.repo-token').value.trim();
    if (token) r.token = token;
    if (!r.name && !r.repo_url && !r.branch && !r.username && !token) continue; // 空卡片忽略
    if (!r.repo_url) {
      showToast(`仓库「${r.name || '未命名'}」还没填仓库地址`, 'error');
      card.querySelector('.repo-url').focus();
      return null;
    }
    const dn = repoDisplayName(r);
    if (seen.has(dn)) {
      showToast(`仓库名称「${dn}」重复，请改成不同的名称`, 'error');
      card.querySelector('.repo-name').focus();
      return null;
    }
    seen.add(dn);
    out.push(r);
  }
  if (out.length && !out.some(r => r.default)) out[0].default = true;
  return out;
}

// 新建会话弹窗：勾选本次涉及的仓库（默认勾选默认仓库）；只在附带私密文档时显示
function renderDispatchRepos() {
  if (!el.dispRepoGroup || !el.dispRepoList) return;
  const repos = getProfileRepos(state.config?.developer).filter(r => r.id);
  el.dispRepoList.innerHTML = repos.map(r => `
    <label class="repo-check">
      <input type="checkbox" value="${escapeHTML(r.id)}" ${r.default ? 'checked' : ''} />
      <span>${escapeHTML(repoDisplayName(r))}</span>${r.default ? '<span class="repo-default-tag">默认</span>' : ''}
    </label>`).join('');
  syncDispatchRepoVisibility();
}

function syncDispatchRepoVisibility() {
  const attach = el.dispAttachProfile ? el.dispAttachProfile.checked : true;
  if (el.dispRepoGroup) {
    el.dispRepoGroup.hidden = !attach || !el.dispRepoList.children.length;
  }
  const docCard = document.getElementById('dispDevDocCard');
  if (docCard) docCard.hidden = !attach;
}

function selectedDispatchRepoIds() {
  if (!el.dispRepoList || (el.dispAttachProfile && !el.dispAttachProfile.checked)) return [];
  return Array.from(el.dispRepoList.querySelectorAll('input[type="checkbox"]:checked')).map(i => i.value);
}

// 字段映射默认值（与后端 config.applyDefaults 对齐）
const FIELD_MAPPING_DEFAULTS = {
  code: '序号',
  title: '开发项描述',
  description: '备注',
  status: '开发状态',
  priority: '优先级',
  assignee: '开发人员',
  deadline: '开发完成时间',
  module: '功能菜单',
};

function settingsInput(id) {
  return document.getElementById(id);
}

async function loadPersonalSettings() {
  return loadProjectProfile();
}

function legacyServerCredentials(server) {
  if (Array.isArray(server.credentials)) return server.credentials;
  const entries = [];
  if (server.password || (server.username && !server.ssh_key)) {
    entries.push({id: 'legacy-password', type: 'password', username: server.username, password: server.password});
  }
  if (server.ssh_key) {
    entries.push({id: 'legacy-key', type: 'ssh_key', username: server.username, ssh_key: server.ssh_key});
  }
  return entries;
}

function renderServerCredentials(server) {
  const list = document.getElementById('cfgCredentials');
  list.replaceChildren();
  legacyServerCredentials(server).forEach(addServerCredential);
}

function addServerCredential(entry = {}) {
  const list = document.getElementById('cfgCredentials');
  if (list.children.length >= 20) {
    showToast('最多添加 20 项 SSH 登录凭据', 'info');
    return;
  }
  const card = document.createElement('fieldset');
  card.className = 'server-credential';
  card.dataset.credentialId = entry.id || '';
  card.innerHTML = `
    <legend>登录凭据</legend>
    <div class="form-grid-2">
      <label class="form-group">名称<input type="text" data-credential="name" maxlength="80" placeholder="例如：日常开发" /></label>
      <label class="form-group">登录账号<input type="text" data-credential="username" maxlength="120" autocomplete="off" /></label>
      <label class="form-group">授权方式<select class="form-select" data-credential="type">
        <option value="password">账号密码</option><option value="ssh_key">SSH 私钥</option>
      </select></label>
      <label class="form-group" data-credential-secret="password">密码<input type="password" data-credential="password" autocomplete="new-password" /></label>
      <label class="form-group" data-credential-secret="ssh_key" hidden>SSH 私钥<textarea rows="3" data-credential="ssh_key" autocomplete="off" spellcheck="false"></textarea></label>
    </div>
    <button type="button" class="btn btn-sm btn-secondary" data-credential-remove>移除此凭据</button>`;
  const field = key => card.querySelector('[data-credential="' + key + '"]');
  field('name').value = entry.name || '';
  field('username').value = entry.username || '';
  field('type').value = entry.type || 'password';
  for (const type of ['password', 'ssh_key']) {
    field(type).placeholder = entry[type] ? '已保存，留空保持原值' : (type === 'password' ? '输入登录密码' : '输入 SSH 私钥');
  }
  const toggleSecret = () => {
    for (const label of card.querySelectorAll('[data-credential-secret]')) {
      label.hidden = label.dataset.credentialSecret !== field('type').value;
    }
  };
  field('type').addEventListener('change', toggleSecret);
  card.querySelector('[data-credential-remove]').addEventListener('click', () => card.remove());
  toggleSecret();
  list.appendChild(card);
}

function collectProjectProfile() {
  const repos = collectRepoEditor();
  if (!repos) return null;
  const val = id => settingsInput(id)?.value.trim() || '';
  const credentials = Array.from(document.querySelectorAll('#cfgCredentials [data-credential-id]'), card => {
    const value = key => card.querySelector('[data-credential="' + key + '"]').value;
    const type = value('type');
    return {
      id: card.dataset.credentialId, name: value('name').trim(), type,
      username: value('username').trim(), [type]: value(type),
    };
  });
  return {
    developer_name: val('cfgCurrentUser'), parent_field: val('cfgParentField') || PARENT_FIELD_DEFAULT,
    server: {host: val('cfgServerHost'), port: Number(val('cfgServerPort')) || 22, work_dir: val('cfgServerWorkDir'), credentials},
    repos, connection_notes: val('pcConnectionNotes'),
  };
}

function bindProjectCredentials() {
  document.getElementById('cfgAddCredential').addEventListener('click', () => {
    addServerCredential();
    document.querySelector('#cfgCredentials .server-credential:last-child [data-credential="name"]')?.focus();
  });
  document.getElementById('pcDevDocURL').addEventListener('input', renderProjectDevDoc);
  document.getElementById('pcDevDocSave').addEventListener('click', () => void saveProjectDevDoc());
  document.getElementById('pcDevDocAuthorize').addEventListener('click', e => void startFeishuOAuth(e.currentTarget, true));
}

async function loadProjectDevDoc() {
  const id = pcProjectId();
  const input = document.getElementById('pcDevDocURL');
  input.value = '';
  pc.doc = null;
  document.getElementById('pcDevDocAuthorize').hidden = true;
  renderProjectDevDoc();
  if (!id) return;
  try {
    const { json } = await apiFetch('/api/dev-doc', {projectId: id});
    if (id !== pcProjectId()) return;
    if (json.code !== 0) throw new Error(json.msg || '读取文档状态失败');
    pc.doc = json.data || {exists: false};
    renderProjectDevDoc();
  } catch (err) {
    if (id === pcProjectId()) setStatusMessage('pcDevDocStatus', err.message, true);
  }
}

function renderProjectDevDoc() {
  const status = document.getElementById('pcDevDocStatus');
  if (status) status.classList.remove('is-error');
  const input = document.getElementById('pcDevDocURL');
  const save = document.getElementById('pcDevDocSave');
  const current = pc.doc?.exists && !pc.doc.from_history;
  const update = current || input.value.trim();
  save.textContent = pc.docBusy ? '正在写入…' : (update ? '更新文档' : '生成文档');
  save.disabled = pc.docBusy || !pc.doc;
  input.disabled = pc.docBusy;
  if (current && pc.doc.url && isSafeUrl(pc.doc.url)) {
    const link = document.createElement('a');
    link.href = pc.doc.url;
    link.target = '_blank';
    link.rel = 'noopener noreferrer';
    link.textContent = shortDocUrl(pc.doc.url);
    status.replaceChildren(link);
  } else {
    status.textContent = pc.doc ? '尚未生成' : (pcProjectId() ? '正在查询…' : '请选择项目');
  }
}

async function saveProjectDevDoc() {
  const id = pcProjectId();
  if (!id || !pc.doc || pc.docBusy) return;
  const profile = collectProjectProfile();
  if (pc.profileId !== id || !profile || JSON.stringify(profile) !== pc.savedProfile) {
    showToast('请先保存本项目的开发机与 Git 配置', 'info');
    return;
  }
  const url = document.getElementById('pcDevDocURL').value.trim();
  const target = url || (pc.doc.exists && !pc.doc.from_history ? pc.doc.url : '');
  if (target && !confirm('确定更新文档吗？\n\n将使用本项目已保存的开发机与 Git 配置替换目标文档的正文。')) return;
  pc.docBusy = true;
  renderProjectDevDoc();
  try {
    const { status, json } = await apiFetch('/api/dev-doc/save', {
      projectId: id, method: 'POST', timeout: 90000, body: JSON.stringify({url, confirm: Boolean(target)}),
    });
    if (json.code !== 0) {
      if (id === pcProjectId() && json.need_dev_doc_scope) document.getElementById('pcDevDocAuthorize').hidden = false;
      if (!handleNeedAuth(status, json, '保存私密云文档')) showToast(json.msg || '保存私密云文档失败', 'error');
      return;
    }
    if (id === pcProjectId()) {
      pc.doc = json.data;
      document.getElementById('pcDevDocURL').value = '';
      document.getElementById('pcDevDocAuthorize').hidden = true;
    }
    if (id === state.currentProject?.id) {
      state.devDoc = json.data;
      renderDevDocStatus();
    }
    showToast(json.msg || '私密云文档已保存', 'success');
  } catch (err) {
    showToast(err.message, 'error');
  } finally {
    pc.docBusy = false;
    renderProjectDevDoc();
  }
}

function fillPersonalSettings(profile) {
  const server = profile?.server || {};
  document.getElementById('pcConnectionNotes').value = profile?.connection_notes || '';
  el.cfgServerHost.value = server.host || '';
  el.cfgServerPort.value = server.port || 22;
  renderServerCredentials(server);
  el.cfgServerWorkDir.value = server.work_dir || '';
  el.cfgCurrentUser.value = profile?.developer_name || state.sessionUser?.name || '';
  if (el.cfgParentField) el.cfgParentField.value = profile?.parent_field || PARENT_FIELD_DEFAULT;
  renderRepoEditor(getProfileRepos(profile));
}

async function loadProjectProfile() {
  const id = pcProjectId();
  pc.profileId = '';
  el.btnSaveAllSettings.disabled = true;
  if (!id) { fillPersonalSettings({}); return; }
  try {
    const { json } = await apiFetch('/api/project-profile?edit=1', { projectId: id });
    if (id !== pcProjectId()) return;
    if (json.code !== 0) throw new Error(json.msg || '读取个人配置失败');
    fillPersonalSettings(json.data || {});
    pc.profileId = id;
    pc.savedProfile = JSON.stringify(collectProjectProfile());
    el.btnSaveAllSettings.disabled = false;
  } catch (err) { showToast(err.message, 'error'); }
}

async function loadSystemSettings() {
  try {
    const { json } = await apiFetch('/api/system-config');
    if (json.code !== 0) return;
    el.cfgAppId.value = json.data.app_id || '';
    el.cfgAppSecret.value = '';
    settingsInput('cfgOAuthRedirect').value = json.data.oauth_redirect_uri || '';
  } catch (err) { showToast(err.message, 'error'); }
}

async function pcConfirmConnectionCheck(projectId, draft) {
  const status = document.getElementById('pcConnectionCheckStatus');
  status.textContent = '正在根据项目背景检查连接信息…';
  let message = '';
  try {
    const {json} = await apiFetch('/api/project-profile/check', {
      projectId, method: 'POST', timeout: 34000, body: JSON.stringify(draft),
    });
    if (json.code !== 0) {
      message = json.msg || '暂时无法完成 AI 检查。';
    } else {
      const missing = json.data?.missing || [];
      if (missing.length) message = '建议补充以下连接信息：\n' + missing.map(item => '• ' + item).join('\n');
    }
  } catch (_) {
    message = '暂时无法完成 AI 检查。';
  } finally {
    status.textContent = '';
  }
  // A project switch or an edit during the check invalidates this draft.
  if (pcProjectId() !== projectId || JSON.stringify(collectProjectProfile()) !== JSON.stringify(draft)) {
    showToast('配置已变更，请重新保存', 'info');
    return false;
  }
  return !message || confirm(message + '\n\n仍然保存当前配置吗？');
}

async function saveAllSettings() {
  let tab = el.viewSettings.querySelector('.settings-tab-btn.active')?.dataset.tab;
  let projectId;
  if (tab === 'projectCfg') {
    if (pc.sub !== 'dev') return;
    projectId = pcProjectId();
    if (!projectId) { showToast('尚未加入任何项目，无法保存配置', 'error'); return; }
    tab = 'projectProfile';
  }
  const val = id => settingsInput(id)?.value.trim() || '';
  let endpoint, payload;
  switch (tab) {
    case 'projectProfile': {
      if (pc.profileId !== projectId) return;
      endpoint = 'project-profile?edit=1';
      payload = collectProjectProfile();
      if (!payload) return;
      break;
    }
    case 'system':
      endpoint = 'system-config';
      payload = { app_id: val('cfgAppId'), app_secret: val('cfgAppSecret'), oauth_redirect_uri: val('cfgOAuthRedirect') };
      break;
    default:
      return;
  }
  el.btnSaveAllSettings.disabled = true;
  try {
    if (tab === 'projectProfile' && !(await pcConfirmConnectionCheck(projectId, payload))) return;
    const { json } = await apiFetch('/api/' + endpoint, { method: 'PUT', body: JSON.stringify(payload), ...(projectId !== undefined ? { projectId } : {}) });
    if (json.code !== 0) throw new Error(json.msg || '保存失败');
    if (tab === 'projectProfile' && projectId === pcProjectId()) {
      fillPersonalSettings(json.data || {});
      pc.savedProfile = JSON.stringify(collectProjectProfile());
    }
    if (projectId !== undefined) pcRenderDevHint();
    if (tab === 'system') await loadSystemSettings();
    await loadConfig();
    renderTasksTable();
    showToast('配置已保存', 'success');
  } catch (err) {
    showToast(err.message, 'error');
  } finally {
    el.btnSaveAllSettings.disabled = tab === 'projectProfile' && pc.profileId !== pcProjectId();
  }
}

function updateTaskCountBadges() {
}

function mapStatusLabel(status) {
  switch (status) {
    case 'pending': return '未开始';
    case 'in_progress': return '进行中';
    case 'review': return '进行中';
    case 'done': return '已完成';
    case 'blocked': return '暂缓';
    default: return status || '未开始';
  }
}

function formatTime(isoString) {
  if (!isoString) return '';
  const d = new Date(isoString);
  if (isNaN(d.getTime())) return '';
  const now = new Date();

  const timeStr = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  const isToday = d.toDateString() === now.toDateString();
  if (isToday) return timeStr;

  const yesterday = new Date(now);
  yesterday.setDate(now.getDate() - 1);
  if (d.toDateString() === yesterday.toDateString()) {
    return `昨天 ${timeStr}`;
  }

  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  if (d.getFullYear() === now.getFullYear()) {
    return `${mm}-${dd} ${timeStr}`;
  }
  return `${d.getFullYear()}-${mm}-${dd}`;
}

function escapeHTML(str) {
  if (!str) return '';
  return String(str)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

// ==========================================================================
// 飞书个人身份授权管理逻辑
// ==========================================================================

// 加载并渲染当前飞书个人身份授权状态
async function loadFeishuAuthStatus() {
  try {
    const { json } = await apiFetch('/api/feishu/auth/status');
    if (json.code === 0 && json.data) {
      renderFeishuAuthStatus(json.data);
      return json.data;
    }
  } catch (err) {
    console.error('获取飞书个人授权状态失败:', err);
  }
  return null;
}

// 日期 + 时间（zh-CN 24 小时制）
function formatDateTime(v) {
  const d = new Date(v);
  if (isNaN(d.getTime())) return '';
  return d.toLocaleString('zh-CN', {
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', hour12: false,
  });
}

// 授权三态：authed（个人身份 · 自动续期中）/ reauth（需重新授权）/ none（未授权）
function authStateOf(data) {
  const info = data?.auth_info || {};
  const hasAuth = info.has_auth !== undefined ? !!info.has_auth : !!(data?.is_authorized && data?.user_auth);
  const needReauth = !!(info.need_reauth || data?.need_reauth);
  if (needReauth && (hasAuth || data?.user_auth)) return 'reauth';
  if (hasAuth && data?.user_auth) return 'authed';
  if (needReauth) return 'reauth';
  return 'none';
}

// 有效时间（Go 零值 0001-01-01 视为无）
function isValidTime(v) {
  if (!v) return false;
  const d = new Date(v);
  return !isNaN(d.getTime()) && d.getFullYear() >= 2000;
}

// YYYY-MM-DD
function formatDateOnly(v) {
  if (!isValidTime(v)) return '';
  const d = new Date(v);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

function renderAuthAvatar(user) {
  const img = el.authAvatarImg;
  const fallback = el.authAvatarFallback;
  const showFallback = () => {
    img.style.display = 'none';
    fallback.style.display = 'flex';
  };
  if (user?.avatar_url && isSafeUrl(user.avatar_url)) {
    img.onerror = showFallback;
    img.style.display = 'block';
    fallback.style.display = 'none';
    img.src = user.avatar_url;
  } else {
    img.removeAttribute('src');
    showFallback();
  }
}

function renderFeishuAuthStatus(data) {
  if (el.oauthCallbackUrlText && data.oauth_redirect_uri) {
    el.oauthCallbackUrlText.textContent = data.oauth_redirect_uri;
  }
  state.feishuAuth = data;
  const user = data.user_auth || null;
  const info = data.auth_info || {};
  const mode = authStateOf(data);
  state.userAuth = mode === 'authed' ? user : null;
  renderAuthAvatar(mode === 'none' ? null : user);

  // 侧栏用户区授权状态小圆点
  const roleLabel = state.sessionUser?.role === 'admin' ? '管理员' : (state.sessionUser ? '成员' : '');
  const authLabel = { authed: '个人身份 · 自动续期中', reauth: '授权已失效 · 需重新授权', none: '未授权个人身份' }[mode];
  const sbText = roleLabel ? `${roleLabel} · ${authLabel}` : authLabel;
  if (el.sbAuthDot) el.sbAuthDot.className = `auth-dot ${mode === 'authed' ? 'authed' : mode === 'reauth' ? 'expired' : 'unauthed'}`;
  if (el.sbAuthText) {
    el.sbAuthText.textContent = sbText;
    el.sbAuthText.className = `role auth-role-${mode}`;
  }
  if (el.sbUserProfile) el.sbUserProfile.title = `个人中心 · ${sbText}`;
  if (window.ibpcMobile) window.ibpcMobile.syncSession();
  if (el.sendIdentityHint) {
    const isMock = state.config?.server?.mock;
    if (isMock) {
      el.sendIdentityHint.classList.remove('is-warn');
      el.sendIdentityHint.textContent = '离线模拟模式：以本地模拟身份发送，不会发到飞书群';
    } else {
      el.sendIdentityHint.classList.toggle('is-warn', mode !== 'authed');
      el.sendIdentityHint.textContent = mode === 'authed'
        ? '消息将以你本人身份发送到飞书群话题'
        : (mode === 'reauth' ? '个人授权已失效，需重新授权后才能发送' : '未授权：无法以个人身份发送消息');
    }
  }

  // 醒目提示条：未授权 / 需重新授权
  if (el.authAlert) {
    if (mode === 'authed') {
      el.authAlert.style.display = 'none';
    } else {
      el.authAlert.style.display = 'flex';
      el.authAlert.className = `auth-alert ${mode === 'reauth' ? 'is-expired' : 'is-none'}`;
      el.authAlertText.innerHTML = mode === 'reauth'
        ? '<b>授权已失效：</b>无法以个人身份发送消息。请点击「重新授权」完成飞书授权（飞书规定授权满 365 天须重新授权）。'
        : '<b>未授权：无法以个人身份发送消息。</b>请通过下方「飞书 OAuth 快捷授权」完成授权，授权后令牌在后台自动续期。';
    }
  }

  if (user && mode !== 'none') {
    el.authUserName.textContent = user.name || '已授权用户';
    el.authOpenIdText.textContent = user.open_id || '已分配';
    el.authTypeText.textContent = user.auth_type === 'oauth' ? 'OAuth 网页授权' : '手动绑定个人令牌';

    if (mode === 'reauth') {
      el.authExpireText.innerHTML = '<span class="text-danger">授权已失效，请重新授权</span>';
      el.authStatusPill.className = 'auth-status-pill expired';
      el.authStatusText.textContent = '需重新授权';
    } else {
      el.authExpireText.innerHTML = '<span class="text-success">个人身份 · 自动续期中</span>';
      el.authStatusPill.className = 'auth-status-pill authed';
      el.authStatusText.textContent = '个人身份 · 自动续期中';
    }

    // 续期与 365 天重新授权期限
    if (el.authRenewRow) {
      const nextRenew = formatDateTime(isValidTime(info.access_expires_at) ? info.access_expires_at : user.expires_at);
      const deadline = formatDateOnly(info.reauth_deadline);
      el.authNextRenewText.textContent = mode === 'reauth' ? '已停止（授权失效）' : (nextRenew || '-');
      if (deadline) {
        el.authDeadlineText.innerHTML = `需在 <b>${escapeHTML(deadline)}</b> 前重新授权（飞书规定授权满 365 天须重新授权）`;
      } else {
        el.authDeadlineText.textContent = '飞书规定授权满 365 天须重新授权';
      }
      el.authRenewRow.style.display = 'flex';
    }

    el.authCardActions.style.display = 'flex';
    if (el.btnReauth) {
      el.btnReauth.style.display = 'inline-flex';
      el.btnReauth.className = `btn btn-sm ${mode === 'reauth' ? 'btn-primary' : 'btn-secondary'}`;
    }
    if (el.btnTestBitableAuth) el.btnTestBitableAuth.style.display = mode === 'authed' ? '' : 'none';
    if (el.btnSyncNowAuth) el.btnSyncNowAuth.style.display = mode === 'authed' ? '' : 'none';

  } else {
    el.authUserName.textContent = '未授权个人身份';
    el.authOpenIdText.textContent = '无';
    el.authTypeText.textContent = '无';
    el.authExpireText.innerHTML = '<span class="text-danger">未授权：无法以个人身份发送消息</span>';
    el.authStatusPill.className = 'auth-status-pill unauthed';
    el.authStatusText.textContent = '未授权';
    el.authCardActions.style.display = 'none';
    if (el.authRenewRow) el.authRenewRow.style.display = 'none';

  }
}

// 跳转到「个人配置 → 飞书个人授权」
function goToAuthPanel() {
  closeDispatchModal();
  openPersonalCenter('feishuAuth');
  const card = document.getElementById('settingsPaneFeishuAuth');
  if (card) card.scrollIntoView({ block: 'start', behavior: 'smooth' });
}

// 401 need_auth：提示并提供「去授权」；返回是否已处理
function handleNeedAuth(status, json, actionLabel) {
  if (json?.need_login) return false;
  if (!(status === 401 || json?.code === 40100 || json?.need_auth)) return false;
  const reason = json?.msg ? `\n${json.msg}` : '';
  showToast(`${actionLabel || '操作'}失败：需要以你本人飞书身份发送，当前未授权或授权已失效。${reason}`, 'warning', 10000, {
    label: '去授权',
    onClick: goToAuthPanel,
  });
  loadFeishuAuthStatus();
  return true;
}

// ---------- 本人私密云文档（开发机 / Git 连接信息） ----------

async function loadDevDoc() {
  try {
    const { json } = await apiFetch('/api/dev-doc');
    if (json.code === 0 && json.data) {
      state.devDoc = json.data;
    }
  } catch (err) {
    console.warn('获取私密云文档状态失败:', err);
  }
  renderDevDocStatus();
}

// 链接显示为「域名/docx/token」（去掉协议与查询串），完整地址在悬停提示里
function shortDocUrl(url) {
  try {
    const u = new URL(url);
    return u.host + u.pathname;
  } catch (_) {
    return url;
  }
}

function renderDevDocStatus() {
  const d = state.devDoc;
  const modalBtn = document.getElementById('dispDevDocBtn');
  let html;
  if (!d) {
    html = '<span class="text-weak">正在查询…</span>';
  } else if (d.exists) {
    const when = isValidTime(d.created_at) ? formatDateTime(d.created_at) : '';
    const label = d.from_history
      ? `最近附带${when ? `（${escapeHTML(when)}）` : ''}`
      : `已就绪${when ? `（${escapeHTML(when)}）` : ''}`;
    const linkText = d.doc_id || shortDocUrl(d.url);
    const link = d.url && isSafeUrl(d.url)
      ? `<a href="${escapeHTML(d.url)}" target="_blank" rel="noopener noreferrer" class="dev-doc-link" title="${escapeHTML(d.url)}">${escapeHTML(linkText)} ${ICONS.ext}</a>`
      : (d.doc_id ? `<span class="dev-doc-link">${escapeHTML(d.doc_id)}</span>` : '');
    html = `<span class="dev-doc-ok">${label}</span>${link}`;
    if (modalBtn) modalBtn.textContent = '重新生成';
  } else {
    html = '<span class="text-weak">发送时将自动生成并把文档 ID 写入正文</span>';
    if (modalBtn) modalBtn.textContent = '立即生成';
  }
  [el.dispDevDocStatus, el.settingsDevDocStatus].forEach(node => {
    if (node) node.innerHTML = html;
  });
}

async function rotateDevDoc(btn) {
  if (state.devDoc?.exists && !confirm('确定要重新生成连接信息文档吗？\n\n将按最新配置生成新文档，旧文档将作废。')) {
    return;
  }
  const buttons = document.querySelectorAll('[data-action="rotate-dev-doc"]');
  buttons.forEach(b => { b.disabled = true; });
  const original = btn ? btn.innerHTML : '';
  if (btn) btn.innerHTML = `${SPINNER}<span>生成中...</span>`;
  try {
    const { status, json } = await apiFetch('/api/dev-doc/rotate', { method: 'POST', timeout: 60000 });
    if (json.code === 0) {
      if (json.data) state.devDoc = json.data;
      renderDevDocStatus();
      showToast(state.devDoc?.exists
        ? '私密云文档已重新生成（仅本人可见）'
        : '私密云文档已重新生成', 'success', 5000);
      if (json.warning) showToast(json.warning, 'warning', 12000);
    } else if (!handleNeedAuth(status, json, '重新生成私密云文档')) {
      showToast('重新生成失败：' + (json.msg || '未知错误'), 'error');
    }
  } catch (err) {
    showToast('重新生成失败：' + err.message, 'error');
  } finally {
    buttons.forEach(b => { b.disabled = false; });
    if (btn) btn.innerHTML = original;
  }
}

let feishuOAuthWindow = null;
let feishuOAuthOrigin = '';

async function onFeishuOAuthMessage(event) {
  if (!feishuOAuthWindow || event.source !== feishuOAuthWindow ||
      event.origin !== feishuOAuthOrigin || event.data?.type !== 'FEISHU_AUTH_SUCCESS') return;
  feishuOAuthWindow = null;
  feishuOAuthOrigin = '';
  const status = await loadFeishuAuthStatus();
  if (status?.is_authorized && !status.need_reauth) {
    showToast('飞书个人身份授权成功', 'success');
  }
}

// 唤起飞书 OAuth2 授权窗口
async function startFeishuOAuth(btn, opts = false) {
  const button = btn instanceof HTMLElement ? btn : el.btnStartOAuth;
  const forDevDoc = typeof opts === 'object' && opts ? !!opts.devDoc : !!opts;
  const forWorkspace = typeof opts === 'object' && opts ? !!opts.workspace : false;
  const originalText = button ? button.innerHTML : '';
  if (button) {
    button.disabled = true;
    button.innerHTML = `${SPINNER}<span>正在获取授权链接...</span>`;
  }

  try {
    // 回调地址由服务端按配置固定（须与飞书开放平台登记的重定向 URL 逐字一致），前端不再按 origin 拼装
    const query = new URLSearchParams({ origin: window.location.origin });
    if (forDevDoc) query.set('dev_doc', 'true');
    if (forWorkspace) query.set('workspace', 'true');
    const { json } = await apiFetch('/api/feishu/oauth/url?' + query);
    if (json.code === 0 && json.data?.url && isSafeUrl(json.data.url)) {
      const authUrl = json.data.url;
      const callbackOrigin = new URL(json.data.redirect_uri).origin;
      const width = 640;
      const height = 720;
      const left = Math.max(0, (window.screen.width - width) / 2);
      const top = Math.max(0, (window.screen.height - height) / 2);
      const popup = window.open(authUrl, 'feishu_oauth_window', `width=${width},height=${height},left=${left},top=${top},toolbar=no,menubar=no`);
      if (!popup || popup.closed || typeof popup.closed === 'undefined') {
        window.location.href = authUrl;
      } else {
        feishuOAuthWindow = popup;
        feishuOAuthOrigin = callbackOrigin;
      }
    } else {
      showToast('获取飞书授权地址失败: ' + (json.msg || '未知错误'), 'error');
    }
  } catch (err) {
    showToast('网络异常: ' + err.message, 'error');
  } finally {
    if (button) {
      button.disabled = false;
      button.innerHTML = originalText;
    }
  }
}

// 手动验证并保存个人 User Access Token
async function saveManualToken() {
  const token = el.inputManualToken.value.trim();
  if (!token) {
    showToast('请先输入你的飞书个人访问令牌 (user_access_token)', 'info');
    el.inputManualToken.focus();
    return;
  }

  el.btnSaveManualToken.disabled = true;
  el.btnSaveManualToken.innerHTML = `${SPINNER}<span>验证中...</span>`;

  try {
    const { json } = await apiFetch('/api/feishu/auth/token', {
      method: 'POST',
      body: JSON.stringify({ access_token: token })
    });
    if (json.code === 0) {
      el.inputManualToken.value = '';
      await loadFeishuAuthStatus();
      showToast('飞书个人令牌验证绑定成功', 'success');
    } else {
      showToast('令牌验证失败: ' + json.msg, 'error');
    }
  } catch (err) {
    showToast('网络异常: ' + err.message, 'error');
  } finally {
    el.btnSaveManualToken.disabled = false;
    el.btnSaveManualToken.textContent = '验证并绑定';
  }
}

// 解除当前飞书个人身份授权
async function clearFeishuAuth() {
  if (!confirm('确定要断开飞书个人授权吗？\n\n断开后将删除本机保存的个人授权，无法再以你本人身份在项目群发起话题或发送消息，需重新授权后才能继续。')) {
    return;
  }

  try {
    const { json } = await apiFetch('/api/feishu/auth/clear', { method: 'POST' });
    if (json.code === 0) {
      await loadFeishuAuthStatus();
      await loadTasks();
      showToast('已断开飞书个人授权。', 'success');
    } else {
      showToast('操作失败: ' + json.msg, 'error');
    }
  } catch (err) {
    showToast('网络异常: ' + err.message, 'error');
  }
}

// 测试当前凭证对多维表格的读取权限
async function testBitableAuth() {
  el.btnTestBitableAuth.disabled = true;
  const originalText = el.btnTestBitableAuth.innerHTML;
  el.btnTestBitableAuth.innerHTML = `${SPINNER}<span>正在探测...</span>`;

  try {
    const { json } = await apiFetch('/api/feishu/auth/test-bitable', { method: 'POST', timeout: 30000 });
    if (json.code === 0) {
      const data = json.data || {};
      const tableNames = (data.tables || []).map(t => `• ${t.name} (ID: ${t.table_id})`).join('\n');
      showToast(`多维表格连接探测成功！\n\n当前操作身份：${data.operator}\n成功识别到 ${data.table_count} 张数据表：\n${tableNames}\n\n你的个人身份已完全具备该多维表格的读取权限！`, 'success', 6000);
    } else {
      showToast('多维表格权限测试失败：\n' + json.msg, 'error');
    }
  } catch (err) {
    showToast('测试异常: ' + err.message, 'error');
  } finally {
    el.btnTestBitableAuth.disabled = false;
    el.btnTestBitableAuth.innerHTML = originalText;
  }
}

async function loadSession() {
  try {
    const { ok, status, json } = await apiFetch('/api/auth/me');
    if (status === 401 && json.need_login === true) {
      memoryWorkspace?.leave();
      if (glEditState.draft) glCloseEdit({scopeChanged: true});
      return false;
    }
    if (!ok || json.code !== 0 || !json.data) {
      showToast(json.msg || '暂时无法获取登录状态，请刷新重试', 'error');
      return false;
    }
    state.sessionUser = json.data;
    memoryWorkspace?.scopeChanged();
    if (glEditState.draft && !glTicketInScope(glEditState.draft)) glCloseEdit({scopeChanged: true});
    applySessionChrome();
    return true;
  } catch (err) {
    showToast('暂时无法获取登录状态，请刷新重试', 'error');
    return false;
  }
}

function applySessionChrome() {
  const systemAdmin = state.sessionUser?.role === 'admin';
  const hasProjects = Array.isArray(state.projects) && state.projects.length > 0;
  document.body.classList.toggle('is-admin', systemAdmin);
  document.body.classList.toggle('is-project-admin', systemAdmin || !!state.currentProject?.can_manage);
  // 「项目管理」菜单：系统管理员，或至少管理一个项目的项目管理员
  document.body.classList.toggle('is-project-mgr', systemAdmin || (state.projects || []).some(p => p.can_manage));
  document.body.classList.toggle('has-no-project', !hasProjects);
  const nameEl = document.getElementById('noProjectUserName');
  const idEl = document.getElementById('noProjectOpenID');
  if (nameEl) nameEl.textContent = state.sessionUser?.name || '—';
  if (idEl) idEl.textContent = state.sessionUser?.open_id || '—';
  // 所有已登录用户在任意项目均显示工作台反馈入口
  const showFeedback = !!state.sessionUser;
  document.querySelectorAll('.workbench-feedback').forEach(link => { link.hidden = !showFeedback; });
  updateSidebarProfile(state.config);
}

async function logoutWorkbench(e) {
  state.eventSource?.close();
  state.eventSource = null;
  state.eventWSReady = false;
  memoryWorkspace?.leave();
  if (e) e.stopPropagation();
  if (glEditState.draft) glCloseEdit({scopeChanged: true});
  try {
    await apiFetch('/api/auth/logout', { method: 'POST' });
  } catch (_) { /* 仍然离开控制台 */ }
  clearUIState();
  clearAllGlCache();
  clearAllListsCache();
  try { localStorage.removeItem(TASK_CACHE_KEY); } catch (_) { /* 忽略 */ }
  window.location.replace('/login');
}

async function loadMembers() {
  if (state.sessionUser?.role !== 'admin' || !el.memberTable) return;
  el.memberTable.innerHTML = '<p class="text-weak">正在加载成员…</p>';
  try {
    const { json } = await apiFetch('/api/admin/users');
    if (json.code !== 0) {
      el.memberTable.innerHTML = `<p class="text-danger">${escapeHTML(json.msg || '加载失败')}</p>`;
      return;
    }
    renderMembers(json.data || []);
  } catch (err) {
    el.memberTable.innerHTML = `<p class="text-danger">${escapeHTML(err.message)}</p>`;
  }
}

function renderMembers(users) {
  if (!users.length) {
    el.memberTable.innerHTML = '<p class="text-weak">还没有成员</p>';
    return;
  }
  const seedID = 'ou_addef40d53fdd4b54cd6011bbe9cc01c';
  const rows = users.map((u) => {
    const seed = u.open_id === seedID;
    const role = u.role === 'admin' ? 'admin' : 'member';
    const roleCell = seed
      ? '<span class="member-role-lock">管理员 · 种子账号</span>'
      : `<select class="form-select member-role-select" data-open-id="${escapeHTML(u.open_id)}">
          <option value="member"${role === 'member' ? ' selected' : ''}>成员</option>
          <option value="admin"${role === 'admin' ? ' selected' : ''}>管理员</option>
        </select>`;
    const remove = seed
      ? ''
      : `<button type="button" class="btn btn-sm btn-danger-outline" data-action="remove-member" data-open-id="${escapeHTML(u.open_id)}" data-name="${escapeHTML(u.name || '')}">移除</button>`;
    return `<tr>
      <td>${escapeHTML(u.name || '未命名')}</td>
      <td><code>${escapeHTML(u.open_id || '')}</code></td>
      <td>${roleCell}</td>
      <td class="member-actions">${remove}</td>
    </tr>`;
  }).join('');
  el.memberTable.innerHTML = `<table class="member-table"><thead><tr><th>姓名</th><th>Open ID</th><th>角色</th><th></th></tr></thead><tbody>${rows}</tbody></table>`;
}

async function addMember(e) {
  e.preventDefault();
  const openID = (el.memberOpenID?.value || '').trim();
  const name = (el.memberName?.value || '').trim();
  const role = el.memberRole?.value || 'member';
  if (!openID) {
    showToast('请填写飞书 Open ID', 'info');
    return;
  }
  try {
    const { json } = await apiFetch('/api/admin/users', {
      method: 'POST',
      body: JSON.stringify({ open_id: openID, name, role }),
    });
    if (json.code === 0) {
      if (el.memberOpenID) el.memberOpenID.value = '';
      if (el.memberName) el.memberName.value = '';
      PM.users = null;
      state.personOptionsCache = {};
      showToast('成员已保存', 'success');
      await loadMembers();
    } else {
      showToast(json.msg || '保存失败', 'error');
    }
  } catch (err) {
    showToast(err.message, 'error');
  }
}

async function onMemberRoleChange(e) {
  const sel = e.target.closest('.member-role-select');
  if (!sel) return;
  try {
    const { json } = await apiFetch('/api/admin/users/' + encodeURIComponent(sel.dataset.openId), {
      method: 'PUT',
      body: JSON.stringify({ role: sel.value }),
    });
    if (json.code !== 0) {
      showToast(json.msg || '更新角色失败', 'error');
      await loadMembers();
    } else {
      PM.users = null;
      state.personOptionsCache = {};
    }
  } catch (err) {
    showToast(err.message, 'error');
    await loadMembers();
  }
}

async function onMemberRemoveClick(e) {
  const btn = e.target.closest('[data-action="remove-member"]');
  if (!btn) return;
  const name = btn.dataset.name || btn.dataset.openId;
  if (!confirm(`确定移除 ${name} 吗？对方将无法再登录工作台。`)) return;
  try {
    const { json } = await apiFetch('/api/admin/users/' + encodeURIComponent(btn.dataset.openId), { method: 'DELETE' });
    if (json.code === 0) {
      PM.users = null;
      state.personOptionsCache = {};
      showToast('已移除成员', 'success');
      await loadMembers();
    } else {
      showToast(json.msg || '移除失败', 'error');
    }
  } catch (err) {
    showToast(err.message, 'error');
  }
}

document.addEventListener('DOMContentLoaded', init);

// ==========================================================================
// 可配置清单（菜单管理里配置的多维表格，只读展示；数据读服务端本地缓存，后台每 5 分钟同步）
// ==========================================================================
const GL_COLS_KEY = 'ibpc.glist.cols.';   // + 清单 ID：本地记住的显示列
const GL_SORT_KEY = 'ibpc.glist.sort.';   // + 清单 ID：表头排序 {name, dir}
const GL_NAV_ICON = '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2"></rect><path d="M3 10h18M9 10v10"></path></svg>';
const gl = { id: '', data: null, search: '', pollTimer: null, editId: null, editProjectId: null, editSourceURL: '', editSeq: 0, sel: new Set(), visibleIds: [], page: 1, statusTab: 'all', filters: {}, filterLogic: 'and', filterSearch: '' };

function glLoadJSON(key, fallback) {
  try { const v = JSON.parse(localStorage.getItem(key) || 'null'); return v === null ? fallback : v; } catch (e) { return fallback; }
}
function glSaveJSON(key, v) {
  try { localStorage.setItem(key, JSON.stringify(v)); } catch (e) { /* 忽略 */ }
}

// 表头点击排序的通用三态：升序 → 降序 → 恢复默认
function nextSortState(cur, name) {
  if (!cur || cur.name !== name) return { name, dir: 'asc' };
  if (cur.dir === 'asc') return { name, dir: 'desc' };
  return null;
}
function compareCellText(a, b) {
  const ea = a === '' || a == null, eb = b === '' || b == null;
  if (ea !== eb) return ea ? 1 : -1; // 空值始终在最后
  if (ea) return 0;
  const na = Number(a), nb = Number(b);
  if (Number.isFinite(na) && Number.isFinite(nb)) return na - nb;
  return String(a).localeCompare(String(b), 'zh-CN');
}

const LISTS_CACHE_PREFIX = 'ibpc.lists.v1.';

function listsCacheKeyFor(openId, projectId) {
  return openId ? `${LISTS_CACHE_PREFIX}${openId}:${projectId || 'default'}` : '';
}

function listsCacheKey() {
  return listsCacheKeyFor(uiOpenId(), state.currentProject?.id || 'default');
}

function readListsCache(openId, projectId) {
  const key = listsCacheKeyFor(openId, projectId);
  if (!key) return null;
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return null;
    const cached = JSON.parse(raw);
    if (!Array.isArray(cached) || !cached.length) return null;
    return cached;
  } catch (e) {
    return null;
  }
}

function applyListsCache(cached) {
  if (!cached) return false;
  state.lists = cached;
  renderNavLists();
  const createDev = document.getElementById('btnCreateDevelopment');
  const dev = cached.find(def => def.kind === 'development');
  if (createDev) createDev.hidden = !dev?.editable || !dev.app_token || !dev.table_id;
  return true;
}

// 不依赖 sessionUser：刷新早期用 openId + 项目 ID 即可还原左侧清单菜单。
function hydrateNavListsFromCache(openId, projectId) {
  applyListsCache(readListsCache(openId, projectId));
}

function hydrateListsFromCache() {
  applyListsCache(readListsCache(uiOpenId(), state.currentProject?.id || 'default'));
}

function saveListsCache(lists) {
  const key = listsCacheKey();
  if (!key || !Array.isArray(lists)) return;
  try {
    localStorage.setItem(key, JSON.stringify(lists));
  } catch (e) { /* 忽略 */ }
}

function clearListsCache() {
  const key = listsCacheKey();
  if (key) {
    try { localStorage.removeItem(key); } catch (e) { /* 忽略 */ }
  }
}

function clearAllListsCache() {
  try {
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const k = localStorage.key(i);
      if (k && k.startsWith(LISTS_CACHE_PREFIX)) localStorage.removeItem(k);
    }
  } catch (e) { /* 忽略 */ }
}

function listsSignature(lists) {
  return JSON.stringify((lists || []).map(l => [l.id, l.name, l.icon || '', l.kind || '', !!l.editable, !!l.allow_dispatch, l.title_field || '', l.assignee_field || '', l.parent_field || '']));
}

async function loadLists({ syncAdmin = true } = {}) {
  const projectId = state.currentProject?.id || 'default';
  const prevSig = listsSignature(state.lists);
  let changed = !document.getElementById('navLists')?.childElementCount;
  try {
    const { status, json } = await apiFetch('/api/lists', { timeout: 30000 });
    if ((state.currentProject?.id || 'default') !== projectId) return;
    if (json.code === 0) {
      const next = json.data?.lists || [];
      const nextSig = listsSignature(next);
      state.lists = next;
      saveListsCache(next);
      changed = changed || nextSig !== prevSig;
    } else {
      if (status === 401 || status === 403) {
        clearListsCache();
        state.lists = [];
        changed = true;
      }
      handleNeedAuth(status, json, '加载菜单列表');
    }
  } catch (e) { /* 网络超时保留已有本地缓存菜单，避免白屏 */ }
  if (state.taskListReady && changed) void loadTasks();
  if (changed) renderNavLists();
  const createDev = document.getElementById('btnCreateDevelopment');
  const dev = (state.lists || []).find(def => def.kind === 'development');
  if (createDev) createDev.hidden = !dev?.editable || !dev.app_token || !dev.table_id;
  if (String(state.currentView || '').startsWith('list:')) {
    const activeId = state.currentView.slice(5);
    if (changed || gl.id !== activeId) {
      glOpen(activeId);
    } else if (gl.data) {
      glRender({ table: false });
    }
  }
  if (changed && state.currentView === 'conversations') {
    renderTopicBinding();
    renderTaskDetailSidebar();
  }
  if (syncAdmin && pmListsActive(projectId) && !PM.listsLoading && !PM.listsWriting.has(projectId)) {
    void loadManageLists(projectId);
  }
}

function scheduleIdleListPrefetch() {
  setTimeout(async () => {
    if (!state.sessionUser || !(state.lists || []).length) return;
    const pid = state.currentProject?.id || 'default';
    for (const l of state.lists) {
      if (l.kind === 'development') continue;
      if ((state.currentProject?.id || 'default') !== pid) return;
      if (String(state.currentView || '') === 'list:' + l.id) continue;
      const cacheKey = glCacheKey(l.id);
      if (cacheKey) {
        try { if (localStorage.getItem(cacheKey)) continue; } catch (_) {}
      }
      try {
        const { json } = await apiFetch(`/api/lists/${encodeURIComponent(l.id)}/data`, { projectId: pid, timeout: 15000 });
        if (json?.code === 0 && (json.data?.records || []).length) {
          glSaveCache(l.id, json.data);
        }
      } catch (_) { /* 静默预热失败不打扰用户 */ }
      break; // 每次空闲仅预热 1 张未缓存表，零并发冲击
    }
  }, 2500);
}

function pmListsActive(projectId) {
  return !!projectId && state.currentView === 'project-settings' && PM.tab === 'lists' && pmProject()?.id === projectId;
}

function glManageLists() {
  return PM.listsProjectId === pmProject()?.id ? PM.lists : [];
}

function glAdminDef(id) {
  return glManageLists().find(l => l.id === id) || null;
}

async function loadManageLists(projectId) {
  if (!projectId) return;
  const active = pmListsActive(projectId);
  const seq = active ? ++PM.listsReqSeq : null;
  if (active) {
    PM.lists = [];
    PM.listsProjectId = projectId;
    PM.listsLoading = true;
    PM.listsError = '';
    glRenderAdmin();
  }
  let lists = [];
  let error = '';
  try {
    const { json } = await apiFetch('/api/lists?manage=1', { projectId, timeout: 30000 });
    if (json.code !== 0) throw new Error(json.msg || '请稍后重试');
    lists = json.data?.lists || [];
  } catch (e) {
    error = e.message || '请稍后重试';
  }
  if (seq !== PM.listsReqSeq || !pmListsActive(projectId)) return;
  PM.lists = lists;
  PM.listsError = error;
  PM.listsLoading = false;
  glRenderAdmin();
}

function renderNavLists() {
  const box = document.getElementById('navLists');
  if (!box) return;
  box.innerHTML = (state.lists || []).map(l => `
    <button class="nav-item${state.currentView === listView(l) ? ' active' : ''}" data-view="${escapeHTML(listView(l))}" data-tooltip="${escapeHTML(l.name)}" aria-label="${escapeHTML(l.name)}">
      <span class="nav-icon" aria-hidden="true">${l.icon ? `<span class="nav-emoji">${escapeHTML(l.icon)}</span>` : GL_NAV_ICON}</span>
      <span class="nav-label">${escapeHTML(l.name)}</span>
    </button>`).join('');
}

function listView(def) { return 'list:' + (def?.id || ''); }

function glDef(id) { return (state.lists || []).find(l => l.id === id) || null; }

const GL_CACHE_PREFIX = 'ibpc.glcache.v1.';

function glCacheKey(id) {
  const uid = uiOpenId();
  const pid = state.currentProject?.id || 'default';
  return uid && id ? `${GL_CACHE_PREFIX}${uid}:${pid}:${id}` : '';
}

function glHydrateCache(id) {
  const key = glCacheKey(id);
  if (!key) return null;
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return null;
    const cached = JSON.parse(raw);
    if (!cached || !Array.isArray(cached.fields) || !Array.isArray(cached.records) || !cached.records.length) return null;
    return { ...cached, syncing: true, cached_preview: true };
  } catch (e) {
    return null;
  }
}

function glSaveCache(id, data) {
  const key = glCacheKey(id);
  if (!key || !data || !Array.isArray(data.fields) || !Array.isArray(data.records) || !data.records.length) return;
  try {
    const capped = data.records.slice(0, 200);
    localStorage.setItem(key, JSON.stringify({
      fields: data.fields,
      records: capped,
      partial: !!data.partial || data.records.length > capped.length,
      last_synced_at: data.last_synced_at || '',
    }));
  } catch (e) { /* 配额满时静默忽略 */ }
}

function glDeleteCache(id) {
  const key = glCacheKey(id);
  if (key) {
    try { localStorage.removeItem(key); } catch (e) { /* 忽略 */ }
  }
}

function clearAllGlCache() {
  try {
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const k = localStorage.key(i);
      if (k && k.startsWith(GL_CACHE_PREFIX)) localStorage.removeItem(k);
    }
  } catch (e) { /* 忽略 */ }
}

function glDataFingerprint(d) {
  if (!d) return '';
  if (d.missing) return 'missing';
  return JSON.stringify([d.last_synced_at || '', d.partial ? 1 : 0, (d.records || []).length, d.fields || [], d.records || []]);
}

async function glOpen(id) {
  if (gl.id !== id) {
    if (glEditState.draft && glEditState.listId !== id) glCloseEdit({scopeChanged: true});
    gl.manualSync = null; gl.revealRecord = ''; gl.renderedId = ''; gl.renderedSnap = '';
    gl.id = id; gl.data = glHydrateCache(id); gl.search = ''; gl.sel = new Set(); gl.page = 1;
    gl.statusTab = 'all'; gl.filters = {}; gl.filterLogic = 'and';
    glResetFilterSearch();
    const s = document.getElementById('glSearch'); if (s) s.value = '';
    const pop = document.getElementById('glFilterPop'); if (pop) pop.hidden = true;
  }
  glRender();
  await glFetch();
  // 进入清单页签且缓存超过 30 秒时，非阻塞触发后台同步并开启轮询
  if (gl.id === id && gl.data && !gl.data.missing && !gl.data.syncing && !gl.manualSync) {
    const rawSync = gl.data.last_synced_at;
    const syncedMs = rawSync && !String(rawSync).startsWith('0001') ? Date.parse(rawSync) : 0;
    if (!syncedMs || (Date.now() - syncedMs > 30000)) {
      void glTriggerStaleSync(id);
    }
  }
}

async function glTriggerStaleSync(id) {
  try {
    const { json } = await apiFetch(`/api/lists/${encodeURIComponent(id)}/sync`, { method: 'POST' });
    if (gl.id === id && json?.code === 0 && gl.data && json.data?.syncing) {
      gl.data.syncing = true;
      glRender({ table: false });
      glSchedulePoll();
    }
  } catch (e) { /* 后台异步刷新失败不影响当前缓存阅读 */ }
}

async function glFetch() {
  if (gl.manualSync?.waiting) return;
  const id = gl.id;
  const pending = gl.manualSync;
  if (!id) return;
  const projectId = state.currentProject?.id;
  const userId = state.sessionUser?.open_id;
  const hadTable = gl.renderedId === id && !!gl.renderedSnap && gl.renderedSnap !== 'missing';
  try {
    const { json, status } = await apiFetch(`/api/lists/${encodeURIComponent(id)}/data`, { timeout: 60000 });
    if (gl.id !== id || pending !== gl.manualSync || projectId !== state.currentProject?.id ||
        userId !== state.sessionUser?.open_id) return;
    if ([401, 403, 404].includes(status) && glEditState.listId === id && glTicketInScope(glEditState.draft)) {
      glCloseEdit({scopeChanged: true});
    }
    if (json.code === 0) {
      const incoming = json.data || {};
      if (incoming.syncing && !(incoming.records || []).length && gl.data?.cached_preview && (gl.data.records || []).length) {
        gl.data = { ...gl.data, syncing: true, partial: true };
      } else {
        gl.data = incoming;
        if ((incoming.records || []).length) glSaveCache(id, incoming);
      }
      if (!incoming.syncing) glFinishManualSync();
    } else if (status === 404) {
      glDeleteCache(id);
      gl.data = { missing: true };
    } else {
      if (status === 401 || status === 403) glDeleteCache(id);
      if (!handleNeedAuth(status, json, '读取清单') && json.msg) {
        gl.data = { fields: [], records: [], last_error: json.msg, last_error_at: json.data?.last_error_at || '' };
      }
    }
  } catch (e) { /* 保留旧数据 */ }
  const nextSnap = glDataFingerprint(gl.data);
  if (hadTable && nextSnap && nextSnap === gl.renderedSnap) {
    glRender({ table: false });
  } else {
    glRender();
  }
  glSchedulePoll();
}

// 同步中每 2 秒刷新一次本地数据，直到同步结束
function glSchedulePoll() {
  clearTimeout(gl.pollTimer);
  if (gl.data?.syncing && String(state.currentView || '') === 'list:' + gl.id) {
    gl.pollTimer = setTimeout(glFetch, 2000);
  }
}

async function glSyncNow() {
  const id = gl.id;
  if (!id || gl.manualSync) return;
  const known = new Set((gl.data?.records || []).map(r => r.record_id));
  const operation = {id, known, waiting: true};
  gl.manualSync = operation;
  clearTimeout(gl.pollTimer);
  if (gl.data) gl.data.syncing = true;
  glRender();
  try {
    const { json } = await apiFetch(`/api/lists/${encodeURIComponent(id)}/sync?wait=1`, { method: 'POST', timeout: 75000 });
    if (gl.id !== id || gl.manualSync !== operation) return;
    if (json.code !== 0) throw new Error(json.msg || '同步失败');
    operation.waiting = false;
    gl.data = json.data;
    glFinishManualSync();
  } catch (e) {
    if (gl.id === id && gl.manualSync === operation) {
      gl.manualSync = null;
      showToast('同步失败: ' + e.message, 'error');
      await glFetch();
    }
  }
  glRender();
  glSchedulePoll();
}

function glFinishManualSync() {
  const pending = gl.manualSync;
  if (!pending || pending.id !== gl.id || gl.data?.syncing) return;
  gl.manualSync = null;
  if (gl.data?.last_error) {
    if (String(gl.data.last_error).startsWith('权限')) {
      showToast('飞书权限未能更新，已继续显示此前由本人验证的缓存', 'info');
    } else {
      showToast('同步失败: ' + gl.data.last_error, 'error');
    }
    return;
  }
  const records = gl.data?.records || [];
  const added = records.filter(r => !pending.known.has(r.record_id));
  if (added.length) {
    gl.search = '';
    document.getElementById('glSearch').value = '';
    gl.mine = false;
    gl.collapsed?.clear();
    gl.revealRecord = added[0].record_id;
  }
  showToast(`同步完成，共 ${records.length} 条${added.length ? '，新增 ' + added.length + ' 条，已定位新增记录所在页' : ''}`, 'success');
  void loadListItems();
}

function glIsButtonField(f) {
  return Number(f?.type) === 3001 || f?.ui_type === 'Button';
}

function glButtonLinkHTML(record, field, listId) {
  const name = escapeHTML(field.name);
  const direct = record.links?.[field.name] || '';
  if (/^https?:\/\//i.test(direct) && isSafeUrl(direct)) {
    return `<a class="gl-field-button" href="${escapeHTML(direct)}" target="_blank" rel="noopener noreferrer" title="打开按钮链接">${name}</a>`;
  }
  if (!listId || !record.record_id) return `<span class="gl-field-button">${name}</span>`;
  const query = new URLSearchParams({project_id: state.currentProject?.id || 'default'});
  const href = `/api/lists/${encodeURIComponent(listId)}/record-link/${encodeURIComponent(record.record_id)}?${query}`;
  return `<a class="gl-field-button" href="${escapeHTML(href)}" target="_blank" rel="noopener noreferrer" title="前往飞书记录执行${name}" aria-label="${name}（前往飞书）">${name} ↗</a>`;
}

function glVisibleFields(d, listId = gl.id) {
  const fields = d?.fields || [];
  const saved = listId ? glLoadJSON(GL_COLS_KEY + listId, null) : null;
  if (Array.isArray(saved?.fields)) {
    const names = new Set(saved.fields);
    return fields.filter(f => names.has(f.name));
  }
  // Older preferences included all button columns when saving unrelated choices.
  const oldNames = Array.isArray(saved) ? new Set(saved) : null;
  return fields.filter(f => !glIsButtonField(f) && (!oldNames || oldNames.has(f.name)));
}

// 列宽按飞书字段类型给建议的最小/最大宽度：内容短的不浪费横向空间，长文本最多到上限后省略号
// （鼠标悬停有 title 全文），否则字段一多每列都被平均挤压、日期都折行。
function glFieldColStyle(f) {
  if (glIsButtonField(f)) return 'width:1%;min-width:64px';
  const t = Number(f && f.type);
  let min = 140, max = 320;
  switch (t) {
    case 2: min = 80; max = 160; break;      // 数字
    case 3: min = 110; max = 240; break;     // 单选
    case 4: min = 140; max = 300; break;     // 多选
    case 5: min = 130; max = 190; break;     // 日期
    case 7: min = 80; max = 110; break;      // 复选框
    case 11: min = 140; max = 280; break;    // 人员
    case 13: min = 130; max = 180; break;    // 电话
    case 15: min = 160; max = 360; break;    // 超链接
    case 17: min = 110; max = 160; break;    // 附件
    case 18: min = 160; max = 320; break;    // 关联
    default: min = 180; max = 420; break;    // 文本 / 公式 / 其他
  }
  return `min-width:${min}px;max-width:${max}px`;
}

function glTitleField(def, fields) {
  if (def?.title_field && fields.some(f => f.name === def.title_field)) return def.title_field;
  const t = fields.find(f => f.type === 1) || fields.find(f => f.primary) || fields[0];
  return t ? t.name : '';
}

// glCellHTML 「可配置清单」单元格：超链接渲染成可点击链接、附件里的图片渲染成缩略图（点击放大），其余仍是文本
function glCellHTML(r, f) {
  if (glIsButtonField(f)) {
    return { cls: 'gl-cell gl-button-column', tip: '', html: glButtonLinkHTML(r, f, gl.id) };
  }
  const v = r.fields?.[f.name] ?? '';
  const t = Number(f.type);
  if (t === 15 || f.ui_type === 'Url') {
    const href = r.links?.[f.name] || '';
    if (href) return { cls: 'gl-cell', tip: ` data-fulltext="${escapeHTML(v || href)}"`, html: linkHTML(href, v) };
  }
  if (t === 17 || f.ui_type === 'Attachment') {
    const imgs = imagesOf(r.images?.[f.name] || []);
    if (imgs.length) return { cls: 'gl-cell gl-cell-media', tip: '', html: imgThumbsHTML(imgs) };
  }
  return { cls: 'gl-cell', tip: v ? ` data-fulltext="${escapeHTML(v)}"` : '', html: escapeHTML(v) };
}

const GL_EMPTY_FILTER_VALUE = '（空）';

function glDetectStatusSchema(fields) {
  const names = new Set((fields || []).map(f => String(f?.name || '').trim()).filter(Boolean));
  if (names.has('技术处理状态') && names.has('功能验证状态')) {
    return { kind: 'dual', techField: '技术处理状态', verifyField: '功能验证状态' };
  }
  for (const candidate of ['处理状态', '状态', '技术处理状态', '开发状态', '功能验证状态']) {
    if (names.has(candidate)) return { kind: 'single', field: candidate };
  }
  return null;
}

function glClassifyRecordStatus(rec, schema) {
  if (!rec || !schema) return '';
  if (schema.kind === 'dual') {
    const tech = String(rec.fields?.[schema.techField] || '').trim();
    const verify = String(rec.fields?.[schema.verifyField] || '').trim();
    if (/已验证|已完成|已发版|已关闭|验收通过/.test(verify) && !/不通过|待验证/.test(verify)) return 'verified';
    if (/不通过/.test(verify) || /待处理|处理中|待功能确认|测试不通过|不通过|待解决|进行中|重新打开/.test(tech)) return 'pending';
    if (/已处理|已解决|已修复|待部署|已发版|已完成/.test(tech) || /待验证/.test(verify)) return 'handled';
    if (!tech && !verify) return 'pending';
    return '';
  }
  const v = String(rec.fields?.[schema.field] || '').trim();
  if (!v || /不通过|打回/.test(v)) return 'pending';
  if (/待验证|待测试|已处理|已解决|已修复|待部署|待发布/.test(v)) return 'handled';
  if (/已验证|已完成|已关闭|已上线|已发布|已部署|已发版/.test(v)) return 'verified';
  if (/待处理|处理中|进行中|待确认|未开始|待解决/.test(v)) return 'pending';
  return '';
}

function glRecordFieldTokens(rec, field) {
  const raw = String(rec?.fields?.[field?.name] ?? '').trim();
  if (!raw) return [GL_EMPTY_FILTER_VALUE];
  if (field && ([4, 11].includes(field.type) || ['MultiSelect', 'User'].includes(field.ui_type))) {
    const parts = raw.split(/[,，、;；]+/).map(s => s.trim()).filter(Boolean);
    return parts.length ? parts : [GL_EMPTY_FILTER_VALUE];
  }
  return [raw];
}

function glFilterableFields(d) {
  const records = d?.records || [];
  const longTextNameRe = /详情|详细|描述|方案|原因|备注|内容|总结|链接|url/i;
  return (d?.fields || []).filter(f => {
    if (!f?.name || glIsButtonField(f)) return false;
    if ([5, 17, 20, 1001, 1002, 1003, 1004, 1005].includes(f.type)) return false;
    if (['Attachment', 'DateTime', 'CreatedTime', 'ModifiedTime', 'AutoNumber'].includes(f.ui_type)) return false;
    if ([3, 4, 11].includes(f.type) || ['SingleSelect', 'MultiSelect', 'User'].includes(f.ui_type)) {
      return (Array.isArray(f.options) && f.options.length > 0) || records.some(r => String(r?.fields?.[f.name] ?? '').trim() !== '');
    }
    if (longTextNameRe.test(f.name) || records.length === 0) return false;
    const distinct = new Set();
    let totalLen = 0;
    for (const r of records) {
      const v = String(r?.fields?.[f.name] ?? '').trim();
      if (!v) continue;
      if (!distinct.has(v)) {
        distinct.add(v);
        totalLen += v.length;
        if (distinct.size > 80) return false;
      }
    }
    if (!distinct.size) return false;
    const avgLen = totalLen / distinct.size;
    if (avgLen > 24) return false;
    if (records.length >= 15 && distinct.size > Math.min(80, Math.floor(records.length * 0.75))) return false;
    return true;
  });
}

function glFieldOptionValues(field, records) {
  const counts = new Map();
  let emptyCount = 0;
  for (const r of (records || [])) {
    for (const tok of glRecordFieldTokens(r, field)) {
      if (tok === GL_EMPTY_FILTER_VALUE) emptyCount += 1;
      else counts.set(tok, (counts.get(tok) || 0) + 1);
    }
  }
  const seen = new Set();
  const list = [];
  for (const opt of (field?.options || [])) {
    const val = String(opt || '').trim();
    if (!val || seen.has(val)) continue;
    seen.add(val);
    list.push({ value: val, count: counts.get(val) || 0 });
  }
  const extras = [...counts.keys()].filter(k => !seen.has(k)).sort((a, b) => (counts.get(b) - counts.get(a)) || a.localeCompare(b, 'zh-CN'));
  for (const val of extras) list.push({ value: val, count: counts.get(val) || 0 });
  if (emptyCount > 0) list.push({ value: GL_EMPTY_FILTER_VALUE, count: emptyCount });
  return list;
}

function glActiveFilterEntries() {
  return Object.entries(gl.filters || {})
    .map(([name, vals]) => [name, Array.isArray(vals) ? vals.filter(Boolean) : []])
    .filter(([, vals]) => vals.length > 0);
}

function glRecordMatchesFilters(rec, filters, logic, fieldMap) {
  const entries = Object.entries(filters || {})
    .map(([name, vals]) => [name, Array.isArray(vals) ? vals.filter(Boolean) : []])
    .filter(([, vals]) => vals.length > 0);
  if (!entries.length) return true;
  const matchOne = ([name, vals]) => {
    const tokens = glRecordFieldTokens(rec, fieldMap.get(name));
    return vals.some(v => tokens.includes(v));
  };
  return logic === 'or' ? entries.some(matchOne) : entries.every(matchOne);
}

function glSyncFilterBadge() {
  const entries = glActiveFilterEntries();
  const totalSelected = entries.reduce((sum, [, vals]) => sum + vals.length, 0);
  const badge = document.getElementById('glFilterBadge');
  if (badge) {
    badge.hidden = totalSelected === 0;
    badge.textContent = String(totalSelected);
  }
}

function glRenderStatusTabs(rows, schema) {
  const box = document.getElementById('glStatusTabs');
  if (!box) return;
  if (!schema || !rows) {
    box.hidden = true;
    box.innerHTML = '';
    return;
  }
  const counts = { all: rows.length, pending: 0, handled: 0, verified: 0 };
  for (const { r } of rows) {
    const bucket = glClassifyRecordStatus(r, schema);
    if (bucket && Object.hasOwn(counts, bucket)) counts[bucket] += 1;
  }
  const tabs = [
    { key: 'all', label: '全部' },
    { key: 'pending', label: '待处理' },
    { key: 'handled', label: '已处理' },
    { key: 'verified', label: '已验证' },
  ];
  box.hidden = false;
  box.innerHTML = tabs.map(t => `<button type="button" role="tab" aria-selected="${gl.statusTab === t.key ? 'true' : 'false'}" class="gl-status-tab${gl.statusTab === t.key ? ' is-active' : ''}" data-gl-status-tab="${t.key}"><span>${t.label}</span><span class="gl-status-tab-count">${counts[t.key]}</span></button>`).join('');
}

function glRenderActiveFilters(d) {
  const box = document.getElementById('glActiveFilters');
  if (!box) return;
  const entries = glActiveFilterEntries();
  if (!d || d.missing || !entries.length) {
    box.hidden = true;
    box.innerHTML = '';
    return;
  }
  const logicLabel = entries.length > 1
    ? `<span class="gl-filter-logic-tag">${gl.filterLogic === 'or' ? '并集（满足任一条件）' : '交集（同时满足全部）'}</span>`
    : '';
  const chips = entries.flatMap(([field, vals]) => vals.map(val =>
    `<span class="gl-filter-chip"><span>${escapeHTML(field)}：${escapeHTML(val)}</span><button type="button" data-gl-filter-rm-field="${escapeHTML(field)}" data-gl-filter-rm-val="${escapeHTML(val)}" aria-label="移除 ${escapeHTML(field)} ${escapeHTML(val)}">×</button></span>`
  )).join('');
  box.hidden = false;
  box.innerHTML = `${logicLabel}${chips}<button type="button" class="btn-link" data-gl-filter-clear>清空筛选</button>`;
}

function glResetFilterSearch() {
  gl.filterSearch = '';
  const input = document.getElementById('glFilterSearchInput');
  if (input) input.value = '';
}

function glRenderFilterPop(d) {
  const pop = document.getElementById('glFilterPop');
  if (!pop || pop.hidden) return;
  const fields = glFilterableFields(d);
  const records = d?.records || [];
  const q = String(gl.filterSearch || '').trim().toLowerCase();
  const activeCount = glActiveFilterEntries().reduce((sum, [, vals]) => sum + vals.length, 0);
  const groupsHTML = fields.map(f => {
    const opts = glFieldOptionValues(f, records).filter(opt => !q || f.name.toLowerCase().includes(q) || opt.value.toLowerCase().includes(q));
    if (!opts.length) return '';
    const selected = new Set(Array.isArray(gl.filters?.[f.name]) ? gl.filters[f.name] : []);
    return `<div class="gl-filter-group"><div class="gl-filter-group-head"><span>${escapeHTML(f.name)}</span>${selected.size ? `<button type="button" class="btn-link" data-gl-filter-clear-field="${escapeHTML(f.name)}">清除(${selected.size})</button>` : ''}</div><div class="gl-filter-opts">${opts.map(opt => {
      const checked = selected.has(opt.value);
      return `<label class="gl-filter-opt${checked ? ' is-checked' : ''}"><input type="checkbox" data-gl-filter-field="${escapeHTML(f.name)}" value="${escapeHTML(opt.value)}"${checked ? ' checked' : ''}><span>${escapeHTML(opt.value)}</span><em>${opt.count}</em></label>`;
    }).join('')}</div></div>`;
  }).filter(Boolean).join('');

  let input = pop.querySelector('#glFilterSearchInput');
  if (!input) {
    pop.innerHTML = `
      <div class="gl-filter-head">
        <div class="gl-logic-toggle" role="group" aria-label="多字段组合逻辑">
          <button type="button" class="gl-logic-btn" data-gl-filter-logic="and">交集 (AND)</button>
          <button type="button" class="gl-logic-btn" data-gl-filter-logic="or">并集 (OR)</button>
        </div>
        <div style="display:flex;gap:8px;align-items:center">
          <button type="button" class="btn-link" data-gl-filter-clear hidden>清空全部</button>
          <button type="button" class="btn-link" data-gl-filter-close>完成</button>
        </div>
      </div>
      <div class="gl-filter-search-row"><input type="text" id="glFilterSearchInput" placeholder="搜索字段或选项值…"></div>
      <div class="gl-filter-body"></div>
    `;
    input = pop.querySelector('#glFilterSearchInput');
  }
  if (document.activeElement !== input) input.value = gl.filterSearch || '';
  pop.querySelector('[data-gl-filter-logic="and"]').classList.toggle('is-active', gl.filterLogic !== 'or');
  pop.querySelector('[data-gl-filter-logic="or"]').classList.toggle('is-active', gl.filterLogic === 'or');
  pop.querySelector('[data-gl-filter-clear]').hidden = !activeCount;
  pop.querySelector('.gl-filter-body').innerHTML = groupsHTML ||
    '<div class="text-weak" style="padding:8px 0">当前清单没有匹配的可筛选选项</div>';
}

function glRender(opts = {}) {
  if (glTicketInScope(glEditState.draft) && glEditState.listId === gl.id) {
    document.getElementById('glTicketCoverage').textContent = ticketAssistant.coverage(gl.data);
  }
  const rebuildTable = opts.table !== false;
  const def = glDef(gl.id);
  const d = gl.data;
  const titleEl = document.getElementById('glTitle');
  if (titleEl) titleEl.textContent = def ? def.name : (d?.missing ? '清单不存在' : '清单');
  const create = document.getElementById('glBtnCreate');
  create.hidden = !def?.editable;
  create.disabled = !glEditableFields(d).length && !glAttachmentFields(d).length;
  const btn = document.getElementById('glBtnSync');
  const visualSyncing = !!d?.syncing && (!!gl.manualSync || !!d?.partial || !(d?.records || []).length);
  if (btn) {
    btn.disabled = visualSyncing || !def;
    btn.innerHTML = visualSyncing ? `${SPINNER}<span>同步中...</span>` : `<svg class="i" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><polyline points="23 4 23 10 17 10"></polyline><polyline points="1 20 1 14 7 14"></polyline><path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15"></path></svg><span>手工同步</span>`;
  }
  const meta = document.getElementById('glSyncMeta');
  const synced = d?.last_synced_at && !String(d.last_synced_at).startsWith('0001');
  if (meta) {
    if (visualSyncing && d?.partial && (d.records || []).length) {
      meta.textContent = `已加载前 ${d.records.length} 条，后台同步中…`;
    } else if (visualSyncing && !(d?.records || []).length) {
      meta.textContent = '数据同步中，请稍候…';
    } else {
      meta.textContent = '上次同步: ' + (synced ? formatTime(d.last_synced_at) : '尚未成功同步');
    }
  }
  const errEl = document.getElementById('glError');
  if (errEl) {
    errEl.hidden = !d?.last_error;
    const hasErrAt = d?.last_error_at && !String(d.last_error_at).startsWith('0001');
    errEl.textContent = d?.last_error
      ? (String(d.last_error).startsWith('权限') || !hasErrAt ? d.last_error : `最近一次同步失败（${formatTime(d.last_error_at)}）：${d.last_error}`)
      : '';
  }
  if (!rebuildTable) return;
  const head = document.getElementById('glHead');
  const body = document.getElementById('glBody');
  if (!head || !body) return;
  if (!d || d.missing) {
    gl.renderedId = '';
    gl.renderedSnap = '';
    glRenderStatusTabs(null, null);
    glRenderActiveFilters(null);
    glSyncFilterBadge();
    head.innerHTML = '';
    body.innerHTML = `<tr><td class="gl-empty">${d?.missing ? '清单不存在或已被删除' : `${SPINNER} 数据同步中，请稍候…`}</td></tr>`;
    document.getElementById('glCount').textContent = '-';
    return;
  }
  gl.renderedId = gl.id;
  gl.renderedSnap = glDataFingerprint(d);
  const fields = glVisibleFields(d);
  const sort = glLoadJSON(GL_SORT_KEY + gl.id, null);
  const q = gl.search;
  let rows = (d.records || []).map((r, i) => ({ r, i }));
  // 「和我相关」：仅清单配置了负责人字段时提供，按负责人字段包含本人姓名过滤
  const mineWrap = document.getElementById('glMineWrap');
  const assignee = def?.assignee_field || '';
  if (mineWrap) mineWrap.hidden = !assignee;
  const mineBox = document.getElementById('glMine');
  if (mineBox) mineBox.checked = !!(assignee && gl.mine);
  const myName = getFilterName();
  const isMine = (r) => !!myName && String(r.fields?.[assignee] || '').split(/[,，、\s]+/).includes(myName);
  if (assignee && gl.mine) rows = rows.filter(({ r }) => isMine(r));
  if (q) {
    const buttons = new Set((d.fields || []).filter(glIsButtonField).map(f => f.name));
    rows = rows.filter(({ r }) => Object.entries(r.fields || {}).some(([name, value]) =>
      !buttons.has(name) && String(value).toLowerCase().includes(q)));
  }
  const activeFilters = glActiveFilterEntries();
  if (activeFilters.length) {
    const fieldMap = new Map((d.fields || []).map(f => [f.name, f]));
    rows = rows.filter(({ r }) => glRecordMatchesFilters(r, gl.filters, gl.filterLogic, fieldMap));
  }
  glSyncFilterBadge();
  glRenderActiveFilters(d);
  const statusSchema = glDetectStatusSchema(d.fields || []);
  glRenderStatusTabs(rows, statusSchema);
  if (statusSchema && gl.statusTab !== 'all') {
    rows = rows.filter(({ r }) => glClassifyRecordStatus(r, statusSchema) === gl.statusTab);
  }
  glRenderFilterPop(d);
  const tree = glBuildTree(def, d.records || [], rows);
  if (tree) rows = tree;
  if (!tree && sort && fields.some(f => f.name === sort.name && !glIsButtonField(f))) {
    const sign = sort.dir === 'desc' ? -1 : 1;
    rows.sort((a, b) => {
      const va = a.r.fields?.[sort.name] ?? '', vb = b.r.fields?.[sort.name] ?? '';
      const ea = va === '', eb = vb === '';
      if (ea || eb) return ea === eb ? a.i - b.i : (ea ? 1 : -1);
      return (compareCellText(va, vb) * sign) || (a.i - b.i);
    });
  }
  const dispatch = def?.allow_dispatch;
  const totalCount = (d.records || []).length;
  const countEl = document.getElementById('glCount');
  const hasAnyFilter = !!q || !!(assignee && gl.mine) || activeFilters.length > 0 || (!!statusSchema && gl.statusTab !== 'all');
  if (countEl) {
    if (hasAnyFilter) countEl.textContent = `匹配 ${rows.length} / 已加载 ${totalCount} 条`;
    else if (d.syncing && (d.partial || !!gl.manualSync)) countEl.textContent = `已加载 ${totalCount} 条（同步中…）`;
    else if (d.partial) countEl.textContent = `已加载 ${totalCount} 条（部分未同步）`;
    else countEl.textContent = `共 ${totalCount} 条`;
  }
  // 分页：默认 50 条/页，可切到 100 条/页
  if (gl.revealRecord) {
    const index = rows.findIndex(({r}) => r.record_id === gl.revealRecord);
    if (index >= 0) gl.page = Math.floor(index / state.pageSize) + 1;
    gl.revealRecord = '';
  }
  const page = pagerSlice(gl.page, rows.length, state.pageSize);
  gl.page = page.page;
  renderPager('gl', page.total, page.page, page.pages, page.size);
  rows = rows.slice(page.start, page.start + page.size);
  const convMap = glConvMap(gl.id);
  gl.visibleIds = rows.map(({ r }) => r.record_id);
  const allOn = dispatch && gl.visibleIds.length > 0 && gl.visibleIds.every(id => gl.sel.has(id));
  const glTableEl = document.getElementById('glTable');
  if (glTableEl) glTableEl.classList.toggle('no-dispatch', !dispatch);
  head.innerHTML = `<tr>${dispatch ? `<th class="th-sel"><input type="checkbox" id="glSelAll" title="全选当前筛选结果"${allOn ? ' checked' : ''}></th>` : ''}<th class="gl-seq">#</th>${fields.map(f => {
    if (glIsButtonField(f)) return `<th class="gl-button-column" style="${glFieldColStyle(f)}">${escapeHTML(f.name)}</th>`;
    const on = sort && sort.name === f.name;
    const arrow = on ? (sort.dir === 'asc' ? ' ▲' : ' ▼') : '';
    return `<th class="th-sortable${on ? ' is-sorted' : ''}" data-gl-sort="${escapeHTML(f.name)}" title="点击排序" style="${glFieldColStyle(f)}">${escapeHTML(f.name)}${arrow}</th>`;
  }).join('')}<th class="th-action">操作</th></tr>`;
  glSyncSelBar();
  const colspan = fields.length + 2 + (dispatch ? 1 : 0);
  if (!rows.length) {
    body.innerHTML = `<tr><td class="gl-empty" colspan="${colspan}">${(d.records || []).length ? '没有匹配的记录' : (d.syncing ? `${SPINNER} 数据同步中，请稍候…` : '暂无数据，可点击右上角「手工同步」')}</td></tr>`;
    return;
  }
  body.innerHTML = rows.map(({ r }, n) => `<tr data-rec="${escapeHTML(r.record_id)}">${dispatch ? `<td class="td-sel"><input type="checkbox" data-gl-sel="${escapeHTML(r.record_id)}"${gl.sel.has(r.record_id) ? ' checked' : ''}></td>` : ''}<td class="gl-seq">${page.start + n + 1}</td>${fields.map((f, fi) => {
    const cell = glCellHTML(r, f);
    if (fi === 0 && tree) {
      const row = rows[n];
      const tog = row.hasKids ? `<button type="button" class="gl-tree-tog" data-gl-tree="${escapeHTML(r.record_id)}" aria-label="${row.open ? '收起' : '展开'}">${row.open ? '▾' : '▸'}</button>` : '<span class="gl-tree-sp"></span>';
      cell.html = `<span class="gl-tree-cell" style="padding-left:${row.depth * 18}px">${tog}${row.ctx ? '<span class="gl-tree-ctx" title="为显示匹配的子项而带出的上级">' : '<span>'}${cell.html}</span></span>`;
    }
    return `<td class="${cell.cls}"${cell.tip} style="${glFieldColStyle(f)}">${cell.html}</td>`;
  }).join('')}<td class="th-action">${def?.editable ? `<button type="button" class="btn btn-secondary btn-sm" data-gl-edit="${escapeHTML(r.record_id)}">编辑</button>` : ''}${dispatch ? ((convMap.get(r.record_id) || []).length ? `<button type="button" class="btn btn-secondary btn-sm gl-btn-conv" data-gl-convs="${escapeHTML(r.record_id)}" title="已关联 ${(convMap.get(r.record_id) || []).length} 个协同会话，点击查看/进入">${ICONS.chat}<span>会话 (${(convMap.get(r.record_id) || []).length})</span></button>` : `<button type="button" class="btn btn-secondary btn-sm" data-gl-dispatch="${escapeHTML(r.record_id)}">发起会话</button>`) : ''}</td></tr>`).join('');
}

// glBuildTree 清单配置了父子关联字段时把记录组织成树：返回按深度优先排好的行（带 depth/hasKids/open/ctx），未配置返回 null。
// 筛选（搜索 / 和我相关）后，命中的子项连同其上级一起显示（上级标为 ctx）；有筛选时自动展开。
function glBuildTree(def, all, matched) {
  const pf = def?.parent_field;
  if (!pf) return null;
  const byId = new Map(all.map((r, i) => [r.record_id, { r, i }]));
  const parentOf = (r) => (r.link_ids?.[pf] || []).find(id => id !== r.record_id && byId.has(id)) || '';
  const kids = new Map();
  for (const r of all) {
    const p = parentOf(r);
    if (!kids.has(p)) kids.set(p, []);
    kids.get(p).push(r.record_id);
  }
  const filtered = matched.length !== all.length;
  const show = new Set();
  const hit = new Set(matched.map(x => x.r.record_id));
  for (const id of hit) {
    let cur = id; const seen = new Set();
    while (cur && !seen.has(cur)) { seen.add(cur); show.add(cur); cur = parentOf(byId.get(cur).r); }
  }
  gl.collapsed = gl.collapsed || new Set();
  const out = [];
  const visit = (id, depth, seen) => {
    if (seen.has(id) || !show.has(id)) return;
    seen.add(id);
    const node = byId.get(id);
    const ch = (kids.get(id) || []).filter(k => show.has(k));
    const open = filtered || !gl.collapsed.has(id);
    out.push({ ...node, depth, hasKids: ch.length > 0, open, ctx: !hit.has(id) });
    if (open) ch.forEach(k => visit(k, depth + 1, seen));
  };
  const seen = new Set();
  (kids.get('') || []).forEach(id => visit(id, 0, seen));
  all.forEach(r => { if (show.has(r.record_id) && !seen.has(r.record_id)) visit(r.record_id, 0, seen); }); // 成环兜底
  return out;
}

function glRenderColPick() {
  const box = document.getElementById('glColPick');
  if (!box) return;
  const fields = gl.data?.fields || [];
  const vis = new Set(glVisibleFields(gl.data).map(f => f.name));
  box.innerHTML = fields.length
    ? fields.map(f => `<label><input type="checkbox" data-gl-col="${escapeHTML(f.name)}"${vis.has(f.name) ? ' checked' : ''}> ${escapeHTML(f.name)}</label>`).join('') + '<button type="button" class="btn btn-secondary btn-sm" data-gl-col-reset>恢复默认</button>'
    : '<div class="gl-empty">同步后才有字段</div>';
}

// ---------- 单元格悬停提示：内容被列宽截断时才浮出完整内容 ----------
let cellTipEl = null;
function cellTipNode() {
  if (!cellTipEl) {
    cellTipEl = document.createElement('div');
    cellTipEl.className = 'cell-tip';
    cellTipEl.hidden = true;
    document.body.appendChild(cellTipEl);
  }
  return cellTipEl;
}
function hideCellTip() { if (cellTipEl) cellTipEl.hidden = true; }
document.addEventListener('mouseover', (e) => {
  const cell = e.target.closest('[data-fulltext]');
  if (!cell) { hideCellTip(); return; }
  // 没被截断就不用提示，避免满屏气泡
  if (cell.scrollWidth <= cell.clientWidth + 1) { hideCellTip(); return; }
  const text = cell.dataset.fulltext || '';
  if (!text) { hideCellTip(); return; }
  const tip = cellTipNode();
  tip.textContent = text;
  tip.hidden = false;
  const r = cell.getBoundingClientRect();
  const tw = tip.offsetWidth, th = tip.offsetHeight;
  let left = Math.min(r.left, window.innerWidth - tw - 12);
  let top = r.bottom + 6;
  if (top + th > window.innerHeight - 8) top = Math.max(8, r.top - th - 6);
  tip.style.left = `${Math.max(8, left)}px`;
  tip.style.top = `${top}px`;
});
document.addEventListener('mouseout', (e) => { if (e.target.closest('[data-fulltext]')) hideCellTip(); });
window.addEventListener('scroll', hideCellTip, true);

// ---------- 可配置清单：编辑记录（右侧抽屉，保存即回写对应多维表格） ----------

function glEditFieldKind(f) {
  const t = Number(f.type);
  if (t === 2 || f.ui_type === 'Number') return 'number';
  if (t === 5 || f.ui_type === 'DateTime') return 'date';
  if (t === 3 || f.ui_type === 'SingleSelect') return 'select';
  if (t === 11 || f.ui_type === 'User') return 'user';
  return 'text';
}

function glIsFieldEditable(f) {
  if (!f || f.read_only || glIsButtonField(f)) return false;
  if ([1, 2, 3, 5, 11].includes(Number(f.type))) return true;
  return ['Text', 'Number', 'SingleSelect', 'DateTime', 'User'].includes(f.ui_type);
}

// 与后端 ListFieldEditable 保持一致：支持文本 / 数字 / 日期 / 单选 / 人员，且排除飞书侧只读字段
function glEditableFields(data) {
  return (data?.fields || []).filter(glIsFieldEditable);
}

function glPersonOptionsList() {
  const pid = state.currentProject?.id || 'default';
  return state.personOptionsCache?.[pid]?.items || [];
}

async function ensurePersonOptionsLoaded(force = false) {
  const pid = state.currentProject?.id || 'default';
  if (!state.personOptionsCache) state.personOptionsCache = {};
  let entry = state.personOptionsCache[pid];
  if (!entry) {
    entry = { items: [], loadedAt: 0, promise: null };
    state.personOptionsCache[pid] = entry;
  }
  if (!force && entry.items.length && Date.now() - entry.loadedAt < 60000) return entry.items;
  if (entry.promise) return entry.promise;
  entry.promise = (async () => {
    try {
      const { json } = await apiFetch('/api/person-options');
      if (json?.code === 0 && Array.isArray(json.data?.options)) {
        entry.items = json.data.options;
        entry.loadedAt = Date.now();
        document.querySelectorAll('.person-picker-pop:not([hidden])').forEach(pop => {
          const picker = pop.closest('.person-picker');
          if (picker) glRenderPersonPickerPop(picker);
        });
        document.querySelectorAll('.person-picker').forEach(picker => glRefreshPersonPicker(picker, { skipPop: true }));
      }
    } catch (_) { /* 保留已有缓存 */ }
    finally { entry.promise = null; }
    return entry.items;
  })();
  return entry.promise;
}

function glFindPersonMeta(id, name = '') {
  const list = glPersonOptionsList();
  if (id) {
    const byId = list.find(u => u.open_id === id);
    if (byId) return byId;
  }
  if (name) {
    const lower = name.trim().toLowerCase();
    const matches = list.filter(u => (u.name || '').trim().toLowerCase() === lower);
    if (matches.length === 1) return matches[0];
  }
  return null;
}

function glParseUserPicks(raw) {
  const text = String(raw ?? '').trim();
  if (!text) return [];
  if (text.startsWith('[')) {
    try {
      const arr = JSON.parse(text);
      if (Array.isArray(arr)) {
        const out = [];
        const seen = new Set();
        arr.forEach(item => {
          const id = String(typeof item === 'string' ? item : (item?.id || item?.open_id || '')).trim();
          let name = String(typeof item === 'string' ? '' : (item?.name || '')).trim();
          const meta = glFindPersonMeta(id, name);
          if (!name) name = meta?.name || id;
          const resolvedId = id || meta?.open_id || '';
          const key = resolvedId || ('name:' + name);
          if (!name && !resolvedId) return;
          if (seen.has(key)) return;
          seen.add(key);
          out.push({ id: resolvedId, name });
        });
        return out;
      }
    } catch (_) { /* 回退纯文本分割 */ }
  }
  const out = [];
  const seen = new Set();
  text.split(/[、,，;；]/).map(s => s.trim()).filter(Boolean).forEach(part => {
    const meta = /^ou_[A-Za-z0-9_-]{6,}$/.test(part) ? glFindPersonMeta(part) : glFindPersonMeta('', part);
    const id = /^ou_[A-Za-z0-9_-]{6,}$/.test(part) ? part : (meta?.open_id || '');
    const name = meta?.name || part;
    const key = id || ('name:' + name);
    if (seen.has(key)) return;
    seen.add(key);
    out.push({ id, name });
  });
  return out;
}

function glSerializeUserPicks(picks) {
  if (!Array.isArray(picks) || !picks.length) return '';
  return JSON.stringify(picks.map(p => ({ id: p.id || '', name: p.name || p.id || '' })));
}

function glInitialFieldValue(f, rec) {
  if (glEditFieldKind(f) !== 'user') {
    if (!rec && glEditFieldKind(f) === 'select' &&
        ['处理状态', '技术处理状态', '状态'].includes(String(f.name || '').trim()) &&
        Array.isArray(f.options) && f.options.includes('待处理')) {
      return '待处理';
    }
    return String(rec?.fields?.[f.name] ?? '');
  }
  const ids = Array.isArray(rec?.user_ids?.[f.name]) ? rec.user_ids[f.name] : [];
  const rawText = String(rec?.fields?.[f.name] ?? '').trim();
  const names = rawText ? rawText.split(/[、,，;；]/).map(s => s.trim()).filter(Boolean) : [];
  if (ids.length) {
    const picks = ids.map((id, i) => ({ id, name: names[i] || glFindPersonMeta(id)?.name || id }));
    return glSerializeUserPicks(picks);
  }
  if (names.length) {
    return glSerializeUserPicks(names.map(name => ({ id: glFindPersonMeta('', name)?.open_id || '', name })));
  }
  if (!rec && String(f.name || '').trim() === '负责功能' && state.sessionUser?.open_id) {
    const myName = state.sessionUser.name || glFindPersonMeta(state.sessionUser.open_id)?.name || state.sessionUser.open_id;
    return glSerializeUserPicks([{ id: state.sessionUser.open_id, name: myName }]);
  }
  return '';
}

function glPersonAvatarHTML(name, id = '', cls = 'person-chip-avatar') {
  const meta = glFindPersonMeta(id, name);
  const avatar = meta?.avatar_url || getUserAvatar(id) || getUserAvatar(name);
  return avatarImgHTML(avatar, '', cls, cls);
}

function glPersonPlaceholder(multiple, count) {
  if (!multiple && count > 0) return '搜索替换人员…';
  return multiple ? '搜索姓名添加人员…' : '搜索姓名选择人员…';
}

function glPersonChipHTML(p, idx) {
  const label = p.name || p.id || '';
  return `<span class="person-chip" data-pick-index="${idx}" title="${escapeHTML(label)}">${glPersonAvatarHTML(label, p.id, 'person-chip-avatar')}<span class="person-chip-name">${escapeHTML(label)}</span><button type="button" class="person-chip-x" data-person-remove="${idx}" aria-label="移除 ${escapeHTML(label)}">×</button></span>`;
}

function glRenderPersonPickerPop(picker) {
  const pop = picker?.querySelector('.person-picker-pop');
  const inp = picker?.querySelector('[data-person-picker-input]');
  const search = picker?.querySelector('.person-picker-search');
  if (!pop || !inp) return;
  const q = String(search?.value || '').trim().toLowerCase();
  const picks = glParseUserPicks(inp.value);
  const selectedIds = new Set(picks.map(p => p.id).filter(Boolean));
  const selectedNames = new Set(picks.filter(p => !p.id && p.name).map(p => p.name.toLowerCase()));
  const options = glPersonOptionsList();
  const filtered = q
    ? options.filter(u => [u.name, u.en_name, u.open_id, u.role, u.email].some(v => v && String(v).toLowerCase().includes(q)))
    : options;
  const rows = filtered.slice(0, 60).map(u => {
    const isSel = selectedIds.has(u.open_id) || (u.name && selectedNames.has(u.name.toLowerCase()));
    const sub = [u.role, u.en_name].filter(Boolean).join(' · ');
    return `<button type="button" class="person-opt${isSel ? ' selected' : ''}" data-person-id="${escapeHTML(u.open_id)}" data-person-name="${escapeHTML(u.name || u.open_id)}">${glPersonAvatarHTML(u.name || u.open_id, u.open_id, 'person-opt-avatar')}<span class="person-opt-main"><span class="person-opt-name">${escapeHTML(u.name || u.open_id)}</span>${sub ? `<span class="person-opt-role">${escapeHTML(sub)}</span>` : ''}</span>${isSel ? '<span class="person-opt-check">✓</span>' : ''}</button>`;
  });
  const rawQuery = String(search?.value || '').trim();
  if (/^ou_[A-Za-z0-9_-]{6,}$/.test(rawQuery) && !filtered.some(u => u.open_id === rawQuery)) {
    const isSel = selectedIds.has(rawQuery);
    rows.unshift(`<button type="button" class="person-opt${isSel ? ' selected' : ''}" data-person-id="${escapeHTML(rawQuery)}" data-person-name="${escapeHTML(rawQuery)}">${glPersonAvatarHTML(rawQuery, rawQuery, 'person-opt-avatar')}<span class="person-opt-main"><span class="person-opt-name">按 OpenID 添加：${escapeHTML(rawQuery)}</span></span>${isSel ? '<span class="person-opt-check">✓</span>' : ''}</button>`);
  }
  if (!rows.length) {
    const entry = state.personOptionsCache?.[state.currentProject?.id || 'default'];
    const msg = entry?.promise ? '正在加载人员列表…' : (q ? '未找到匹配人员（可直接粘贴 ou_ 开头的 OpenID）' : '暂无可选人员，请先同步飞书或联系管理员确认通讯录');
    pop.innerHTML = `<div class="person-picker-empty">${escapeHTML(msg)}</div>`;
    return;
  }
  pop.innerHTML = rows.join('');
}

function glRefreshPersonPicker(picker, opts = {}) {
  if (!picker) return;
  const inp = picker.querySelector('[data-person-picker-input]');
  const chips = picker.querySelector('.person-picker-chips');
  const search = picker.querySelector('.person-picker-search');
  if (!inp || !chips) return;
  const multiple = picker.dataset.multiple !== '0';
  const picks = glParseUserPicks(inp.value);
  chips.innerHTML = picks.map((p, idx) => glPersonChipHTML(p, idx)).join('');
  if (search) search.placeholder = glPersonPlaceholder(multiple, picks.length);
  const pop = picker.querySelector('.person-picker-pop');
  if (!opts.skipPop && pop && !pop.hidden) glRenderPersonPickerPop(picker);
}

function glSyncFieldInputValue(input, nextVal) {
  if (!input) return;
  if (input.dataset.personPickerInput) {
    const picks = glParseUserPicks(nextVal);
    input.value = glSerializeUserPicks(picks);
    glRefreshPersonPicker(input.closest('.person-picker'));
    return;
  }
  input.value = nextVal ?? '';
}

function glClosePersonPops(exceptPicker = null) {
  document.querySelectorAll('.person-picker-pop:not([hidden])').forEach(pop => {
    if (exceptPicker && exceptPicker.contains(pop)) return;
    pop.hidden = true;
  });
}

function bindPersonPickers() {
  if (document.body.dataset.personPickerBound) return;
  document.body.dataset.personPickerBound = '1';

  const openPop = (picker) => {
    if (!picker) return;
    glClosePersonPops(picker);
    const pop = picker.querySelector('.person-picker-pop');
    if (!pop) return;
    pop.hidden = false;
    glRenderPersonPickerPop(picker);
    ensurePersonOptionsLoaded();
    pop.scrollIntoView({ block: 'nearest' });
  };

  document.addEventListener('mousedown', (e) => {
    if (e.target.closest('.person-opt, .person-chip-x')) {
      e.preventDefault();
      return;
    }
    const picker = e.target.closest('.person-picker');
    if (!picker) glClosePersonPops();
  });

  document.addEventListener('click', (e) => {
    const rmBtn = e.target.closest('.person-chip-x');
    if (rmBtn) {
      e.stopPropagation();
      const picker = rmBtn.closest('.person-picker');
      const inp = picker?.querySelector('[data-person-picker-input]');
      if (!picker || !inp) return;
      const idx = Number(rmBtn.dataset.personRemove);
      const picks = glParseUserPicks(inp.value);
      if (idx >= 0 && idx < picks.length) {
        picks.splice(idx, 1);
        inp.value = glSerializeUserPicks(picks);
        glRefreshPersonPicker(picker);
        inp.dispatchEvent(new Event('change', {bubbles: true}));
      }
      picker.querySelector('.person-picker-search')?.focus();
      return;
    }

    const optBtn = e.target.closest('.person-opt');
    if (optBtn) {
      e.stopPropagation();
      const picker = optBtn.closest('.person-picker');
      const inp = picker?.querySelector('[data-person-picker-input]');
      const search = picker?.querySelector('.person-picker-search');
      if (!picker || !inp) return;
      const id = String(optBtn.dataset.personId || '').trim();
      const name = String(optBtn.dataset.personName || id).trim();
      const multiple = picker.dataset.multiple !== '0';
      let picks = glParseUserPicks(inp.value);
      if (multiple) {
        const existIdx = picks.findIndex(p => (id && p.id === id) || (!p.id && p.name && name && p.name.toLowerCase() === name.toLowerCase()));
        if (existIdx >= 0) picks.splice(existIdx, 1);
        else picks.push({ id, name });
        inp.value = glSerializeUserPicks(picks);
        if (search) search.value = '';
        glRefreshPersonPicker(picker);
        search?.focus();
      } else {
        picks = [{ id, name }];
        inp.value = glSerializeUserPicks(picks);
        if (search) search.value = '';
        glRefreshPersonPicker(picker);
        glClosePersonPops();
      }
      inp.dispatchEvent(new Event('change', {bubbles: true}));
      return;
    }

    const box = e.target.closest('.person-picker-box');
    if (box) {
      const picker = box.closest('.person-picker');
      picker?.querySelector('.person-picker-search')?.focus();
      openPop(picker);
    }
  });

  document.addEventListener('focusin', (e) => {
    const search = e.target.closest('.person-picker-search');
    if (search) openPop(search.closest('.person-picker'));
  });

  document.addEventListener('input', (e) => {
    const search = e.target.closest('.person-picker-search');
    if (!search) return;
    const picker = search.closest('.person-picker');
    openPop(picker);
  });

  document.addEventListener('keydown', (e) => {
    const search = e.target.closest('.person-picker-search');
    if (!search) return;
    const picker = search.closest('.person-picker');
    const pop = picker?.querySelector('.person-picker-pop');
    if (e.key === 'Escape' && pop && !pop.hidden) {
      e.preventDefault();
      e.stopPropagation();
      pop.hidden = true;
      return;
    }
    if (e.key === 'Enter' && pop && !pop.hidden) {
      const first = pop.querySelector('.person-opt');
      if (first) {
        e.preventDefault();
        first.click();
      }
    }
  });
}

function glFieldInputHTML(f, cur, dataAttr, extraClass = '', id = '') {
  const kind = glEditFieldKind(f);
  const val = cur ?? '';
  const cls = extraClass ? ` class="${escapeHTML(extraClass)}"` : '';
  const idAttr = id ? ` id="${escapeHTML(id)}"` : '';
  const attr = `${idAttr}${cls} ${dataAttr}="${escapeHTML(f.name)}"`;
  if (kind === 'user') {
    const multiple = f.multiple !== false;
    const picks = glParseUserPicks(val);
    const serialized = glSerializeUserPicks(picks);
    const hiddenAttr = `${cls} ${dataAttr}="${escapeHTML(f.name)}"`;
    const searchIdAttr = id ? ` id="${escapeHTML(id)}"` : '';
    return `<div class="person-picker" data-multiple="${multiple ? '1' : '0'}" data-field-name="${escapeHTML(f.name)}">`
      + `<input type="hidden"${hiddenAttr} value="${escapeHTML(serialized)}" data-person-picker-input="1">`
      + `<div class="person-picker-box">`
      + `<div class="person-picker-chips">${picks.map((p, idx) => glPersonChipHTML(p, idx)).join('')}</div>`
      + `<input type="text"${searchIdAttr} class="person-picker-search" placeholder="${glPersonPlaceholder(multiple, picks.length)}" autocomplete="off">`
      + `</div><div class="person-picker-pop" hidden></div></div>`;
  }
  if (kind === 'select') {
    const opts = [''].concat(f.options || []);
    if (val && !opts.includes(val)) opts.push(val);
    return `<select${attr}>${opts.map(o => `<option value="${escapeHTML(o)}"${o === val ? ' selected' : ''}>${o ? escapeHTML(o) : '（清空）'}</option>`).join('')}</select>`;
  }
  if (kind === 'text') {
    return `<textarea${attr} rows="${val.length > 40 || val.includes('\n') ? 4 : 2}">${escapeHTML(val)}</textarea>`;
  }
  return `<input${attr} type="${kind === 'number' ? 'number' : 'date'}"${kind === 'number' ? ' step="any"' : ''} value="${escapeHTML(val)}">`;
}

function syncAfterRecordSave(listId, updated) {
  if (updated?.record_id) {
    if (gl.id === listId && gl.data?.records) {
      const index = gl.data.records.findIndex(row => row.record_id === updated.record_id);
      if (index >= 0) gl.data.records[index] = updated;
      else gl.data.records.unshift(updated);
      glRender();
    }
    const cached = SRC_DETAIL.data[listId];
    if (cached?.records) {
      const idx = cached.records.findIndex(row => row.record_id === updated.record_id);
      if (idx >= 0) cached.records[idx] = updated;
      else cached.records.unshift(updated);
    }
  }
  if (glDef(listId)?.kind === 'development' || listId === DEV_LIST_ID) void loadTasks();
  void loadListItems();
  void apiFetch('/api/lists/' + encodeURIComponent(listId) + '/sync', { method: 'POST' }).catch(() => {});
}

function glAttachmentFields(data) {
  return (data?.fields || []).filter(f => !f.read_only && (Number(f.type) === 17 || f.ui_type === 'Attachment'));
}

function glRecordById(id) { return (gl.data?.records || []).find(r => r.record_id === id) || null; }

function glOpenEdit(recordId = '', definition = glDef(gl.id), data = gl.data) {
  const def = definition, rec = recordId ? glRecordById(recordId) : null;
  if (!def || (recordId && !rec) || glEditState.saving) return;
  if (!def.editable) {
    showToast('该清单未开启编辑，请管理员在「菜单管理」里勾选「允许编辑」', 'info');
    return;
  }
  const fields = glEditableFields(data);
  const attachmentFields = glAttachmentFields(data);
  if (!fields.length && (recordId || !attachmentFields.length)) {
    showToast('这张清单没有可编辑的字段', 'info');
    return;
  }
  glEditState.listId = def.id;
  glEditState.recordId = recordId;
  glEditState.initial = Object.create(null);
  glEditState.clientToken = '';
  const draft = ticketAssistant.createDraft(def.id, state.currentProject?.id || 'default', state.sessionUser?.open_id || '', !!recordId);
  glEditState.draft = draft;
  draft.id = ticketAssistant.recall(draft);
  draft.restorePending = !!draft.id;
  glRenderTicketResult({}, []);
  document.getElementById('glTicketCoverage').textContent = ticketAssistant.coverage(data);
  document.getElementById('glAssistChat').replaceChildren();
  glTicketWelcome(true);
  glResetAttachments();
  document.getElementById('glAssistDrop').hidden = !!recordId;
  document.getElementById('glAttachmentField').replaceChildren(...attachmentFields.map(f => new Option(f.name, f.name)));
  document.getElementById('glAssistText').value = '';
  setStatusMessage('glAssistStatus', '', false);
  document.getElementById('glAssistRun').disabled = false;
  const title = rec?.fields?.[glTitleField(def, data?.fields || [])] || def.name;
  document.getElementById('glEditTitle').textContent = rec ? `编辑：${title}` : `新建条目 · ${def.name}`;
  document.getElementById('glEditSave').textContent = '确认并保存到飞书';
  if (fields.some(f => glEditFieldKind(f) === 'user')) ensurePersonOptionsLoaded();
  document.getElementById('glEditBody').innerHTML = fields.map((f, index) => {
    const kind = glEditFieldKind(f);
    const cur = glInitialFieldValue(f, rec);
    glEditState.initial[f.name] = cur;
    const id = 'glTicketField' + index;
    const input = glFieldInputHTML(f, cur, 'data-gledit-name', '', id);
    return `<div class="form-group"><label for="${id}">${escapeHTML(f.name)}<span class="edit-kind">${FIELD_KIND_LABEL[kind] || ''}</span></label>${input}<div class="ticket-field-meta"></div></div>`;
  }).join('');
  for (const input of glTicketFields()) {
    draft.fields.set(input.dataset.gleditName, {value: input.value, revision: 0});
  }
  glRenderTicketReview(draft);
  document.getElementById('glEditMask').style.display = 'block';
  const dr = document.getElementById('glEditDrawer');
  dr.setAttribute('aria-hidden', 'false');
  glTicketControls(draft);
  if (draft.restorePending) void glRestoreTicket(draft);
  requestAnimationFrame(() => {
    if (glTicketInScope(draft)) {
      dr.classList.add('open');
      document.getElementById('glAssistText').focus();
    }
  });
}

function glCloseEdit({discard = false, scopeChanged = false} = {}) {
  const dr = document.getElementById('glEditDrawer');
  if (!dr || (glEditState.saving && !scopeChanged)) return;
  if (discard && glEditState.draft) ticketAssistant.remember(glEditState.draft, '');
  dr.classList.remove('open');
  dr.setAttribute('aria-hidden', 'true');
  document.getElementById('glEditMask').style.display = 'none';
  glEditState.listId = '';
  glEditState.recordId = '';
  glEditState.draft = null;
  document.getElementById('glAssistChat').replaceChildren();
  glTicketWelcome(true);
  document.getElementById('glAssistText').value = '';
  document.getElementById('glEditBody').replaceChildren();
  document.getElementById('glTicketReview').textContent = '';
  document.getElementById('glTicketCoverage').textContent = '';
  glRenderTicketResult({}, []);
  setStatusMessage('glAssistStatus', '');
  document.getElementById('glTicketFilePreview').close();
  document.getElementById('glTicketFileText').textContent = '';
  document.getElementById('glTicketFileTitle').textContent = '';
  if (imageViewer.list.some(item => item.src?.startsWith('blob:'))) closeImgViewer();
  glResetAttachments();
}

function glResetAttachments() {
  for (const entry of [...glEditState.pendingFiles, ...glEditState.files]) {
    if (entry.preview) URL.revokeObjectURL(entry.preview);
  }
  glEditState.pendingFiles = [];
  glEditState.files = [];
  document.getElementById('glAssistPendingPreviews')?.replaceChildren();
  const pendingBox = document.getElementById('glAssistPendingPreviews');
  if (pendingBox) pendingBox.hidden = true;
  document.getElementById('glAssistPreviews').replaceChildren();
  document.getElementById('glAssistAttachments').hidden = true;
  document.getElementById('glAttachmentField').hidden = true;
  document.getElementById('glAttachmentFieldLabel').hidden = true;
}

function glAttachmentRowNode({file, preview}, index, dataAttr) {
  const row = document.createElement('div');
  row.className = 'gl-attachment-preview';
  if (preview) {
    const open = document.createElement('button');
    open.type = 'button';
    open.className = 'ticket-image-preview';
    open.setAttribute('aria-label', '预览 ' + file.name);
    open.dataset.imgUrl = preview;
    open.dataset.imgName = file.name;
    const img = document.createElement('img');
    img.src = preview;
    img.alt = '';
    open.replaceChildren(img);
    row.append(open);
  }
  const name = document.createElement('span');
  name.textContent = file.name + ' · ' + formatTicketFileSize(file.size);
  row.append(name);
  if (!preview && (file.type.startsWith('text/') || /\.(txt|log|md|csv|json)$/i.test(file.name))) {
    row.append(glTicketButton('预览', () => void glPreviewTicketText(file)));
  }
  const remove = document.createElement('button');
  remove.type = 'button';
  remove.className = 'btn btn-secondary btn-sm';
  remove.dataset[dataAttr] = String(index);
  remove.setAttribute('aria-label', '移除 ' + file.name);
  remove.textContent = '移除';
  row.append(remove);
  return row;
}

function formatTicketFileSize(size) {
  if (size < 1024) return size + ' B';
  if (size < 1024 * 1024) return (size / 1024).toFixed(1) + ' KB';
  return (size / (1024 * 1024)).toFixed(1) + ' MB';
}

async function glPreviewTicketText(file) {
  const draft = glEditState.draft;
  const dialog = document.getElementById('glTicketFilePreview');
  const body = document.getElementById('glTicketFileText');
  document.getElementById('glTicketFileTitle').textContent = file.name;
  body.textContent = '正在读取…';
  dialog.showModal();
  const preview = Symbol();
  draft.preview = preview;
  const isCurrent = () => glTicketInScope(draft) && dialog.open && draft.preview === preview;
  const limit = 64 * 1024;
  try {
    const text = await file.slice(0, limit).text();
    if (!isCurrent()) return;
    body.textContent = text + (file.size > limit ? '\n\n仅预览前 64 KB。' : '');
  } catch (_) {
    if (isCurrent()) body.textContent = '无法读取此文件。';
  }
}

function glTicketAttachmentsChanged() {
  const draft = glEditState.draft;
  if (!draft) return;
  draft.attachmentRevision++;
  draft.revision++;
  glEditState.clientToken = '';
}

function glRenderPendingAttachments() {
  const box = document.getElementById('glAssistPendingPreviews');
  if (!box) return;
  const nodes = glEditState.pendingFiles.map((entry, index) => glAttachmentRowNode(entry, index, 'removePendingAttachment'));
  box.replaceChildren(...nodes);
  box.hidden = glEditState.pendingFiles.length === 0 || !!glEditState.recordId;
}

function glRenderAttachments(preferDefault = false) {
  const container = document.getElementById('glAssistAttachments');
  const select = document.getElementById('glAttachmentField');
  const hasFiles = glEditState.files.length > 0 && !glEditState.recordId;
  if (container) container.hidden = !hasFiles;
  const showField = hasFiles && select.options.length > 0;
  select.hidden = !showField;
  document.getElementById('glAttachmentFieldLabel').hidden = !showField;
  if (showField && preferDefault) {
    const allImages = glEditState.files.every(entry => entry.preview);
    const preferred = [...select.options].find(option => allImages ? option.value.includes('截图') : option.value.includes('附件'));
    select.selectedIndex = preferred?.index ?? 0;
  }
  const nodes = glEditState.files.map((entry, index) => glAttachmentRowNode(entry, index, 'removeAttachment'));
  document.getElementById('glAssistPreviews').replaceChildren(...nodes);
}

function setStatusMessage(elOrId, text = '', isError = false) {
  const target = typeof elOrId === 'string' ? document.getElementById(elOrId) : elOrId;
  if (!target) return;
  target.textContent = text || '';
  target.classList.toggle('is-error', !!(text && isError));
}

function glAddAttachments(files) {
  if (!glTicketInScope(glEditState.draft) || glEditState.recordId || glEditState.saving) return;
  const status = document.getElementById('glAssistStatus');
  const next = [...files];
  if (!next.length) return;
  const existing = [...glEditState.pendingFiles, ...glEditState.files].map(entry => entry.file);
  const combined = [...existing, ...next];
  if (combined.length > 5 || combined.some(file => file.size === 0) ||
      combined.reduce((total, file) => total + file.size, 0) > 20 * 1024 * 1024) {
    setStatusMessage(status, '最多添加 5 个非空附件，合计不能超过 20 MB', true);
    return;
  }
  const previewTypes = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp']);
  for (const file of next) {
    glEditState.pendingFiles.push({file, preview: previewTypes.has(file.type) ? URL.createObjectURL(file) : ''});
  }
  glTicketAttachmentsChanged();
  glRenderPendingAttachments();
  const hasField = document.getElementById('glAttachmentField').options.length > 0;
  setStatusMessage(status, hasField ? '附件已添加，可随消息发送或直接保存到飞书' : '该清单没有附件字段，文件可用于识别，保存时需先移除', false);
}

function glAttachmentBody(values, files) {
  if (files.length === 0) return JSON.stringify(values);
  const body = new FormData();
  for (const [name, value] of Object.entries(values)) {
    body.append(name, typeof value === 'string' ? value : JSON.stringify(value));
  }
  for (const file of files) body.append('attachments', file);
  return body;
}

function aiFormChat(id, role, text) {
  const box = document.getElementById(id);
  const row = document.createElement('div');
  row.className = 'ai-form-message ' + role;
  row.textContent = text;
  box.append(row);
  row.scrollIntoView({block: 'nearest'});
}

function glTicketInScope(draft) {
  return !!draft && draft === glEditState.draft && draft.listId === glEditState.listId &&
    draft.projectId === (state.currentProject?.id || 'default') &&
    draft.userId === (state.sessionUser?.open_id || '');
}

function glTicketControls(draft) {
  document.getElementById('glAssistRun').disabled = !!draft.request || draft.restorePending || glEditState.saving;
  document.getElementById('glEditSave').disabled = draft.restorePending || glEditState.saving;
  document.getElementById('glEditDiscard').hidden = draft.legacy || !draft.id;
}

function glTicketRequest(draft) {
  return {
    localRevision: draft.revision,
    values: Object.fromEntries(glTicketFields().map(input => [input.dataset.gleditName, input.value])),
    manualFields: new Map(draft.manualFields),
  };
}

function glTicketEndpoint(draft) {
  return '/api/lists/' + encodeURIComponent(draft.listId) + '/ticket-agent';
}

function glTicketAcceptVersion(draft, response, allowCurrent = false) {
  if (!ticketAssistant.acceptsServerVersion(draft, response, allowCurrent)) return false;
  draft.id = response.draft_id;
  draft.serverRevision = response.draft_revision;
  ticketAssistant.remember(draft);
  return true;
}

function glTicketFields() {
  return [...document.querySelectorAll('#glEditBody [data-gledit-name]')];
}

function glTicketButton(label, onClick) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'btn btn-secondary btn-sm';
  button.textContent = label;
  button.addEventListener('click', onClick);
  return button;
}

function glTicketSource(item) {
  const row = document.createElement('div');
  row.className = 'ticket-source';
  const title = item.title;
  if (typeof item.url === 'string' && /^https?:\/\//i.test(item.url) && isSafeUrl(item.url)) {
    const link = document.createElement('a');
    link.href = item.url;
    link.target = '_blank';
    link.rel = 'noopener noreferrer';
    link.textContent = title;
    row.append(link);
  } else {
    row.append(title);
  }
  if (item.uncertain !== false) {
    const flag = document.createElement('span');
    flag.className = 'ticket-flag';
    flag.textContent = '待核实';
    row.append(flag);
  }
  if (typeof item.reason === 'string' && item.reason) {
    const detail = document.createElement('p');
    detail.textContent = item.reason;
    row.append(detail);
  }
  return row;
}

function glRenderTicketReview(draft) {
  const pending = [...draft.fields.values()].filter(field => field.status === 'pending').length;
  const corrections = [...draft.fields.values()].filter(field => field.suggestion).length;
  const summary = [
    pending ? pending + ' 个字段由 AI 生成' : '',
    corrections ? corrections + ' 个更正建议未采用' : '',
  ].filter(Boolean);
  document.getElementById('glTicketReview').textContent = summary.length
    ? summary.join(' · ') + '，请核对后保存。'
    : '可直接编辑字段，核对后确认保存。';
}

function glRenderTicketField(input, field) {
  const group = input.closest('.form-group');
  group?.classList?.toggle?.('is-pending', field.status === 'pending');
  const meta = group.querySelector('.ticket-field-meta');
  const children = [];
  if (field.status) {
    const status = document.createElement('span');
    status.className = 'ticket-flag ' + field.status;
    status.textContent = field.status === 'confirmed' ? '已确认' : 'AI 生成';
    children.push(status);
  }
  if (field.note) {
    const note = document.createElement('p');
    note.textContent = field.note;
    children.push(note);
  }
  if (field.suggestion) {
    const suggestion = document.createElement('p');
    suggestion.textContent = '建议更正为：' + (field.suggestion.label || '清空');
    children.push(suggestion, glTicketButton('采用更正', () => {
      const draft = glEditState.draft;
      if (!glTicketInScope(draft) || glEditState.saving || draft.fields.get(input.dataset.gleditName) !== field) return;
      glSyncFieldInputValue(input, field.suggestion.value);
      glConfirmTicketField(input, true);
    }));
  }
  meta.replaceChildren(...children);
}

function glConfirmTicketField(input, explicit = false) {
  const draft = glEditState.draft;
  if (!glTicketInScope(draft) || glEditState.saving || !input) return;
  const field = draft.fields.get(input.dataset.gleditName);
  if (!field || (!explicit && field.value === input.value)) return;
  field.value = input.value;
  field.status = 'confirmed';
  field.revision = ++draft.revision;
  draft.manualFields.set(input.dataset.gleditName, field.revision);
  field.note = '';
  field.suggestion = null;
  glRenderTicketField(input, field);
  glRenderTicketReview(draft);
}

function glTicketSuggestedValue(input, value) {
  if (typeof value !== 'string' && typeof value !== 'number') return null;
  value = String(value);
  if (input.dataset.personPickerInput) {
    const picks = glParseUserPicks(value);
    const multiple = input.closest('.person-picker').dataset.multiple !== '0';
    if ((value.trim() && !picks.length) || (!multiple && picks.length > 1) ||
        picks.some(pick => !pick.id || !glPersonOptionsList().some(person => person.open_id === pick.id))) return null;
    return {value: glSerializeUserPicks(picks), label: picks.map(pick => pick.name || pick.id).join('、')};
  }
  const check = input.cloneNode(true);
  check.value = value;
  if (check.value !== value || !check.validity.valid) return null;
  return {value, label: value};
}

function glTicketApplyChanges(draft, request, changes) {
  const updated = [];
  for (const input of glTicketFields()) {
    const name = input.dataset.gleditName;
    if (!Object.hasOwn(changes, name)) continue;
    const field = draft.fields.get(name);
    if (field.revision > request.localRevision || input.value !== request.values[name]) continue;
    const next = glTicketSuggestedValue(input, changes[name]);
    field.suggestion = null;
    field.note = '';
    if (!next) {
      field.note = '建议值无法通过字段校验，请手动核对。';
    } else if (next.value === input.value && field.status === 'pending') {
      field.note = '来源：AI 整理';
    } else if (next.value !== input.value) {
      if (field.status === 'confirmed') {
        field.suggestion = next;
      } else {
        const corrected = field.status === 'pending';
        glSyncFieldInputValue(input, next.value);
        field.value = input.value;
        field.status = 'pending';
        field.note = corrected ? 'AI 已更新此字段，请重新确认。' : '来源：AI 整理';
        updated.push(name);
      }
    }
    glRenderTicketField(input, field);
  }
  glRenderTicketReview(draft);
  return updated;
}

function glTicketApplySnapshot(draft, request, snapshot) {
  if (!snapshot || typeof snapshot !== 'object' || Array.isArray(snapshot)) return;
  for (const input of glTicketFields()) {
    const name = input.dataset.gleditName;
    const field = draft.fields.get(name);
    if (field.revision > 0 || input.value !== request.values[name]) continue;
    const entry = Object.hasOwn(snapshot, name) ? snapshot[name] : null;
    const next = glTicketSuggestedValue(input, entry?.value ?? '');
    if (!next) {
      // A previously valid value may no longer meet the current schema or permissions.
      glSyncFieldInputValue(input, '');
      field.value = input.value;
      field.status = '';
      field.note = '恢复的字段值无法通过校验，请核对后重新填写。';
    } else {
      glSyncFieldInputValue(input, next.value);
      field.value = input.value;
      field.status = entry ? (entry.confirmed === true ? 'confirmed' : 'pending') : '';
      field.note = field.status === 'pending' ? '来源：服务端草稿' : '';
    }
    field.suggestion = null;
    glRenderTicketField(input, field);
  }
  glRenderTicketReview(draft);
}

function glTicketRenderSnapshot(draft, request, response) {
  glTicketApplySnapshot(draft, request, response.fields);
  glRenderTicketResult(draft.manualFields.size ? {...response, ready_to_submit: null} : response, []);
}

async function glRestoreTicket(draft, turn = null) {
  const turnId = turn?.retryRequest?.clientTurnID || '';
  if (!glTicketInScope(draft) || (!draft.id && !turnId) || draft.request || glEditState.saving) return;
  const request = glTicketRequest(draft);
  const active = () => glTicketInScope(draft) && draft.request === request;
  draft.request = request;
  glTicketControls(draft);
  glRenderTicketResult({}, []);
  setStatusMessage('glAssistStatus', '正在核对服务端草稿与轮次状态…');
  let query = '';
  if (draft.id) query += 'draft_id=' + encodeURIComponent(draft.id);
  if (turnId) query += (query ? '&' : '') + 'client_turn_id=' + encodeURIComponent(turnId);
  try {
    const {status, json} = await apiFetch(glTicketEndpoint(draft) + '?' + query, {
      projectId: draft.projectId, method: 'GET', cache: 'no-store',
    });
    if (!active()) return;
    if (status === 404) {
      if (turn) {
        turn.deliveryUnknown = false;
        glTicketShowTurnError(draft, turn, '服务端未找到该轮次回执，可以使用原轮次编号重试。', false);
        setStatusMessage('glAssistStatus', '');
        return;
      }
      ticketAssistant.remember(draft, '');
      draft.id = '';
      draft.serverRevision = 0;
      draft.restorePending = false;
      setStatusMessage('glAssistStatus', '服务端草稿不可用。可以继续填写当前表单。', true);
      return;
    }
    if (json.code !== 0) {
      handleNeedAuth(status, json, '恢复提单草稿');
      throw new Error(json.msg || '无法读取服务端草稿。');
    }
    const response = json.data;
    if (!response?.fields || typeof response.fields !== 'object' || Array.isArray(response.fields) ||
        (turnId && response.client_turn_id !== turnId) ||
        !glTicketAcceptVersion(draft, response, true)) throw new Error('无法确认服务端草稿的轮次、编号、版本或字段。');
    if (turn && response.turn_status === 'pending') {
      turn.deliveryUnknown = true;
      glTicketShowTurnError(draft, turn, '服务端仍在处理本轮，稍后可继续检查状态。', true);
      setStatusMessage('glAssistStatus', '');
      return;
    }
    if (turn && (response.turn_status === 'retryable' || response.turn_status === 'conflict')) {
      turn.retryRequest = null;
      turn.deliveryUnknown = false;
      glTicketRenderSnapshot(draft, request, response);
      glTicketShowTurnError(draft, turn, '本轮未应用。已恢复最新草稿，可使用新轮次编号重试。', false);
      setStatusMessage('glAssistStatus', '');
      return;
    }
    const reopen = draft.restorePending;
    draft.restorePending = false;
    glTicketRenderSnapshot(draft, request, response);
    if (reopen || (response.reply && response.reply !== draft.lastReply)) {
      const row = glTicketChat('assistant', response.reply || '已恢复服务端草稿。', {
        thinking: response.thinking,
        response,
        evidence: Array.isArray(response.evidence) ? response.evidence : [],
      });
      glTicketShowQuestions(row, Array.isArray(response.questions) ? response.questions : [], draft, request);
      draft.lastReply = response.reply || '';
    }
    if (turn) {
      turn.deliveryUnknown = false;
      turn.error?.remove();
      draft.failedTurn = null;
    }
    setStatusMessage('glAssistStatus', reopen ? '已恢复服务端草稿。上次未同步的内容和本地附件需重新添加。' : '已从服务端核对并恢复本轮状态。');
  } catch (error) {
    if (!active()) return;
    setStatusMessage('glAssistStatus', error.message || '无法恢复服务端草稿。', true);
    if (turn) glTicketShowTurnError(draft, turn, '轮次状态查询失败，请稍后再次检查。', true);
    else document.getElementById('glAssistStatus').append(glTicketButton('重试恢复', () => void glRestoreTicket(draft)));
  } finally {
    if (active()) {
      draft.request = null;
      glTicketControls(draft);
    }
  }
}
function glRenderTicketResult(response, evidence) {
  const validation = document.getElementById('glTicketValidation');
  const messages = Array.isArray(response.warnings)
    ? response.warnings.map(warning => warning?.message).filter(message => typeof message === 'string')
    : [];
  if (response.ready_to_submit === true) messages.push('AI 校验已通过，请核对草稿后确认保存。');
  if (response.ready_to_submit === false) messages.unshift('AI 校验提示仍需补充或确认。');
  validation.replaceChildren(...messages.map(message => {
    const line = document.createElement('p');
    line.textContent = message;
    return line;
  }));
  validation.hidden = !messages.length;
  const sources = document.getElementById('glTicketEvidence');
  const title = document.createElement('h5');
  title.textContent = '相似记录依据';
  const matches = evidence.filter(item => typeof item?.title === 'string' && item.title.trim());
  sources.replaceChildren(title, ...matches.map(glTicketSource));
  sources.hidden = !matches.length;
}

function glTicketWelcome(show = true) {
  const welcome = document.getElementById('glAssistWelcome');
  const chat = document.getElementById('glAssistChat');
  if (welcome) welcome.hidden = !show;
  if (chat) chat.hidden = !!show;
}

function glTicketAvatarNode(role) {
  const wrap = document.createElement('div');
  wrap.className = 'ai-msg-avatar ' + (role === 'user' ? 'user' : 'bot');
  if (role === 'user') {
    wrap.innerHTML = avatarImgHTML(getUserAvatar('我'), '', 'sidebar-avatar-img', 'sb-user-avatar');
  } else {
    wrap.textContent = '提';
  }
  return wrap;
}

function glTicketAttachmentNodes(entries) {
  if (!Array.isArray(entries) || !entries.length) return null;
  const wrap = document.createElement('div');
  wrap.className = 'ai-msg-attachments';
  for (const entry of entries) {
    const file = entry?.file;
    if (!file) continue;
    const card = document.createElement('div');
    card.className = 'ai-msg-att-card';
    if (entry.preview) {
      const open = document.createElement('button');
      open.type = 'button';
      open.className = 'ticket-image-preview';
      open.setAttribute('aria-label', '预览 ' + file.name);
      open.dataset.imgUrl = entry.preview;
      open.dataset.imgName = file.name;
      const img = document.createElement('img');
      img.src = entry.preview;
      img.alt = '';
      open.append(img);
      card.append(open);
    }
    const meta = document.createElement('div');
    meta.className = 'ai-msg-att-meta';
    const nm = document.createElement('span');
    nm.className = 'ai-msg-att-name';
    nm.textContent = file.name + ' · ' + formatTicketFileSize(file.size);
    meta.append(nm);
    if (entry.preview) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'ai-msg-att-link ticket-image-preview';
      btn.dataset.imgUrl = entry.preview;
      btn.dataset.imgName = file.name;
      btn.textContent = '查看大图';
      meta.append(btn);
    } else if (file.type?.startsWith('text/') || /\.(txt|log|md|csv|json)$/i.test(file.name)) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'ai-msg-att-link';
      btn.textContent = '查看内容';
      btn.addEventListener('click', () => void glPreviewTicketText(file));
      meta.append(btn);
    } else if (typeof URL?.createObjectURL === 'function') {
      const a = document.createElement('a');
      a.className = 'ai-msg-att-link';
      a.href = URL.createObjectURL(file);
      a.download = file.name;
      a.textContent = '下载附件';
      meta.append(a);
    }
    card.append(meta);
    wrap.append(card);
  }
  return wrap.children.length ? wrap : null;
}

function glTicketSummaryNode(opts) {
  const updated = Array.isArray(opts?.updated) ? opts.updated : [];
  const response = opts?.response;
  const evidence = Array.isArray(opts?.evidence) ? opts.evidence.filter(item => typeof item?.title === 'string' && item.title.trim()) : [];
  const warnings = Array.isArray(response?.warnings)
    ? response.warnings.map(w => w?.message).filter(m => typeof m === 'string' && m.trim())
    : [];
  const hasReady = response && (response.ready_to_submit === true || response.ready_to_submit === false);
  if (!updated.length && !warnings.length && !hasReady && !evidence.length) return null;

  const box = document.createElement('div');
  box.className = 'ticket-chat-summary';
  if (updated.length) {
    const row = document.createElement('div');
    row.className = 'ticket-chat-changes';
    const lbl = document.createElement('span');
    lbl.textContent = '已更新字段：';
    row.append(lbl);
    for (const name of updated) {
      const chip = document.createElement('span');
      chip.className = 'ticket-chat-chip';
      chip.textContent = name;
      row.append(chip);
    }
    box.append(row);
  }
  if (hasReady || warnings.length) {
    const status = document.createElement('div');
    status.className = 'ticket-chat-status' + (response?.ready_to_submit === true ? ' is-ready' : (warnings.length || response?.ready_to_submit === false ? ' is-warn' : ''));
    const lines = [...warnings];
    if (response?.ready_to_submit === true) lines.push('AI 校验已通过，请核对右侧草稿后确认保存。');
    else if (response?.ready_to_submit === false) lines.unshift('AI 校验提示仍需补充或确认。');
    for (const line of lines) {
      const p = document.createElement('div');
      p.textContent = line;
      status.append(p);
    }
    box.append(status);
  }
  if (evidence.length) {
    const ev = document.createElement('div');
    ev.className = 'ticket-chat-evidence';
    const title = document.createElement('div');
    title.className = 'ticket-chat-evidence-title';
    title.textContent = '相似记录依据';
    ev.append(title, ...evidence.map(glTicketSource));
    box.append(ev);
  }
  return box;
}

function glTicketChat(role, text, opts = {}) {
  const box = document.getElementById('glAssistChat');
  glTicketWelcome(false);

  const row = document.createElement('div');
  row.className = 'ai-form-message ' + role;
  const avatar = glTicketAvatarNode(role);
  const main = document.createElement('div');
  main.className = 'ai-msg-main';
  const who = document.createElement('span');
  who.className = 'ai-msg-role';
  who.textContent = role === 'user' ? (state.sessionUser?.name || '我') : '提单助手';
  const bubble = document.createElement('div');
  bubble.className = 'ai-msg-bubble';

  if (role !== 'user' && typeof opts?.thinking === 'string' && opts.thinking.trim()) {
    const details = document.createElement('details');
    details.className = 'ticket-thinking';
    details.open = false;
    const sum = document.createElement('summary');
    sum.textContent = '提单助手思考过程';
    const body = document.createElement('div');
    body.className = 'ticket-thinking-body';
    body.textContent = opts.thinking.trim();
    details.append(sum, body);
    bubble.append(details);
  }

  const message = document.createElement('div');
  message.className = 'ai-msg-text';
  message.textContent = text || '';
  bubble.append(message);

  const attNodes = glTicketAttachmentNodes(opts?.attachments);
  if (attNodes) bubble.append(attNodes);

  const summaryNode = glTicketSummaryNode(opts);
  if (summaryNode) bubble.append(summaryNode);

  main.append(who, bubble);
  row.append(avatar, main);
  box.append(row);
  box.scrollTop = box.scrollHeight;
  return row;
}

function glTicketShowQuestions(row, questions, draft, request) {
  const inputs = new Map(glTicketFields().map(input => [input.dataset.gleditName, input]));
  const target = row.querySelector?.('.ai-msg-bubble') || row;
  for (const question of questions) {
    if (typeof question?.message !== 'string' || !question.message.trim()) continue;
    const field = draft.fields.get(question.field);
    if (field && field.revision > request.localRevision) continue;
    const block = document.createElement('div');
    block.className = 'ticket-question';
    const prompt = document.createElement('div');
    prompt.textContent = question.message;
    block.append(prompt);
    const input = inputs.get(question.field);
    if (input instanceof HTMLSelectElement) {
      for (const option of input.options) {
        if (!option.value) continue;
        const value = option.value;
        const button = glTicketButton(option.textContent, () => {
          if (!glTicketInScope(draft) || draft.request || draft.restorePending || glEditState.saving) return;
          input.value = value;
          glConfirmTicketField(input, true);
          void glAssistEdit({message: question.field + '：' + value});
        });
        button.dataset.ticketCandidate = '';
        block.append(button);
      }
    }
    target.append(block);
  }
  row.parentElement.scrollTop = row.parentElement.scrollHeight;
}

async function glTicketTransport(request, draft) {
  if (!draft.userId) throw new Error('请登录工作台后重试。');
  const url = '/api/lists/' + encodeURIComponent(draft.listId);
  const options = {projectId: draft.projectId, method: 'POST', timeout: 175000};
  if (!draft.legacy) {
    const payload = request.serverPayload || ticketAssistant.payload(draft, request.message, request.values, request.manualFields, request.clientTurnID);
    request.serverPayload = payload;
    const {status, json} = await apiFetch(glTicketEndpoint(draft), {
      ...options, body: ticketAssistant.body(payload, request.attachments),
    });
    // Only the baseline router's exact unknown-action error permits the existing
    // viewer-scoped path. Missing drafts, inaccessible lists and auth errors do not.
    if (draft.id || status !== 404 || json.code !== 404 || json.msg !== 'Not found') {
      if (status === 409 && json.code === 409) return {response: json.data, conflict: true};
      if (json.code !== 0) {
        if (glTicketInScope(draft) && draft.request === request) {
          if ([401, 403, 404].includes(status)) glRenderTicketResult({}, []);
          handleNeedAuth(status, json, 'AI 智能填单');
        }
        throw Object.assign(new Error(json.msg || 'AI 整理失败'), {status});
      }
      return {response: json.data};
    }
    if (!glTicketInScope(draft) || draft.request !== request) return {};
    draft.legacy = true;
  }
  const {status, json} = await apiFetch(url + '/ai-assist', {
    ...options, body: glAttachmentBody({text: request.message, history: draft.history}, request.attachments),
  });
  if (json.code !== 0) {
    if (glTicketInScope(draft)) handleNeedAuth(status, json, 'AI 智能填单');
    throw new Error(json.msg || 'AI 整理失败');
  }
  return {
    response: {reply: json.data?.reply, field_changes: json.data?.fields},
    historyContent: JSON.stringify({fields: json.data?.fields || {}, reply: json.data?.reply || ''}),
  };
}

function glTicketMoveAttachments(entries = glEditState.pendingFiles) {
  const moved = glEditState.pendingFiles.filter(entry => entries.includes(entry));
  if (!moved.length) return;
  const first = !glEditState.files.length;
  glEditState.pendingFiles = glEditState.pendingFiles.filter(entry => !moved.includes(entry));
  glEditState.files.push(...moved);
  glRenderPendingAttachments();
  glRenderAttachments(first);
}

function glTicketShowTurnError(draft, turn, message, checkServer) {
  draft.failedTurn = turn;
  turn.error?.remove();
  turn.error = document.createElement('div');
  turn.error.className = 'ticket-turn-error';
  turn.error.setAttribute('role', 'status');
  turn.error.textContent = message + ' 草稿已保留。';
  const label = checkServer ? '检查服务端草稿' : (turn.deliveryUnknown ? '仍要重试本轮' : '重试本轮');
  turn.retryButton = glTicketButton(label, () => {
    if (!glTicketInScope(draft) || draft.failedTurn !== turn) return;
    if (checkServer) void glRestoreTicket(draft, turn);
    else void glAssistEdit({retry: true});
  });
  turn.error.append(turn.retryButton);
  turn.row.append(turn.error);
  turn.row.parentElement.scrollTop = turn.row.parentElement.scrollHeight;
}

async function glAssistEdit({message = '', retry = false} = {}) {
  const draft = glEditState.draft;
  if (!glTicketInScope(draft) || draft.request || draft.restorePending || glEditState.saving) return;
  const composer = document.getElementById('glAssistText');
  const pending = [...glEditState.pendingFiles];
  const attachments = [...glEditState.files, ...pending].map(entry => entry.file);
  const text = message || composer.value.trim();
  const turn = retry ? draft.failedTurn : {message: text || (attachments.length ? '请识别已添加的附件' : '')};
  if (!turn?.message) {
    setStatusMessage('glAssistStatus', '填写事项描述或添加附件', true);
    return;
  }
  draft.failedTurn?.retryButton?.remove();
  draft.failedTurn = null;
  if (!retry) {
    const sentEntries = pending.length ? pending : (!draft.lastReply && glEditState.files.length ? [...glEditState.files] : []);
    turn.row = glTicketChat('user', text, {attachments: sentEntries});
    if (!message) composer.value = '';
  }
  turn.error?.remove();
  document.querySelectorAll('#glAssistChat [data-ticket-candidate]').forEach(button => { button.disabled = true; });
  const request = retry && turn.retryRequest
    ? turn.retryRequest
    : {...glTicketRequest(draft), message: turn.message, attachments, clientTurnID: ticketAssistant.newId()};
  turn.retryRequest = request;
  const attachmentRevision = draft.attachmentRevision;
  draft.request = request;
  glTicketControls(draft);
  glRenderTicketResult({}, []);
  setStatusMessage('glAssistStatus', '提单助手正在思考…');
  const thinkingRow = glTicketChat('assistant', '正在结合描述、附件与历史记录思考并整理表单…');
  try {
    let result;
    try {
      result = await glTicketTransport(request, draft);
    } catch (error) {
      turn.deliveryUnknown = !draft.legacy && (!error.status || error.status >= 500);
      throw error;
    }
    const {response, historyContent, conflict} = result;
    if (!glTicketInScope(draft) || draft.request !== request) return;
    if (thinkingRow.parentElement) thinkingRow.remove();
    turn.deliveryUnknown = !draft.legacy;
    if (!response || (!draft.legacy && (
        (response.client_turn_id && response.client_turn_id !== request.clientTurnID) ||
        !glTicketAcceptVersion(draft, response)
      ))) {
      throw new Error('回复版本无法确认。');
    }
    turn.deliveryUnknown = false;
    if (response.turn_status === 'pending') {
      turn.deliveryUnknown = true;
      glTicketShowTurnError(draft, turn, '服务端已经接收本轮但仍在处理，请检查服务端状态。', true);
      return;
    }
    if (conflict || response.turn_status === 'conflict') {
      turn.retryRequest = null;
      glTicketRenderSnapshot(draft, request, response);
      throw new Error('服务端草稿版本已更新，请核对草稿后重试本轮。');
    }
    for (const [name, revision] of request.manualFields) {
      if (draft.manualFields.get(name) === revision) draft.manualFields.delete(name);
    }
    const unavailable = Array.isArray(response.warnings) && response.warnings.find(
      warning => warning?.code === 'agent_timeout' || warning?.code === 'agent_unavailable',
    );
    if (unavailable || response.turn_status === 'retryable') {
      turn.retryRequest = null;
      glRenderTicketResult(response, []);
      throw new Error(unavailable?.message || 'AI 暂时不可用，使用新轮次编号重试。');
    }
    if (attachmentRevision !== draft.attachmentRevision) {
      setStatusMessage('glAssistStatus', '本轮发送后附件已变更，可按当前附件继续补充。');
      glTicketChat('assistant', '附件已变更，请检查当前草稿。');
    } else {
      const changes = response.field_changes;
      const updated = glTicketApplyChanges(draft, request, changes && typeof changes === 'object' ? changes : {});
      const reply = typeof response.reply === 'string' && response.reply.trim() ? response.reply : '已分析本轮补充。';
      const evidence = Array.isArray(response.evidence) ? response.evidence : [];
      const summaryResp = draft.manualFields.size ? {...response, ready_to_submit: null} : response;
      const row = glTicketChat('assistant', reply, {
        thinking: response.thinking,
        updated,
        response: summaryResp,
        evidence,
      });
      draft.lastReply = reply;
      glTicketShowQuestions(row, Array.isArray(response.questions) ? response.questions : [], draft, request);
      glRenderTicketResult(summaryResp, evidence);
      glTicketMoveAttachments(pending);
      setStatusMessage('glAssistStatus', updated.length ? '已更新 ' + updated.length + ' 个字段，请核对右侧草稿。' : '');
    }
    if (draft.legacy) {
      draft.history.push({role: 'user', content: turn.message}, {role: 'assistant', content: historyContent});
      draft.history = draft.history.slice(-18);
    }
  } catch (error) {
    if (thinkingRow.parentElement) thinkingRow.remove();
    if (!glTicketInScope(draft) || draft.request !== request) return;
    const checkServer = turn.deliveryUnknown && !!(draft.id || turn.retryRequest?.clientTurnID);
    const message = (error.message || '发送失败') + (turn.deliveryUnknown
      ? ' 无法确认服务端是否已执行本轮，重发可能重复处理。' : '');
    glTicketShowTurnError(draft, turn, message, checkServer);
    setStatusMessage('glAssistStatus', '');
  } finally {
    if (thinkingRow.parentElement) thinkingRow.remove();
    if (glTicketInScope(draft) && draft.request === request) {
      draft.request = null;
      glTicketControls(draft);
    }
  }
}

async function glSaveEdit() {
  const {listId, recordId, saving, draft} = glEditState;
  if (!glTicketInScope(draft) || saving || draft.restorePending) return;
  const fields = Object.create(null);
  let hasChange = false;
  document.querySelectorAll('#glEditBody [data-gledit-name]').forEach(inp => {
    const name = inp.dataset.gleditName;
    const changed = inp.value !== glEditState.initial[name];
    if (changed) hasChange = true;
    if (recordId ? changed : inp.value !== '') fields[name] = inp.value;
  });
  if (!recordId) glTicketMoveAttachments();
  if ((!Object.keys(fields).length || (!recordId && !hasChange)) && !glEditState.files.length) {
    if (recordId) glCloseEdit();
    else showToast('请填写至少一个字段', 'info');
    return;
  }
  const btn = document.getElementById('glEditSave');
  const url = '/api/lists/' + encodeURIComponent(listId) + '/records';
  const payload = {fields};
  if (!recordId) {
    if (glEditState.files.length > 0) {
      payload.attachment_field = document.getElementById('glAttachmentField').value;
      if (!payload.attachment_field) {
        showToast('清单没有可写的附件字段，请先移除附件或添加附件字段', 'info');
        return;
      }
    }
    if (!glEditState.clientToken) glEditState.clientToken = ticketAssistant.newId();
    payload.client_token = glEditState.clientToken;
  }
  glEditState.saving = true;
  const layout = document.querySelector('#glEditDrawer .ai-form-layout');
  layout.inert = true;
  if (draft.request) {
    draft.request = null;
    setStatusMessage('glAssistStatus', '');
    document.getElementById('glAssistRun').disabled = false;
  }
  btn.disabled = true;
  btn.textContent = '保存中…';
  try {
    const {json, status} = await apiFetch(recordId ? url + '/' + encodeURIComponent(recordId) : url, {
      projectId: draft.projectId,
      method: 'POST', timeout: 175000, body: glAttachmentBody(payload, glEditState.files.map(entry => entry.file)),
    });
    if (!glTicketInScope(draft)) return;
    if (handleNeedAuth(status, json, '保存附件')) return;
    if (json.code !== 0) { showToast(json.msg || '保存失败', 'error'); return; }
    const updated = json.data?.record;
    if (gl.id === listId && gl.data && updated?.record_id && !recordId) gl.page = 1;
    syncAfterRecordSave(listId, updated);
    showToast(json.msg || '已保存并同步飞书', 'success');
    glEditState.saving = false;
    glCloseEdit({discard: true});
    renderTaskDetailSidebar();
  } catch (error) {
    if (glTicketInScope(draft)) showToast(error.message, 'error');
  } finally {
    glEditState.saving = false;
    layout.inert = false;
    btn.disabled = false;
    btn.textContent = '确认并保存到飞书';
    if (glEditState.draft === draft && !glTicketInScope(draft)) glCloseEdit({scopeChanged: true});
  }
}

// 该清单每条记录关联的会话（来自全量会话缓存）
function glConvMap(listId) {
  const m = new Map();
  (state.allConversations || []).forEach(c => convSourceItems(c).forEach(it => {
    if (it.list_id !== listId) return;
    if (!m.has(it.record_id)) m.set(it.record_id, []);
    m.get(it.record_id).push(c);
  }));
  return m;
}

function glSyncSelBar() {
  const bar = document.getElementById('glSelBar');
  if (!bar) return;
  // 常显「发起会话」：一条都没勾时点它要给出提示，而不是按钮凭空消失
  bar.hidden = false;
  const clear = document.getElementById('glSelClear');
  if (clear) clear.hidden = gl.sel.size === 0;
  const b = document.getElementById('glSelDispatch');
  if (b) b.textContent = `发起会话（${gl.sel.size}）`;
}

function glDispatchSelected() {
  const def = glDef(gl.id);
  if (!def || !gl.data) return;
  if (gl.sel.size === 0) { showToast('请先选择条目', 'info'); return; }
  const tf = glTitleField(def, gl.data.fields || []);
  const items = (gl.data.records || []).filter(r => gl.sel.has(r.record_id))
    .map(r => {
      const title = (tf && String(r.fields?.[tf] || '').trim()) || glRecordNo(def, r.record_id);
      const eff = effectivePromptTpl(def.id);
      const prompt = (eff.source === 'mine' && eff.tpl)
        ? renderPromptFromTemplate(eff.tpl, r, gl.data.fields || [], def.name)
        : '';
      return { list_id: def.id, record_id: r.record_id, title, prompt };
    });
  if (items.length === 1) { glDispatch(items[0].record_id); return; }
  if (items.length) {
    openDispatchModal({ listId: def.id, items });
  }
}

function glShowConvPop(anchor, recordId) {
  document.querySelector('.gl-conv-pop')?.remove();
  const convs = sortConvsDesc(glConvMap(gl.id).get(recordId) || []);
  if (!convs.length) return;
  const pop = document.createElement('div');
  pop.className = 'gl-conv-pop';
  pop.innerHTML = convs.map(c => `<button type="button" data-goto-conv="${escapeHTML(c.id)}" title="${escapeHTML(convTitleOf(c))}">${escapeHTML(convTitleOf(c))}</button>`).join('');
  document.body.appendChild(pop);
  const r = anchor.getBoundingClientRect();
  pop.style.top = `${Math.min(r.bottom + 4, window.innerHeight - pop.offsetHeight - 8)}px`;
  pop.style.left = `${Math.max(8, Math.min(r.left, window.innerWidth - pop.offsetWidth - 8))}px`;
  pop.addEventListener('click', async (e) => {
    const b = e.target.closest('[data-goto-conv]');
    if (!b) return;
    pop.remove();
    switchView('conversations');
    await selectConversation(b.dataset.gotoConv);
  });
  setTimeout(() => document.addEventListener('mousedown', function off(ev) {
    if (!pop.contains(ev.target)) { pop.remove(); document.removeEventListener('mousedown', off); }
  }), 0);
}

function renderPromptFromTemplate(tpl, rec, fields, defName) {
  if (tpl === undefined || tpl === null || tpl === '') tpl = '';
  if (!tpl) {
    const recId = rec?.record_id || '';
    const titleField = (fields || []).find(f => rec.fields?.[f.name]);
    const title = titleField ? rec.fields[titleField.name] : defName;
    return recId ? `请帮我处理「${title}」（${recId}）。` : `请帮我处理「${title}」。`;
  }
  let res = tpl.replace(/\{_清单名称\}/g, defName || '')
               .replace(/\{_当前用户\}/g, state.sessionUser?.name || state.user?.name || '');
  (fields || []).forEach(f => {
    const val = rec.fields?.[f.name] ?? '';
    const re = new RegExp('\\{' + f.name.replace(/[-\/\\^$*+?.()|[\]{}]/g, '\\$&') + '\\}', 'g');
    res = res.replace(re, val);
  });
  return res;
}

function glDispatch(recordId) {
  const def = glDef(gl.id);
  const rec = (gl.data?.records || []).find(r => r.record_id === recordId);
  if (!def || !rec) return;
  const tf = glTitleField(def, gl.data.fields || []);
  const title = (tf && String(rec.fields?.[tf] || '').trim()) || glRecordNo(def, rec.record_id);
  const eff = effectivePromptTpl(def.id);
  const prompt = (eff.source === 'mine' && eff.tpl)
    ? renderPromptFromTemplate(eff.tpl, rec, gl.data.fields || [], def.name)
    : '';
  openDispatchModal({
    listId: def.id,
    items: [{ list_id: def.id, record_id: rec.record_id, title, prompt }],
  });
}

// 标题字段为空时的兜底标题：「清单名 #序号」（序号与后端 AllListItems 一致，按缓存记录顺序）
function glRecordNo(def, recordId) {
  const idx = (gl.data?.records || []).findIndex(r => r.record_id === recordId);
  return `${def.name} #${idx + 1}`;
}

function bindGenericLists() {
  document.getElementById('glBtnSync')?.addEventListener('click', glSyncNow);
  document.getElementById('glBtnCreate')?.addEventListener('click', () => glOpenEdit());
  document.getElementById('btnCreateDevelopment')?.addEventListener('click', async () => {
    const dev = (state.lists || []).find(def => def.kind === 'development');
    if (!dev?.editable) return;
    try {
      const {json} = await apiFetch('/api/lists/' + encodeURIComponent(dev.id) + '/data');
      if (json.code !== 0) throw new Error(json.msg || '读取开发清单字段失败');
      if (state.currentView === listView(dev)) glOpenEdit('', dev, json.data);
    } catch (err) { showToast(err.message, 'error'); }
  });
  document.getElementById('glAssistRun')?.addEventListener('click', () => void glAssistEdit());
  const editBody = document.getElementById('glEditBody');
  for (const type of ['input', 'change']) {
    editBody?.addEventListener(type, event => glConfirmTicketField(event.target.closest('[data-gledit-name]')));
  }
  bindSendOnEnter(document.getElementById('glAssistText'), glAssistEdit);
  const inputFiles = document.getElementById('glAssistFiles');
  const drop = document.getElementById('glAssistBox');
  document.getElementById('glAssistBrowse')?.addEventListener('click', () => inputFiles.click());
  inputFiles?.addEventListener('change', () => {
    glAddAttachments(inputFiles.files);
    inputFiles.value = '';
  });
  document.getElementById('glEditDrawer')?.addEventListener('paste', event => {
    if (!glEditState.recordId && event.clipboardData?.files.length) {
      event.preventDefault();
      glAddAttachments(event.clipboardData.files);
    }
  });
  drop?.addEventListener('dragover', event => {
    if (glEditState.recordId) return;
    event.preventDefault();
    drop.classList.add('is-dragover');
  });
  drop?.addEventListener('dragleave', event => {
    if (!drop.contains(event.relatedTarget)) drop.classList.remove('is-dragover');
  });
  drop?.addEventListener('drop', event => {
    event.preventDefault();
    drop.classList.remove('is-dragover');
    glAddAttachments(event.dataTransfer.files);
  });
  document.getElementById('glAssistPendingPreviews')?.addEventListener('click', event => {
    const button = event.target.closest('[data-remove-pending-attachment]');
    if (!button || glEditState.saving) return;
    const [removed] = glEditState.pendingFiles.splice(Number(button.dataset.removePendingAttachment), 1);
    if (removed?.preview) URL.revokeObjectURL(removed.preview);
    glTicketAttachmentsChanged();
    glRenderPendingAttachments();
    if (!glEditState.pendingFiles.length && !glEditState.files.length) setStatusMessage('glAssistStatus', '', false);
  });
  document.getElementById('glAssistPreviews')?.addEventListener('click', event => {
    const button = event.target.closest('[data-remove-attachment]');
    if (!button || glEditState.saving) return;
    const [removed] = glEditState.files.splice(Number(button.dataset.removeAttachment), 1);
    if (removed?.preview) URL.revokeObjectURL(removed.preview);
    glTicketAttachmentsChanged();
    glRenderAttachments();
    if (!glEditState.pendingFiles.length && !glEditState.files.length) setStatusMessage('glAssistStatus', '', false);
  });
  document.getElementById('glAttachmentField')?.addEventListener('change', () => { glEditState.clientToken = ''; });
  const search = document.getElementById('glSearch');
  search?.addEventListener('input', () => { gl.search = search.value.trim().toLowerCase(); gl.page = 1; glRender(); });
  document.getElementById('glMine')?.addEventListener('change', (e) => { gl.mine = e.target.checked; gl.page = 1; glRender(); });
  document.getElementById('glBody')?.addEventListener('click', (e) => {
    const b = e.target.closest('[data-gl-tree]');
    if (!b) return;
    e.stopPropagation();
    gl.collapsed = gl.collapsed || new Set();
    const id = b.dataset.glTree;
    if (gl.collapsed.has(id)) gl.collapsed.delete(id); else gl.collapsed.add(id);
    glRender();
  });
  document.getElementById('glHead')?.addEventListener('click', (e) => {
    const th = e.target.closest('[data-gl-sort]');
    if (!th) return;
    const next = nextSortState(glLoadJSON(GL_SORT_KEY + gl.id, null), th.dataset.glSort);
    glSaveJSON(GL_SORT_KEY + gl.id, next);
    gl.page = 1;
    glRender();
  });
  document.getElementById('glBody')?.addEventListener('click', (e) => {
    const eb = e.target.closest('[data-gl-edit]');
    if (eb) { glOpenEdit(eb.dataset.glEdit); return; }
    const b = e.target.closest('[data-gl-dispatch]');
    if (b) glDispatch(b.dataset.glDispatch);
    const badge = e.target.closest('[data-gl-convs]');
    if (badge) glShowConvPop(badge, badge.dataset.glConvs);
  });
  document.getElementById('glEditClose')?.addEventListener('click', glCloseEdit);
  document.getElementById('glEditCancel')?.addEventListener('click', glCloseEdit);
  document.getElementById('glEditDiscard')?.addEventListener('click', () => glCloseEdit({discard: true}));
  document.getElementById('glEditMask')?.addEventListener('click', glCloseEdit);
  document.getElementById('glEditSave')?.addEventListener('click', glSaveEdit);
  document.getElementById('glBody')?.addEventListener('change', (e) => {
    const cb = e.target.closest('[data-gl-sel]');
    if (!cb) return;
    if (cb.checked) gl.sel.add(cb.dataset.glSel); else gl.sel.delete(cb.dataset.glSel);
    const all = document.getElementById('glSelAll');
    if (all) all.checked = gl.visibleIds.length > 0 && gl.visibleIds.every(id => gl.sel.has(id));
    glSyncSelBar();
  });
  document.getElementById('glHead')?.addEventListener('change', (e) => {
    if (e.target.id !== 'glSelAll') return;
    gl.visibleIds.forEach(id => { if (e.target.checked) gl.sel.add(id); else gl.sel.delete(id); });
    glRender();
  });
  document.getElementById('glSelDispatch')?.addEventListener('click', glDispatchSelected);
  document.getElementById('glSelClear')?.addEventListener('click', () => { gl.sel.clear(); glRender(); });
  const pick = document.getElementById('glColPick');
  const filterPop = document.getElementById('glFilterPop');
  document.getElementById('glStatusTabs')?.addEventListener('click', (e) => {
    const tab = e.target.closest('[data-gl-status-tab]');
    if (!tab) return;
    gl.statusTab = tab.dataset.glStatusTab || 'all';
    gl.page = 1;
    glRender();
  });
  document.getElementById('glBtnFilter')?.addEventListener('click', (e) => {
    e.stopPropagation();
    if (!filterPop) return;
    if (pick) pick.hidden = true;
    filterPop.hidden = !filterPop.hidden;
    if (!filterPop.hidden) glRenderFilterPop(gl.data);
  });
  filterPop?.addEventListener('click', (e) => {
    e.stopPropagation();
    const logicBtn = e.target.closest('[data-gl-filter-logic]');
    if (logicBtn) {
      gl.filterLogic = logicBtn.dataset.glFilterLogic === 'or' ? 'or' : 'and';
      gl.page = 1;
      glRender();
      return;
    }
    if (e.target.closest('[data-gl-filter-clear]')) {
      gl.filters = {};
      glResetFilterSearch();
      gl.page = 1;
      glRender();
      return;
    }
    const clearFieldBtn = e.target.closest('[data-gl-filter-clear-field]');
    if (clearFieldBtn) {
      delete gl.filters[clearFieldBtn.dataset.glFilterClearField];
      gl.page = 1;
      glRender();
      return;
    }
    if (e.target.closest('[data-gl-filter-close]')) {
      filterPop.hidden = true;
    }
  });
  filterPop?.addEventListener('change', (e) => {
    const cb = e.target.closest('[data-gl-filter-field]');
    if (!cb) return;
    const field = cb.dataset.glFilterField;
    const next = new Set(Array.isArray(gl.filters[field]) ? gl.filters[field] : []);
    if (cb.checked) next.add(cb.value);
    else next.delete(cb.value);
    if (next.size) gl.filters[field] = [...next];
    else delete gl.filters[field];
    gl.page = 1;
    glRender();
  });
  filterPop?.addEventListener('input', (e) => {
    if (e.target.id !== 'glFilterSearchInput') return;
    gl.filterSearch = e.target.value;
    glRenderFilterPop(gl.data);
  });
  document.getElementById('glActiveFilters')?.addEventListener('click', (e) => {
    const rm = e.target.closest('[data-gl-filter-rm-field]');
    if (rm) {
      const field = rm.dataset.glFilterRmField;
      const val = rm.dataset.glFilterRmVal;
      const next = (Array.isArray(gl.filters[field]) ? gl.filters[field] : []).filter(v => v !== val);
      if (next.length) gl.filters[field] = next;
      else delete gl.filters[field];
      gl.page = 1;
      glRender();
      return;
    }
    if (e.target.closest('[data-gl-filter-clear]')) {
      gl.filters = {};
      glResetFilterSearch();
      gl.page = 1;
      glRender();
    }
  });
  document.getElementById('glBtnCols')?.addEventListener('click', (e) => {
    e.stopPropagation();
    if (!pick) return;
    if (filterPop) filterPop.hidden = true;
    pick.hidden = !pick.hidden;
    if (!pick.hidden) glRenderColPick();
  });
  pick?.addEventListener('click', (e) => {
    e.stopPropagation();
    if (e.target.closest('[data-gl-col-reset]')) { localStorage.removeItem(GL_COLS_KEY + gl.id); glRenderColPick(); glRender(); }
  });
  pick?.addEventListener('change', () => {
    const names = Array.from(pick.querySelectorAll('[data-gl-col]:checked')).map(i => i.dataset.glCol);
    glSaveJSON(GL_COLS_KEY + gl.id, {fields: names});
    glRender();
  });
  document.addEventListener('click', () => {
    if (pick) pick.hidden = true;
    if (filterPop) filterPop.hidden = true;
  });

  // 菜单管理
  document.getElementById('glAdminAdd')?.addEventListener('click', () => glOpenForm(null));
  document.getElementById('glFPromptVars')?.addEventListener('click', (e) => {
    const btn = e.target.closest('[data-var]');
    if (!btn) return;
    const v = '{' + btn.dataset.var + '}';
    const ta = document.getElementById('glFPrompt');
    if (!ta) return;
    const start = ta.selectionStart || 0;
    const end = ta.selectionEnd || 0;
    ta.value = ta.value.substring(0, start) + v + ta.value.substring(end);
    ta.focus();
    ta.setSelectionRange(start + v.length, start + v.length);
  });
  document.getElementById('glFCancel')?.addEventListener('click', glCloseAdminForm);
  document.getElementById('glAdminForm')?.addEventListener('submit', (e) => { e.preventDefault(); glSaveForm(); });
  document.getElementById('glAdminTable')?.addEventListener('click', glAdminAction);

  document.getElementById('proxyCfgForm')?.addEventListener('submit', (e) => {
    e.preventDefault();
    proxyCfgSave();
  });
  document.getElementById('proxyTestBtn')?.addEventListener('click', proxyCfgTest);
  document.getElementById('aiProxySettings')?.addEventListener('click', () => {
    document.querySelector('.settings-tab-btn[data-settings-scope="system"][data-tab="proxy"]')?.click();
  });
  document.getElementById('proxyAuthClear')?.addEventListener('click', () => {
    const input = document.getElementById('proxyURL');
    input.value = input.value.replace(/^(https?:\/\/)[^/]*@/i, '$1');
    document.getElementById('proxyAuthClear').hidden = true;
  });

  // AI 能力
  document.getElementById('aiCfgForm')?.addEventListener('submit', (e) => { e.preventDefault(); aiCfgSave(); });
  document.getElementById('aiTestBtn')?.addEventListener('click', aiCfgTest);
  document.getElementById('aiKeyClear')?.addEventListener('click', () => {
    aiCfg.clearKey = true;
    const k = document.getElementById('aiApiKey');
    k.value = '';
    k.placeholder = '保存后将清除已配置的 Key';
    document.getElementById('aiKeyClear').hidden = true;
  });
}

// ================= AI 能力配置（管理员） =================
const aiCfg = { clearKey: false };

function aiCfgFill(d) {
  aiCfg.clearKey = false;
  document.getElementById('aiBaseUrl').value = d.base_url || '';
  document.getElementById('aiModel').value = d.model || '';
  document.getElementById('aiTemp').value = d.temperature ?? '';
  document.getElementById('aiTimeout').value = d.timeout_seconds || '';
  const k = document.getElementById('aiApiKey');
  k.value = '';
  k.placeholder = d.has_key ? `已配置 ${d.key_hint}，留空保持不变` : 'sk-…';
  document.getElementById('aiKeyClear').hidden = !d.has_key;
  const meta = document.getElementById('aiCfgMeta');
  const at = d.updated_at && !String(d.updated_at).startsWith('0001') ? new Date(d.updated_at).toLocaleString() : '';
  meta.textContent = at ? `最近保存：${at}${d.updated_by ? ' · ' + d.updated_by : ''}` : '尚未配置';
}

function aiCfgBody() {
  const tv = document.getElementById('aiTemp').value.trim();
  const to = document.getElementById('aiTimeout').value.trim();
  const key = document.getElementById('aiApiKey').value.trim();
  return {
    base_url: document.getElementById('aiBaseUrl').value.trim(),
    api_key: key || (aiCfg.clearKey ? '-' : ''),
    model: document.getElementById('aiModel').value.trim(),
    temperature: tv === '' ? null : Number(tv),
    timeout_seconds: to === '' ? 0 : parseInt(to, 10),
  };
}

async function aiCfgLoad() {
  try {
    const { json } = await apiFetch('/api/ai-config');
    if (json.code === 0) aiCfgFill(json.data || {});
    else showToast('读取 AI 配置失败: ' + (json.msg || ''), 'error');
  } catch (e) { showToast('网络异常: ' + e.message, 'error'); }
}

async function aiCfgSave() {
  const btn = document.getElementById('aiSaveBtn');
  btn.disabled = true;
  try {
    const { json } = await apiFetch('/api/ai-config', { method: 'PUT', body: JSON.stringify(aiCfgBody()) });
    if (json.code === 0) { aiCfgFill(json.data || {}); showToast('AI 能力配置已保存', 'success'); }
    else showToast('保存失败: ' + (json.msg || ''), 'error');
  } catch (e) { showToast('网络异常: ' + e.message, 'error'); } finally { btn.disabled = false; }
}

async function aiCfgTest() {
  const btn = document.getElementById('aiTestBtn');
  const box = document.getElementById('aiTestResult');
  btn.disabled = true;
  box.hidden = false;
  box.className = 'ai-test-result';
  box.textContent = '正在测试…';
  const body = aiCfgBody();
  if (body.api_key === '-') body.api_key = '';
  const tmo = (body.timeout_seconds || 60) * 1000 + 5000;
  try {
    const { json } = await apiFetch('/api/ai-config/test', { method: 'POST', body: JSON.stringify(body), timeout: tmo });
    const r = json.data || {};
    if (json.code !== 0) { box.className = 'ai-test-result fail'; box.textContent = '测试失败：' + (json.msg || ''); return; }
    box.className = 'ai-test-result ' + (r.ok ? 'ok' : 'fail');
    box.innerHTML = r.ok
      ? `<b>连接成功</b> · 耗时 ${r.elapsed_ms} ms<div class="ai-test-reply">模型回复：${escapeHTML(r.reply || '')}</div>`
      : `<b>连接失败</b> · 耗时 ${r.elapsed_ms} ms${r.http_status ? ' · HTTP ' + r.http_status : ''}<div class="ai-test-reply">${escapeHTML(r.error || '')}</div>`;
  } catch (e) {
    box.className = 'ai-test-result fail';
    box.textContent = '网络异常：' + e.message;
  } finally { btn.disabled = false; }
}

function proxyCfgStatus(d) {
  if (d.effective_mode === 'custom') return d.scope === 'global' ? '自定义代理（全局）' : '自定义代理（仅 AI）';
  if (d.effective_mode === 'env') return '容器环境代理' + (d.env_proxy_hint ? ' · ' + d.env_proxy_hint : '');
  return '直连';
}

function proxyCfgFill(d, fillForm = true) {
  const summary = '当前网络代理：' + proxyCfgStatus(d);
  document.getElementById('aiProxyStatus').textContent = summary;
  if (!fillForm) return;
  document.getElementById('proxyEnabled').checked = !!d.enabled;
  document.getElementById('proxyScope').value = d.scope || 'ai';
  document.getElementById('proxyURL').value = d.proxy_url || '';
  document.getElementById('proxyAuthClear').hidden = !d.has_auth;
  document.getElementById('proxyNoProxy').value = d.no_proxy || '';
  const updated = d.updated_at && !d.updated_at.startsWith('0001-')
    ? ' · 更新于 ' + new Date(d.updated_at).toLocaleString() + (d.updated_by ? ' · ' + d.updated_by : '') : '';
  document.getElementById('proxyCfgMeta').textContent = summary + updated;
}

function proxyCfgBody() {
  return {
    enabled: document.getElementById('proxyEnabled').checked,
    scope: document.getElementById('proxyScope').value,
    proxy_url: document.getElementById('proxyURL').value.trim(),
    no_proxy: document.getElementById('proxyNoProxy').value.trim(),
  };
}

async function proxyCfgLoad(fillForm) {
  try {
    const { json } = await apiFetch('/api/proxy-config');
    if (json.code !== 0) throw new Error(json.msg || '读取失败');
    proxyCfgFill(json.data, fillForm);
  } catch (e) {
    const id = fillForm ? 'proxyCfgMeta' : 'aiProxyStatus';
    document.getElementById(id).textContent = '读取网络代理状态失败';
  }
}

async function proxyCfgSave() {
  const btn = document.getElementById('proxySaveBtn');
  btn.disabled = true;
  try {
    const { json } = await apiFetch('/api/proxy-config', { method: 'PUT', body: JSON.stringify(proxyCfgBody()) });
    if (json.code !== 0) throw new Error(json.msg || '保存失败');
    proxyCfgFill(json.data);
    showToast('网络代理配置已保存', 'success');
  } catch (e) {
    showToast(e.message, 'error');
  } finally { btn.disabled = false; }
}

async function proxyCfgTest() {
  const btn = document.getElementById('proxyTestBtn');
  const box = document.getElementById('proxyTestResult');
  btn.disabled = true;
  box.hidden = false;
  box.className = 'ai-test-result';
  box.textContent = '正在测试…';
  const body = { config: proxyCfgBody(), target_url: document.getElementById('proxyTargetURL').value.trim() };
  try {
    const { json } = await apiFetch('/api/proxy-config/test', { method: 'POST', body: JSON.stringify(body), timeout: 20000 });
    if (json.code !== 0) throw new Error(json.msg || '测试失败');
    const r = json.data;
    box.className = 'ai-test-result ' + (r.ok ? 'ok' : 'fail');
    box.textContent = (r.ok ? '连接成功' : '连接失败') + ' · 耗时 ' + r.elapsed_ms + ' ms'
      + (r.http_status ? ' · HTTP ' + r.http_status : '') + (r.error ? ' · ' + r.error : '');
  } catch (e) {
    box.className = 'ai-test-result fail';
    box.textContent = '测试失败：' + e.message;
  } finally { btn.disabled = false; }
}

function glRenderAdmin() {
  const box = document.getElementById('glAdminTable');
  if (!box) return;
  const projectId = pmProject()?.id;
  const writing = PM.listsWriting.has(projectId);
  const ready = projectId && projectId === PM.listsProjectId && !PM.listsLoading && !PM.listsError;
  document.getElementById('glAdminAdd').disabled = !ready || writing;
  document.getElementById('glFSave').disabled = writing;
  if (!ready) {
    if (!projectId) box.textContent = '请选择要维护的项目';
    else if (PM.listsProjectId === projectId && PM.listsError) {
      box.innerHTML = `<p role="status">加载菜单失败：${escapeHTML(PM.listsError)}
        <button type="button" class="btn btn-secondary btn-sm" data-gl-act="retry"${writing ? ' disabled' : ''}>重试</button></p>`;
    } else box.innerHTML = '<p role="status">正在加载菜单…</p>';
    return;
  }
  const lists = glManageLists();
  box.innerHTML = `<table class="member-table gl-admin-table"><thead><tr><th>顺序</th><th>名称</th><th>数据表</th><th>标题字段</th><th>允许编辑</th><th>发起会话</th><th>操作</th></tr></thead><tbody>
    ${lists.map((l, i) => `<tr data-gl-id="${escapeHTML(l.id)}"><td>${i + 1}</td><td>${escapeHTML(l.name)}</td>
      <td><code>${escapeHTML(l.table_id)}</code>${l.view_id ? ` / <code>${escapeHTML(l.view_id)}</code>` : ''}</td>
      <td>${escapeHTML(l.title_field || '（默认）')}</td><td>${l.editable ? '是' : '否'}</td><td>${l.allow_dispatch ? '是' : '否'}</td>
      <td class="gl-admin-ops"><button type="button" class="btn btn-secondary btn-sm" data-gl-act="up"${writing || i === 0 ? ' disabled' : ''}>上移</button><button type="button" class="btn btn-secondary btn-sm" data-gl-act="down"${writing || i === lists.length - 1 ? ' disabled' : ''}>下移</button><button type="button" class="btn btn-secondary btn-sm" data-gl-act="edit"${writing ? ' disabled' : ''}>编辑</button>${l.kind === 'development' ? '' : `<button type="button" class="btn btn-secondary btn-sm" data-gl-act="del"${writing ? ' disabled' : ''}>删除</button>`}</td></tr>`).join('')}
  </tbody></table>`;
}

function summaryTargets(conv) {
  if (!conv) return [];
  return [
    ...convSourceItems(conv).map(it => ({ listId: it.list_id, recordId: it.record_id, label: srcItemText(it) })),
    ...boundTasksOfConv(conv).filter(task => task.bitable_record_id).map(task => ({
      listId: DEV_LIST_ID, recordId: task.bitable_record_id, label: '开发清单 · ' + (task.title || task.code),
    })),
  ];
}

function bindConversationSummary() {
  const dialog = document.getElementById('conversationSummaryDialog');
  const form = document.getElementById('conversationSummaryForm');
  const target = document.getElementById('conversationSummaryTarget');
  const fieldSelect = document.getElementById('conversationSummaryField');
  const text = document.getElementById('conversationSummaryText');
  const status = document.getElementById('conversationSummaryStatus');
  const countLabel = document.getElementById('conversationSummaryCount');
  const generate = document.getElementById('conversationSummaryGenerate');
  const apply = document.getElementById('conversationSummaryApply');
  let request = 0;
  let convId = '';
  let targets = [];
  let busy = '';

  function update() {
    const count = Array.from(text.value.trim()).length;
    generate.disabled = !!busy;
    document.getElementById('conversationSummaryRefine').disabled = !!busy;
    fieldSelect.disabled = busy === 'apply';
    apply.disabled = !!busy || count === 0 || count > 150;
    text.readOnly = !!busy;
    text.setAttribute('aria-busy', String(busy === 'generate'));
    countLabel.textContent = count + ' / 150 字';
    countLabel.hidden = busy === 'generate';
    countLabel.classList.toggle('is-invalid', count > 150);
    target.disabled = busy === 'apply';
    document.getElementById('conversationSummaryClose').disabled = busy === 'apply';
    text.setCustomValidity(count > 150 ? '总结正文最多 150 字' : '');
  }

  async function submit(action) {
    if (busy || !convId) return;
    const selected = targets[Number(target.value)];
    const requestId = ++request;
    if (!selected) return;
    const body = { action, target_list_id: selected.listId, record_id: selected.recordId };
    if (action === 'generate') {
      const instruction = document.getElementById('conversationSummaryInstructions').value.trim();
      body.instructions = instruction ? instruction + '\n当前待改稿：\n' + text.value : '';
      aiFormChat('conversationSummaryChat', 'user', instruction || '请根据当前会话生成总结');
    }
    if (action === 'apply') {
      body.summary = text.value.trim();
      const chosenField = fieldSelect ? fieldSelect.value : '';
      if (chosenField) body.summary_field = chosenField;
    }
    busy = action;
    setStatusMessage(status, action === 'generate' ? '正在读取话题消息并生成总结…' : '正在写入多维表格…', false);
    update();
    try {
      const url = '/api/conversations/' + encodeURIComponent(convId) + '/summary';
      const { ok, json } = await apiFetch(url, { method: 'POST', body: JSON.stringify(body), timeout: 175000 });
      if (request !== requestId || !dialog.open) return;
      if (!ok || json.code !== 0) throw new Error(json.msg || '会话总结处理失败');
      if (action === 'generate') {
        text.value = json.data.summary;
        aiFormChat('conversationSummaryChat', 'assistant', text.value);
        document.getElementById('conversationSummaryInstructions').value = '';
        setStatusMessage(status, '', false);
      } else {
        dialog.close();
        showToast('会话总结已写入多维表格', 'success');
        if (selected.listId === DEV_LIST_ID) void loadTasks();
        else if (gl.id === selected.listId) void glFetch();
      }
    } catch (error) {
      if (request === requestId && dialog.open) setStatusMessage(status, error.message, true);
    } finally {
      if (request === requestId) {
        busy = '';
        update();
      }
    }
  }

  document.getElementById('btnConversationSummary').addEventListener('click', (e) => {
    const btn = e.currentTarget;
    const conv = currentConv();
    targets = summaryTargets(conv);
    if (!targets.length || btn.getAttribute('aria-disabled') === 'true') {
      e.preventDefault();
      return;
    }
    convId = conv.id;
    busy = '';
    setStatusMessage(status, '', false);
    text.value = '';
    document.getElementById('conversationSummaryInstructions').value = '';
    document.getElementById('conversationSummaryChat').replaceChildren();
    target.replaceChildren(...targets.map((item, i) => new Option(item.label, String(i))));
    async function updateFieldOptions() {
      if (!fieldSelect) return;
      const curTarget = targets[Number(target.value)];
      if (!curTarget) return;
      fieldSelect.innerHTML = '<option value="">默认（自动追加到说明/描述/备注）</option>';
      try {
        const { json } = await apiFetch('/api/lists/' + encodeURIComponent(curTarget.listId) + '/data');
        if (!dialog.open || curTarget !== targets[Number(target.value)]) return;
        const fieldList = (json.data?.fields || []).filter(f => !f.read_only && (Number(f.type) === 1 || f.ui_type === 'Text')).map(f => f.name);
        fieldList.forEach(name => {
          if (name) fieldSelect.appendChild(new Option(name, name));
        });
      } catch (e) {}
    }
    target.onchange = updateFieldOptions;
    void updateFieldOptions();
    dialog.showModal();
    void submit('generate');
  });
  generate.addEventListener('click', () => void submit('generate'));
  document.getElementById('conversationSummaryRefine').addEventListener('click', () => void submit('generate'));
  text.addEventListener('input', update);
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    void submit('apply');
  });
  document.getElementById('conversationSummaryClose').addEventListener('click', () => {
    if (busy !== 'apply') dialog.close();
  });
  dialog.addEventListener('cancel', (e) => {
    if (busy === 'apply') e.preventDefault();
  });
}

function glCloseAdminForm() {
  ++gl.editSeq;
  gl.editId = null;
  gl.editProjectId = null;
  gl.editSourceURL = '';
  const form = document.getElementById('glAdminForm');
  form.hidden = true;
  form.reset();
}

async function glOpenForm(id) {
  const projectId = pmProject()?.id;
  if (!pmListsActive(projectId) || PM.listsProjectId !== projectId || PM.listsLoading || PM.listsError || PM.listsWriting.has(projectId)) return;
  const def = id ? glAdminDef(id) : null;
  if (id && !def) return;
  glCloseAdminForm();
  gl.editId = id;
  gl.editProjectId = projectId;
  gl.editSourceURL = def?.source_url || '';
  const seq = gl.editSeq;
  const form = document.getElementById('glAdminForm');
  const isDev = def?.kind === 'development';
  document.getElementById('glFormTitle').textContent = def ? `编辑清单「${def.name}」` : '新增清单';
  document.getElementById('glFName').value = def?.name || '';
  // 开发清单：名称固定；数据表、标题字段、负责人字段写回项目的开发数据源配置；总结回写/编辑/发起会话不在此维护
  document.getElementById('glFName').disabled = isDev;
  ['glFSummaryRow', 'glFEditableRow', 'glFDispatchRow'].forEach(rowId => { document.getElementById(rowId).hidden = isDev; });
  document.getElementById('glFUrl').value = def?.source_url || '';
  document.getElementById('glFUrlHint').textContent = def ? '（不改则保持当前数据表）' : '';
  document.getElementById('glFEditable').checked = !!def?.editable;
  document.getElementById('glFDispatch').checked = def ? !!def.allow_dispatch : true;
  const sel = document.getElementById('glFTitle');
  let fields = [];
  if (def) {
    try {
      const { json } = await apiFetch(`/api/lists/${encodeURIComponent(id)}/data`, { projectId, timeout: 45000 });
      fields = json.data?.fields || [];
    } catch (e) { /* 无字段时只有默认 */ }
  }
  if (gl.editSeq !== seq || gl.editProjectId !== projectId || !pmListsActive(projectId)) return;
  const names = fields.map(f => f.name);
  const summary = document.getElementById('glFSummary');
  const summaryField = def?.summary_field || '';
  const summaryNames = fields.filter(f => !f.read_only && (f.type === 1 || (!f.type && f.ui_type === 'Text'))).map(f => f.name);
  if (summaryField && !summaryNames.includes(summaryField)) summaryNames.unshift(summaryField);
  summary.replaceChildren(new Option('自动追加到说明、描述或备注', ''), ...summaryNames.map(name => new Option(name, name)));
  summary.value = summaryField;
  const cur = def?.title_field || '';
  if (cur && !names.includes(cur)) names.unshift(cur);
  sel.innerHTML = (isDev ? '' : `<option value="">（默认：第一个文本字段）</option>`) + names.map(n => `<option value="${escapeHTML(n)}"${n === cur ? ' selected' : ''}>${escapeHTML(n)}</option>`).join('');
  {
    const asel = document.getElementById('glFAssignee');
    const acur = def?.assignee_field || '';
    const anames = acur && !names.includes(acur) ? [acur, ...names] : names;
    asel.innerHTML = '<option value="">（不设置：不提供「和我相关」）</option>' + anames.map(n => `<option value="${escapeHTML(n)}"${n === acur ? ' selected' : ''}>${escapeHTML(n)}</option>`).join('');
    asel.value = acur;
    const psel = document.getElementById('glFParent');
    const pcur = def?.parent_field || '';
    const pnames = fields.filter(f => f.type === 18 || f.type === 21).map(f => f.name);
    if (pcur && !pnames.includes(pcur)) pnames.unshift(pcur);
    psel.innerHTML = '<option value="">（不设置：平铺显示）</option>' + pnames.map(n => `<option value="${escapeHTML(n)}">${escapeHTML(n)}</option>`).join('');
    psel.value = pcur;
    psel.title = pnames.length ? '' : '数据表中没有关联字段';
  }
  sel.title = names.length ? '' : '同步成功后可选择字段';
  const promptInput = document.getElementById('glFPrompt');
  if (promptInput) promptInput.value = def?.prompt_template || '';
  const varsBox = document.getElementById('glFPromptVars');
  if (varsBox) {
    varsBox.innerHTML = names.length
      ? names.map(n => `<button type="button" class="btn-var-pill" data-var="${escapeHTML(n)}" title="插入变量 {${escapeHTML(n)}}">+{${escapeHTML(n)}}</button>`).join('')
      : '<span class="label-sub">同步后自动解析字段变量</span>';
  }
  form.hidden = false;
  document.getElementById('glFName').focus();
}

async function glSaveForm() {
  const { editId: id, editProjectId: projectId, editSeq: seq } = gl;
  if (!pmListsActive(projectId) || PM.listsWriting.has(projectId) || document.getElementById('glAdminForm').hidden) return;
  const body = {
    name: document.getElementById('glFName').value.trim(),
    url: document.getElementById('glFUrl').value.trim(),
    title_field: document.getElementById('glFTitle').value,
    prompt_template: document.getElementById('glFPrompt') ? document.getElementById('glFPrompt').value.trim() : '',
    editable: document.getElementById('glFEditable').checked,
    allow_dispatch: document.getElementById('glFDispatch').checked,
  };
  body.assignee_field = document.getElementById('glFAssignee').value;
  body.parent_field = document.getElementById('glFParent').value;
  if (!body.name) { showToast('请填写名称', 'info'); return; }
  if (!id && !body.url) { showToast('请粘贴多维表格链接', 'info'); return; }
  if (id && body.url === gl.editSourceURL) body.url = ''; // 链接未改：不重新解析
  if (!body.url) body.summary_field = document.getElementById('glFSummary').value;
  await glWriteAdmin(projectId, id ? `/api/lists/${encodeURIComponent(id)}` : '/api/lists', {
    method: id ? 'PUT' : 'POST', body: JSON.stringify(body), timeout: 30000,
  }, '保存清单', () => {
    if (gl.editSeq === seq) glCloseAdminForm();
    showToast('已保存，正在后台同步', 'success');
  });
}

async function glWriteAdmin(projectId, url, options, label, onSuccess) {
  PM.listsWriting.add(projectId);
  glRenderAdmin();
  try {
    const { status, json } = await apiFetch(url, { ...options, projectId });
    if (json.code !== 0) {
      if (!handleNeedAuth(status, json, label)) showToast(label + '失败：' + (json.msg || ''), 'error');
      return;
    }
    onSuccess?.();
    const refresh = [loadManageLists(projectId)];
    if (projectId === (state.currentProject?.id || 'default')) refresh.push(loadLists({ syncAdmin: false }));
    await Promise.all(refresh);
  } catch (e) {
    showToast(label + '失败：' + e.message, 'error');
  } finally {
    PM.listsWriting.delete(projectId);
    if (pmListsActive(projectId)) glRenderAdmin();
  }
}

async function glAdminAction(e) {
  const b = e.target.closest('[data-gl-act]');
  const projectId = pmProject()?.id;
  if (!b || b.disabled || !pmListsActive(projectId) || PM.listsWriting.has(projectId)) return;
  const act = b.dataset.glAct;
  if (act === 'retry') { await loadManageLists(projectId); return; }
  const id = b.closest('[data-gl-id]')?.dataset.glId;
  const def = glAdminDef(id);
  if (!def || PM.listsLoading || PM.listsError) return;
  if (act === 'edit') { await glOpenForm(id); return; }
  if (act === 'del') {
    if (!confirm(`删除清单「${def.name}」？本地缓存一并清除（不影响飞书多维表格）。`)) return;
    if (gl.editProjectId === projectId && gl.editId === id) glCloseAdminForm();
    await glWriteAdmin(projectId, `/api/lists/${encodeURIComponent(id)}`, { method: 'DELETE' }, '删除清单', () => {
      if (projectId === (state.currentProject?.id || 'default') && state.currentView === 'list:' + id) switchView('tasks');
    });
    return;
  }
  if (act !== 'up' && act !== 'down') return;
  const ids = glManageLists().map(l => l.id);
  const i = ids.indexOf(id);
  const j = act === 'up' ? i - 1 : i + 1;
  if (j < 0 || j >= ids.length) return;
  [ids[i], ids[j]] = [ids[j], ids[i]];
  await glWriteAdmin(projectId, '/api/lists-reorder', { method: 'POST', body: JSON.stringify({ ids }) }, '调整顺序');
}

// ================= 项目管理（租户与默认工作区） =================
const PROJ_STORAGE_KEY = "ibpc_selected_project_id";

async function loadProjects() {
  try {
    const { json } = await apiFetch("/api/projects");
    state.projects = (json.code === 0 && Array.isArray(json.data)) ? json.data : [];
  } catch (e) {
    state.projects = [];
  }
  const prevProjectId = state.currentProject?.id || '';
  const savedId = localStorage.getItem(PROJ_STORAGE_KEY) || '';
  state.currentProject = state.projects.find(p => p.id === savedId) || state.projects[0] || null;
  if ((state.currentProject?.id || '') !== prevProjectId) {
    clearConvSearch({ render: false });
    wsResetProject();
  }
  if (WS.tab === 'workspace') renderWorkspace();
  void loadCommChats();
  memoryWorkspace?.scopeChanged();
  if (glEditState.draft && !glTicketInScope(glEditState.draft)) glCloseEdit({scopeChanged: true});
  applySessionChrome();
  renderProjectSelector();
  if (state.currentView === 'project-settings') renderProjectMgmt();
}

function renderProjectSelector() {
  const sel = document.getElementById("sbProjectSelect");
  if (!sel) return;
  const label = document.getElementById("sbProjectLabel");
  const row = sel.closest(".brand-project-row");
  if (!state.projects.length) {
    sel.innerHTML = '<option value="">暂无可用项目</option>';
    sel.title = '暂无可用项目';
    sel.setAttribute("aria-label", "暂无可用项目");
    if (label) label.textContent = '暂无可用项目';
    if (row) { row.classList.add("is-empty"); row.title = '暂无可用项目'; }
    const sub = document.getElementById("sbProjectSub");
    if (sub) sub.textContent = "请联系管理员将您加入项目";
    return;
  }
  if (row) row.classList.remove("is-empty");
  sel.innerHTML = state.projects.map(p => `<option value="${escapeHTML(p.id)}"${p.id === state.currentProject?.id ? " selected" : ""}>${escapeHTML(String(p.name || "").trim() || "未命名项目")}</option>`).join("");
  const currentName = String(state.currentProject?.name || "").trim() || "未命名项目";
  if (label) label.textContent = currentName;
  sel.title = currentName;
  if (row) row.title = currentName;
  sel.setAttribute("aria-label", "当前项目：" + currentName);
  const sub = document.getElementById("sbProjectSub");
  if (sub && state.currentProject) {
    sub.textContent = "开发工作台";
  }
}

// 项目管理：左侧项目列表（系统管理员看全部，项目管理员看自己管理的），右侧按页签维护所选项目。
// 编辑中的项目 = PM.selectedId；新建时 PM.creating=true，只开放「基本信息」页签。
const PM = { backgroundPending: [], backgroundRemovals: new Set(), savingBasic: false, selectedId: '', creating: false, tab: 'basic', users: null, chats: null, chatsLoading: false, chatsError: '',
  listsProjectId: '', lists: [], listsLoading: false, listsError: '', listsReqSeq: 0, listsWriting: new Set(),
};

function pmProjects() { return (state.projects || []).filter(p => p.can_manage); }
function pmProject() { return PM.creating ? null : pmProjects().find(p => p.id === PM.selectedId) || null; }
function pmIsSystemAdmin() { return state.sessionUser?.role === 'admin'; }

function renderProjectMgmt() {
  const list = document.getElementById('projMgmtList');
  if (!list) return;
  const projects = pmProjects();
  if (!PM.creating && !projects.some(p => p.id === PM.selectedId)) {
    PM.selectedId = (projects.find(p => p.id === state.currentProject?.id) || projects[0])?.id || '';
  }
  list.innerHTML = projects.map(p => `
    <button type="button" class="proj-mgmt-item${!PM.creating && p.id === PM.selectedId ? ' active' : ''}" data-pm-id="${escapeHTML(p.id)}" role="option" aria-selected="${!PM.creating && p.id === PM.selectedId}">
      <span class="proj-mgmt-item-name">${escapeHTML(p.name)}</span>
      ${p.id === state.currentProject?.id ? '<span class="proj-mgmt-item-tag">当前</span>' : ''}
    </button>`).join('') + (PM.creating ? '<div class="proj-mgmt-item active is-new">新建项目</div>' : '');
  const p = pmProject();
  document.getElementById('projMgmtTitle').textContent = PM.creating ? '新建项目' : (p?.name || '暂无可管理的项目');
  document.getElementById('projMgmtSub').textContent = PM.creating ? '填写名称并选择协同群，保存后再维护成员、菜单等' : (p?.description || '');
  document.querySelectorAll('#projMgmtTabs .proj-tab-btn').forEach(b => {
    b.disabled = PM.creating && b.dataset.ptab !== 'basic';
  });
  if (PM.creating) PM.tab = 'basic';
  pmShowTab(PM.tab);
}

function pmShowTab(tab) {
  if (tab !== 'lists' && gl.editProjectId) glCloseAdminForm();
  PM.tab = tab;
  document.querySelectorAll('#projMgmtTabs .proj-tab-btn').forEach(b => b.classList.toggle('active', b.dataset.ptab === tab));
  document.querySelectorAll('#projMgmt .ppane').forEach(el => el.classList.toggle('active', el.dataset.ptab === tab));
  if (tab === 'basic') pmRenderBasic();
  if (tab === 'members') void pmRenderMembers();
  if (tab === 'lists') pmRenderLists();
  if (tab === 'links') pmRenderLinks();
  if (tab === 'env') pmRenderEnv();
  persistUIState();
}

function pmResetCommChats(project) {
  PM.commChats = (project?.comm_chats || []).slice();
  const search = document.getElementById('projCommSearch');
  search.value = '';
  search.dataset.selectedId = '';
  setProjectLookupOpen(search, false);
  document.getElementById('projCommID').value = '';
  document.getElementById('projCommName').value = '';
  pmRenderCommTags();
}

function pmRenderCommTags() {
  document.getElementById('projCommChats').innerHTML = PM.commChats.map(chat =>
    `<span class="attach-chip"><span class="nm" title="${escapeHTML(chat.chat_id)}">${escapeHTML(chat.name || chat.chat_id)}</span>
      <button class="x" type="button" data-pm-comm-remove="${escapeHTML(chat.chat_id)}" aria-label="移除 ${escapeHTML(chat.name || chat.chat_id)}">×</button></span>`).join('');
}

function pmAddCommChat(chatID, name) {
  const chatId = chatID.trim();
  if (!/^oc_[A-Za-z0-9_-]+$/.test(chatId)) {
    showToast('请输入以 oc_ 开头的飞书群 ID', 'info');
    return false;
  }
  if (!PM.commChats.some(chat => chat.chat_id === chatId)) {
    PM.commChats.push({ chat_id: chatId, name: name.trim() });
    pmRenderCommTags();
  }
  return true;
}

function pmRenderCommOptions() {
  const input = document.getElementById('projCommSearch');
  const choices = (PM.botChats || []).filter(chat => !PM.commChats.some(c => c.chat_id === chat.chat_id))
    .map(chat => ({ id: chat.chat_id, label: chat.name || chat.chat_id }));
  const empty = PM.botChatsLoading ? '正在加载机器人所在群…'
    : PM.botChats ? '没有匹配的候选群，可手动输入群 ID' : '群列表暂不可用，可手动输入群 ID';
  renderProjectLookup(input, choices, empty);
}

async function pmLoadBotChats() {
  if (PM.botChatsLoading || PM.botChats) return;
  PM.botChatsLoading = true;
  pmRenderCommOptions();
  try {
    const { json } = await apiFetch('/api/feishu/bot-chats');
    PM.botChats = json.code === 0 ? json.data || [] : null;
  } catch (err) {
    PM.botChats = null;
  } finally {
    PM.botChatsLoading = false;
    pmRenderCommOptions();
  }
}

function bindPMCommChats() {
  const search = document.getElementById('projCommSearch');
  bindProjectLookup(search, pmRenderCommOptions, pmLoadBotChats, chatId => {
    const chat = PM.botChats?.find(item => item.chat_id === chatId);
    if (chat) pmAddCommChat(chatId, chat.name || '');
    search.value = '';
    search.dataset.selectedId = '';
  });
  const id = document.getElementById('projCommID');
  const name = document.getElementById('projCommName');
  document.getElementById('projCommAdd').addEventListener('click', () => {
    if (pmAddCommChat(id.value, name.value)) id.value = name.value = '';
  });
  document.getElementById('projCommChats').addEventListener('click', event => {
    const remove = event.target.closest('[data-pm-comm-remove]');
    if (!remove) return;
    PM.commChats = PM.commChats.filter(chat => chat.chat_id !== remove.dataset.pmCommRemove);
    pmRenderCommTags();
  });
}

function pmRenderBasic() {
  const p = pmProject();
  pmResetCommChats(p);
  document.getElementById('projFName').value = PM.creating ? '' : (p?.name || '');
  document.getElementById('projFDesc').value = PM.creating ? '' : (p?.description || '');
  PM.backgroundPending = [];
  PM.backgroundRemovals.clear();
  document.getElementById('projBackgroundUpload').value = '';
  pmRenderBackgroundFiles();
  const cacheRow = document.getElementById('projDriveCacheRow');
  const cacheLink = document.getElementById('projDriveCacheLink');
  const cacheURL = (!PM.creating && p?.drive_cache_folder_url && isSafeUrl(p.drive_cache_folder_url)) ? p.drive_cache_folder_url : '';
  if (cacheRow && cacheLink) {
    cacheRow.hidden = !cacheURL;
    cacheLink.href = cacheURL || '#';
  }
  document.getElementById('projFCancel').hidden = !PM.creating;
  const picker = document.getElementById('projGroupPicker');
  const groupInput = document.getElementById('projGroupSearch');
  groupInput.value = '';
  groupInput.dataset.selectedId = '';
  setProjectLookupOpen(groupInput, false);
  const fixed = document.getElementById('projFGroupFixed');
  const hint = document.getElementById('projFGroupHint');
  const bound = !PM.creating && p?.group_chat_id;
  const canBind = PM.creating || (!bound && pmIsSystemAdmin());
  picker.hidden = !canBind;
  fixed.hidden = canBind;
  if (!canBind) {
    fixed.textContent = bound ? (p.group_name || p.group_chat_id) : '未关联（由系统管理员关联）';
    hint.textContent = bound ? '已关联，不可修改' : '';
    return;
  }
  hint.textContent = '关联后不可修改；一个群只能关联一个项目';
  void pmLoadChats();
}

function projectLookupBox(input) {
  return document.getElementById(input.getAttribute('aria-controls'));
}

function setProjectLookupOpen(input, open) {
  projectLookupBox(input).hidden = !open;
  input.setAttribute('aria-expanded', String(open));
}

function renderProjectLookup(input, options, emptyText) {
  if (input.getAttribute('aria-expanded') !== 'true') return;
  const query = input.value.trim().toLocaleLowerCase();
  const matches = options.filter(o => !query || o.label.toLocaleLowerCase().includes(query) || o.id.toLocaleLowerCase().includes(query));
  projectLookupBox(input).innerHTML = matches.length
    ? matches.map(o => `<button type="button" data-lookup-id="${escapeHTML(o.id)}" data-lookup-label="${escapeHTML(o.label)}"${o.disabled ? ' disabled' : ''}>${escapeHTML(o.label)}</button>`).join('')
    : `<div class="ws-hint" role="status">${escapeHTML(emptyText)}</div>`;
}

function bindProjectLookup(input, render, onFocus, onSelect) {
  const wrap = input.closest('.pm-lookup');
  const box = projectLookupBox(input);
  const filter = () => {
    setProjectLookupOpen(input, true);
    render();
  };
  input.addEventListener('focus', () => {
    if (!input.dataset.selectedId) filter();
    onFocus?.();
  });
  input.addEventListener('input', () => {
    input.dataset.selectedId = '';
    filter();
  });
  box.addEventListener('click', event => {
    const choice = event.target.closest('[data-lookup-id]');
    if (!choice || choice.disabled) return;
    input.value = choice.dataset.lookupLabel;
    input.dataset.selectedId = choice.dataset.lookupId;
    setProjectLookupOpen(input, false);
    input.focus();
    onSelect?.(input.dataset.selectedId);
  });
  wrap.addEventListener('focusout', event => {
    if (!wrap.contains(event.relatedTarget)) setProjectLookupOpen(input, false);
  });
  wrap.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !box.hidden) {
      input.focus();
      setProjectLookupOpen(input, false);
      event.preventDefault();
      return;
    }
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
    if (box.hidden) filter();
    const buttons = [...box.querySelectorAll('button:not(:disabled)')];
    if (!buttons.length) return;
    const index = buttons.indexOf(document.activeElement);
    const next = event.key === 'ArrowDown' ? (index + 1) % buttons.length
      : index <= 0 ? buttons.length - 1 : index - 1;
    buttons[next].focus();
    event.preventDefault();
  });
}

function pmRenderChatOptions() {
  const input = document.getElementById('projGroupSearch');
  const choices = (PM.chats || []).map(c => ({
    id: c.chat_id,
    label: (c.name || c.chat_id) + (c.used_by ? `（已关联「${c.used_by}」）` : ''),
    disabled: !!c.used_by,
  }));
  const message = PM.chatsLoading ? '正在读取飞书群…' : PM.chatsError || '未找到匹配的飞书群';
  renderProjectLookup(input, choices, message);
}

async function pmLoadChats() {
  if (PM.chats || PM.chatsLoading) return;
  PM.chatsLoading = true;
  PM.chatsError = '';
  pmRenderChatOptions();
  try {
    const { json } = await apiFetch('/api/feishu/chats', { timeout: 30000 });
    if (json.code !== 0) throw new Error(json.msg || '读取失败');
    PM.chats = json.data || [];
  } catch (error) {
    PM.chatsError = '读取飞书群失败，请重新点击搜索框重试：' + error.message;
  } finally {
    PM.chatsLoading = false;
    pmRenderChatOptions();
  }
}

function pmRenderBackgroundFiles() {
  const current = pmProject()?.background_files || [];
  document.getElementById('projBackgroundFiles').innerHTML = current.map(file => {
    const removed = PM.backgroundRemovals.has(file.id);
    return `<li>
      <button type="button" class="cc-link" data-background-view="${escapeHTML(file.id)}"${removed ? ' disabled' : ''}>${escapeHTML(file.name)}</button>
      <button type="button" class="btn btn-secondary btn-sm" data-background-remove="${escapeHTML(file.id)}">${removed ? '撤销删除' : '删除'}</button>
    </li>`;
  }).join('') + PM.backgroundPending.map((file, index) => `<li>
    <span>${escapeHTML(file.name)}（待保存）</span>
    <button type="button" class="btn btn-secondary btn-sm" data-background-pending-remove="${index}">移除</button>
  </li>`).join('');
}

function pmAddBackgroundFiles(files) {
  const keep = (pmProject()?.background_files || []).filter(file => !PM.backgroundRemovals.has(file.id));
  const next = [...PM.backgroundPending, ...files];
  if (next.some(file => !file.size || !/\.(docx|pdf|md|markdown)$/i.test(file.name))) {
    showToast('请选择非空的 DOCX、PDF 或 Markdown 文件', 'info');
    return;
  }
  if (keep.length + next.length > 5 || [...keep, ...next].reduce((sum, file) => sum + file.size, 0) > 20 * 1024 * 1024) {
    showToast('项目背景最多 5 份文件，合计不超过 20 MB', 'info');
    return;
  }
  PM.backgroundPending = next;
  pmRenderBackgroundFiles();
}

function pmBackgroundAction(event) {
  const node = event.target.closest('button');
  if (!node || PM.savingBasic) return;
  if (node.dataset.backgroundRemove !== undefined) {
    const id = node.dataset.backgroundRemove;
    if (!PM.backgroundRemovals.delete(id)) PM.backgroundRemovals.add(id);
    pmRenderBackgroundFiles();
  }
  if (node.dataset.backgroundPendingRemove !== undefined) {
    PM.backgroundPending.splice(Number(node.dataset.backgroundPendingRemove), 1);
    pmRenderBackgroundFiles();
  }
  if (node.dataset.backgroundView !== undefined) {
    const project = pmProject();
    const item = project?.background_files?.find(file => file.id === node.dataset.backgroundView);
    if (!item) return;
    const url = `/api/project-background/${encodeURIComponent(item.id)}?project_id=${encodeURIComponent(project.id)}`;
    const file = {name: item.name, url};
    if (filePreviewKind(file) === 'image') {
      void openFilePreview(file, 'image');
    } else {
      window.open(typeof feishuOpenURL === 'function' ? feishuOpenURL(url) : url, '_blank', 'noopener,noreferrer');
    }
  }

}

// 保存项目：沿用当前字段，只覆盖 patch 里的内容（后端会按权限忽略不可改的部分）
async function pmSaveProject(patch, okText, files = []) {
  const creating = PM.creating;
  const p = pmProject();
  if (!creating && !p) return false;
  const body = creating ? { ...patch } : {
    id: p.id, name: p.name, description: p.description || '', icon: p.icon || '',
    repo_url: p.repo_url || '', server_host: p.server_host || '',
    member_ids: p.member_ids || [], admin_ids: p.admin_ids || [],
    group_chat_id: p.group_chat_id || '', group_name: p.group_name || '', ...patch,
  };
  try {
    let payload = JSON.stringify(body);
    if (files.length) {
      const form = new FormData();
      form.append('request', payload);
      files.forEach(file => form.append('attachments', file));
      payload = form;
    }
    const { json } = await apiFetch('/api/projects', { method: 'POST', body: payload, timeout: 100000 });
    if (json.code !== 0) { showToast('保存失败: ' + (json.msg || ''), 'error'); return false; }
    if (creating) {
      if (PM.creating) { PM.creating = false; PM.selectedId = json.data?.id || ''; }
      PM.chats = null;
    }
    PM.botChats = null;
    showToast(okText || '已保存', 'success');
    state.personOptionsCache = {};
    await loadProjects();
    return true;
  } catch (e) {
    showToast('网络异常: ' + e.message, 'error');
    return false;
  }
}

async function pmSubmitBasic(e) {
  e.preventDefault();
  if (PM.savingBasic) return;
  const name = document.getElementById('projFName').value.trim();
  if (!name) { showToast('项目名称不能为空', 'info'); return; }
  const patch = { name, description: document.getElementById('projFDesc').value.trim(), comm_chats: PM.commChats.slice() };
  const picker = document.getElementById('projGroupPicker');
  if (!picker.hidden) {
    const groupInput = document.getElementById('projGroupSearch');
    const chat = (PM.chats || []).find(c => c.chat_id === groupInput.dataset.selectedId && !c.used_by);
    if ((PM.creating || groupInput.value.trim()) && !chat) { showToast('请选择要关联的飞书协同群', 'info'); return; }
    if (chat) {
      if (!confirm(`关联飞书群「${chat.name}」？关联后不可修改。`)) return;
      patch.group_chat_id = chat.chat_id;
      patch.group_name = chat.name;
    }
  }
  if (PM.backgroundRemovals.size) patch.remove_background_ids = [...PM.backgroundRemovals];
  PM.savingBasic = true;
  const save = document.getElementById('projFSave');
  const upload = document.getElementById('projBackgroundUpload');
  save.disabled = upload.disabled = true;
  try {
    await pmSaveProject(patch, PM.creating ? '项目已创建' : '项目已保存', PM.backgroundPending);
  } finally {
    PM.savingBasic = false;
    save.disabled = upload.disabled = false;
  }
}

async function pmLoadUsers(force = false) {
  if (!force && PM.users) return PM.users;
  if (PM.usersPromise) return PM.usersPromise;
  PM.usersPromise = (async () => {
    try {
      const { json } = await apiFetch('/api/project-users');
      if (json.code !== 0) throw new Error(json.msg || '读取失败');
      PM.users = json.data || [];
    } catch (e) {
      if (!PM.users) PM.users = null;
    } finally {
      PM.usersPromise = null;
    }
    return PM.users;
  })();
  return PM.usersPromise;
}

function pmUserName(openId) {
  const u = (PM.users || []).find(x => x.open_id === openId);
  return u?.name || '';
}

function pmMemberOptions() {
  const p = pmProject();
  const ids = new Set([...(p?.admin_ids || []), ...(p?.member_ids || [])]);
  return (PM.users || []).filter(user => !ids.has(user.open_id)).map(user => ({
    id: user.open_id,
    label: user.name ? `${user.name}（${user.open_id}）` : user.open_id,
  }));
}

function pmRenderMemberOptions() {
  const input = document.getElementById('projMemberSearch');
  const message = !PM.users ? '工作台账号加载失败，请重新点击搜索框重试'
    : input.value.trim() ? '未找到该人员，请先让管理员添加人员' : '暂无可添加的工作台账号';
  renderProjectLookup(input, pmMemberOptions(), message);
}

async function pmRenderMembers() {
  const p = pmProject();
  const intro = document.getElementById('projMembersIntro');
  const form = document.getElementById('projMemberAddForm');
  const box = document.getElementById('projMemberTable');
  if (!p) { box.innerHTML = ''; return; }
  await pmLoadUsers(true);
  if (pmProject() !== p) return;
  const admin = pmIsSystemAdmin();
  intro.textContent = admin ? '只有工作台已开通的账号可以加入项目。项目管理员可维护本项目的成员、菜单与默认工作区。'
    : '只有工作台已开通的账号可以加入项目。设置项目管理员需系统管理员操作。';
  form.hidden = false;
  const roleSelect = document.getElementById('projMemberRole');
  roleSelect.querySelector('option[value="admin"]').disabled = !admin;
  if (!admin && roleSelect.value === 'admin') roleSelect.value = 'member';
  const admins = p.admin_ids || [];
  const ids = [...admins, ...(p.member_ids || []).filter(id => !admins.includes(id))];
  pmRenderMemberOptions();
  if (!ids.length) { box.innerHTML = '<div class="ws-hint">还没有成员</div>'; return; }
  box.innerHTML = `<table class="member-table"><thead><tr><th>姓名</th><th>Open ID</th><th>角色</th><th>操作</th></tr></thead><tbody>
    ${ids.map(id => {
      const isAdmin = admins.includes(id);
      const role = isAdmin ? 'admin' : p.member_roles?.[id] || 'member';
      const options = [...roleSelect.options].map(option =>
        `<option value="${escapeHTML(option.value)}"${option.value === role ? ' selected' : ''}${option.disabled ? ' disabled' : ''}>${escapeHTML(option.textContent)}</option>`).join('');
      return `<tr data-pm-member="${escapeHTML(id)}"><td>${escapeHTML(pmUserName(id) || '（未开通账号）')}</td><td><code>${escapeHTML(id)}</code></td>
        <td><select class="form-select" data-pm-role${!admin && isAdmin ? ' disabled' : ''}>${options}</select></td>
        <td><button type="button" class="btn btn-secondary btn-sm" data-pm-remove${!admin && isAdmin ? ' disabled title="项目管理员只能由系统管理员移除"' : ''}>移除</button></td></tr>`;
    }).join('')}
  </tbody></table>`;
}

function pmMemberLists(p, openId, role) {
  const members = [...(p.member_ids || [])];
  const admins = [...(p.admin_ids || [])];
  const memberRoles = { ...p.member_roles };
  const next = { member_ids: members, admin_ids: admins, member_roles: memberRoles };
  if (!pmIsSystemAdmin() && (role === 'admin' || admins.includes(openId))) return next;
  if (role === 'admin' || !role) next.member_ids = members.filter(id => id !== openId);
  if (role !== 'admin') next.admin_ids = admins.filter(id => id !== openId);
  if (role === 'admin' && !admins.includes(openId)) admins.push(openId);
  if (role && role !== 'admin' && !members.includes(openId)) members.push(openId);
  if (role) next.member_roles = { ...memberRoles, [openId]: role };
  else delete memberRoles[openId];
  return next;
}

async function pmAddMember(e) {
  e.preventDefault();
  const p = pmProject();
  if (!p) return;
  const input = document.getElementById('projMemberSearch');
  const raw = input.value.trim();
  const matches = (PM.users || []).filter(u => input.dataset.selectedId
    ? u.open_id === input.dataset.selectedId
    : u.open_id === raw || u.name === raw);
  const user = matches.length === 1 ? matches[0] : null;
  if (!user) {
    setProjectLookupOpen(input, true);
    pmRenderMemberOptions();
    if (matches.length > 1) showToast('找到多个同名账号，请从候选中点选', 'info');
    return;
  }
  if ((p.member_ids || []).includes(user.open_id) || (p.admin_ids || []).includes(user.open_id)) { showToast('该账号已在项目中', 'info'); return; }
  const role = document.getElementById('projMemberRole').value;
  if (await pmSaveProject(pmMemberLists(p, user.open_id, role), `已添加 ${user.name || user.open_id}`)) {
    input.value = '';
    input.dataset.selectedId = '';
    setProjectLookupOpen(input, false);
  }
}

async function pmMemberTableAction(e) {
  const row = e.target.closest('[data-pm-member]');
  const p = pmProject();
  if (!row || !p) return;
  const id = row.dataset.pmMember;
  if (e.type === 'change' && e.target.matches('[data-pm-role]')) {
    if (!await pmSaveProject(pmMemberLists(p, id, e.target.value), '角色已更新') && pmProject() === p) {
      await pmRenderMembers();
    }
    return;
  }
  if (e.type === 'click' && e.target.closest('[data-pm-remove]')) {
    if (!confirm(`将 ${pmUserName(id) || id} 移出项目「${p.name}」？`)) return;
    await pmSaveProject(pmMemberLists(p, id, ''), '已移除');
  }
}

// 菜单管理沿用清单接口（按当前项目作用域），只能维护当前项目；选了其他项目时提示切换
function pmRenderLists() {
  glCloseAdminForm();
  const projectId = pmProject()?.id;
  if (projectId) void loadManageLists(projectId);
  else glRenderAdmin();
}

function pmRenderLinks() {
  const p = pmProject();
  const box = document.getElementById('projLinkList');
  if (!p) { box.innerHTML = ''; return; }
  const gls = p.global_links || [];
  box.innerHTML = gls.length ? gls.map(l => `
    <div class="proj-gl-item">
      <span class="ws-ico">${wsIcon(l)}</span>
      <span class="proj-gl-name" title="${escapeHTML(l.name)}">${escapeHTML(l.name)}</span>
      <button type="button" class="btn btn-secondary btn-sm" data-proj-del-gl="${escapeHTML(l.id)}">移除</button>
    </div>`).join('') : '<div class="ws-hint">暂无项目级默认文件/文件夹</div>';
}

function pmRenderEnv() {
  const p = pmProject();
  document.getElementById('projFRepo').value = p?.repo_url || '';
  document.getElementById('projFHost').value = p?.server_host || '';
}

function bindProjectHandlers() {
  document.getElementById("sbProjectSelect")?.addEventListener("change", (e) => {
    const pid = e.target.value;
    if (glEditState.draft) glCloseEdit({scopeChanged: true});
    memoryWorkspace?.leave();
    localStorage.setItem(PROJ_STORAGE_KEY, pid);
    clearUIState();
    window.location.reload();
  });
  document.getElementById('projMgmtList')?.addEventListener('click', (e) => {
    const item = e.target.closest('[data-pm-id]');
    if (!item) return;
    PM.creating = false;
    PM.selectedId = item.dataset.pmId;
    renderProjectMgmt();
    persistUIState();
  });
  document.getElementById('btnProjAdminAdd')?.addEventListener('click', () => {
    PM.creating = true;
    PM.chats = null;
    renderProjectMgmt();
    document.getElementById('projFName').focus();
  });
  document.getElementById('projFCancel')?.addEventListener('click', () => { PM.creating = false; renderProjectMgmt(); });
  document.getElementById('projMgmtTabs')?.addEventListener('click', (e) => {
    const b = e.target.closest('.proj-tab-btn');
    if (b && !b.disabled) pmShowTab(b.dataset.ptab);
  });
  document.getElementById('projPaneBasic')?.addEventListener('submit', pmSubmitBasic);
  document.getElementById('projBackgroundUpload').addEventListener('change', event => {
    if (!PM.savingBasic) pmAddBackgroundFiles(event.target.files);
    event.target.value = '';
  });
  document.getElementById('projBackgroundFiles').addEventListener('click', pmBackgroundAction);
  const memberSearch = document.getElementById('projMemberSearch');
  bindProjectLookup(memberSearch, pmRenderMemberOptions, async () => {
    const prev = JSON.stringify(PM.users || []);
    await pmLoadUsers(true);
    if (!projectLookupBox(memberSearch).hidden) pmRenderMemberOptions();
    if (PM.tab === 'members' && JSON.stringify(PM.users || []) !== prev) pmRenderMembers();
  });
  bindProjectLookup(document.getElementById('projGroupSearch'), pmRenderChatOptions, pmLoadChats);
  bindPMCommChats();
  document.getElementById('projMemberAddForm')?.addEventListener('submit', pmAddMember);
  const memberTable = document.getElementById('projMemberTable');
  memberTable?.addEventListener('change', pmMemberTableAction);
  memberTable?.addEventListener('click', pmMemberTableAction);
  document.getElementById('projPaneEnv')?.addEventListener('submit', (e) => {
    e.preventDefault();
    void pmSaveProject({ repo_url: document.getElementById('projFRepo').value.trim(), server_host: document.getElementById('projFHost').value.trim() }, '公共开发环境已保存');
  });
  document.getElementById('projLinkAdd')?.addEventListener('click', () => {
    const p = pmProject();
    if (p) openWsPicker('project:' + p.id);
  });
  document.getElementById('projLinkList')?.addEventListener('click', async (e) => {
    const del = e.target.closest('[data-proj-del-gl]');
    const p = pmProject();
    if (!del || !p) return;
    if (!confirm('确认移除该项目的默认工作区项？')) return;
    try {
      const { json } = await apiFetch('/api/projects/global-links/remove', {
        method: 'POST',
        body: JSON.stringify({ project_id: p.id, link_id: del.dataset.projDelGl }),
      });
      if (json.code === 0) {
        showToast('已移除项目默认关联', 'success');
        await loadProjects();
      } else {
        showToast('移除失败: ' + (json.msg || ''), 'error');
      }
    } catch (err) {
      showToast('网络异常: ' + err.message, 'error');
    }
  });
}


// 会话右侧：绑定的清单条目逐条显示全部字段（任何清单都适用）。清单数据按需拉取并缓存在 SRC_DETAIL。
const SRC_DETAIL = { data: {}, loading: {} };
function srcDetailData(listId) {
  if (SRC_DETAIL.data[listId] || SRC_DETAIL.loading[listId]) return SRC_DETAIL.data[listId] || null;
  SRC_DETAIL.loading[listId] = true;
  apiFetch(`/api/lists/${encodeURIComponent(listId)}/data`).then(({ json }) => {
    if (json.code === 0) SRC_DETAIL.data[listId] = json.data;
  }).catch(() => {}).finally(() => {
    SRC_DETAIL.loading[listId] = false;
    if (SRC_DETAIL.data[listId]) renderTaskDetailSidebar();
  });
  return null;
}
function detailReadonlyValueHTML(rec, f, listId) {
  if (glIsButtonField(f)) return glButtonLinkHTML(rec, f, listId);
  const v = String(rec.fields?.[f.name] ?? '').trim();
  const t = Number(f.type);
  if (t === 15 || f.ui_type === 'Url') {
    const href = rec.links?.[f.name] || '';
    if (href && isSafeUrl(href)) return `<a href="${escapeHTML(href)}" target="_blank" rel="noopener noreferrer">${escapeHTML(v || href)}</a>`;
  }
  return v ? escapeHTML(v) : '<span class="text-weak">-</span>';
}

function srcItemsDetailHTML(items) {
  state.detailInlineInitial = null;
  return items.map(it => {
    const data = srcDetailData(it.list_id);
    const def = glDef(it.list_id);
    const recs = data?.records || [];
    const idx = recs.findIndex(r => r.record_id === it.record_id);
    const rec = idx >= 0 ? recs[idx] : null;
    const no = idx >= 0 ? `${listNameOf(it.list_id)} #${idx + 1}` : listNameOf(it.list_id);
    const tf = data ? glTitleField(def, data.fields || []) : '';
    const itemTitle = rec && tf ? String(rec.fields?.[tf] || '').trim() : '';
    const displayTitle = itemTitle || srcItemTitle(it);
    let body;
    if (!data) {
      body = '<div class="text-weak">加载中…</div>';
    } else if (!rec) {
      body = '<div class="text-weak">该条目已不在清单中（可能已删除或无权查看）</div>';
    } else {
      const visibleFields = glVisibleFields(data, it.list_id);
      const canEdit = !!def?.editable;
      const initialValues = Object.create(null);
      let editableCount = 0;
      if (!visibleFields.length) {
        body = '<div class="text-weak">当前清单未勾选显示字段，请在清单页「显示字段」中选择</div>';
      } else {
        if (canEdit && visibleFields.some(f => glEditFieldKind(f) === 'user' && glIsFieldEditable(f))) {
          ensurePersonOptionsLoaded();
        }
        body = visibleFields.map((f, fi) => {
          if (canEdit && glIsFieldEditable(f)) {
            const cur = glInitialFieldValue(f, rec);
            initialValues[f.name] = cur;
            editableCount++;
            const inputId = `detailField_${fi}`;
            return `<div class="detail-kv src-kv src-kv-editable"><label class="detail-k" for="${escapeHTML(inputId)}">${escapeHTML(f.name)}</label><div class="src-v">${glFieldInputHTML(f, cur, 'data-detail-edit-name', 'detail-inline-input', inputId)}</div></div>`;
          }
          return `<div class="detail-kv src-kv"><span class="detail-k">${escapeHTML(f.name)}</span><span class="src-v">${detailReadonlyValueHTML(rec, f, it.list_id)}</span></div>`;
        }).join('');
        if (canEdit && editableCount > 0) {
          state.detailInlineInitial = { listId: it.list_id, recordId: it.record_id, values: initialValues };
          body += `
            <div class="detail-edit-actions">
              <span class="detail-edit-hint">保存后回写飞书并后台同步</span>
              <button type="button" class="btn btn-primary btn-sm" id="btnDetailInlineSave"${state.detailInlineSaving ? ' disabled' : ''}>${state.detailInlineSaving ? '保存中…' : '保存并同步飞书'}</button>
            </div>`;
        }
      }
    }
    return `<div class="detail-card src-detail-card">
      <div class="detail-code-row"><span class="code-pill">${escapeHTML(no)}</span>${def?.editable ? '<span class="proj-mgmt-item-tag">可编辑</span>' : ''}</div>
      <div class="detail-task-title">${escapeHTML(displayTitle)}</div>
      ${body}
    </div>`;
  }).join('');
}

async function saveDetailInlineRecord() {
  const initState = state.detailInlineInitial;
  if (!initState || !initState.listId || !initState.recordId || state.detailInlineSaving || !el.detailPanelBody) return;
  const { listId, recordId, values } = initState;
  const fields = Object.create(null);
  el.detailPanelBody.querySelectorAll('[data-detail-edit-name]').forEach(inp => {
    const name = inp.dataset.detailEditName;
    if (inp.value !== (values[name] ?? '')) fields[name] = inp.value;
  });
  if (!Object.keys(fields).length) {
    showToast('未修改任何字段', 'info');
    return;
  }
  const btn = document.getElementById('btnDetailInlineSave');
  state.detailInlineSaving = true;
  if (btn) { btn.disabled = true; btn.textContent = '保存中…'; }
  try {
    const url = '/api/lists/' + encodeURIComponent(listId) + '/records/' + encodeURIComponent(recordId);
    const { status, json } = await apiFetch(url, { method: 'POST', timeout: 175000, body: JSON.stringify({ fields }) });
    if (handleNeedAuth(status, json, '保存记录')) return;
    if (json.code !== 0) {
      showToast(json.msg || '保存失败', 'error');
      return;
    }
    syncAfterRecordSave(listId, json.data?.record);
    showToast(json.msg || '已保存并同步飞书', 'success');
    state.detailInlineSaving = false;
    renderTaskDetailSidebar({ force: true });
  } catch (err) {
    showToast(err.message || '保存失败', 'error');
  } finally {
    state.detailInlineSaving = false;
    const saveBtn = document.getElementById('btnDetailInlineSave');
    if (saveBtn) { saveBtn.disabled = false; saveBtn.textContent = '保存并同步飞书'; }
  }
}

// ================= 个人中心 · 项目配置（问题46） =================
// 左侧项目列表；右侧 开发机与 Git / 我的提示词 / 我的 Skill，均按左侧所选项目读写（apiFetch 的 projectId）。
// 发起会话时提示词优先级：我的提示词 > 管理员提示词（菜单管理）> 系统默认；变量只能引用该菜单已同步的字段与系统变量。
const GENERAL_MENU_ID = '_general';
const PROMPT_VAR_RE = /\{([^{}\r\n]{1,60})\}/g;
const pc = { projectId: '', sub: 'dev', menus: [], skills: [], menuId: '', bound: false, profileId: '', savedProfile: '', doc: null, docBusy: false };
state.myPrompts = { projectId: null, menus: [], skills: [] };

function pcProjects() { return state.projects || []; }
function pcProjectId() { return pc.projectId || state.currentProject?.id || pcProjects()[0]?.id || ''; }
function pcProjectName(id) { return pcProjects().find(p => p.id === id)?.name || id; }
function pcSettingsTabActive() { return el.viewSettings?.querySelector('.settings-tab-btn.active')?.dataset.tab === 'projectCfg'; }

function pcOpen() {
  pcBind();
  const projects = pcProjects();
  if (!projects.length) {
    pc.projectId = '';
  } else if (!pc.projectId || !projects.some(p => p.id === pc.projectId)) {
    pc.projectId = state.currentProject?.id || projects[0].id;
  }
  pcRenderProjects();
  pcSwitchSub(pc.sub);
}

function pcRenderProjects() {
  const box = document.getElementById('pcProjList');
  if (box) {
    const projects = pcProjects();
    box.innerHTML = '<div class="pc-proj-title">项目</div>' + (projects.length ? projects.map(p => `
      <button type="button" class="pc-proj-item${p.id === pc.projectId ? ' active' : ''}" data-pc-proj="${escapeHTML(p.id)}" title="${escapeHTML(p.name)}">
        <span class="pc-proj-item-name">${escapeHTML(p.name)}</span>${p.id === state.currentProject?.id ? '<span class="pc-proj-cur">当前</span>' : ''}
      </button>`).join('') : '<div class="ws-hint">暂无可用项目</div>');
  }
  const name = document.getElementById('pcProjName');
  if (name) name.textContent = pcProjectId() ? pcProjectName(pc.projectId) : '暂无项目';
}

function pcSelectProject(id) {
  if (id === pc.projectId) return;
  pc.projectId = id;
  pc.menuId = '';
  pcRenderProjects();
  pcSwitchSub(pc.sub);
  persistUIState();
}

function pcSwitchSub(sub) {
  pc.sub = sub;
  document.querySelectorAll('.pc-subtab').forEach(b => b.classList.toggle('active', b.dataset.pcTab === sub));
  const panes = { dev: 'pcSubDev', prompts: 'pcSubPrompts', skills: 'pcSubSkills', workspace: 'pcSubWorkspace', comm: 'pcSubComm' };
  Object.entries(panes).forEach(([k, id]) => document.getElementById(id)?.classList.toggle('active', k === sub));
  if (pcSettingsTabActive()) el.btnSaveAllSettings.hidden = sub !== 'dev';
  if (sub === 'dev') void pcLoadDev();
  else if (sub === 'prompts') void pcLoadPrompts();
  else if (sub === 'skills') void pcLoadSkills();
  else if (sub === 'workspace') void pcLoadWorkspace();
  else if (sub === 'comm') void pcLoadComm();
  persistUIState();
}

async function pcLoadComm() {
  const pane = document.getElementById('pcSubComm');
  if (!pane) return;
  const projectId = pcProjectId();
  pane.innerHTML = '<div class="ws-hint">' + (projectId ? '加载中…' : '请选择项目') + '</div>';
  const request = Symbol();
  pc.commLoad = request;
  if (!projectId) return;
  const active = () => pc.commLoad === request && pcProjectId() === projectId;
  let chats = [], defaults = [];
  const render = () => {
    if (!active()) return;
    const pins = commPinRows(chats) || '<div class="ws-hint">暂无显示的群</div>';
    const results = pane.querySelector?.('[data-comm-results]');
    if (results) {
      results.innerHTML = commSearchResults(chats, search);
      pane.querySelector('[data-comm-pins]').innerHTML = pins;
      return;
    }
    const section = (title, rows) => '<section class="ws-section"><h4 class="ws-section-title">' + title + '</h4>' + rows + '</section>';
    const hint = text => '<div class="ws-hint">' + escapeHTML(text) + '</div>';
    pane.innerHTML = section('项目默认参考群', defaults.map(chat => hint(chat.name || chat.chat_id)).join('') || hint('暂无项目默认群')) +
      section('我显示的沟通群（按顺序）', '<div data-comm-pins>' + pins + '</div>') +
      section('可添加的群', commSearchInput(search) + '<div data-comm-results aria-live="polite">' + commSearchResults(chats, search) + '</div>');
  };
  const search = createCommSearch(projectId, active, render);
  pane.oninput = event => {
    const input = commClosest(event.target, '[data-comm-search]');
    if (active() && input) search.run(input.value);
  };
  pane.onclick = async event => {
    if (!active()) return;
    if (commClosest(event.target, '[data-comm-auth]')) {
      ccGoSettings('personal:feishuAuth');
      return;
    }
    const edited = commPinEdit(event.target, chats, search.candidates);
    if (!edited) return;
    const saved = await saveCommPins(edited, projectId);
    if (saved && active()) {
      chats = saved;
      render();
    }
  };
  try {
    const { json } = await apiFetch('/api/comm-chats', { projectId });
    if (json.code !== 0) throw commRequestError(json, '读取沟通群失败');
    chats = json.data || [];
    defaults = json.defaults || [];
  } catch (err) {
    if (active()) pane.innerHTML = commCandidateErrorHTML(err.message);
    return;
  }
  render();
}

async function pcLoadWorkspace() {
  const pid = pcProjectId();
  const defaults = document.getElementById('pcWorkspaceGlobal');
  const personal = document.getElementById('pcWorkspacePersonal');
  const add = document.getElementById('pcWorkspaceAdd');
  const localAdd = document.getElementById('pcLocalWorkspaceAdd');
  localWorkspace.mount(document.getElementById('pcLocalWorkspace'), pid, {
    mode: 'personal',
    statusBox: document.getElementById('pcLocalBridgeStatus'),
  });
  const loading = '<div class="ws-hint">加载中…</div>';
  defaults.innerHTML = pid ? loading : '<div class="ws-hint">请选择项目</div>';
  personal.innerHTML = pid ? loading : '';
  add.disabled = localAdd.disabled = !pid;
  const request = Symbol();
  pc.workspaceLoad = request;
  if (!pid) return;
  const isCurrent = () => pc.workspaceLoad === request && pcProjectId() === pid;
  try {
    const { json } = await apiFetch('/api/workspace/links?scope=project', { projectId: pid });
    if (!isCurrent()) return;
    if (json.code !== 0) throw new Error(json.msg || '读取工作区失败');
    const links = json.data || [];
    const rows = (global) => links.filter(link => !!link.is_global === global).map(link => {
      const action = global ? wsGlobalTag()
        : `<button type="button" class="btn btn-sm btn-secondary" data-ws-del="${escapeHTML(link.id)}" data-ws-del-scope="project" data-ws-project="${escapeHTML(pid)}" aria-label="移除 ${escapeHTML(link.name)}">移除</button>`;
      return `<div class="ws-row"><span class="ws-ico" aria-hidden="true">${wsIcon(link)}</span>${wsLinkLabel(link)}${action}</div>`;
    }).join('');
    defaults.innerHTML = rows(true) || '<div class="ws-hint">暂无项目默认工作区</div>';
    personal.innerHTML = rows(false) || '<div class="ws-hint">暂无个人关联。点击「＋ 关联工作区」添加。</div>';
  } catch (err) {
    if (!isCurrent()) return;
    defaults.innerHTML = `<div class="ws-hint ws-err" role="status">${escapeHTML(err.message)}</div>`;
    personal.innerHTML = '';
  }
}

// ---------- 开发机与 Git ----------
async function pcLoadDev() {
  pcRenderCopySelect();
  pcRenderDevHint();
  await Promise.all([loadProjectProfile(), loadProjectDevDoc()]);
}

function pcRenderDevHint() {
  const hint = document.getElementById('pcDevHint');
  if (!hint) return;
  const pid = pcProjectId();
  hint.textContent = pid
    ? `「${pcProjectName(pid)}」的个人开发机（SSH）与 Git 仓库；仅用于本项目的开发与调度。`
    : '尚未加入任何项目，请联系管理员将您加入项目。';
}

function pcRenderCopySelect() {
  const sel = document.getElementById('pcCopyFrom');
  const ctrl = sel?.closest('.pc-copy-ctrl');
  if (!sel) return;
  const others = pcProjects().filter(p => p.id !== pcProjectId());
  sel.innerHTML = '<option value="">选择来源项目…</option>' + others.map(p => `<option value="${escapeHTML(p.id)}">${escapeHTML(p.name)}</option>`).join('');
  if (ctrl) ctrl.hidden = !others.length;
}

async function pcCopyDevProfile() {
  const from = document.getElementById('pcCopyFrom')?.value;
  const to = pcProjectId();
  if (!from) { showToast('请先选择来源项目', 'info'); return; }
  if (!confirm(`用「${pcProjectName(from)}」的开发机与 Git（含密码、私钥、Token）覆盖「${pcProjectName(to)}」的配置？`)) return;
  try {
    const { json } = await apiFetch('/api/project-profile/copy', { method: 'POST', projectId: 'default',
      body: JSON.stringify({ from_project_id: from, to_project_id: to }) });
    if (json.code !== 0) throw new Error(json.msg || '复制失败');
    showToast('已复制开发机与 Git', 'success');
    await pcLoadDev();
    if (to === (state.currentProject?.id || 'default')) await loadConfig();
  } catch (err) { showToast(err.message, 'error'); }
}

// ---------- 我的提示词 ----------
async function pcFetchPrompts(pid) {
  const { json } = await apiFetch('/api/my/prompts', { projectId: pid });
  if (json.code !== 0) throw new Error(json.msg || '读取提示词失败');
  return json.data?.menus || [];
}
async function pcFetchSkills(pid) {
  const { json } = await apiFetch('/api/my/skills', { projectId: pid });
  if (json.code !== 0) throw new Error(json.msg || '读取 Skill 失败');
  return json.data?.skills || [];
}

async function pcLoadPrompts() {
  const pid = pcProjectId();
  try {
    const [menus, skills] = await Promise.all([pcFetchPrompts(pid), pcFetchSkills(pid)]);
    if (pid !== pcProjectId()) return;
    pc.menus = menus;
    pc.skills = skills;
    if (!menus.some(m => m.menu_id === pc.menuId)) pc.menuId = menus[0]?.menu_id || '';
    pcRenderPromptMenus();
    pcRenderPromptEditor();
  } catch (err) { showToast(err.message, 'error'); }
}

function pcMenu() { return pc.menus.find(m => m.menu_id === pc.menuId) || null; }

function pcRenderPromptMenus() {
  const box = document.getElementById('pcPromptMenus');
  if (!box) return;
  box.innerHTML = pc.menus.map(m => {
    const tag = m.my_template ? '<span class="pc-tag pc-tag-mine">我的</span>' : m.admin_template ? '<span class="pc-tag">管理员</span>' : '<span class="pc-tag pc-tag-sys">默认</span>';
    return `<button type="button" class="pc-menu-item${m.menu_id === pc.menuId ? ' active' : ''}" data-pc-menu="${escapeHTML(m.menu_id)}"><span>${escapeHTML(m.name)}</span>${tag}</button>`;
  }).join('') || '<div class="ws-hint">本项目没有开启发起会话的菜单</div>';
}

function pcBuiltinDesc(m) {
  if (!m) return '';
  if (m.kind === 'general') return '（未配置个人提示词：发起自由讨论时默认留空，按自然语言直接提问）';
  return '（未配置个人提示词：选中条目后默认由 AI 总结为自然语言并带入唯一条目 ID，无 AI 时自动切换简洁自然兜底文案）';
}

function pcVarChips(m) {
  const fields = (m.field_vars || []).map(v => `<button type="button" class="btn-var-pill" data-var="${escapeHTML(v)}" title="插入字段 {${escapeHTML(v)}}">+{${escapeHTML(v)}}</button>`).join('');
  const sys = (m.system_vars || []).map(v => `<button type="button" class="btn-var-pill pc-var-sys" data-var="${escapeHTML(v)}" title="插入系统变量 {${escapeHTML(v)}}">+{${escapeHTML(v)}}</button>`).join('');
  const none = (m.kind !== 'general' && !(m.field_vars || []).length)
    ? '<span class="label-sub">该菜单的多维表格还没有同步到字段，暂不能插入字段变量</span>' : '';
  return fields + sys + none;
}

function pcInvalidVars(tpl, m) {
  const allowed = new Set([...(m?.field_vars || []), ...(m?.system_vars || [])]);
  const bad = [];
  for (const mm of String(tpl || '').matchAll(PROMPT_VAR_RE)) {
    if (!allowed.has(mm[1]) && !bad.includes('{' + mm[1] + '}')) bad.push('{' + mm[1] + '}');
  }
  return bad;
}

function pcShowVarErr(errEl, bad) {
  if (!errEl) return;
  errEl.hidden = !bad.length;
  errEl.textContent = bad.length ? `以下变量在该菜单的多维表格里不存在，无法使用：${bad.join('、')}` : '';
}

function pcRenderPromptEditor() {
  const m = pcMenu();
  const editor = document.getElementById('pcPromptEditor');
  if (!editor) return;
  editor.hidden = !m;
  if (!m) return;
  document.getElementById('pcPromptTitle').textContent = m.name;
  document.getElementById('pcPromptAdmin').textContent = m.admin_template || pcBuiltinDesc(m);
  document.getElementById('pcPromptVars').innerHTML = pcVarChips(m);
  const ta = document.getElementById('pcPromptText');
  ta.value = m.my_template || '';
  pcShowVarErr(document.getElementById('pcPromptErr'), []);
  const skillBox = document.getElementById('pcPromptSkills');
  skillBox.innerHTML = pc.skills.length
    ? pc.skills.map(sk => `<label class="repo-check"><input type="checkbox" value="${escapeHTML(sk.id)}"${(m.skill_ids || []).includes(sk.id) ? ' checked' : ''}><span>${escapeHTML(sk.name)}</span></label>`).join('')
    : '<span class="label-sub">还没有上传 Skill，可在「我的 Skill」页签上传</span>';
  document.getElementById('pcPromptReset').disabled = !m.my_template;
}

async function pcSavePrompt(reset) {
  const m = pcMenu();
  if (!m) return;
  const tpl = reset ? '' : document.getElementById('pcPromptText').value.trim();
  if (!reset) {
    const bad = pcInvalidVars(tpl, m);
    if (bad.length) { pcShowVarErr(document.getElementById('pcPromptErr'), bad); return; }
  } else if (!confirm('恢复默认后，该位置发起会话将使用管理员提示词（或系统默认），确定？')) {
    return;
  }
  const skillIds = Array.from(document.querySelectorAll('#pcPromptSkills input:checked')).map(i => i.value);
  const pid = pcProjectId();
  try {
    const { json } = await apiFetch('/api/my/prompts', { method: 'PUT', projectId: pid,
      body: JSON.stringify({ menu_id: m.menu_id, template: tpl, skill_ids: skillIds }) });
    if (json.code !== 0) throw new Error(json.msg || '保存失败');
    if (pid === pcProjectId()) {
      pc.menus = json.data?.menus || pc.menus;
      pcRenderPromptMenus();
      pcRenderPromptEditor();
    }
    if (pid === (state.currentProject?.id || 'default')) void loadMyPrompts();
    showToast(reset ? '已恢复默认' : '我的提示词已保存', 'success');
  } catch (err) { showToast(err.message, 'error'); }
}

function pcInsertVar(ta, name) {
  if (!ta) return;
  const v = '{' + name + '}';
  const start = ta.selectionStart ?? ta.value.length;
  const end = ta.selectionEnd ?? ta.value.length;
  ta.value = ta.value.slice(0, start) + v + ta.value.slice(end);
  ta.focus();
  ta.setSelectionRange(start + v.length, start + v.length);
  ta.dispatchEvent(new Event('input'));
}

// ---------- 我的 Skill ----------
async function pcLoadSkills() {
  const pid = pcProjectId();
  try {
    const skills = await pcFetchSkills(pid);
    if (pid !== pcProjectId()) return;
    pc.skills = skills;
    pcRenderSkills();
  } catch (err) { showToast(err.message, 'error'); }
}

function pcFmtSize(n) {
  if (n >= 1 << 20) return (n / (1 << 20)).toFixed(1) + ' MB';
  if (n >= 1024) return Math.round(n / 1024) + ' KB';
  return n + ' B';
}

function pcRenderSkills() {
  const box = document.getElementById('pcSkillTable');
  if (!box) return;
  if (!pc.skills.length) { box.innerHTML = '<div class="ws-hint">本项目还没有上传 Skill</div>'; return; }
  box.innerHTML = `<table class="member-table pc-skill-table"><thead><tr><th>名称</th><th>文件</th><th>大小</th><th>上传时间</th><th>操作</th></tr></thead><tbody>${
    pc.skills.map(sk => `<tr><td>${escapeHTML(sk.name)}</td>
      <td>${sk.url ? `<a href="${escapeHTML(sk.url)}" target="_blank" rel="noopener">${escapeHTML(sk.file_name)} ↗</a>` : escapeHTML(sk.file_name) + (sk.mock ? ' <span class="label-sub">（离线模式未上传）</span>' : '')}</td>
      <td>${pcFmtSize(sk.size || 0)}</td><td>${escapeHTML(String(sk.uploaded_at || '').slice(0, 16).replace('T', ' '))}</td>
      <td><button type="button" class="btn btn-secondary btn-sm" data-pc-skill-del="${escapeHTML(sk.id)}">删除</button></td></tr>`).join('')
  }</tbody></table>`;
}

async function pcUploadSkill(e) {
  e.preventDefault();
  const fileEl = document.getElementById('pcSkillFile');
  const file = fileEl?.files?.[0];
  if (!file) { showToast('请选择要上传的 Skill 文件', 'info'); return; }
  if (file.size > 20 * 1024 * 1024) { showToast('Skill 文件不能超过 20MB', 'error'); return; }
  const fd = new FormData();
  fd.append('file', file);
  fd.append('name', document.getElementById('pcSkillName').value.trim());
  const btn = document.getElementById('pcSkillUpload');
  btn.disabled = true;
  const pid = pcProjectId();
  try {
    const { json } = await apiFetch('/api/my/skills', { method: 'POST', body: fd, projectId: pid, timeout: 180000 });
    if (json.code !== 0) throw new Error(json.msg || '上传失败');
    fileEl.value = '';
    document.getElementById('pcSkillName').value = '';
    showToast('Skill 已上传', 'success');
    await pcLoadSkills();
    if (pid === (state.currentProject?.id || 'default')) void loadMyPrompts();
  } catch (err) { showToast(err.message, 'error'); } finally { btn.disabled = false; }
}

async function pcDeleteSkill(id) {
  const sk = pc.skills.find(x => x.id === id);
  if (!confirm(`删除 Skill「${sk?.name || ''}」？（飞书云盘里的文件不会删除）`)) return;
  const pid = pcProjectId();
  try {
    const { json } = await apiFetch('/api/my/skills/' + encodeURIComponent(id), { method: 'DELETE', projectId: pid });
    if (json.code !== 0) throw new Error(json.msg || '删除失败');
    await pcLoadSkills();
    if (pid === (state.currentProject?.id || 'default')) void loadMyPrompts();
  } catch (err) { showToast(err.message, 'error'); }
}

// ---------- 管理员：菜单默认提示词（开发清单用；其余清单在编辑表单里改） ----------
async function pcOpenAdminPrompt(listId) {
  const dlg = document.getElementById('pcAdminPromptDialog');
  if (!dlg) return;
  try {
    const menus = await pcFetchPrompts(state.currentProject?.id || 'default');
    const m = menus.find(x => x.menu_id === listId);
    if (!m) { showToast('请先开启该菜单的「发起会话」', 'info'); return; }
    dlg.dataset.listId = listId;
    dlg._menu = m;
    document.getElementById('pcAdminPromptTitle').textContent = `「${m.name}」默认提示词`;
    document.getElementById('pcAdminPromptVars').innerHTML = pcVarChips(m);
    document.getElementById('pcAdminPromptText').value = m.admin_template || '';
    pcShowVarErr(document.getElementById('pcAdminPromptErr'), []);
    dlg.showModal();
  } catch (err) { showToast(err.message, 'error'); }
}

async function pcSaveAdminPrompt() {
  const dlg = document.getElementById('pcAdminPromptDialog');
  const tpl = document.getElementById('pcAdminPromptText').value.trim();
  const bad = pcInvalidVars(tpl, dlg._menu);
  if (bad.length) { pcShowVarErr(document.getElementById('pcAdminPromptErr'), bad); return; }
  try {
    const { json } = await apiFetch(`/api/lists/${encodeURIComponent(dlg.dataset.listId)}/prompt`, { method: 'PUT', body: JSON.stringify({ template: tpl }) });
    if (json.code !== 0) throw new Error(json.msg || '保存失败');
    dlg.close();
    showToast('默认提示词已保存', 'success');
    await loadLists();
    void loadMyPrompts();
  } catch (err) { showToast(err.message, 'error'); }
}

// ---------- 发起会话：取生效模板、Skill ----------
async function loadMyPrompts() {
  const pid = state.currentProject?.id || 'default';
  try {
    const [menus, skills] = await Promise.all([pcFetchPrompts(pid), pcFetchSkills(pid)]);
    const before = JSON.stringify(state.myPrompts);
    state.myPrompts = { projectId: pid, menus, skills };
    return JSON.stringify(state.myPrompts) !== before;
  } catch (err) { return false; }
}

function effectivePromptTpl(menuId) {
  const m = (state.myPrompts?.menus || []).find(x => x.menu_id === menuId);
  if (m?.my_template) return { tpl: m.my_template, source: 'mine' };
  const adminTpl = m ? m.admin_template : (menuId === GENERAL_MENU_ID ? '' : (state.lists || []).find(l => l.id === menuId)?.prompt_template);
  if (adminTpl) return { tpl: adminTpl, source: 'admin' };
  return { tpl: '', source: 'builtin' };
}

function dispMenuId() { return (state.dispItems || []).length ? (state.dispListId || DEV_LIST_ID) : GENERAL_MENU_ID; }

function renderDispPromptSource() {
  const box = document.getElementById('dispPromptSource');
  if (!box) return;
  if (state.dispPromptTouched) {
    box.textContent = '已手动修改';
    return;
  }
  const src = effectivePromptTpl(dispMenuId()).source;
  if (src === 'mine') {
    box.textContent = '使用：我的提示词';
    return;
  }
  if ((state.dispItems || []).length > 0) {
    if (state.dispDraftAIState === 'loading') { box.textContent = 'AI 生成中…'; return; }
    if (state.dispDraftAIState === 'ai') { box.textContent = 'AI 生成'; return; }
    if (state.dispDraftAIState === 'fallback') { box.textContent = '自然语言兜底'; return; }
  }
  box.textContent = src === 'admin' ? '使用：管理员提示词' : '';
}

// 开发清单模板渲染：系统变量 + 开发项字段（未知变量原样保留，便于发现）
function renderDevTemplate(tpl, task, ctx = {}) {
  const fields = task?.fields || {};
  const known = new Set((state.bitableFields || []).map(f => f.field_name || f.name).filter(Boolean));
  const sys = {
    _清单名称: '开发清单', _当前用户: state.sessionUser?.name || '', _编号: task?.code_hidden ? '' : (task?.code || ''),
    _FS文档: ctx.fs || '', _轮次: String(ctx.round || 1), _前期会话: ctx.prevConv || '', _交接文档: ctx.handover || '',
  };
  return String(tpl).replace(PROMPT_VAR_RE, (all, name) => {
    if (Object.hasOwn(sys, name)) return sys[name];
    if (Object.hasOwn(fields, name) || known.has(name)) {
      const v = formatFieldValue(fields[name]);
      return v === '-' ? '' : v;
    }
    return all;
  });
}

function renderDispatchSkills() {
  const group = document.getElementById('dispSkillGroup');
  const list = document.getElementById('dispSkillList');
  if (!group || !list) return;
  const skills = state.myPrompts?.skills || [];
  if (!skills.length) { group.hidden = true; list.innerHTML = ''; return; }
  if (state.dispSkillsTouched && list.children.length) return;
  const m = (state.myPrompts?.menus || []).find(x => x.menu_id === dispMenuId());
  const def = m?.skill_ids || [];
  list.innerHTML = skills.map(sk => `<label class="repo-check"><input type="checkbox" value="${escapeHTML(sk.id)}"${def.includes(sk.id) ? ' checked' : ''}><span>${escapeHTML(sk.name)}</span></label>`).join('');
  group.hidden = false;
}

function selectedDispatchSkillIds() {
  const list = document.getElementById('dispSkillList');
  if (!list || document.getElementById('dispSkillGroup')?.hidden) return [];
  return Array.from(list.querySelectorAll('input:checked')).map(i => i.value);
}

function pcBind() {
  if (pc.bound) return;
  pc.bound = true;
  bindProjectCredentials();
  document.getElementById('pcProjList')?.addEventListener('click', e => {
    const b = e.target.closest('[data-pc-proj]');
    if (b) pcSelectProject(b.dataset.pcProj);
  });
  document.querySelectorAll('.pc-subtab').forEach(b => b.addEventListener('click', () => pcSwitchSub(b.dataset.pcTab)));
  document.getElementById('pcWorkspaceAdd')?.addEventListener('click', () => {
    const pid = pcProjectId();
    if (pid) openWsPicker('pc-project:' + pid);
  });
  document.getElementById('pcLocalWorkspaceAdd')?.addEventListener('click', () => {
    const pid = pcProjectId();
    if (pid) void localWorkspace.associate(pid);
  });
  document.getElementById('pcCopyBtn')?.addEventListener('click', pcCopyDevProfile);
  document.getElementById('pcPromptMenus')?.addEventListener('click', e => {
    const b = e.target.closest('[data-pc-menu]');
    if (!b) return;
    pc.menuId = b.dataset.pcMenu;
    pcRenderPromptMenus();
    pcRenderPromptEditor();
  });
  document.getElementById('pcPromptVars')?.addEventListener('click', e => {
    const b = e.target.closest('[data-var]');
    if (b) pcInsertVar(document.getElementById('pcPromptText'), b.dataset.var);
  });
  document.getElementById('pcPromptText')?.addEventListener('input', e => {
    pcShowVarErr(document.getElementById('pcPromptErr'), pcInvalidVars(e.target.value, pcMenu()));
  });
  document.getElementById('pcPromptSave')?.addEventListener('click', () => pcSavePrompt(false));
  document.getElementById('pcPromptReset')?.addEventListener('click', () => pcSavePrompt(true));
  document.getElementById('pcSkillForm')?.addEventListener('submit', pcUploadSkill);
  document.getElementById('pcSkillTable')?.addEventListener('click', e => {
    const b = e.target.closest('[data-pc-skill-del]');
    if (b) pcDeleteSkill(b.dataset.pcSkillDel);
  });
  document.getElementById('pcAdminPromptVars')?.addEventListener('click', e => {
    const b = e.target.closest('[data-var]');
    if (b) pcInsertVar(document.getElementById('pcAdminPromptText'), b.dataset.var);
  });
  document.getElementById('pcAdminPromptText')?.addEventListener('input', e => {
    pcShowVarErr(document.getElementById('pcAdminPromptErr'), pcInvalidVars(e.target.value, document.getElementById('pcAdminPromptDialog')._menu));
  });
  document.getElementById('pcAdminPromptSave')?.addEventListener('click', pcSaveAdminPrompt);
  document.getElementById('pcAdminPromptCancel')?.addEventListener('click', () => document.getElementById('pcAdminPromptDialog').close());
  document.getElementById('dispSkillList')?.addEventListener('change', () => { state.dispSkillsTouched = true; });
  document.getElementById('dispPrompt')?.addEventListener('input', () => renderDispPromptSource());
}
pcBind();

// ================= 配置中心（问题49）：左侧配置清单与状态，右侧与 AI 对话；修改先生成提议，确认后才生效 =================
const CC = { items: [], aiReady: true, msgs: [], files: [], busy: false, bound: false };
const CC_STATE_TEXT = { ok: '已配置', todo: '未配置', warn: '需处理', info: '默认' };
const CC_ACTION_TEXT = { update: '修改', create: '新增', delete: '删除' };
const CC_SUGGESTIONS = ['我还有哪些配置没完成？', '我能在这里配置什么？', '看看当前项目的菜单配置'];

function ccProjectId() { return state.currentProject?.id || 'default'; }

let ccCatalogRequest = 0;
let ccCatalogProject = '';

async function ccLoadCatalog() {
  const box = document.getElementById('ccCatalog');
  const summary = document.getElementById('ccSummary');
  const refresh = document.getElementById('ccRefresh');
  const project = ccProjectId();
  const request = ++ccCatalogRequest;
  if (ccCatalogProject !== project) {
    CC.items = [];
    ccCatalogProject = project;
    if (box) box.innerHTML = '';
  }
  box?.querySelector('[data-cc-catalog-error]')?.remove();
  if (summary) summary.textContent = '正在读取配置清单…';
  if (refresh) refresh.disabled = true;
  try {
    const json = await ccReadResponse('/api/config-center/catalog?stream=1&project_id=' + encodeURIComponent(project),
      { method: 'GET', timeout: 35000 }, message => {
        if (request === ccCatalogRequest && summary) summary.textContent = message;
      }, {
        disconnected: '配置清单连接中断，请重试。',
        gateway: '工作台网关暂时无法加载配置清单，请重试。',
        timeout: '加载配置清单超时，请重试。',
      });
    if (request !== ccCatalogRequest || project !== ccProjectId()) return;
    if (json.code !== 0) throw new Error(json.msg || '加载配置清单失败');
    CC.items = json.data.items || [];
    CC.aiReady = json.data.ai_ready !== false;
    ccRenderCatalog();
    if (!CC.busy && !CC.msgs.length) ccRenderMsgs();
  } catch (err) {
    if (request !== ccCatalogRequest || project !== ccProjectId()) return;
    if (CC.items.length) ccRenderCatalog();
    else if (summary) summary.textContent = '配置清单暂未加载';
    box?.insertAdjacentHTML('afterbegin', `<div class="cc-pad text-weak" role="status" data-cc-catalog-error>
      ${escapeHTML(err.message)} <button type="button" data-cc-catalog-retry class="cc-link">重试</button></div>`);
  } finally {
    if (request === ccCatalogRequest && refresh) refresh.disabled = false;
  }
}

function ccRenderCatalog() {
  const box = document.getElementById('ccCatalog');
  if (!box) return;
  const groups = ['系统', '项目', '个人'];
  const pending = CC.items.filter(it => it.state === 'todo' || it.state === 'warn');
  document.getElementById('ccSummary').innerHTML = pending.length
    ? `<span class="cc-sum-warn">${pending.length} 项待完成</span>：${pending.map(it => escapeHTML(it.name)).join('、')}`
    : '<span class="cc-sum-ok">可见配置均已完成</span>';
  box.innerHTML = groups.map(g => {
    const list = CC.items.filter(it => it.group === g);
    if (!list.length) return '';
    return `<div class="cc-group"><div class="cc-group-title">${g}配置</div>${list.map(it => `
      <div class="cc-item cc-state-${escapeHTML(it.state)}" data-cc-id="${escapeHTML(it.id)}">
        <div class="cc-item-top">
          <span class="cc-item-name">${escapeHTML(it.name)}</span>
          <span class="cc-badge cc-badge-${escapeHTML(it.state)}">${CC_STATE_TEXT[it.state] || escapeHTML(it.state)}</span>
        </div>
        <div class="cc-item-text" title="${escapeHTML(it.desc)}">${escapeHTML(it.state_text || '')}</div>
        <div class="cc-item-ops">
          <button type="button" class="cc-link" data-cc-ask="${escapeHTML(it.id)}">问 AI</button>
          ${it.settings ? `<button type="button" class="cc-link" data-cc-go="${escapeHTML(it.settings)}">去页面修改</button>` : ''}
          ${it.writable ? '' : '<span class="cc-ro">只读 / 仅页面操作</span>'}
          ${it.risk === 'high' ? '<span class="cc-risk">高风险</span>' : ''}
        </div>
      </div>`).join('')}</div>`;
  }).join('') || '<div class="cc-pad text-weak">没有可见的配置项</div>';
}

function ccGoSettings(target) {
  const [scope, tab] = String(target || '').split(':');
  if (scope === 'project') {
    switchView('project-settings');
    setTimeout(() => document.querySelector(`.proj-tab-btn[data-ptab="${tab}"]`)?.click(), 50);
  } else {
    switchView(scope === 'system' ? 'system-settings' : 'settings');
    setTimeout(() => document.querySelector(`#settingsTabs .settings-tab-btn[data-tab="${tab}"]`)?.click(), 50);
  }
}

function ccFmtVal(v) {
  if (v === undefined || v === null || v === '') return '<span class="text-weak">（空）</span>';
  const s = typeof v === 'object' ? JSON.stringify(v) : String(v);
  return escapeHTML(s.length > 300 ? s.slice(0, 300) + '…' : s);
}

function ccProposalHTML(p) {
  const rows = (p.diff || []).map(d => `<tr><td class="cc-diff-k">${escapeHTML(d.path)}</td><td>${ccFmtVal(d.before)}</td><td>${ccFmtVal(d.after)}</td></tr>`).join('');
  const slots = (p.secret_slots || []).map(sl => `<label class="cc-secret"><span>${escapeHTML(sl)}</span><input type="password" autocomplete="new-password" data-cc-secret="${escapeHTML(sl)}" placeholder="留空则不修改"></label>`).join('');
  return `<div class="cc-card" data-cc-prop="${escapeHTML(p.id)}">
    <div class="cc-card-head"><span class="cc-card-act">${CC_ACTION_TEXT[p.action] || escapeHTML(p.action)}</span><span class="cc-card-item">${escapeHTML(p.item_name)}${p.target_key ? ' · ' + escapeHTML(p.target_key) : ''}</span>${p.risk === 'high' ? '<span class="cc-risk">高风险</span>' : ''}</div>
    <div class="cc-card-sum">${escapeHTML(p.summary || '')}</div>
    ${rows ? `<table class="cc-diff"><thead><tr><th>字段</th><th>当前</th><th>修改后</th></tr></thead><tbody>${rows}</tbody></table>` : ''}
    ${slots ? `<div class="cc-secrets"><div class="cc-secrets-tip">以下敏感信息请直接在这里填写（不会发给 AI）：</div>${slots}</div>` : ''}
    ${p.risk === 'high' ? '<label class="cc-confirm2"><input type="checkbox" data-cc-confirm2> 我已核对，这是高风险配置，确认修改</label>' : ''}
    <div class="cc-card-ops"><button type="button" class="btn btn-secondary btn-sm" data-cc-discard>取消</button><button type="button" class="btn btn-primary btn-sm" data-cc-apply${p.risk === 'high' ? ' disabled' : ''}>确认生效</button></div>
    <div class="cc-card-result" hidden></div>
  </div>`;
}

function ccBubbleContent(m, i) {
  const raw = String(m.content || '');
  const text = m.role === 'user' ? raw.trim() : raw;
  if (!text.trim()) return '';
  const html = m.role === 'user' ? escapeHTML(text) : renderMarkdown(text);
  return `<div class="cc-message-content${m.expanded ? '' : ' is-folded'}" id="ccMessageContent${i}">${html}</div><button type="button" class="cc-fold" data-cc-fold="${i}" aria-controls="ccMessageContent${i}" aria-expanded="${!!m.expanded}" hidden>${m.expanded ? '收起' : '展开全文'}</button>`;
}

function ccMeasureMessages() {
  document.querySelectorAll('#ccMsgs [data-cc-fold]').forEach(button => {
    const content = document.getElementById(button.getAttribute('aria-controls'));
    const style = getComputedStyle(content);
    button.hidden = !content.clientWidth || content.scrollHeight <= Math.ceil(parseFloat(style.lineHeight) * 10);
  });
}

function ccAttachmentNames(names) {
  if (!names?.length) return '';
  return `<ul class="cc-sent-files" aria-label="已发送附件">${names.map(name => `<li>${escapeHTML(name)}</li>`).join('')}</ul>`;
}

function ccRenderMsgs() {
  const box = document.getElementById('ccMsgs');
  if (!box) return;
  if (!CC.msgs.length) {
    box.innerHTML = `<div class="cc-empty">${CC.aiReady ? '可以直接问我：哪些还没配置、某项现在是什么，或者告诉我要改成什么。' : 'AI 模型尚未配置：请系统管理员先到「系统配置 → AI 能力」配置；左侧清单仍可查看状态并跳转到页面修改。'}</div>`;
  } else {
    box.innerHTML = CC.msgs.map((m, i) => {
      if (m.role === 'user') {
        const body = ccBubbleContent(m, i);
        const files = ccAttachmentNames(m.attachments);
        if (!body && !files) return '';
        return `<div class="cc-msg cc-msg-user"><div class="cc-bubble">${body}${files}</div></div>`;
      }
      const cards = (m.proposals || []).map(ccProposalHTML).join('');
      const err = m.error ? `<div class="cc-err">${escapeHTML(m.error)}</div>` : '';
      return `<div class="cc-msg cc-msg-ai" data-cc-idx="${i}"><div class="cc-bubble md-body">${ccBubbleContent(m, i)}${err}</div>${cards}</div>`;
    }).join('');
    // 已处理的卡片保持结果状态
    CC.msgs.forEach(m => (m.proposals || []).forEach(p => { if (p._done) ccMarkCard(p.id, p._done, p._ok); }));
  }
  if (CC.busy) box.insertAdjacentHTML('beforeend', '<div class="cc-msg cc-msg-ai"><div class="cc-bubble cc-typing" role="status">正在思考…</div></div>');
  ccMeasureMessages();
  box.scrollTop = box.scrollHeight;
  document.getElementById('ccSuggest').innerHTML = CC.msgs.length ? '' : CC_SUGGESTIONS.map(s => `<button type="button" class="cc-chip" data-cc-suggest="${escapeHTML(s)}">${escapeHTML(s)}</button>`).join('');
}

function ccFindProposal(id) {
  for (const m of CC.msgs) for (const p of (m.proposals || [])) if (p.id === id) return p;
  return null;
}

function ccMarkCard(id, text, ok) {
  const card = document.querySelector(`[data-cc-prop="${CSS.escape(id)}"]`);
  if (!card) return;
  card.classList.add(ok ? 'cc-card-ok' : 'cc-card-off');
  card.querySelectorAll('button, input').forEach(n => { n.disabled = true; });
  const r = card.querySelector('.cc-card-result');
  r.hidden = false;
  r.textContent = text;
}

// Read progress while the server works, keeping proxy connections active.
async function ccReadResponse(url, options, onProgress, errors = {}) {
  const { timeout = 200000, headers = {}, ...init } = options;
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeout);
  const disconnected = errors.disconnected || '配置助手连接中断，请重试。配置仍需确认后才会生效。';
  const gateway = errors.gateway || '配置助手网关暂时无法完成请求，请重试。配置仍需确认后才会生效。';
  const timedOut = errors.timeout || '配置助手处理超时，请重试。配置仍需确认后才会生效。';
  try {
    const res = await fetch(url, {...init, headers: {Accept: 'application/x-ndjson', ...headers}, signal: controller.signal});
    const type = res.headers.get('Content-Type') || '';
    if (type.includes('application/json')) {
      const json = await res.json();
      if (res.status === 401 && json.need_login) window.location.replace('/login');
      return json;
    }
    if (!res.ok || !type.includes('application/x-ndjson') || !res.body) {
      throw new Error([502, 503, 504].includes(res.status) ? gateway : disconnected);
    }
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let pending = '';
    try {
      while (true) {
        const {value, done} = await reader.read();
        pending += decoder.decode(value, {stream: !done});
        if (pending.length > 2 * 1024 * 1024) throw new Error(disconnected);
        let newline;
        while ((newline = pending.indexOf('\n')) >= 0) {
          const line = pending.slice(0, newline).trim();
          pending = pending.slice(newline + 1);
          if (!line) continue;
          let event;
          try { event = JSON.parse(line); } catch (_) { throw new Error(disconnected); }
          if (event.type === 'result' && event.response && typeof event.response.code === 'number') return event.response;
          if (event.type === 'progress') onProgress?.(event.message || '正在处理…');
        }
        if (done) throw new Error(disconnected);
      }
    } finally {
      await reader.cancel().catch(() => {});
      reader.releaseLock();
    }
  } catch (error) {
    if (error.name === 'AbortError') throw new Error(timedOut);
    if (error instanceof TypeError) throw new Error(disconnected);
    throw error;
  } finally { clearTimeout(timer); }
}

function ccRequestChat(request, files) {
  const headers = {};
  if (request.project_id !== 'default') headers['X-Workbench-Project'] = request.project_id;
  let body = JSON.stringify(request);
  if (files.length) {
    const form = new FormData();
    form.append('request', body);
    for (const file of files) form.append('attachments', file);
    body = form;
  } else {
    headers['Content-Type'] = 'application/json';
  }
  return ccReadResponse('/api/config-center/chat?stream=1', {method: 'POST', headers, body}, message => {
    const status = document.querySelector('#ccMsgs .cc-typing');
    if (status) status.textContent = message;
  });
}

function ccAttachmentError(message = '') {
  const error = document.getElementById('ccAttachmentError');
  error.textContent = message;
  error.hidden = !message;
}

function ccRenderAttachments() {
  const box = document.getElementById('ccFiles');
  box.hidden = CC.files.length === 0;
  box.innerHTML = CC.files.map((file, i) => `<span class="cc-file"><span title="${escapeHTML(file.name)}">${escapeHTML(file.name)}</span>
    <button type="button" data-cc-remove-file="${i}" aria-label="移除 ${escapeHTML(file.name)}"${CC.busy ? ' disabled' : ''}>×</button></span>`).join('');
  document.getElementById('ccAttach').disabled = CC.busy;
  document.getElementById('ccSend').disabled = CC.busy;
}

function ccAddAttachments(files) {
  if (CC.busy) {
    ccAttachmentError('当前消息正在发送，请完成后再添加附件。');
    return;
  }
  ccAttachmentError();
  const supportedExtension = /\.(png|jpe?g|gif|webp|pdf|docx|txt|text|md|markdown|csv|tsv|log|json|xml|ya?ml)$/i;
  const supportedImage = /^image\/(png|jpeg|gif|webp)$/i;
  let total = CC.files.reduce((sum, file) => sum + file.size, 0);
  for (const file of files) {
    if (!supportedExtension.test(file.name) && !supportedImage.test(file.type)) {
      ccAttachmentError('不支持此附件格式：' + file.name);
      continue;
    }
    if (!file.size) {
      ccAttachmentError('附件没有内容：' + file.name);
      continue;
    }
    if (CC.files.length >= 5 || total + file.size > 20 * 1024 * 1024) {
      ccAttachmentError('每次最多添加 5 个附件，合计不超过 20 MB。');
      break;
    }
    CC.files.push(file);
    total += file.size;
  }
  ccRenderAttachments();
}

async function ccSend(text, composer = false) {
  text = String(text || '').trim();
  const files = composer ? CC.files : [];
  if ((!text && !files.length) || CC.busy) return;
  const ta = document.getElementById('ccText');
  if (composer) {
    ta.value = '';
    ccAttachmentError();
  }
  const userMessage = {role: 'user', content: text, attachments: files.map(file => file.name)};
  CC.msgs.push(userMessage);
  CC.busy = true;
  ccRenderAttachments();
  ccRenderMsgs();
  const history = CC.msgs.filter(m => !m.failed && (m.content || m.proposals?.length || m.attachments?.length)).slice(-20).map(m => {
    const notes = (m.proposals || []).map(p => `${CC_ACTION_TEXT[p.action] || p.action}「${p.item_name}」：${p._done || '待用户确认'}`);
    const attachmentNote = m.attachments?.length ? '\n\n附件：' + m.attachments.join('、') : '';
    const content = m.content || (m.attachments?.length ? '请分析附件，生成适用的配置提议。' : '');
    return {role: m.role, content: content + attachmentNote + (notes.length ? `\n\n[提议状态] ${notes.join('；')}` : '')};
  });
  let failed = true;
  try {
    const json = await ccRequestChat({messages: history, project_id: ccProjectId()}, files);
    const proposals = json.data?.proposals || [];
    if (json.code !== 0) {
      CC.msgs.push({role: 'assistant', content: '', error: json.msg || '请求失败', proposals});
      userMessage.failed = proposals.length === 0;
    } else {
      failed = false;
      CC.msgs.push({role: 'assistant', content: json.data?.reply || '', proposals});
    }
  } catch (err) {
    userMessage.failed = true;
    CC.msgs.push({role: 'assistant', content: '', error: err.message});
  } finally {
    if (composer) {
      if (!failed) CC.files = [];
      else if (!ta.value) ta.value = text;
    }
    CC.busy = false;
    ccRenderAttachments();
    ccRenderMsgs();
  }
}

async function ccApply(card) {
  const id = card.dataset.ccProp;
  const p = ccFindProposal(id);
  const secrets = {};
  card.querySelectorAll('[data-cc-secret]').forEach(inp => { if (inp.value.trim()) secrets[inp.dataset.ccSecret] = inp.value.trim(); });
  const confirm2 = card.querySelector('[data-cc-confirm2]');
  const btn = card.querySelector('[data-cc-apply]');
  btn.disabled = true;
  try {
    const { json } = await apiFetch(`/api/config-center/proposals/${encodeURIComponent(id)}/apply`, { method: 'POST', timeout: 60000, body: JSON.stringify({ secrets, confirm: !!(confirm2 ? confirm2.checked : true) }) });
    if (json.code === 0) {
      if (p) { p._done = '已生效'; p._ok = true; }
      ccMarkCard(id, '已生效', true);
      card.querySelectorAll('[data-cc-secret]').forEach(inp => { inp.value = ''; });
      showToast('配置已生效', 'success');
      void ccLoadCatalog();
      if (p && (p.item_id === 'proj.lists' || p.item_id === 'proj.info')) { try { await loadLists(); } catch (_) {} }
    } else {
      btn.disabled = false;
      showToast(json.msg || '确认失败', 'error');
    }
  } catch (err) {
    btn.disabled = false;
    showToast('确认失败：' + err.message, 'error');
  }
}

async function ccDiscard(card) {
  const id = card.dataset.ccProp;
  const p = ccFindProposal(id);
  try { await apiFetch(`/api/config-center/proposals/${encodeURIComponent(id)}/discard`, { method: 'POST' }); } catch (_) {}
  if (p) { p._done = '已取消'; p._ok = false; }
  ccMarkCard(id, '已取消', false);
}

async function ccOpenLogs() {
  const dlg = document.getElementById('ccLogsDialog');
  const body = document.getElementById('ccLogsBody');
  body.innerHTML = '<div class="text-weak cc-pad">加载中…</div>';
  dlg.showModal();
  try {
    const { json } = await apiFetch('/api/config-center/logs');
    const list = json.data?.changes || [];
    body.innerHTML = list.length ? `<table class="member-table cc-logs-table"><thead><tr><th>时间</th><th>操作人</th><th>配置项</th><th>内容</th><th></th></tr></thead><tbody>${list.map(c => `
      <tr><td>${escapeHTML(new Date(c.created_at).toLocaleString('zh-CN', { hour12: false }))}</td><td>${escapeHTML(c.actor_name || c.actor_id)}</td>
      <td>${escapeHTML(c.item_name)}${c.target_key ? '<br><span class="text-weak">' + escapeHTML(c.target_key) + '</span>' : ''}</td>
      <td>${escapeHTML(c.summary)}${c.revert_of ? ' <span class="cc-tag">撤销</span>' : ''}<div class="text-weak cc-log-diff">${(c.diff || []).slice(0, 4).map(d => escapeHTML(d.path)).join('、')}</div></td>
      <td>${c.reverted_by ? '<span class="text-weak">已撤销</span>' : (c.action === 'delete' ? '' : `<button type="button" class="btn btn-secondary btn-sm" data-cc-revert="${escapeHTML(c.id)}">撤销</button>`)}</td></tr>`).join('')}</tbody></table>`
      : '<div class="text-weak cc-pad">还没有通过配置中心做过修改</div>';
  } catch (err) {
    body.innerHTML = `<div class="cc-err cc-pad">加载失败：${escapeHTML(err.message)}</div>`;
  }
}

async function ccRevert(id) {
  try {
    const { json } = await apiFetch(`/api/config-center/logs/${encodeURIComponent(id)}/revert`, { method: 'POST' });
    if (json.code !== 0) { showToast(json.msg || '无法撤销', 'error'); return; }
    document.getElementById('ccLogsDialog').close();
    CC.msgs.push({ role: 'assistant', content: '已生成撤销提议，请核对后确认：', proposals: [json.data.proposal], local: true });
    ccRenderMsgs();
  } catch (err) {
    showToast('撤销失败：' + err.message, 'error');
  }
}

function ccBind() {
  if (CC.bound) return;
  CC.bound = true;
  const form = document.getElementById('ccForm');
  const input = document.getElementById('ccFileInput');
  const box = document.getElementById('ccMsgs');
  form.addEventListener('submit', e => {
    e.preventDefault();
    void ccSend(document.getElementById('ccText').value, true);
  });
  form.addEventListener('paste', e => {
    const files = e.clipboardData?.files;
    if (!files?.length) return;
    e.preventDefault();
    ccAddAttachments(files);
  });
  document.getElementById('ccAttach').addEventListener('click', () => input.click());
  input.addEventListener('change', () => {
    ccAddAttachments(input.files);
    input.value = '';
  });
  document.getElementById('ccFiles').addEventListener('click', e => {
    const button = e.target.closest('[data-cc-remove-file]');
    if (!button || CC.busy) return;
    CC.files.splice(Number(button.dataset.ccRemoveFile), 1);
    ccAttachmentError();
    ccRenderAttachments();
  });
  new ResizeObserver(ccMeasureMessages).observe(box);
  box.addEventListener('load', ccMeasureMessages, true);
  bindSendOnEnter(document.getElementById('ccText'), () => document.getElementById('ccForm').requestSubmit());
  document.getElementById('ccRefresh')?.addEventListener('click', () => void ccLoadCatalog());
  document.getElementById('ccLogsBtn')?.addEventListener('click', () => void ccOpenLogs());
  document.getElementById('ccLogsClose')?.addEventListener('click', () => document.getElementById('ccLogsDialog').close());
  document.getElementById('ccLogsBody')?.addEventListener('click', e => {
    const b = e.target.closest('[data-cc-revert]');
    if (b) void ccRevert(b.dataset.ccRevert);
  });
  document.getElementById('ccCatalog')?.addEventListener('click', e => {
    if (e.target.closest('[data-cc-catalog-retry]')) { void ccLoadCatalog(); return; }
    const ask = e.target.closest('[data-cc-ask]');
    if (ask) {
      const it = CC.items.find(x => x.id === ask.dataset.ccAsk);
      if (it) void ccSend(`「${it.name}」现在是怎么配置的？`);
      return;
    }
    const go = e.target.closest('[data-cc-go]');
    if (go) ccGoSettings(go.dataset.ccGo);
  });
  document.getElementById('ccSuggest')?.addEventListener('click', e => {
    const b = e.target.closest('[data-cc-suggest]');
    if (b) void ccSend(b.dataset.ccSuggest);
  });
  document.getElementById('ccMsgs')?.addEventListener('click', e => {
    const toggle = e.target.closest('[data-cc-fold]');
    if (toggle) {
      const message = CC.msgs[Number(toggle.dataset.ccFold)];
      message.expanded = !message.expanded;
      const content = document.getElementById(toggle.getAttribute('aria-controls'));
      content.classList.toggle('is-folded', !message.expanded);
      toggle.setAttribute('aria-expanded', String(message.expanded));
      toggle.textContent = message.expanded ? '收起' : '展开全文';
      return;
    }
    const card = e.target.closest('[data-cc-prop]');
    if (!card) return;
    if (e.target.closest('[data-cc-apply]')) void ccApply(card);
    else if (e.target.closest('[data-cc-discard]')) void ccDiscard(card);
  });
  document.getElementById('ccMsgs')?.addEventListener('change', e => {
    const c = e.target.closest('[data-cc-confirm2]');
    if (c) c.closest('[data-cc-prop]').querySelector('[data-cc-apply]').disabled = !c.checked;
  });
}

function ccOpen() {
  ccBind();
  ccRenderMsgs();
  void ccLoadCatalog();
}

// 等 pc / PM / 清单缓存辅助就绪后再跑：刷新首屏即可还原视图与左侧清单菜单。
bootUIFromSession();
