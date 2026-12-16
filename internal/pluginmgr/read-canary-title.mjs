import { lstatSync, readFileSync, realpathSync } from "node:fs";
import { dirname, isAbsolute, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const titleOf = value => value === null ? "" : typeof value === "string" ? value : undefined;
const same = (a, b) => process.platform === "win32" ? a.toLowerCase() === b.toLowerCase() : a === b;
const exactPath = (a, b) => typeof a === "string" && isAbsolute(a) && same(resolve(a), resolve(b)) &&
  same(realpathSync.native(a), resolve(b));
const withinDate = (value, cutoff) => Date.parse(value) >= cutoff && Date.parse(value) <= Date.now();

async function read(r) {
  const adapter = name => import(pathToFileURL(join(r.Directory, name)).href);
  const before = lstatSync(r.Transcript);
  if (!before.isFile() || before.nlink !== 1 || before.size < 1 || before.size > 16 * 1024 * 1024 ||
      before.birthtimeMs < r.CreatedAfter || !exactPath(r.Transcript, r.Transcript)) return;
  const wire = readFileSync(r.Transcript, "utf8");
  if (!wire.endsWith("\n") || wire.includes("\ufffd")) return;
  const rows = wire.trimEnd().split("\n").map(line => JSON.parse(line));
  let title;
  if (r.Agent === "codex") {
    const { sameCodexPath, withAppServer } = await adapter("app-server.mjs");
    const matchesProject = path => sameCodexPath(dirname(r.Project), path, r.Project, "directory");
    const head = rows[0];
    if (head.type !== "session_meta" || head.payload?.id !== r.ID || !matchesProject(head.payload.cwd) ||
        !withinDate(head.payload.timestamp ?? head.timestamp, r.CreatedAfter)) return;
    title = await withAppServer(r.Codex, async call => {
      const { thread } = await call("thread/read", { threadId: r.ID, includeTurns: false });
      if (thread?.id === r.ID && matchesProject(thread.cwd) &&
          sameCodexPath(join(r.Home, "sessions"), thread.path, r.Transcript, "file")) return titleOf(thread.name);
    }, { ...process.env, CODEX_HOME: r.Home });
  } else if (r.Agent === "claude") {
    const identity = rows.find(row => row.type === "user" && row.sessionId && row.cwd);
    if (identity?.sessionId !== r.ID || !exactPath(identity.cwd, r.Project) ||
        !withinDate(identity.timestamp, r.CreatedAfter)) return;
    const { identify, readObservedTitle } = await adapter("transcript.mjs");
    const session = identify({ session_id: r.ID, transcript_path: r.Transcript }, r.Home);
    if (session && exactPath(session.path, r.Transcript)) title = readObservedTitle(session);
  } else if (r.Agent === "antigravity") {
    const { identify, completedTurn } = await adapter("transcript.mjs");
    const session = identify({ conversationId: r.ID, transcriptPath: r.Transcript }, r.Home);
    if (!session || !exactPath(session.path, r.Transcript) || !completedTurn(session)) return;
    const { readTitleOfficial } = await adapter("annotations.mjs");
    title = await readTitleOfficial(r.ID, { address: r.AGYAddress, csrf: r.Secret, verified: true });
  }
  const after = lstatSync(r.Transcript);
  if (before.ino === after.ino && before.dev === after.dev && before.size === after.size &&
      before.mtimeMs === after.mtimeMs && before.ctimeMs === after.ctimeMs) return title;
}

try {
  const input = JSON.parse(readFileSync(0, "utf8"));
  const title = await read(input);
  if (typeof title === "string") process.stdout.write(JSON.stringify({ title }));
  else process.exitCode = 1;
} catch {
  process.exitCode = 1;
}
