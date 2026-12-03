import {build} from 'esbuild';
import {copyFile, mkdir} from 'node:fs/promises';
import {resolve} from 'node:path';
const destination = process.argv[2];
if (!destination) throw new Error('Usage: npm run build -- /path/to/external/module-observability/view/frontend/web/js');
const directory = resolve(destination);
await mkdir(directory, {recursive:true});
await build({entryPoints: ['src/rum.js'], bundle: true, format: 'iife', minify: true,
    target: 'es2018', legalComments: 'inline', outfile: directory + '/rum.js'});
await copyFile('node_modules/web-vitals/LICENSE', directory + '/web-vitals.LICENSE.txt');
console.log('Built Magento browser module with web-vitals 6.2.3 and its license.');
