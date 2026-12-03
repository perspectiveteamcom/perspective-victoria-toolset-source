// Read-only check of an installed dashboard with already received Web Vitals.
import {chromium} from '../../tools/browser/node_modules/playwright/index.mjs';
import {readFile} from 'node:fs/promises';
import assert from 'node:assert/strict';

const origin = process.env.GRAFANA_URL || 'http://127.0.0.1:3000';
const uid = process.env.FRONTEND_DASHBOARD_UID;
assert(uid && process.env.GRAFANA_AUTH_FILE, 'Supply dashboard UID and a private Grafana auth file');
const browser = await chromium.launch({headless: true});
try {
    const context = await browser.newContext({viewport: {width: 1440, height: 1800}});
    const auth = JSON.parse(await readFile(process.env.GRAFANA_AUTH_FILE, 'utf8'));
    assert.equal((await context.request.post(origin + '/login', {data: auth})).status(), 200);
    const page = await context.newPage();
    const failures = [];
    page.on('pageerror', e => failures.push(e.message));
    page.on('response', r => {
        if (r.status() >= 400 && new URL(r.url()).pathname === '/api/ds/query') failures.push('Datasource HTTP '+r.status());
    });
    await page.goto(`${origin}/d/${uid}?from=now-2h&to=now`);
    for (const name of ['LCP', 'INP', 'CLS', 'FCP', 'TTFB']) {
        const panel = page.getByRole('region', {name: `Browser ${name} p75 / sampled measurements`, exact: true});
        await panel.waitFor({timeout: 30000});
        await panel.scrollIntoViewIfNeeded();
        await panel.getByText('product / p75', {exact: true}).waitFor({timeout: 30000});
        assert.equal(await panel.getByText('No data', {exact: true}).count(), 0, name+' has no data');
        assert(await panel.locator('canvas').count(), name+' graph did not render');
        const text = await panel.innerText();
        assert(text.includes('product / samples'), name+' sample count is missing: '+text);
    }
    if (process.env.FRONTEND_SCREENSHOT) await page.screenshot({path: process.env.FRONTEND_SCREENSHOT, fullPage: true});
    assert.deepEqual(failures, [], 'Frontend dashboard browser/API errors');
    console.log('PASS frontend: LCP, INP, CLS, FCP and TTFB render with sample counts and no datasource errors');
    await context.close();
} finally {
    await browser.close();
}
