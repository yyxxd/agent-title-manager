import { readdir, readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { join } from 'node:path';
const root = fileURLToPath(new URL('.', import.meta.url));
async function walk(dir) { const out = []; for (const entry of await readdir(dir, { withFileTypes: true })) { const path = join(dir, entry.name); if (entry.isDirectory() && entry.name !== 'node_modules') out.push(...await walk(path)); else if (entry.isFile() && /\.(mjs|js)$/.test(entry.name)) out.push(path); } return out; }
for (const file of await walk(root)) { const source = await readFile(file, 'utf8'); if (/catch\s*(?:\([^)]*\))?\s*\{\s*\}/.test(source)) throw new Error(`empty catch in ${file}`); }
console.log('plugin static checks passed');
