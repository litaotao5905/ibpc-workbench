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
for(const id of ['insOverviewMetrics','insOverviewCharts','insAISummary','insAICards','insCardsExpand','insFab','insAssistant','insExport']) {
 assert.ok(html.includes('id="'+id+'"'),'required dashboard element '+id);
}
assert.match(css,/\.ins-metrics\{[^}]*grid-template-columns:repeat\(4,minmax\(0,1fr\)\)/,'four compact desktop metrics');
assert.match(css,/#insAICards\.ins-extra-collapsed \.ins-card-extra\{display:none\}/,'extra cards collapsed on screen');
assert.match(css,/@media print[\s\S]*\.ins-card-extra\{display:flex!important\}/,'PDF prints every generated card');
assert.match(css,/\.insights-app\{background:#f7f8fa/,'titanium-grey dashboard');
assert.match(css,/\.ins-fab\{[^}]*width:49px;height:49px/,'round floating icon');
assert.ok(js.includes("if(i>=4)tile.classList.add('ins-card-extra')"),'four-card first-screen preview');
assert.ok(js.includes("summary.classList.add('ins-summary-collapsed')"),'long AI summary is compact');
console.log('Dashboard layout checks passed: nav last, compact cards, restrained palette, PDF detail.');
