// Read-only checks against an installed central instance. Login credentials are
// supplied in a private JSON file, never printed or put into command arguments.
import {readFile, writeFile} from 'node:fs/promises';
import assert from 'node:assert/strict';

const {chromium} = await import(process.env.PLAYWRIGHT_MODULE_PATH || '../../tools/browser/node_modules/playwright/index.mjs');

const origin = process.env.GRAFANA_URL || 'http://127.0.0.1:3000';
const uid = process.env.JAEGER_DATASOURCE_UID;
const service = process.env.JAEGER_SERVICE;
const details = process.env.JAEGER_TRACE_MANIFEST
    ? JSON.parse(await readFile(process.env.JAEGER_TRACE_MANIFEST, 'utf8'))
    : (process.env.JAEGER_DETAIL_TRACE_ID ? [{trace_id:process.env.JAEGER_DETAIL_TRACE_ID, searches:['PDO']}] : []);
const report = {status:'running', traces:[]};
assert(uid && service && process.env.GRAFANA_AUTH_FILE, 'Supply datasource, service and auth file');
const browser = await chromium.launch({headless:true});
try {
    const context = await browser.newContext();
    const anonymous = await context.request.get(`${origin}/jaeger/${uid}/api/services`);
    assert.equal(anonymous.status(), 401, 'Anonymous trace access was allowed');
    assert.equal((await context.request.get(`${origin}/jaeger/${uid}/search`)).status(), 401, 'Anonymous UI access was allowed');
    const auth = JSON.parse(await readFile(process.env.GRAFANA_AUTH_FILE, 'utf8'));
    assert.equal((await context.request.post(origin + '/login', {data:auth})).status(), 200, 'Grafana login failed');
    const api = `${origin}/jaeger/${uid}/api/`;
    const services = await (await context.request.get(api+'services')).json();
    assert(services.data.includes(service), 'Expected tenant service is missing');
    const query = new URLSearchParams({service, limit:'5', start:String((Date.now()-7*86400000)*1000), end:String(Date.now()*1000)});
    const traces = await (await context.request.get(api+'traces?'+query)).json();
    assert(traces.data?.length >= 2, 'Need two recorded traces for UI comparison checks');
    const [first] = [...traces.data].sort((a,b)=>a.spans.length-b.spans.length);
    assert.equal((await context.request.post(api+'traces', {data:{}})).status(), 403, 'UI accepted a write method');
    const page = await context.newPage();
    // The adapter is part of the module entry point, not an independently
    // loaded classic script. A blocked legacy script must not break discovery.
    await page.route('**/compat.js*', route=>route.abort());
    const failures = [];
    const unadapted = [];
    page.on('request', request=>{
        if (/\/api\/v3\/(services|operations|trace-summaries)(?:\?|$)/.test(request.url())) unadapted.push(request.url());
    });
    page.on('pageerror', e=>failures.push(e.message));
    page.on('response', r=>{
        const path = new URL(r.url()).pathname;
        if (r.status()>=400 && (path.startsWith('/jaeger/') || path==='/api/ds/query')) failures.push(`${r.status()} ${path}`);
    });
    // Full UI uses the same authenticated route and supports direct deep links.
    await page.goto(`${origin}/jaeger/${uid}/trace/${first.traceID}`);
    await page.getByRole('button', {name:/Trace Timeline/}).click({timeout:30000});
    await page.getByText('Trace Graph', {exact:true}).first().click();
    await page.locator('button.AltViewOptions').filter({hasText:'Trace Graph'}).waitFor({timeout:30000});
    await page.waitForTimeout(1000);
    assert((await page.locator('svg').count())>0, 'Trace graph did not render');
    await page.reload();
    await page.locator('button.AltViewOptions').filter({hasText:'Trace Timeline'}).waitFor({timeout:30000});
    // Exercise the v3 search contract through the actual UI (VictoriaTraces is v2).
    const searchQuery=new URLSearchParams({service,limit:'5',start:String((Date.now()-7*86400000)*1000),end:String(Date.now()*1000)});
    await page.goto(`${origin}/jaeger/${uid}/search?${searchQuery}`);
    await page.locator('a[href*="/trace/"]').first().waitFor({timeout:30000});
    // Manifest fixtures require discovery of their fresh traces. An explicitly
    // supplied live detail ID can legitimately be older than the search page.
    const discoveryDetails=details.filter(d=>d.root_operation || d.span_ids);
    if (discoveryDetails.length) {
        const discoveryQuery=new URLSearchParams({'query.serviceName':service,'query.searchDepth':'100',
            'query.startTimeMin':new Date(Date.now()-86400000).toISOString(),'query.startTimeMax':new Date().toISOString()});
        const discovered=await page.evaluate(async url=>await(await fetch(url)).json(),api+'v3/trace-summaries?'+discoveryQuery);
        report.discovery_summaries=[];
        for (const detail of discoveryDetails) {
            const summary=discovered.summaries?.find(s=>s.traceId===detail.trace_id);
            assert(summary,'Actual trace is absent from discovery');
            if (detail.root_operation) assert.equal(summary.rootOperationName,detail.root_operation,'Discovery mislabels the request root');
            if (detail.span_ids) assert.equal(summary.spanCount,detail.span_ids.length,'Discovery count omits spans');
            report.discovery_summaries.push(summary);
        }
    }
    for (const detail of details) {
        const id=detail.trace_id;
        const raw=(await (await context.request.get(api+'traces/'+id)).json()).data[0];
        assert.equal(raw.traceID,id,'Detail endpoint returned a different trace');
        if (detail.span_ids) assert.deepEqual(raw.spans.map(s=>s.spanID).sort(), [...detail.span_ids].sort(), 'Detail endpoint lost spans');
        const traceReport={trace_id:id,spans:raw.spans.length,searches:[]};
        await page.goto(`${origin}/jaeger/${uid}/trace/${id}`);
        await page.getByRole('button',{name:/Trace Timeline/}).click({timeout:30000});
        await page.getByText('Trace Flamegraph',{exact:true}).click();
        const displayed=(await page.evaluate(async url=>await(await fetch(url)).json(),api+'traces/'+id)).data[0];
        const structure=t=>t.spans.map(({operationName,tags,...s})=>s).sort((a,b)=>a.spanID.localeCompare(b.spanID));
        assert.deepEqual(structure(displayed),structure(raw),'Naming changed spans, ancestry or timing');
        for (const term of detail.searches || ['PDO']) {
            const matching=displayed.spans.filter(s=>((displayed.processes?.[s.processID]?.serviceName || '')+': '+s.operationName).toLowerCase().includes(term.toLowerCase()));
            const expected=matching.length;
            assert(expected>0,`Detailed regression trace has no matches for ${term}`);
            await page.getByTestId('flamegraph-search').fill(term);
            await page.waitForFunction(({expected,total})=>document.querySelector('#observability-span-count')?.textContent===`${expected.toLocaleString('en-US')} / ${total.toLocaleString('en-US')} spans match`, {expected,total:raw.spans.length});
            const table=page.getByTestId('flamegraph-table');
            // Count actual operations instead of requiring one provider's spelling.
            await page.waitForFunction(expected=>{
                const rows=[...document.querySelectorAll('[data-testid="flamegraph-table"] tbody tr[data-row-key]')];
                return rows.length>0 && rows.reduce((n,row)=>n+Number(row.querySelectorAll('td')[1]?.textContent.replaceAll(',','')),0)===expected;
            },expected);
            const rows=await table.locator('tbody tr[data-row-key]').all();
            let count=0;for(const row of rows) count+=Number((await row.locator('td').nth(1).innerText()).replaceAll(',',''));
            assert.equal(count,expected,`Flamegraph table loses matching calls for ${term}`);
            await page.waitForFunction(()=>[...document.querySelectorAll('g.frame rect')].some(e=>getComputedStyle(e).fill==='rgb(230, 0, 230)'));
            traceReport.searches.push({term,expected,table_count:count,graph_highlighted:true});
        }
        assert.equal(await page.getByText('Critical path could not be computed for this trace.',{exact:true}).count(),0,'Large trace critical path failed');
        if(process.env.JAEGER_SCREENSHOT) {
            await page.mouse.move(20,500);
            await page.waitForTimeout(300);
            await page.screenshot({path:process.env.JAEGER_SCREENSHOT});
        }
        await page.getByTestId('flamegraph-search').fill('definitely-no-such-operation');
        await page.waitForFunction(()=>document.querySelector('#observability-span-count')?.textContent.startsWith('0 / '));
        report.traces.push(traceReport);
    }
    assert.deepEqual(unadapted, [], 'An unadapted v3 request reached the backend');
    assert.deepEqual(failures, [], 'Jaeger browser/API errors');
    report.status='passed';
    report.authenticated_standalone=true;
    report.discovery=true;
    report.anonymous_and_write_rejected=true;
    console.log('PASS Jaeger: full-trace flamegraph counts/highlights, large-trace critical path, authenticated standalone search without a separate adapter script, trace detail, graph, deep-link reload, anonymous and write rejection');
    await context.close();
} catch (error) {
    report.status='failed';report.error=String(error);
    throw error;
} finally {
    if(process.env.JAEGER_REPORT_FILE) await writeFile(process.env.JAEGER_REPORT_FILE,JSON.stringify(report,null,2)+'\n');
    await browser.close();
}
