import { readFile, rm, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { build, transform } from 'esbuild';
import { fileURLToPath } from 'node:url';

const root = path.dirname(path.dirname(fileURLToPath(import.meta.url)));
const output = path.join(root, 'dist');
const transformOptions = {
  loader: 'js',
  target: 'es2022',
  minify: true,
  legalComments: 'none',
  drop: ['console', 'debugger']
};

await build({
  entryPoints: [path.join(root, 'client-runtime.js')],
  outfile: path.join(output, 'client-runtime.js'),
  bundle: true,
  format: 'iife',
  platform: 'browser',
  target: 'es2022',
  minify: true,
  legalComments: 'none',
  drop: ['console', 'debugger']
});
await Promise.all([
  'app.js',
  'backend-config.js',
  'firebase-client.js',
  'firestore.rules',
  'security.js'
].map(file =>
  rm(path.join(output, file), { force: true })
));

for (const file of ['index.html', 'adminx.html']) {
  const filePath = path.join(output, file);
  const html = await readFile(filePath, 'utf8');
  const scriptPattern = /<script\b([^>]*)>([\s\S]*?)<\/script\s*>/gi;
  let result = '';
  let lastIndex = 0;
  let match;

  while ((match = scriptPattern.exec(html))) {
    result += html.slice(lastIndex, match.index);
    const attributes = match[1];
    if (/\bsrc\s*=/.test(attributes) || /\btype\s*=\s*["']?application\/(?:ld\+)?json\b/i.test(attributes)) {
      result += match[0];
    } else {
      const transformed = await transform(match[2], transformOptions);
      result += `<script${attributes}>${transformed.code}</script>`;
    }
    lastIndex = scriptPattern.lastIndex;
  }

  result += html.slice(lastIndex);
  await writeFile(filePath, result, 'utf8');
}
