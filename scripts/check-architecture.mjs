import { readFile, readdir } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { join, relative } from 'node:path';
const root = fileURLToPath(new URL('..', import.meta.url));
const agentGuidance = await readFile(join(root, 'AGENTS.md'));
const agentLines = agentGuidance.toString('utf8').replace(/\r?\n$/, '').split(/\r?\n/).length;
if (agentGuidance.length > 500 || agentLines > 15) {
  throw new Error(`AGENTS.md exceeds 500 bytes or 15 lines: ${agentGuidance.length} bytes, ${agentLines} lines`);
}
const service = await readFile(join(root, 'internal', 'desktop', 'service_windows.go'), 'utf8');
if (/engine\.AddRecordNames\s*\(/.test(service)) throw new Error('service_windows.go must not synchronously resolve record names');
if (/exec\.Command(?:Context)?\s*\(|\.Run\(\)|\.Output\(\)/.test(service)) throw new Error('new synchronous host CLI call found in desktop service');
const failure = await readFile(join(root, 'internal', 'engine', 'failure.go'), 'utf8');
const decision = await readFile(join(root, 'internal', 'engine', 'decisions.go'), 'utf8');
const records = await readFile(join(root, 'frontend', 'src', 'records', 'messages.ts'), 'utf8');
const values = (source, pattern) => [...source.matchAll(pattern)].map((match) => match[1]);
const failureKeys = values(failure, /^\s*failure\w+\s+failureCode\s*=\s*"([^"]+)"/gm);
const decisionKeys = values(decision, /^\s*decision\w+\s*=\s*"([^"]+)"/gm);
const frontendKeys = (name) => { const block = records.match(new RegExp(`const ${name}: Record<string, string> = \\{([\\s\\S]*?)\\n\\};`)); return block ? values(block[1], /^\s*([A-Za-z0-9_]+):/gm) : []; };
const assertSame = (label, backend, frontend) => { const allowed = new Set(label === 'failure' ? ['title_too_long'] : ['baseline_unverified', 'conditional_write_unavailable', 'orca_title_protected', 'pending_proposal']); const drift = [...new Set([...backend, ...frontend])].filter((key) => !allowed.has(key) && (backend.includes(key) !== frontend.includes(key))); if (drift.length) throw new Error(`${label} enum drift: ${drift.join(', ')}`); };
assertSame('failure', failureKeys, frontendKeys('failureMessages')); assertSame('decision', decisionKeys, frontendKeys('decisionMessages'));
const files = [];
const ignoredDirectories = new Set(['node_modules', 'dist', '.git', '.codegraph']);
async function walk(dir) {
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    const name = entry.name.toLowerCase();
    if (name === 'claude.md' || name.startsWith('.cursor')) {
      throw new Error(`keep repository agent guidance in AGENTS.md: ${relative(root, path)}`);
    }
    if (entry.isDirectory() && !ignoredDirectories.has(name)) await walk(path);
    if (entry.isFile() && /\.(go|ts|tsx|mjs)$/.test(entry.name)) files.push(path);
  }
}
await walk(root); const oversized = []; for (const file of files) if ((await readFile(file, 'utf8')).split(/\r?\n/).length > 300) oversized.push(relative(root, file).replaceAll('\\', '/'));
const baseline = new Set(['internal/desktop/service_windows.go','internal/desktop/update_windows.go','internal/engine/events.go','internal/engine/model.go','internal/engine/session_records.go','internal/engine/api_protocols_test.go','internal/engine/decision_records_test.go','internal/engine/engine_test.go','internal/engine/naming_schedule_test.go','internal/engine/session_records_test.go','internal/engine/subscription_catalog.go','internal/engine/subscription_test.go','internal/orcasync/sync.go','internal/pluginmgr/manager.go','internal/update/helper_windows.go','internal/update/update.go','internal/update/update_test.go','frontend/src/Agents.tsx','frontend/src/Models.tsx','frontend/src/Overview.tsx','frontend/src/Update.tsx','plugins/tests/adapters.test.mjs']);
const newOversized = oversized.filter((file) => !baseline.has(file)); if (newOversized.length) throw new Error(`files over 300 lines without baseline: ${newOversized.join(', ')}`); console.log(`architecture checks passed, oversized baseline: ${oversized.length}`);
