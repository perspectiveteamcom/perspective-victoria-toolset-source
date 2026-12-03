import {readFile,writeFile} from 'node:fs/promises';
import assert from 'node:assert/strict';
const {chromium}=await import('/app/node_modules/playwright/index.mjs');
const origin=process.env.GRAFANA_URL;
const browser=await chromium.launch({headless:true});
try {
    const ctx=await browser.newContext();
    const auth=JSON.parse(await readFile('/out/auth.json','utf8'));
    assert.equal((await ctx.request.get(origin+'/jaeger/a-traces/api/metadata/query?query=*')).status(),401);
    assert.equal((await ctx.request.post(origin+'/login',{data:auth})).status(),200);
    const page=await ctx.newPage(), failures=[];
    page.on('pageerror',e=>failures.push(e.message));
    page.on('response',r=>{if(r.status()>=400 && new URL(r.url()).pathname.startsWith('/jaeger/')) failures.push(r.status());});
    await page.goto(origin+'/jaeger/a-traces/search?service=shop-magento');
    await page.waitForFunction(()=>document.querySelector('#jaeger-ui-root')?.textContent.length>50);
    const api=origin+'/jaeger/a-traces/api/';
    const fetchJson=url=>page.evaluate(async url=>{const r=await fetch(url);if(!r.ok)throw new Error('HTTP '+r.status);return r.json();},url);
    const ops=(await fetchJson(api+'v3/operations?service=shop-magento')).operations.map(x=>x.name);
    const stored=(await fetchJson(api+'services/shop-magento/operations')).data
        .map(op=>typeof op==='string' ? op : op.name).sort();
    assert(stored.length>0);
    assert.deepEqual(ops.sort(),stored);
    assert.deepEqual(failures,[]);
    await writeFile('/out/naming-report.json',JSON.stringify({operations:ops.length}));
} finally {await browser.close();}
