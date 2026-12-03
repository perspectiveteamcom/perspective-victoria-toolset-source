// Read-only acceptance of prepared/published UI against supplied real trace IDs.
import {chromium} from '/app/node_modules/playwright/index.mjs';
import {readFile,writeFile} from 'node:fs/promises';
import assert from 'node:assert/strict';
const origin=process.env.GRAFANA_URL;
const prefix=process.env.REPORT_PREFIX || 'live';
const inputs=JSON.parse(await readFile('/out/live-input.json','utf8'));
const browser=await chromium.launch({headless:true});
try {
  const context=await browser.newContext({viewport:{width:1920,height:1200}});
  context.setDefaultTimeout(20000);
  const auth=JSON.parse(await readFile('/auth/auth.json','utf8'));
  assert.equal((await context.request.post(origin+'/login',{data:auth})).status(),200);
  const reports=[];
  for (const {project,traceID} of inputs) {
    const api=`${origin}/jaeger/${project}-traces/api/traces/${traceID}`;
    const raw=(await(await context.request.get(api)).json()).data[0];
    const page=await context.newPage(), errors=[];
    page.on('pageerror',error=>errors.push(error.message));
    await page.goto(`${origin}/jaeger/${project}-traces/trace/${traceID}`);
    if (process.env.MODULE_MANIFEST) {
      const manifest=JSON.parse(await readFile(process.env.MODULE_MANIFEST,'utf8'));
      const modules=Object.keys(manifest.ui_files).filter(p=>/^static\/(Monitor-|QualityMetrics-|DependencyGraph-|input-number-).*\.js$/.test(p));
      assert.equal(modules.length,4);
      await page.evaluate(async urls=>{
        for (const url of urls) await import(url);
      },modules.map(p=>`${origin}/jaeger/${project}-traces/${p}`));
    }
    await page.getByRole('button',{name:/Trace Timeline/}).click();
    await page.getByText('Trace Flamegraph',{exact:true}).click();
    await page.getByTestId('flamegraph-search').waitFor();
    const tree=()=>page.getByTestId('flamegraph-chart').evaluate(el=>{
      const root=[...el.querySelectorAll('g.frame')].find(e=>!e.__data__.parent).__data__;
      const result=[];
      root.eachBefore(d=>result.push({id:d.data.frameId,name:d.data.name,count:d.data.count,
        duration:d.data.duration,value:d.data.value,parent:d.parent?.data.frameId}));
      return result;
    });
    const before=await tree();
    assert.equal(before.filter(n=>n.id!=='0').reduce((n,d)=>n+d.count,0),raw.spans.length);
    const table=await page.getByTestId('flamegraph-table').innerText();
    await page.getByTestId('flamegraph-navigation').getByText('Calls',{exact:true}).click();
    const calls=await tree();
    const invariant=items=>items.map(({value,...item})=>item);
    assert.deepEqual(invariant(calls),invariant(before));
    assert.equal(calls[0].value,raw.spans.length);
    assert(calls.every(n=>n.value>0));
    assert.equal(await page.getByTestId('flamegraph-table').innerText(),table);
    const report={project,traceID,spans:raw.spans.length,groups:before.length-1,
      zero_duration_groups:before.filter(n=>n.duration===0).length,terms:[]};
    for (const term of ['PDO','redis']) {
      const matched=calls.filter(n=>n.name.toLowerCase().includes(term.toLowerCase()));
      const count=raw.spans.filter(s=>s.operationName.toLowerCase().includes(term.toLowerCase())).length;
      assert.equal(matched.reduce((n,d)=>n+d.count,0),count);
      await page.getByTestId('flamegraph-search').fill(term);
      await page.locator('#observability-span-count').filter({hasText:`${count.toLocaleString('en-US')} / ${raw.spans.length.toLocaleString('en-US')} spans match`}).waitFor();
      for (let i=0;i<matched.length;i++) {
        await page.getByTestId('flamegraph-next-match').click();
        await page.getByTestId('flamegraph-match-position').filter({hasText:`${i+1} / ${matched.length} matching groups`}).waitFor();
        await page.waitForFunction(id=>[...document.querySelectorAll('g.frame')].some(e=>
          e.__data__.data.frameId===id && e.getBoundingClientRect().width>300 && e.getBoundingClientRect().height>0),matched[i].id);
        if(i===0) {
          await page.waitForTimeout(350);
          await page.screenshot({path:`/out/${prefix}-${project}-${term}.png`,fullPage:true});
        }
      }
      report.terms.push({term,spans:count,groups:matched.length,all_groups_zoomable:true});
      await page.getByTestId('flamegraph-show-full').click();
      assert.equal(await page.getByTestId('flamegraph-search').inputValue(),term);
      await page.getByTestId('flamegraph-scope').filter({hasText:'Full trace'}).waitFor();
      await page.waitForFunction(()=>[...document.querySelectorAll('g.frame')].every(e=>
        !e.__data__.data.hide && !e.__data__.data.fade && e.getBoundingClientRect().width>0));
      await page.getByTestId('flamegraph-next-match').click();
      await page.getByTestId('flamegraph-collapse').click();
      await page.getByTestId('flamegraph-search').fill('');
      await page.getByTestId('flamegraph-scope').filter({hasText:'Full trace'}).waitFor();
      await page.waitForFunction(()=>[...document.querySelectorAll('g.frame')].every(e=>
        !e.__data__.data.hide && !e.__data__.data.fade && e.getBoundingClientRect().width>0));
      assert.deepEqual(invariant(await tree()),invariant(before));
    }
    report.full_tree_after_search_clear=true;
    report.full_tree_after_collapse=true;
    report.explicit_full_trace_preserves_search=true;
    await page.screenshot({path:`/out/${prefix}-${project}-full.png`,fullPage:true});
    await page.getByTestId('flamegraph-navigation').getByText('Duration',{exact:true}).click();
    assert.deepEqual(await tree(),before);
    assert.equal(await page.getByTestId('flamegraph-table').innerText(),table);
    // Storage may return the same spans in a different order after compaction.
    // Compare by ID; keep every span field strict and failures bounded in size.
    const rawAfter=(await(await context.request.get(api)).json()).data[0];
    const {spans:beforeSpans,...beforeMetadata}=raw;
    const {spans:afterSpans,...afterMetadata}=rawAfter;
    assert.deepEqual(afterMetadata,beforeMetadata);
    assert.equal(afterSpans.length,beforeSpans.length);
    assert.equal(new Set(afterSpans.map(s=>s.spanID)).size,afterSpans.length);
    const spansById=new Map(beforeSpans.map(s=>[s.spanID,s]));
    for(const span of afterSpans) assert.deepEqual(span,spansById.get(span.spanID));
    assert.deepEqual(errors,[]);
    await page.close();reports.push(report);
    console.log(JSON.stringify(report));
  }
  await writeFile(`/out/${prefix}-report.json`,JSON.stringify({status:'passed',read_only:true,reports},null,2));
} finally {await browser.close();}
