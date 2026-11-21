'use strict';
const fs=require('node:fs');
const assert=require('node:assert/strict');
const html=fs.readFileSync('web/index.html','utf8');
const css=fs.readFileSync('web/insights.css','utf8');
const js=fs.readFileSync('web/insights.js','utf8');
const nav=html.match(/<nav class="sidebar-menu">([\s\S]*?)<\/nav>/)?.[1];
assert.ok(nav,'sidebar menu exists');
const names=[...nav.matchAll(/data-view="([^"]+)"/g)].map(x=>x[1]);
assert.equal(names.filter(n=>n==='insights').length,1,'AI entry occurs once');
assert.equal(names.at(-1),'insights','AI insights must be last workspace menu item');
for(const id of ['insLensSwitcher','insReportHealth','insOverviewMetrics','insOverviewCharts','insAISummary','insAICards','insActions','insFab','insAssistant','insExport']) {
 assert.ok(html.includes('id="'+id+'"'),'required dashboard element '+id);
}
assert.ok(html.indexOf('id="insAISummary"')<html.indexOf('id="insOverviewMetrics"'),'AI brief appears before the KPIs');
assert.deepEqual([...html.matchAll(/data-ins-lens="([^"]+)"/g)].map(x=>x[1]),['exec','pm','dev']);
assert.match(css,/\.ins-metrics\{[^}]*grid-template-columns:repeat\(4,minmax\(0,1fr\)\)/,'four desktop metrics');
assert.match(css,/\.ins-bento\{[^}]*grid-template-columns:minmax\(0,8fr\) minmax\(0,4fr\)/,'desktop bento uses an 8:4 split');
assert.match(css,/\.ins-cards\{[^}]*grid-template-columns:repeat\(2,minmax\(0,1fr\)\)/,'two AI card columns');
for(const rule of css.matchAll(/[^{}]*(?:\.ins-card-text|\.ins-card-list)[^{}]*\{([^}]*)\}/g)){
 assert.doesNotMatch(rule[1],/max-height|overflow\s*:\s*(auto|scroll|hidden)/,'card text and lists print and display in full');
}
assert.match(css,/@media print[\s\S]*#viewInsights \.ins-insights-main\{overflow:visible!important;height:auto!important/,'PDF uses full report height');
assert.match(css,/@media print[\s\S]*#viewInsights \.ins-action\b[^}]*break-inside:avoid/,'PDF keeps each action together');
assert.match(css,/@media print[\s\S]*\.ins-action-button\{display:none!important\}/,'PDF hides interactive controls');
assert.match(css,/\.ins-fab\{[^}]*width:49px;height:49px/,'round floating icon');
assert.match(js,/function insSwitchLens\(lens\)\{[\s\S]*?\+\+INS\.generation;[\s\S]*?insStartBrief\(\)/,'lens switch invalidates earlier analysis and starts a new brief');
assert.match(js,/JSON\.stringify\(\{text:question,context,lens:INS\.lens\}\)/,'AI requests include the selected lens');
assert.match(js,/window\.print\(\)/,'PDF export uses the browser print layout');
console.log('Insights layout checks passed: nav last, hero first, role bento, full cards, PDF detail.');
