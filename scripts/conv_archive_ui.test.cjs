'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const { test } = require('node:test');

const html = fs.readFileSync('web/index.html', 'utf8');
const js = fs.readFileSync('web/app.js', 'utf8');
const css = fs.readFileSync('web/style.css', 'utf8');

test('会话归档：右键菜单入口紧挨置顶', () => {
  assert.ok(html.includes('id="convContextArchive"'), 'context menu has archive action');
  assert.ok(html.includes('id="convContextArchiveLabel"'), 'archive label exists');
  const pinIdx = html.indexOf('id="convContextPin"');
  const archIdx = html.indexOf('id="convContextArchive"');
  assert.ok(pinIdx >= 0 && archIdx > pinIdx, 'archive sits after pin');
  assert.ok(js.includes("e.target.closest('#convContextMenu [data-archive-conv]')"), 'archive click wired');
  assert.ok(js.includes("archiveLabel.textContent = conv.archived ? '取消归档' : '归档会话'"), 'label toggles');
});

test('主列表默认过滤已归档，搜索可展示标签', () => {
  assert.ok(js.includes('state.conversations = state.conversations.filter(c => !c.archived)'), 'default filter hides archived');
  assert.ok(js.includes("thread-archived-mark"), 'search/list can show archived mark');
  assert.ok(css.includes('.thread-archived-mark'), 'archived mark styled');
  assert.ok(!html.includes('data-tab="archived"'), 'no archived tab in conv list');
  assert.ok(!/convFilter.*archived|已归档[\s\S]{0,40}conv-filter/i.test(js.slice(0, 5000)), 'no list archived filter tab');
});

test('个人中心已归档会话页签与批量操作', () => {
  assert.ok(html.includes('data-tab="archives"') && html.includes('data-settings-scope="personal"'), 'personal archives tab');
  assert.equal((html.match(/id="settingsPaneArchives"/g) || []).length, 1, 'single archives pane');
  assert.ok(html.includes('id="archivesFilterInput"'), 'keyword filter');
  assert.ok(html.includes('id="archivesBatchUnarchive"'), 'batch unarchive');
  assert.ok(html.includes('id="archivesSelectAll"'), 'select all');
  assert.ok(js.includes('function renderArchivesPane'), 'pane renderer');
  assert.ok(js.includes('function batchUnarchiveSelected'), 'batch handler');
  assert.ok(js.includes('data-archive-open'), 'open conversation action');
  assert.ok(js.includes('escapeHTML(convTitleOf(c))'), 'XSS-escaped titles');
  assert.ok(css.includes('.archives-row'), 'archives layout');
  assert.ok(css.includes('@media (max-width: 720px)'), 'narrow-screen archives layout');
});

test('归档当前会话会切换选中或清空', () => {
  assert.ok(js.includes('showNoConversationState()'), 'clears selection when no next');
  assert.ok(js.includes('await selectConversation(next.id)'), 'selects next unarchived');
  assert.ok(js.includes("/archive`"), 'calls archive API');
});

test('归档页签单行取消归档、全选重置与列表联动刷新', () => {
  assert.ok(js.includes('unBtn.disabled = true') && js.includes("showToast('取消归档失败: '"), 'single unarchive guards button and errors');
  assert.ok(js.includes('all.disabled = total.length === 0') && js.includes('all.checked = total.length > 0 && boxes.length === total.length'), 'select all resets when empty');
  assert.ok(/renderConversationsList\(\);\s*if \(document\.getElementById\('settingsPaneArchives'\)\?\.classList\.contains\('active'\)\)/.test(js), 'filterAndRenderConversations syncs active archives pane');
});
