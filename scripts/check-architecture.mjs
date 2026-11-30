import { readFile, readdir } from 'node:fs/promises';
import { join, relative } from 'node:path';
import { execFileSync } from 'node:child_process';

const root = new URL('..', import.meta.url).pathname.replace(/^\//, '').replaceAll('/', '\\');
const engineImports = execFileSync('go', ['list', '-f', '{{join .Imports "\\n"}}', './internal/engine'], { cwd: root, encoding: 'utf8' });
if (engineImports.includes('/internal/desktop')) throw new Error('engine must not import desktop');
const service = await readFile(join(root, 'internal', 'desktop', 'service_windows.go'), 'utf8');
const calls = [...service.matchAll(/exec\.Command(?:Context)?\s*\(/g)].map((m) => m.index);
if (calls.length) throw new Error('new synchronous host CLI call found in desktop service');
const files = [];
async function walk(dir) { for (const e of await readdir(dir, { withFileTypes: true })) { const p = join(dir, e.name); if (e.isDirectory() && !['node_modules', 'dist', '.git'].includes(e.name)) await walk(p); else if (e.isFile() && /\.(go|ts|tsx|mjs)$/.test(e.name)) files.push(p); } }
await walk(root);
const oversized = [];
for (const file of files) { const lines = (await readFile(file, 'utf8')).split(/\r?\n/).length; if (lines > 300) oversized.push(relative(root, file)); }
const baseline = new Set([
  'internal/desktop/service_windows.go', 'internal/desktop/update_windows.go', 'internal/engine/events.go', 'internal/engine/model.go', 'internal/engine/session_records.go',
  'internal/engine/api_protocols_test.go', 'internal/engine/decision_records_test.go', 'internal/engine/engine_test.go', 'internal/engine/naming_schedule_test.go', 'internal/engine/session_records_test.go', 'internal/engine/subscription_catalog.go', 'internal/engine/subscription_test.go',
  'internal/orcasync/sync.go', 'internal/pluginmgr/manager.go', 'internal/update/helper_windows.go', 'internal/update/update.go', 'internal/update/update_test.go',
  'frontend/src/Agents.tsx', 'frontend/src/Models.tsx', 'frontend/src/Overview.tsx', 'frontend/src/Records.tsx', 'frontend/src/Update.tsx', 'plugins/tests/adapters.test.mjs',
]);
const newOversized = oversized.filter((x) => !baseline.has(x.replaceAll('\\', '/')));
if (newOversized.length) throw new Error(`files over 300 lines without baseline: ${newOversized.join(', ')}`);
console.log(`architecture checks passed, oversized baseline: ${oversized.length}`);
