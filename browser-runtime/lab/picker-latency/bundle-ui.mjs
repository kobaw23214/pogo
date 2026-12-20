// Bundle the UI's element-picker state machine (pogo/web/ui/src/agent/
// browserPicker.ts) to one ESM file that measure.mjs can import in Node.
//
//   node lab/picker-latency/bundle-ui.mjs <ui directory> <output.mjs>
//
// <ui directory> is a pogo/web/ui checkout with node_modules installed (it
// may be an exported older commit, for a baseline). Only the picker and the
// geometry helpers it imports are kept.
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const [uiDir, output] = process.argv.slice(2);
if (!uiDir || !output) throw new Error('usage: bundle-ui.mjs <ui directory> <output.mjs>');
const root = path.resolve(uiDir);
const { build } = await import(pathToFileURL(path.join(root, 'node_modules/rolldown/dist/index.mjs')).href);
await build({
  input: path.join(root, 'src/agent/browserPicker.ts'),
  resolve: { alias: { '@': path.join(root, 'src') } },
  platform: 'neutral',
  treeshake: { moduleSideEffects: false },
  output: { file: path.resolve(output), format: 'esm' },
  logLevel: 'silent',
});
console.log(path.resolve(output));
