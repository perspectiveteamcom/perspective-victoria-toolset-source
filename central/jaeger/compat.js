// Jaeger 2.22 discovery uses v3; detail/comparison still use Jaeger JSON.
// Every underlying read still uses Grafana's authenticated tenant datasource.
(() => {
    'use strict';
    const original = window.fetch.bind(window);
    const api = new URL('api/', document.baseURI);
    const traces = new Map();
    const ns = us => (BigInt(Math.trunc(us)) * 1000n).toString();
    const traceId = id => id.padStart(32, '0').toLowerCase();
    const tags = values => Object.fromEntries((values || []).map(t => [t.key, t.value]));
    const response = data => new Response(JSON.stringify(data), {headers:{'Content-Type':'application/json'}});
    const fail = message => new Response(JSON.stringify({error:message}), {status:502});
    // These are actual PHP stack snapshots captured on each SQL call, not
    // timed spans. Aggregate SQL time only; do not invent method durations.
    function sqlCallerTree(trace) {
        const node = name => ({name, count:0, duration:0, children:new Map(), queries:[]});
        const root = node('SQL callers');
        for (const span of trace.spans || []) {
            const attributes = tags(span.tags), stack = attributes['magento.sql.call_stack'];
            if (!span.operationName?.startsWith('SQL:') || typeof stack !== 'string' || !stack) continue;
            const frames = stack.split('\n').filter(Boolean).reverse();
            if (!frames.length) continue;
            let current = root;
            current.count++; current.duration += Number(span.duration) || 0;
            for (const frame of frames) {
                if (!current.children.has(frame)) current.children.set(frame, node(frame));
                current = current.children.get(frame);
                current.count++; current.duration += Number(span.duration) || 0;
            }
            current.queries.push({name:span.operationName, id:span.spanID,
                duration:Number(span.duration) || 0, query:attributes['db.query.text'] || ''});
        }
        return root;
    }
    if (typeof module !== 'undefined' && module.exports) module.exports = {sqlCallerTree};

    function sqlCallerPanel(trace) {
        const tree = sqlCallerTree(trace);
        if (!tree.count) return null;
        const panel = document.createElement('details');
        panel.id = 'observability-sql-callers';
        panel.style.cssText = 'margin:8px 12px;padding:8px 12px;border:1px solid #aaa;max-height:60vh;overflow:auto';
        const title = document.createElement('summary');
        title.textContent = `SQL call stacks (${tree.count.toLocaleString()} queries)`;
        panel.append(title);
        const info = document.createElement('p');
        info.textContent = 'Actual PHP stacks at SQL execution. Times below are cumulative SQL time, not method duration.';
        panel.append(info);
        function branch(parent, item) {
            const details = document.createElement('details');
            const summary = document.createElement('summary');
            summary.textContent = `${item.name} · ${item.count.toLocaleString()} SQL · ${(item.duration / 1000).toFixed(2)} ms SQL`;
            details.append(summary); details.style.marginLeft = '1em'; parent.append(details);
            details.addEventListener('toggle', () => {
                if (!details.open || details.dataset.rendered) return;
                details.dataset.rendered = 'true';
                for (const child of [...item.children.values()].sort((a,b) => b.duration-a.duration)) branch(details, child);
                for (const query of item.queries) {
                    const leaf = document.createElement('details'), label = document.createElement('summary');
                    label.textContent = `${query.name} · ${(query.duration / 1000).toFixed(2)} ms · span ${query.id}`;
                    leaf.append(label); leaf.style.marginLeft = '1em';
                    const link = document.createElement('a'), url = new URL(location.href);
                    url.searchParams.set('uiFind', query.id);
                    link.href = url.toString(); link.textContent = 'Find this recorded span in the trace';
                    leaf.append(link);
                    const sql = document.createElement('pre'); sql.textContent = query.query || '(query text unavailable)';
                    sql.style.whiteSpace = 'pre-wrap'; leaf.append(sql); details.append(leaf);
                }
            });
        }
        panel.addEventListener('toggle', () => {
            if (!panel.open || panel.dataset.rendered) return;
            panel.dataset.rendered = 'true';
            for (const child of [...tree.children.values()].sort((a,b) => b.duration-a.duration)) branch(panel, child);
        });
        return panel;
    }
    function present(trace) {
        for (const span of trace.spans || []) {
            const attributes=tags(span.tags);
            let name=span.operationName;
            const path=attributes['url.path'];
            if (typeof path === 'string' && path.startsWith('/') && path.length <= 2048
                && !/[\u0000-\u001f\u007f]/.test(path) && !name.endsWith(' · '+path)) {
                name += ' · '+path;
            }
            if (name !== span.operationName) {
                (span.tags ||= []).push({key:'observability.original_operation',type:'string',value:span.operationName});
                span.operationName=name;
            }
        }
        return trace;
    }
    async function searchWindow(params, request, budget, depth=0) {
        if (--budget.remaining < 0) return fail('Trace search exceeded its retry budget; narrow the time range or add filters.');
        const r=await original(new Request(new URL('traces?'+params,api),request));
        if (r.ok || r.status !== 400) return r;
        const error=await r.clone().text();
        if (!/cannot calculate .*requires more than .*memory/s.test(error)) return r;
        const start=Number(params.get('start')), end=Number(params.get('end'));
        if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || end-start<=1000000 || depth>=20) return r;
        budget.split=true;
        const middle=Math.floor((start+end)/2), limit=Number(params.get('limit')) || 20;
        const newer=new URLSearchParams(params);newer.set('start',String(middle));
        const recent=await searchWindow(newer,request,budget,depth+1);
        if (!recent.ok) return recent;
        const a=await recent.json();
        if (a.errors?.length || (a.data || []).length>=limit) return response(a);
        const older=new URLSearchParams(params);older.set('end',String(middle));
        const previous=await searchWindow(older,request,budget,depth+1);
        if (!previous.ok) return previous;
        const b=await previous.json();
        if (b.errors?.length) return response(b);
        // Newest windows first, deduplicating traces which cross a boundary.
        const found=new Map();
        for (const trace of [...(a.data || []),...(b.data || [])]) {
            if (!found.has(traceId(trace.traceID))) found.set(traceId(trace.traceID),trace);
        }
        return response({data:[...found.values()].slice(0,limit),errors:null});
    }
    async function search(params, request) {
        const budget={remaining:128,split:false};
        const r=await searchWindow(params,request,budget);
        if (!r.ok) return r;
        const json=await r.json();
        if (json.errors?.length) return fail(json.errors.map(e=>e.msg || String(e)).join('; '));
        const found=new Map();
        for (const trace of json.data || []) found.set(traceId(trace.traceID),present(trace));
        let data=[...found.values()].sort((a,b)=>Number(BigInt(summary(b).minStartTimeUnixNano)-BigInt(summary(a).minStartTimeUnixNano)));
        data=data.slice(0,Number(params.get('limit')) || 20);
        if (budget.split) {
            // A window boundary can cut a long trace. Fetch complete details by
            // ID before computing summaries; never present a partial span set.
            const complete=[];
            for (let i=0;i<data.length;i+=4) {
                const replies=await Promise.all(data.slice(i,i+4).map(t=>original(new Request(new URL('traces/'+traceId(t.traceID),api),request))));
                for (const r of replies) {
                    if (!r.ok) return r;
                    const json=await r.json();
                    if (json.errors?.length || !json.data?.length) return fail('Cannot load complete trace details after search retry.');
                    complete.push(...json.data.map(present));
                }
            }
            data=complete.sort((a,b)=>Number(BigInt(summary(b).minStartTimeUnixNano)-BigInt(summary(a).minStartTimeUnixNano)));
        }
        return response({summaries:data.slice(0,Number(params.get('limit')) || 20).map(summary)});
    }
    function summary(trace) {
        const spans = trace.spans || [];
        const ids = new Set(spans.map(s => s.spanID));
        const isChild = r => r.refType === 'CHILD_OF';
        const parentPresent = r => isChild(r) && ids.has(r.spanID)
            && (!r.traceID || traceId(r.traceID) === traceId(trace.traceID));
        // Storage order is not tree order. A request with a remote parent is
        // still the local root; never label it with an arbitrary SQL child.
        const roots = spans.filter(s => !(s.references || []).some(isChild));
        const candidates = roots.length ? roots : spans.filter(s => !(s.references || []).some(parentPresent));
        const root = candidates.reduce((first, s) => !first || s.startTime < first.startTime ? s : first, null) || spans[0];
        let start = Infinity, end = 0, errors = 0, orphans = 0;
        const services = new Map();
        for (const s of spans) {
            start = Math.min(start,s.startTime); end = Math.max(end,s.startTime+s.duration);
            const name = trace.processes?.[s.processID]?.serviceName || s.process?.serviceName || 'unknown';
            if (!services.has(name)) services.set(name,{name,spanCount:0,errorSpanCount:0});
            const service = services.get(name); service.spanCount++;
            if (tags(s.tags).error === true || tags(s.tags)['otel.status_code'] === 'ERROR') { errors++; service.errorSpanCount++; }
            if ((s.references || []).some(r => isChild(r) && !parentPresent(r))) orphans++;
        }
        return {traceId:traceId(trace.traceID),rootServiceName:trace.processes?.[root?.processID]?.serviceName || root?.process?.serviceName || '',
            rootOperationName:root?.operationName || '',spanCount:spans.length,errorSpanCount:errors,orphanSpanCount:orphans,
            minStartTimeUnixNano:ns(Number.isFinite(start)?start:0),maxEndTimeUnixNano:ns(end),services:[...services.values()]};
    }
    window.fetch = async (input, options) => {
        const request = new Request(input,options), url = new URL(request.url);
        if (request.method !== 'GET' || url.origin !== api.origin) return original(request);
        const legacy = url.pathname.slice(api.pathname.length);
        if (url.pathname.startsWith(api.pathname) && /^traces\/[a-f0-9]{16,32}$/i.test(legacy)) {
            const r = await original(request);
            if (r.ok) {
                const json = await r.clone().json();
                for (const trace of json.data || []) traces.set(traceId(trace.traceID),present(trace));
                while (traces.size > 4) traces.delete(traces.keys().next().value);
                return response(json);
            }
            return r;
        }
        if (url.pathname === api.pathname+'traces' && url.searchParams.has('traceID')) {
            const ids = [...new Set(url.searchParams.getAll('traceID'))];
            if (ids.length > 4 || ids.some(id => !/^[a-f0-9]{16,32}$/i.test(id))) return new Response('Invalid trace IDs',{status:400});
            const replies = await Promise.all(ids.map(id => original(new Request(new URL('traces/'+id,api),request))));
            const failed = replies.find(r => !r.ok); if (failed) return failed;
            const results = await Promise.all(replies.map(r => r.json()));
            const data = results.flatMap(r => r.data || []).map(present), errors = results.flatMap(r => r.errors || []);
            for (const trace of data) traces.set(traceId(trace.traceID), trace);
            while (traces.size > 4) traces.delete(traces.keys().next().value);
            return response({data,errors:errors.length ? errors : null,total:data.length,limit:0,offset:0});
        }
        if (!url.pathname.startsWith(api.pathname+'v3/')) return original(request);
        const path = url.pathname.slice((api.pathname+'v3/').length);
        let target;
        if (path === 'services') target = 'services';
        else if (path === 'operations') target='services/'+encodeURIComponent(url.searchParams.get('service') || '')+'/operations';
        else if (path === 'trace-summaries') {
            const params = new URLSearchParams();
            for (const [from,to] of Object.entries({'query.serviceName':'service','query.operationName':'operation',
                'query.searchDepth':'limit','query.durationMin':'minDuration','query.durationMax':'maxDuration','query.attributes':'tags'})) {
                if (url.searchParams.has(from)) params.set(to,url.searchParams.get(from));
            }
            for (const [from,to] of [['query.startTimeMin','start'],['query.startTimeMax','end']]) {
                if (url.searchParams.has(from)) params.set(to,String(Date.parse(url.searchParams.get(from))*1000));
            }
            try {return await search(params,request);} catch (error) {return fail(error.message);}
        } else return original(request);
        const r = await original(new Request(new URL(target,api),request));
        if (!r.ok) return r;
        const json = await r.json();
        if (json.errors?.length) return fail(json.errors.map(e => e.msg || String(e)).join('; '));
        if (path === 'services') return response({services:json.data || []});
        if (path === 'operations') return response({operations:(json.data || []).map(o => typeof o === 'string' ? {name:o,spanKind:''} : o)});
        if (path === 'trace-summaries') return response({summaries:(json.data || []).map(summary)});

    };
    // Upstream provides Count per operation. Add the total matches in the FULL
    // trace beside the flamegraph's local search (not just visible/zoomed nodes).
    let pending = false;
    function update() {
        pending = false;
        const search = document.querySelector('[data-testid="flamegraph-search"]');
        const id = location.pathname.match(/\/trace\/([a-f0-9]{16,32})/i)?.[1];
        const trace = id && traces.get(traceId(id));
        if (!trace) return;
        const anchor = document.querySelector('[data-testid="traceName"]')?.closest('header')
            || search?.closest('[role="toolbar"]');
        let callerPanel = document.getElementById('observability-sql-callers');
        if (callerPanel && callerPanel.dataset.traceId !== traceId(id)) { callerPanel.remove(); callerPanel = null; }
        if (!callerPanel && anchor) {
            callerPanel = sqlCallerPanel(trace);
            if (callerPanel) {
                callerPanel.dataset.traceId = traceId(id);
                anchor.insertAdjacentElement('afterend', callerPanel);
            }
        }
        if (!search) return;
        let output = document.getElementById('observability-span-count');
        if (!output) {
            output = document.createElement('output'); output.id = 'observability-span-count';
            output.setAttribute('aria-live','polite'); output.style.margin = '0 12px';
            search.closest('[role="toolbar"]').append(output);
        }
        const q = search.value.toLowerCase();
        const count = trace.spans.filter(s => ((trace.processes?.[s.processID]?.serviceName || '')+': '+s.operationName).toLowerCase().includes(q)).length;
        const text = `${count.toLocaleString('en-US')} / ${trace.spans.length.toLocaleString('en-US')} spans match`;
        if (output.textContent !== text) output.textContent = text;
    }
    const schedule = () => { if (!pending) { pending=true; requestAnimationFrame(update); } };
    document.addEventListener('input',schedule);
    document.addEventListener('DOMContentLoaded',() => new MutationObserver(schedule).observe(document.body,{childList:true,subtree:true}));
})();
