'use strict';

const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const readWeb = file => readFileSync(join(__dirname, '../web', file), 'utf8');
const app = readWeb('app.js');
const section = (start, end) => {
  const from = app.indexOf(start);
  const to = app.indexOf(end, from + start.length);
  assert.ok(from >= 0 && to > from);
  return app.slice(from, to);
};

test('发送框保留输入法确认和 Shift+Enter，合成结束后的保护只消费一次', () => {
  let now = 0;
  let sends = 0;
  const listeners = {};
  const input = { addEventListener(type, cb) { listeners[type] = cb; } };
  const ctx = vm.createContext({ performance: { now: () => now } });
  vm.runInContext(section('function bindSendOnEnter', 'async function init'), ctx);
  ctx.bindSendOnEnter(input, () => sends++);
  const key = (props = {}) => {
    let prevented = false;
    listeners.keydown({ key: 'Enter', preventDefault() { prevented = true; }, ...props });
    return prevented;
  };

  assert.equal(key({ isComposing: true }), false);
  assert.equal(key({ keyCode: 229 }), false);
  listeners.compositionstart();
  assert.equal(key(), false);
  assert.equal(sends, 0);
  listeners.compositionend();
  assert.equal(key({ key: 'a' }), false);
  now = 20;
  assert.equal(key(), true);
  assert.equal(sends, 0);
  assert.equal(key(), true);
  assert.equal(sends, 1);

  listeners.compositionstart();
  listeners.compositionend();
  assert.equal(key({ keyCode: 229 }), false);
  assert.equal(key(), true);
  assert.equal(sends, 2);
  listeners.compositionend();
  now += 81;
  assert.equal(key(), true);
  assert.equal(key({ shiftKey: true }), false);
  assert.equal(sends, 3);

  assert.match(app, /bindSendOnEnter\(el\.chatInput, sendMessage\)/);
  assert.match(app, /bindSendOnEnter\(document\.getElementById\('glAssistText'\), glAssistEdit\)/);
  assert.match(app, /bindSendOnEnter\(document\.getElementById\('ccText'\), .*requestSubmit\(\)/);
});

test('筛选搜索重绘保留同一输入框与光标，清空或切换清单重置搜索', async () => {
  let value = '';
  let writes = 0;
  let builds = 0;
  let input;
  const body = {};
  const logic = { classList: { toggle() {} } };
  const clear = {};
  const listeners = {};
  const pop = {
    hidden: false,
    addEventListener(type, cb) { listeners[type] = cb; },
    set innerHTML(html) {
      assert.match(html, /id="glFilterSearchInput"/);
      builds++;
      input = {
        id: 'glFilterSearchInput', selectionStart: 1,
        get value() { return value; },
        set value(next) { value = next; writes++; },
      };
    },
    querySelector(selector) {
      return {
        '#glFilterSearchInput': input, '.gl-filter-body': body, '[data-gl-filter-clear]': clear,
        '[data-gl-filter-logic="and"]': logic, '[data-gl-filter-logic="or"]': logic,
      }[selector];
    },
  };
  const document = {
    activeElement: null,
    getElementById: id => ({ glFilterPop: pop, glFilterSearchInput: input })[id],
  };
  const data = { fields: [{ name: '状态', type: 3, options: ['cd', 'ab', '草稿'] }], records: [] };
  const gl = { id: 'first', data, filters: { 状态: ['cd'] }, filterLogic: 'and', filterSearch: '' };
  const ctx = vm.createContext({
    gl, document, glEditState: {}, escapeHTML: String, glIsButtonField: () => false,
    glHydrateCache: () => data, glFetch: async () => { data.syncing = true; },
  });
  vm.runInContext(section('async function glOpen(id)', 'async function glTriggerStaleSync') +
    section('function glRecordFieldTokens', 'function glRecordMatchesFilters') +
    section('function glResetFilterSearch', 'function glRender(opts') +
    'function glRender() { glRenderFilterPop(gl.data); }\nconst filterPop = document.getElementById("glFilterPop");\n' +
    section("  filterPop?.addEventListener('click'", "  document.getElementById('glActiveFilters')"), ctx);
  ctx.glRenderFilterPop(data);
  const original = input;
  document.activeElement = input;
  const initialWrites = writes;
  for (const text of ['c', 'cd', '草', '草稿']) {
    value = text;
    listeners.input({ target: input, isComposing: true });
    assert.equal(input, original);
    assert.equal(input.value, text);
    assert.equal(input.selectionStart, 1);
    assert.match(body.innerHTML, new RegExp(text === 'c' ? 'cd' : text === '草' ? '草稿' : text));
    assert.doesNotMatch(body.innerHTML, /value="ab"/);
  }
  assert.equal(builds, 1);
  assert.equal(writes, initialWrites);
  assert.equal(clear.hidden, false);

  listeners.click({ stopPropagation() {}, target: { closest: sel => sel === '[data-gl-filter-clear]' ? {} : null } });
  assert.equal(gl.filterSearch, '');
  assert.equal(input.value, '');
  assert.equal(clear.hidden, true);
  assert.match(body.innerHTML, /value="ab"/);
  value = 'cd';
  listeners.input({ target: input });
  await ctx.glOpen('second');
  assert.equal(gl.filterSearch, '');
  assert.equal(input.value, '');
  assert.equal(pop.hidden, true);
  assert.equal(builds, 1);
});

test('消息流与输入框共用桌面和移动端边距，输入框补偿双侧滚动槽', () => {
  const style = readWeb('style.css');
  const mobile = readWeb('mobile.css');
  assert.match(style, /\.chat-body-wrapper\s*\{\s*--chat-inline-padding:\s*24px/);
  assert.match(style, /\.message-stream\s*\{[^}]*padding:\s*24px var\(--chat-inline-padding\) 20px;[^}]*scrollbar-gutter:\s*stable both-edges/);
  assert.match(style, /\.chat-input-panel\s*\{[^}]*padding:\s*10px calc\(var\(--chat-inline-padding\) \+ var\(--chat-scroll-gutter, 0px\)\) 12px;[^}]*border-top:\s*1px solid var\(--border\);[^}]*background:/);
  assert.match(style, /\.input-form\s*\{[^}]*box-shadow:/);
  assert.match(mobile, /\.chat-body-wrapper\s*\{\s*--chat-inline-padding:\s*12px/);
  assert.match(mobile, /\.message-stream\s*\{\s*padding-top:\s*12px;\s*}/);
  assert.match(mobile, /\.chat-input-panel\s*\{\s*padding-bottom:\s*calc\(10px \+ var\(--kb, 0px\)\);\s*}/);
  let update;
  const changes = [];
  const stream = {
    offsetWidth: 800, clientWidth: 788,
    closest: () => ({ style: { setProperty: (...args) => changes.push(args) } }),
  };
  const ctx = vm.createContext({ ResizeObserver: class {
    constructor(cb) { update = cb; }
    observe(element) { assert.equal(element, stream); }
  } });
  vm.runInContext(section('function observeChatScrollbar', 'function autoGrowChatInput'), ctx);
  ctx.observeChatScrollbar(stream);
  update();
  stream.clientWidth = 800;
  update();
  assert.deepEqual(changes, [['--chat-scroll-gutter', '6px'], ['--chat-scroll-gutter', '0px']]);
});
