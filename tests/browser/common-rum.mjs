import {chromium} from '../../tools/browser/node_modules/playwright/index.mjs';
import {readFile} from 'node:fs/promises';
import assert from 'node:assert/strict';
import {join} from 'node:path';

const scriptPath = process.env.RUM_SCRIPT || (process.env.OBSERVABILITY_MODULES
    && join(process.env.OBSERVABILITY_MODULES, 'module-observability/view/frontend/web/js/rum.js'));
if (!scriptPath) throw new Error('Set RUM_SCRIPT or OBSERVABILITY_MODULES');
const script = await readFile(scriptPath, 'utf8');
const browser = await chromium.launch({headless:true, executablePath:process.env.CHROMIUM_EXECUTABLE || undefined});
async function fixture(flags = {}) {
    const context = await browser.newContext();
    await context.addInitScript(flags => {
        window.perspectiveObservabilityConsent = flags.granted === true;
        window.consoleOriginalCalls = 0;
        console.error = () => { window.consoleOriginalCalls++; return 123; };
        if (flags.dnt) Object.defineProperty(navigator, 'doNotTrack', {value:'1'});
        if (flags.gpc) Object.defineProperty(navigator, 'globalPrivacyControl', {value:true});
    }, flags);
    const reports = [];
    await context.route('**/*', async route => {
        const path = new URL(route.request().url()).pathname;
        if (path === '/rum.js') return route.fulfill({contentType:'application/javascript', body:script});
        if (path === '/__observability/rum') {
            assert(Buffer.byteLength(route.request().postData(), 'utf8') <= 4096);
            reports.push(route.request().postDataJSON());
            return route.fulfill({status:flags.status || 202, body:''});
        }
        if (path === '/missing.png') return route.abort();
        return route.fulfill({contentType:'text/html', body:'<!doctype html><title>RUM fixture</title>' +
            '<p>Generic Magento page</p><button id="interact">Interact</button>' +
            '<script>document.getElementById("interact").onclick=()=>{const end=performance.now()+100;while(performance.now()<end){}}</script>' +
            '<script src="/rum.js" defer data-observability-config=\'' +
            JSON.stringify({page:'product',sampleRate:flags.rate ?? 1,requireConsent:true}) + '\'></script>'});
    });
    const page = await context.newPage();
    await page.goto('https://rum.example.invalid' + (flags.path || '/products/real-product.html?token=PRIVATE_QUERY#private-fragment'));
    await page.waitForFunction(() => window.__perspectiveRumLoaded);
    return {context,page,reports};
}
async function hide(page) {
    await page.evaluate(() => {
        Object.defineProperty(document, 'visibilityState', {configurable:true,get:()=> 'hidden'});
        document.dispatchEvent(new Event('visibilitychange', {bubbles:true}));
        window.dispatchEvent(new Event('pagehide'));
    });
    await page.waitForTimeout(250);
}
async function errors(page) {
    await page.evaluate(() => {
        window.dispatchEvent(new ErrorEvent('error', {error:new TypeError('broken'),
            message:'Failed user@example.com token=PRIVATE_TOKEN https://cdn.test/a.js?secret=PRIVATE_URL',
            filename:'https://cdn.test/app.js?key=PRIVATE_SOURCE',lineno:42,colno:7}));
        Promise.reject(new RangeError('Unhandled fixture'));
        const image = new Image();
        image.src = '/missing.png?secret=PRIVATE_RESOURCE';
        document.body.append(image);
        window.consoleReturnValue = console.error('Cookiebanner failed:', new TypeError('staging domain not allowed'), {password:'PRIVATE_OBJECT'});
        document.dispatchEvent(new SecurityPolicyViolationEvent('securitypolicyviolation',
            {disposition:'report',effectiveDirective:'frame-src',blockedURI:'https://frame.test/embed?token=PRIVATE_FRAME'}));
    });
    await page.waitForTimeout(150);
}
try {
    const {context,page,reports} = await fixture();
    // The consent callback starts well after the real paint, testing buffered FCP.
    await page.waitForFunction(() => performance.getEntriesByName('first-contentful-paint').length);
    await errors(page);
    assert.equal(reports.length, 0, 'Sent before consent');
    await page.evaluate(() => {
        window.perspectiveObservabilityConsent = true;
        window.dispatchEvent(new Event('perspective:observability-consent'));
    });
    assert.equal(await page.evaluate(() => window.__perspectiveRumStarted), true);
    await page.click('#interact'); // Real Event Timing entry, not a mocked INP value.
    await page.waitForTimeout(350);
    await errors(page);
    await hide(page);
    const metrics = new Set(reports.flatMap(report => report.metrics.map(metric => metric.name)));
    assert(metrics.has('FCP'), 'Missing actual buffered FCP');
    assert(metrics.has('INP'), 'Missing actual interaction INP at visibility change');
    assert(metrics.has('TTFB'), 'Missing navigation TTFB');
    const recordedErrors = reports.flatMap(report => report.errors);
    for (const kind of ['runtime','unhandledrejection','resource','console','csp']) {
        assert(recordedErrors.some(error => error.kind === kind), 'Missing error kind: ' + kind);
    }
    assert.equal(await page.evaluate(() => window.consoleReturnValue), 123, 'Changed console return value');
    assert(recordedErrors.some(error => error.kind === 'console' && error.message.includes('staging domain not allowed')));
    assert.equal(await page.evaluate(() => window.consoleOriginalCalls), 2, 'Did not call existing console wrapper');
    assert.equal(reports.filter(report => report.pageView).length, 1, 'Page view counted per flush');
    assert(reports.every(report => report.path === '/products/real-product.html'));
    assert(!JSON.stringify(reports).includes('PRIVATE_'), 'Sensitive payload leaked');
    assert(!JSON.stringify(reports).includes('user@example.com'));
    assert(reports.every(report => report.version === 2 && /^[a-f0-9]{32}$/.test(report.view)));
    assert.equal(new Set(reports.map(report => report.view)).size, 1);
    assert.equal(await page.evaluate(() => window.__perspectiveRumDelivery.failed), 0);
    const before = reports.length;
    await page.evaluate(() => {
        console.error('queued before withdrawal');
        window.perspectiveObservabilityConsent = false;
        window.dispatchEvent(new Event('perspective:observability-consent'));
    });
    await errors(page);
    await hide(page);
    assert.equal(reports.length, before, 'Sent after withdrawal');
    await context.close();
    for (const flag of ['dnt','gpc']) {
        const test = await fixture({granted:true,[flag]:true});
        await errors(test.page);
        await hide(test.page);
        assert.equal(test.reports.length, 0, flag + ' ignored');
        assert.equal(await test.page.evaluate(() => !!window.__perspectiveRumStarted), false);
        await test.context.close();
    }
    const excluded = await fixture({granted:true,rate:0});
    await hide(excluded.page);
    assert.equal(excluded.reports.length, 0, 'Sampling ignored');
    await excluded.context.close();
    const second = await fixture({granted:true,path:'/another-product.html'});
    await hide(second.page);
    assert(second.reports.every(report => report.path === '/another-product.html'));
    assert.notEqual(second.reports[0].view, reports[0].view, 'Reused document visit identifier');
    await second.context.close();
    const failed = await fixture({granted:true,status:401});
    await failed.page.waitForFunction(() => window.__perspectiveRumDelivery.failed > 0);
    assert.equal(await failed.page.evaluate(() => window.__perspectiveRumDelivery.lastStatus), 401);
    await failed.context.close();
    console.log('PASS RUM: real FCP/INP/TTFB, five issue types, URL attribution, page counting, consent, DNT/GPC, sampling, redaction and delivery diagnostics');
} finally { await browser.close(); }
