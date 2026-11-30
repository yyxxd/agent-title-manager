import { readdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
const root = new URL('.', import.meta.url).pathname.replace(/^\//, '').replaceAll('/', '\\');
async function walk(dir) { const out = []; for (const e of await readdir(dir, { withFileTypes: true })) { const p = join(dir, e.name); if (e.isDirectory() && e.name !== 'node_modules') out.push(...await walk(p)); else if (e.isFile() && e.name.endsWith('.mjs')) out.push(p); } return out; }
for (const file of await walk(root)) { const source = await readFile(file, 'utf8'); if (/catch\s*\{\s*\}/.test(source)) throw new Error(`empty catch in ${file}`); }
console.log('plugin static checks passed');
