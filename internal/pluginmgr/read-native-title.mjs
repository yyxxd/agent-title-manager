import { createHash } from "node:crypto";
import { createReadStream, opendirSync, lstatSync, readFileSync, realpathSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { pathToFileURL } from "node:url";

const [agent, sessionId, pluginDir, hostDir, explicitRoot, expectedScope, transcriptRoot, evidence] = process.argv.slice(1);
const importAdapter = (filename) => import(pathToFileURL(join(pluginDir, filename)).href);

function matchesScope(path) {
  if (!expectedScope) return true;
  const canonical = realpathSync.native(resolve(path));
  return createHash("sha256").update(process.platform === "win32" ? canonical.toLowerCase() : canonical).digest("hex") === expectedScope;
}

function pairedRound(title, round) {
  if (!round?.prompt || !round?.reply || !Number.isSafeInteger(round.completedAt) || round.completedAt <= 0 ||
      !/^[A-Za-z0-9_-]{1,120}$/.test(round.revision ?? "")) return;
  const hash = text => createHash("sha256").update(text.trim()).digest("hex");
  return { title, revision: round.revision, roundContent: hash(round.prompt) + hash(round.reply), startedAt: round.startedAt, completedAt: round.completedAt };
}

async function readCodex() {
  if (!matchesScope(explicitRoot || hostDir)) return;
  const { findCodex, withAppServer } = await importAdapter("app-server.mjs");
  const runtime = JSON.parse(readFileSync(join(pluginDir, "atm-runtime.json"), "utf8"));
  const env = explicitRoot ? { ...process.env, CODEX_HOME: explicitRoot } : process.env;
  return withAppServer(findCodex(runtime.codexPath), async (call) => {
    const { thread } = await call("thread/read", { threadId: sessionId, includeTurns: false });
    if (thread?.id !== sessionId || (thread.name !== null && typeof thread.name !== "string")) return;
    const title = thread.name ?? "";
    if (!evidence) return title;
    const { latestTurn } = await importAdapter("history.mjs");
    const turn = await latestTurn(call, thread);
    if (turn?.status === "completed" && /^[A-Za-z0-9_-]{1,120}$/.test(turn.id ?? "")) {
      return { title, revision: turn.id };
    }
  }, env);
}

function findClaudeTranscript(home) {
  const root = join(home, "projects");
  const projects = opendirSync(root);
  let found;
  try {
    for (let count = 0; count < 4096; count++) {
      const project = projects.readSync();
      if (!project) return found;
      if (!project.isDirectory()) continue;
      const path = join(root, project.name, sessionId + ".jsonl");
      if (!lstatSync(path, { throwIfNoEntry: false })?.isFile()) continue;
      if (found) return undefined;
      found = path;
    }
  } finally {
    projects.closeSync();
  }
}

async function readClaude() {
  const { identify, readObservedTitle, settledTitleEvidence } = await importAdapter("transcript.mjs");
  const home = explicitRoot || hostDir;
  const path = findClaudeTranscript(home);
  if (!path) return undefined;
  const session = identify({ session_id: sessionId, transcript_path: path }, home);
  if (!session || !matchesScope(session.configDir ?? home)) return;
  const before = lstatSync(session.path);
  if (!before.isFile() || before.size === 0 || before.size > 128 * 1024 * 1024) return;
  const sidecar = join(dirname(session.path), sessionId, "custom-title.json");
  const meta = lstatSync(sidecar, { throwIfNoEntry: false });
  if (meta && (!meta.isFile() || meta.size > 32 * 1024 || realpathSync(sidecar) !== sidecar ||
      typeof JSON.parse(readFileSync(sidecar, "utf8"))?.customTitle !== "string")) return;
  let identified = false;
  const stream = createReadStream(session.path, { encoding: "utf8" });
  const lines = createInterface({ input: stream, crlfDelay: Infinity });
  try {
    for await (const line of lines) {
      if (!line.trim()) continue;
      if (line.includes("\ufffd")) return;
      const entry = JSON.parse(line);
      if (!entry || typeof entry.type !== "string" ||
          (entry.type === "custom-title" && typeof entry.customTitle !== "string")) return;
      if (entry.sessionId === sessionId) identified = true;
    }
  } finally {
    lines.close();
    stream.destroy();
  }
  if (!identified) return;
  const title = readObservedTitle(session);
  const round = evidence ? pairedRound(title, settledTitleEvidence?.(session)) : undefined;
  const after = lstatSync(session.path);
  const finalMeta = lstatSync(sidecar, { throwIfNoEntry: false });
  if (before.ino !== after.ino || before.size !== after.size || before.mtimeMs !== after.mtimeMs ||
      meta?.ino !== finalMeta?.ino || meta?.size !== finalMeta?.size || meta?.mtimeMs !== finalMeta?.mtimeMs) return;
  return evidence ? round : title;
}

async function readAntigravity() {
  const { identify, locateNative, readObservedTitle, completedTurn } = await importAdapter("transcript.mjs");
  const { transcriptPath } = await importAdapter("paths.mjs");
  const { readTitle } = await importAdapter("annotations.mjs");
  const transcript = transcriptRoot || explicitRoot;
  let session;
  if (explicitRoot) {
    const normal = transcriptPath(transcript, sessionId);
    const full = normal.replace(/transcript\.jsonl$/, "transcript_full.jsonl");
    session = identify({ conversationId: sessionId, transcriptPath: full }, transcript)
      ?? identify({ conversationId: sessionId, transcriptPath: join(dirname(normal), "chunks", "transcript_full") }, transcript)
      ?? identify({ conversationId: sessionId, transcriptPath: normal }, transcript)
      ?? identify({ conversationId: sessionId, transcriptPath: join(dirname(normal), "chunks", "transcript") }, transcript);
  } else {
    session = locateNative(sessionId);
  }
  if (!session || !matchesScope(explicitRoot || session.appDataDir)) return;
  const title = transcriptRoot ? readTitle(explicitRoot, sessionId) : readObservedTitle(session);
  if (!evidence) return title;
  const turn = completedTurn(session);
  if (!turn || turn.truncated) return;
  for (let i = 0; i + 2 < turn.turns.length; i += 2) {
    const [user, reply] = turn.turns.slice(i, i + 2);
    if (user?.text === turn.user.text && reply?.text === turn.answer.text) return;
  }
  return pairedRound(title, { revision: turn.revision, prompt: turn.user.fullText ?? turn.user.text, reply: turn.answer.fullText ?? turn.answer.text, startedAt: turn.user.at, completedAt: turn.answer.at });
}

try {
  if (["codex", "claude", "antigravity"].includes(agent) && /^[A-Za-z0-9_-]{1,120}$/.test(sessionId)) {
    const value = await (agent === "claude" ? readClaude() : agent === "antigravity" ? readAntigravity() : readCodex());
    const title = evidence ? value?.title : value;
    if (typeof title === "string" && Buffer.byteLength(title) <= 4096) {
      process.stdout.write(JSON.stringify(evidence ? value : { title }));
    } else {
      process.exitCode = 1;
    }
  }
} catch {
  // The caller treats missing output as a pending read, without writing a title.
  process.exitCode = 1;
}
