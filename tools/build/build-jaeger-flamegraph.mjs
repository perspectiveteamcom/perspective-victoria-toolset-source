// Build the local component using Jaeger's own React, d3 and table components.
// No npm/Node is needed on the central host: preparation verifies this artifact.
import { readFile, writeFile } from 'node:fs/promises';
import { createHash } from 'node:crypto';
import { transform, version } from '../browser/node_modules/esbuild/lib/main.js';

if (version !== '0.28.2') throw new Error('Use the pinned tools/browser esbuild 0.28.2');
const root = new URL('../../central/jaeger/', import.meta.url);
const source = await readFile(new URL('flamegraph.tsx', root), 'utf8');
const {code} = await transform(source, {
  loader: 'tsx', format: 'iife', globalName: 'FlamegraphExtension',
  jsxFactory: 'React.createElement', jsxFragment: 'React.Fragment',
  minify: true, target: 'es2022', legalComments: 'inline',
});
const bindings = {
  React:'G', Tooltip:'Mr', Button:'tn', Radio:'ri', flamegraph:'uBe', select:'Di', IoHelp:'$e',
  OtelTraceFacade:'j4', colorGenerator:'vM', formatDuration:'pO', formatDurationCompact:'gO',
  convertOtelTraceToFlameData:'dBe', generateTableData:'fBe', FlamegraphToolbar:'gBe',
  FlamegraphTable:'_Be', FlamegraphContextMenu:'vBe', FlamegraphTooltip:'yBe', VerticalResizer:'s4',
};
const compiled = `(()=>{${code}return FlamegraphExtension.default({${Object.entries(bindings).map(([k,v])=>`${k}:${v}`).join(',')}})})()`;
const metadata = JSON.parse(await readFile(new URL('flamegraph.json', root), 'utf8'));
const hash = s => createHash('sha256').update(s).digest('hex');
metadata.source_sha256 = hash(source);
metadata.compiled_sha256 = hash(compiled);
if (process.argv.includes('--check')) {
  if (await readFile(new URL('flamegraph.js',root),'utf8') !== compiled) throw new Error('Flamegraph artifact is stale');
  const saved = JSON.parse(await readFile(new URL('flamegraph.json',root),'utf8'));
  if (saved.source_sha256 !== metadata.source_sha256 || saved.compiled_sha256 !== metadata.compiled_sha256) throw new Error('Flamegraph checksums are stale');
  console.log('PASS flamegraph source, compiled component and checksums agree');
} else {
  await writeFile(new URL('flamegraph.js',root),compiled);
  await writeFile(new URL('flamegraph.json',root),JSON.stringify(metadata,null,2)+'\n');
}
