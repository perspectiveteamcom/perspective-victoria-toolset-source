import {readFile,writeFile} from 'node:fs/promises';
import assert from 'node:assert/strict';
import {chromium} from '/app/node_modules/playwright/index.mjs';

const origin=process.env.GRAFANA_URL, id='6'.padStart(32,'0');
const browser=await chromium.launch({headless:true});
try {
  const ctx=await browser.newContext({viewport:{width:1600,height:1100}});
  ctx.setDefaultTimeout(15000);
  assert.equal((await ctx.request.post(origin+'/login',{data:JSON.parse(await readFile('/out/auth.json','utf8'))})).status(),200);
  const page=await ctx.newPage(), failures=[];
  page.on('pageerror',error=>failures.push(error.message));
  const api=origin+'/jaeger/a-traces/api/traces/'+id;
  const raw=(await(await ctx.request.get(api)).json()).data[0];
  assert.equal(raw.spans.length,16);
  await page.goto(origin+'/jaeger/a-traces/trace/'+id);
  await page.getByRole('button',{name:/Trace Timeline/}).click();
  await page.getByText('Trace Flamegraph',{exact:true}).click();
  const search=page.getByTestId('flamegraph-search');
  const next=page.getByTestId('flamegraph-next-match'), previous=page.getByTestId('flamegraph-previous-match');
  const position=page.getByTestId('flamegraph-match-position');
  await search.waitFor();
  const tree=()=>page.getByTestId('flamegraph-chart').evaluate(el=>{
    const root=[...el.querySelectorAll('g.frame')].find(e=>!e.__data__.parent)?.__data__;
    return root.descendants().map(d=>({name:d.data.name,count:d.data.count,duration:d.data.duration,
      id:d.data.frameId,value:d.data.value,parent:d.parent?.data.frameId,
      subtreeCount:d.data.subtreeCount}));
  });
  const before=await tree();
  assert.equal(before.filter(n=>n.id!=='0').reduce((n,d)=>n+d.count,0),raw.spans.length);
  const invariant=rows=>rows.map(({value,...d})=>d).sort((a,b)=>a.id.localeCompare(b.id));
  // No query: match navigation is disabled. No text matching: also disabled.
  assert(await next.isDisabled());
  await search.fill('no-such-operation');assert(await next.isDisabled());
  await search.fill('PDO');
  await page.locator('#observability-span-count').filter({hasText:'5 / 16 spans match'}).waitFor();
  await position.filter({hasText:'0 / 3 matching groups'}).waitFor();
  const focused=[];
  for(let index=1;index<=3;index++) {
    await next.click();await position.filter({hasText:`${index} / 3 matching groups`}).waitFor();
    await page.waitForFunction(()=>[...document.querySelectorAll('g.frame')].some(e=>
      e.__data__.data.name.includes('PDO') && !e.__data__.data.fade && e.getBoundingClientRect().width>300));
    await page.waitForTimeout(350);
    focused.push(await page.evaluate(()=>[...document.querySelectorAll('g.frame')].filter(e=>
      e.__data__.data.name.includes('PDO') && !e.__data__.data.fade && e.getBoundingClientRect().width>300).map(e=>e.__data__.data.frameId)));
  }
  assert.equal(new Set(focused.flat()).size,3,'Navigation must reach each call path');
  await next.click();await position.filter({hasText:'1 / 3 matching groups'}).waitFor();
  await previous.click();await position.filter({hasText:'3 / 3 matching groups'}).waitFor();
  // Zero-duration frames cannot be zoomed in a time graph: navigation selects Calls explicitly.
  await search.fill('Redis.clearLastError');
  await next.click();await position.filter({hasText:'1 / 2 matching groups'}).waitFor();
  assert(await page.getByTestId('flamegraph-width-calls').isChecked());
  await page.waitForFunction(()=>[...document.querySelectorAll('g.frame')].some(e=>
    e.__data__.data.name.includes('Redis.clearLastError') && e.__data__.data.duration===0 && e.getBoundingClientRect().width>300));
  const calls=await tree();assert.deepEqual(invariant(calls),invariant(before),'Call mode changed durations/counts/ancestry');
  assert.equal(calls.find(n=>n.id==='0').value,16,'Virtual root must not count as a span');
  assert(calls.every(n=>n.value===n.subtreeCount && n.value>0));
  await next.click();await position.filter({hasText:'2 / 2 matching groups'}).waitFor();
  await page.waitForTimeout(350);
  // Collapse and then navigate to a group in the other branch of the full trace.
  await page.getByRole('button',{name:'Collapse nodes above',exact:true}).click();
  await next.click();await position.filter({hasText:'1 / 2 matching groups'}).waitFor();
  await page.getByRole('button',{name:'Reset View',exact:true}).click();
  await page.getByTestId('flamegraph-navigation').getByText('Duration',{exact:true}).click();
  assert.deepEqual(await tree(),before,'Returning to Duration must restore original weights');
  // Table counts/timings do not depend on graph width mode.
  const tableBefore=await page.getByTestId('flamegraph-table').innerText();
  await page.getByTestId('flamegraph-navigation').getByText('Calls',{exact:true}).click();
  assert.equal(await page.getByTestId('flamegraph-table').innerText(),tableBefore);
  const full=async()=>{
    await page.getByTestId('flamegraph-scope').filter({hasText:'Full trace · 16 recorded spans'}).waitFor();
    await page.waitForFunction(()=>[...document.querySelectorAll('g.frame')].every(e=>
      !e.__data__.data.hide && !e.__data__.data.fade && e.getBoundingClientRect().width>0));
    assert.deepEqual(invariant(await tree()),invariant(before));
  };
  // Clearing/changing a search must undo previous zoom visibility, not merely
  // remove its highlights while leaving most of the trace hidden.
  await search.fill('PDO');await next.click();
  await page.getByTestId('flamegraph-scope').filter({hasText:'Focused branch'}).waitFor();
  await search.fill('');await full();
  await search.fill('PDO');await next.click();
  await page.getByTestId('flamegraph-show-full').click();await full();
  assert.equal(await search.inputValue(),'PDO','Show full trace must preserve the search');
  await next.click();await page.getByTestId('flamegraph-collapse').click();
  await search.fill('Redis');await full();
  await next.click();await page.getByTestId('flamegraph-collapse').click();
  await page.getByTestId('flamegraph-show-full').click();await full();
  await next.click();
  await page.getByTestId('flamegraph-table').locator('tbody tr[data-row-key]').first().click();
  await full();
  await search.fill('');await full();
  await page.getByText('Table',{exact:true}).click();
  await page.getByText('Both',{exact:true}).click();await full();
  await search.fill('Redis');await next.click();
  await page.setViewportSize({width:1200,height:900});
  await page.waitForTimeout(400);
  await page.screenshot({path:'/out/flamegraph-calls.png',fullPage:true});
  const ordered=trace=>({...trace,spans:[...trace.spans].sort((a,b)=>a.spanID.localeCompare(b.spanID))});
  assert.deepEqual(ordered((await(await ctx.request.get(api)).json()).data[0]),ordered(raw),'Backend spans changed');
  assert.deepEqual(failures,[]);
  await writeFile('/out/flamegraph-report.json',JSON.stringify({status:'passed',spans:16,
    pdo:5,redis:7,zero_duration:6,group_navigation:true,zero_duration_auto_calls:true,
    unchanged_durations_counts_parents:true,unchanged_table:true,unchanged_backend:true,reset:true,
    search_clear_restores_full_tree:true,search_change_restores_full_tree:true,
    collapsed_tree_restores_all_branches:true,explicit_full_trace_preserves_search:true,
    row_selection_restores_tree:true,scope_indicator:true},null,2));
  console.log('PASS flamegraph: short/zero-time spans, count widths, all matching branches, reset, table and original data preserved');
} finally {await browser.close();}
