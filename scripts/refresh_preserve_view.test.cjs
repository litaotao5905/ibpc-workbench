'use strict';

const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const root = join(__dirname, '..');
const app = readFileSync(join(root, 'web/app.js'), 'utf8');

function extractSlice(startAnchor, endAnchor) {
  const s = app.indexOf(startAnchor);
  assert.ok(s >= 0, `missing anchor: ${startAnchor}`);
  const e = app.indexOf(endAnchor, s);
  assert.ok(e > s, `missing end anchor: ${endAnchor}`);
  return app.slice(s, e);
}

function makeStorage() {
  const map = new Map();
  return {
    getItem: (k) => (map.has(k) ? map.get(k) : null),
    setItem: (k, v) => { map.set(String(k), String(v)); },
    removeItem: (k) => { map.delete(k); },
    clear: () => map.clear(),
    _map: map,
  };
}

function buildUIStateCtx(overrides = {}) {
  const sessionStorage = makeStorage();
  const localStorage = makeStorage();
  const navLists = { innerHTML: '' };
  const settingsTabs = [];
  const settingsPanes = [];
  const scopeNodes = [];
  const bodyClass = new Set();
  const pc = { projectId: '', sub: 'dev', bound: true };
  const PM = { selectedId: '', tab: 'basic', creating: false };
  const state = {
    projects: [],
    currentView: 'tasks',
    currentProject: null,
    sessionUser: { open_id: 'ou_test', role: 'user' },
    selectedTaskId: '',
    selectedConvId: '',
    convFilter: 'all',
    filterScope: 'mine',
    filterStatus: 'all',
    searchQuery: '',
    uiHydrating: false,
    pendingConvRestore: false,
    lists: [],
    uiSettingsTab: '',
  };
  const el = {
    taskStatusFilter: null,
    taskSearchInput: null,
    viewTasks: { classList: { toggle() {} } },
    viewConversations: { classList: { toggle() {} } },
    viewSettings: {
      classList: { contains: () => false, toggle() {} },
      querySelector: () => null,
      querySelectorAll: () => [],
    },
    btnSaveAllSettings: { hidden: true },
  };

  const ctx = {
    state,
    el,
    pc,
    PM,
    UI_STATE_KEY: 'ibpc.uistate.v1',
    UI_VIEWS: new Set(['tasks', 'conversations', 'insights', 'settings', 'project-settings', 'system-settings', 'config-center', 'project-memory', 'no-project']),
    UI_CONV_FILTERS: new Set(['all', 'current', 'general']),
    UI_SCOPES: new Set(['mine', 'all']),
    UI_SETTINGS_TABS: new Set(['feishuAuth', 'projectCfg', 'archives', 'system', 'members', 'ai', 'proxy']),
    UI_PC_SUBS: new Set(['dev', 'prompts', 'skills', 'workspace', 'comm']),
    UI_PROJ_TABS: new Set(['basic', 'members', 'lists', 'links', 'env']),
    DEV_LIST_ID: 'dev',
    PROJ_STORAGE_KEY: 'ibpc_selected_project_id',
    LISTS_CACHE_PREFIX: 'ibpc.lists.v1.',
    GL_NAV_ICON: '<svg></svg>',
    uiBootOpenId: '',
    memoryWorkspace: null,
    glEditState: { listId: '' },
    gl: { id: '', editProjectId: '' },
    sessionStorage,
    localStorage,
    document: {
      body: {
        classList: {
          contains: (c) => bodyClass.has(c),
          add: (...cs) => cs.forEach(c => bodyClass.add(c)),
          remove: (...cs) => cs.forEach(c => bodyClass.delete(c)),
          toggle: (c, on) => { if (on) bodyClass.add(c); else bodyClass.delete(c); },
        },
      },
      querySelector: (sel) => {
        if (sel === '#settingsTabs .settings-tab-btn.active') {
          return settingsTabs.find(t => t.classList._active) || null;
        }
        return null;
      },
      querySelectorAll: (sel) => {
        if (sel === '.scope-btn') return [];
        if (sel === '.sidebar-menu .nav-item') return [];
        if (sel === '#settingsTabs .settings-tab-btn') return settingsTabs;
        if (sel === '#settingsPanesCard .pane') return settingsPanes;
        if (sel === '.pc-subtab') return [];
        if (sel === '#projMgmtTabs .proj-tab-btn') return [];
        if (sel === '#projMgmt .ppane') return [];
        return [];
      },
      getElementById: (id) => {
        if (id === 'navLists') return navLists;
        if (id === 'btnCreateDevelopment') return { hidden: true };
        if (id === 'settingsTitle') return { textContent: '' };
        if (id === 'settingsDescription') return { textContent: '' };
        if (id === 'settingsTabs') return { hidden: false };
        if (id === 'settingsPanesCard') return { hidden: false };
        if (id === 'projMgmtList') return { innerHTML: '' };
        if (id.startsWith('pcSub') || id.startsWith('settingsPane')) return { classList: { add() {}, remove() {}, toggle() {} } };
        return null;
      },
    },
    escapeHTML: (s) => String(s ?? ''),
    setConvFilter() {},
    glCloseEdit() {},
    glCloseAdminForm() {},
    glOpen() {},
    renderTasksTable() {},
    openMemoryWorkspace() {},
    ccOpen() {},
    loadCommChats() {},
    loadAllConversations() {},
    renderTaskDetailSidebar() {},
    renderProjectMgmt() {},
    pmProjects: () => [],
    pcBind() {},
    pcRenderProjects() {},
    pcOpen() {},
    wsResetProject() {},
    clearConvSearch() {},
    insightOpen: null,
    insightLeave: null,
    ...overrides,
  };

  // Minimal helpers copied from app.js via extraction where practical.
  vm.runInContext(`
${extractSlice('function isUIView(v)', 'const UI_CONV_FILTERS')}
const UI_CONV_FILTERS = new Set(['all', 'current', 'general']);
const UI_SCOPES = new Set(['mine', 'all']);
const UI_SETTINGS_TABS = new Set(['feishuAuth', 'projectCfg', 'archives', 'system', 'members', 'ai', 'proxy']);
const UI_PC_SUBS = new Set(['dev', 'prompts', 'skills', 'workspace', 'comm']);
const UI_PROJ_TABS = new Set(['basic', 'members', 'lists', 'links', 'env']);
${extractSlice('function uiOpenId()', 'function normalizeUIState')}
${extractSlice('function normalizeUIState(data, openId)', 'function readStoredUIState')}
${extractSlice('function persistUIState()', 'function clearUIState')}
${extractSlice('function applyUISnapshot(snap, opts = {})', 'function resetUIShell')}
${extractSlice('function bootUIFromSession()', 'function restoreUIPlace')}
function switchView(viewName, opts = {}) {
  if (viewName === 'tasks') viewName = 'list:' + DEV_LIST_ID;
  if (!isUIView(viewName)) return;
  const hasProjects = Array.isArray(state.projects) && state.projects.length > 0;
  if (!opts.skipProjectGuard && !hasProjects && !['no-project', 'settings', 'project-settings', 'system-settings'].includes(viewName)) {
    viewName = 'no-project';
  }
  state.currentView = viewName;
  if ((viewName === 'settings' || viewName.endsWith('-settings')) && el.viewSettings) {
    el.viewSettings.classList.contains = () => true;
  }
}
${extractSlice('function listsCacheKeyFor(openId, projectId)', 'function saveListsCache')}
function renderNavLists() {
  const box = document.getElementById('navLists');
  if (!box) return;
  box.innerHTML = (state.lists || []).map(l => '<btn data-view="list:' + l.id + '">' + l.name + '</btn>').join('');
}
`, vm.createContext(ctx));

  return { ctx, sessionStorage, localStorage, navLists, state, pc, PM, settingsTabs };
}

test('source: skipProjectGuard and early nav list hydrate are wired', () => {
  assert.match(app, /opts\.skipProjectGuard/);
  assert.match(app, /applyUISnapshot\(snap, \{ skipProjectGuard: true \}\)/);
  assert.match(app, /hydrateNavListsFromCache\(/);
  assert.match(app, /function hydrateNavListsFromCache\(/);
  assert.match(app, /settingsTab:/);
  assert.match(app, /pcProjectId:/);
  assert.match(app, /pcSub:/);
  assert.match(app, /projMgmtId:/);
  assert.match(app, /projTab:/);
  assert.match(app, /state\.currentView\.startsWith\('list:'\) && gl\.id !== state\.currentView\.slice\(5\)/);
  assert.match(app, /findSettingsTabBtn\(/);
  assert.match(app, /activateSettingsTabChrome\(/);
});

test('bootUIFromSession keeps conversations/list views when projects empty', () => {
  const { ctx, sessionStorage, state } = buildUIStateCtx();
  sessionStorage.setItem('ibpc.uistate.v1', JSON.stringify({
    openId: 'ou_test',
    view: 'conversations',
    convFilter: 'all',
    filterScope: 'mine',
    filterStatus: 'all',
    searchQuery: '',
    selectedTaskId: '',
    selectedConvId: 'c1',
  }));
  state.projects = [];
  ctx.bootUIFromSession();
  assert.equal(state.currentView, 'conversations');
  assert.equal(state.selectedConvId, 'c1');

  sessionStorage.setItem('ibpc.uistate.v1', JSON.stringify({
    openId: 'ou_test',
    view: 'list:issues',
    convFilter: 'all',
    filterScope: 'mine',
    filterStatus: 'all',
    searchQuery: '',
  }));
  state.currentView = 'tasks';
  ctx.bootUIFromSession();
  assert.equal(state.currentView, 'list:issues');
});

test('bootUIFromSession renders #navLists from lists cache immediately', () => {
  const { ctx, sessionStorage, localStorage, navLists, state } = buildUIStateCtx();
  const lists = [
    { id: 'dev', name: '开发清单', kind: 'development' },
    { id: 'issues', name: '问题清单', kind: 'issues' },
    { id: 'changelog', name: '原型Changelog', kind: 'custom' },
  ];
  localStorage.setItem('ibpc.lists.v1.ou_test:proj_a', JSON.stringify(lists));
  sessionStorage.setItem('ibpc.uistate.v1', JSON.stringify({
    openId: 'ou_test',
    view: 'list:issues',
    projectId: 'proj_a',
    convFilter: 'all',
    filterScope: 'mine',
    filterStatus: 'all',
    searchQuery: '',
  }));
  ctx.bootUIFromSession();
  assert.equal(state.lists.length, 3);
  assert.match(navLists.innerHTML, /问题清单/);
  assert.match(navLists.innerHTML, /原型Changelog/);
  assert.match(navLists.innerHTML, /data-view="list:issues"/);
});

test('normalize/persist/apply round-trip settingsTab pcSub pcProjectId projTab', () => {
  const { ctx, state, pc, PM, settingsTabs, sessionStorage } = buildUIStateCtx();
  const archivesBtn = {
    dataset: { tab: 'archives', settingsScope: 'personal' },
    hidden: false,
    classList: {
      _active: true,
      contains: () => false,
      add() { this._active = true; },
      remove() { this._active = false; },
      toggle() {},
    },
  };
  settingsTabs.push(archivesBtn);
  state.sessionUser = { open_id: 'ou_test', role: 'user' };
  state.currentView = 'settings';
  state.currentProject = { id: 'proj_a' };
  pc.projectId = 'proj_b';
  pc.sub = 'workspace';
  PM.selectedId = 'proj_c';
  PM.tab = 'lists';

  ctx.persistUIState();
  const raw = sessionStorage.getItem('ibpc.uistate.v1');
  const saved = JSON.parse(raw);
  assert.equal(saved.settingsTab, 'archives');
  assert.equal(saved.pcProjectId, 'proj_b');
  assert.equal(saved.pcSub, 'workspace');
  assert.equal(saved.projMgmtId, 'proj_c');
  assert.equal(saved.projTab, 'lists');
  assert.equal(saved.projectId, 'proj_a');

  const snap = ctx.normalizeUIState({
    ...saved,
    settingsTab: 'projectCfg',
    pcProjectId: 'proj_x',
    pcSub: 'skills',
    projMgmtId: 'proj_y',
    projTab: 'members',
    view: 'settings',
  }, 'ou_test');
  assert.equal(snap.settingsTab, 'projectCfg');
  assert.equal(snap.pcSub, 'skills');
  assert.equal(snap.pcProjectId, 'proj_x');
  assert.equal(snap.projTab, 'members');
  assert.equal(snap.projMgmtId, 'proj_y');

  // reject invalid enums
  const bad = ctx.normalizeUIState({
    openId: 'ou_test',
    view: 'settings',
    settingsTab: 'nope',
    pcSub: 'nope',
    projTab: 'nope',
  }, 'ou_test');
  assert.equal(bad.settingsTab, '');
  assert.equal(bad.pcSub, '');
  assert.equal(bad.projTab, '');

  pc.projectId = '';
  pc.sub = 'dev';
  PM.selectedId = '';
  PM.tab = 'basic';
  state.uiSettingsTab = '';
  ctx.applyUISnapshot(snap, { skipProjectGuard: true });
  assert.equal(state.uiSettingsTab, 'projectCfg');
  assert.equal(pc.projectId, 'proj_x');
  assert.equal(pc.sub, 'skills');
  assert.equal(PM.selectedId, 'proj_y');
  assert.equal(PM.tab, 'members');
  assert.equal(state.currentView, 'settings');
});
