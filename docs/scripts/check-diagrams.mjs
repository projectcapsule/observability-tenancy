import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { JSDOM } from 'jsdom';

// Mermaid's parser sanitizes labels using the browser DOM. Keep the check local.
const dom = new JSDOM('<!doctype html><html><body></body></html>');
globalThis.window = dom.window;
globalThis.document = dom.window.document;
const { default: mermaid } = await import('mermaid');
mermaid.initialize({ securityLevel: 'strict', startOnLoad: false });
const content = fileURLToPath(new URL('../content/', import.meta.url));
function walk(dir) {
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap(entry =>
    entry.isDirectory() ? walk(path.join(dir, entry.name)) : [path.join(dir, entry.name)]);
}
let count = 0;
for (const file of walk(content).filter(name => name.endsWith('.md'))) {
  for (const match of fs.readFileSync(file, 'utf8').matchAll(/```mermaid\n([\s\S]*?)```/g)) {
    try {
      await mermaid.parse(match[1]);
    } catch (error) {
      throw new Error(`Invalid architecture diagram in ${file}`, { cause: error });
    }
    count++;
  }
}
console.log(`Validated ${count} Mermaid diagrams`);
dom.window.close();
