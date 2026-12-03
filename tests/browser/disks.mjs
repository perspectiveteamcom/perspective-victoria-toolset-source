// Read-only browser verification of the disk cards on installed Overview dashboards.
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE_PATH || '../../tools/browser/node_modules/playwright/index.mjs');
import {readFile} from 'node:fs/promises';
import assert from 'node:assert/strict';

const origin = process.env.GRAFANA_URL || 'http://127.0.0.1:3000';
const uids = (process.env.OVERVIEW_DASHBOARD_UIDS || '').split(',').filter(Boolean);
assert(uids.length && process.env.GRAFANA_AUTH_FILE, 'Supply dashboard UIDs and a private Grafana auth file');
const browser = await chromium.launch({headless: true});
try {
    const context = await browser.newContext({viewport: {width: 1600, height: 1500}});
    const auth = JSON.parse(await readFile(process.env.GRAFANA_AUTH_FILE, 'utf8'));
    assert.equal((await context.request.post(origin + '/login', {data: auth})).status(), 200);
    for (const uid of uids) {
        const page = await context.newPage();
        const failures = [];
        page.on('pageerror', e => failures.push(e.message));
        page.on('response', r => {
            if (r.status() >= 400 && new URL(r.url()).pathname === '/api/ds/query') failures.push('Datasource HTTP '+r.status());
        });
        await page.goto(`${origin}/d/${uid}?from=now-1h&to=now`);
        await page.getByTestId('data-testid dashboard-row-toggle-for-Storage / Filesystem').click();
        const capacity = page.getByRole('region', {name: 'Host filesystem capacity', exact: true});
        await capacity.waitFor({timeout: 30000});
        await capacity.scrollIntoViewIfNeeded();
        for (const name of ['Total', 'Used', 'Available', 'Used %', 'Inodes used %']) {
            await capacity.getByText(name, {exact: true}).first().waitFor({timeout: 30000});
        }
        assert.equal(await capacity.getByText('No data', {exact: true}).count(), 0);
        assert((await capacity.innerText()).includes('/boot'), 'Expected discovered mounts are missing');
        assert.equal(await capacity.getByText('/', {exact: true}).count(), 1, 'Root filesystem must have one joined row');
        if (process.env.DISK_SCREENSHOT_DIR) await capacity.screenshot({path: process.env.DISK_SCREENSHOT_DIR+'/'+uid+'.png'});
        const history = page.getByRole('region', {name: 'Host filesystem usage', exact: true});
        await history.scrollIntoViewIfNeeded();
        await history.locator('canvas').first().waitFor({timeout: 30000});
        assert.deepEqual(failures, [], 'Overview browser/API errors');
        await page.close();
    }
    console.log('PASS disk cards: capacity, available/used space, percentage, inodes and history on all supplied dashboards');
    await context.close();
} finally {
    await browser.close();
}
