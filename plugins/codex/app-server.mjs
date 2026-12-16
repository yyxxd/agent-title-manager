import { spawn } from "node:child_process";
import { existsSync, lstatSync, realpathSync } from "node:fs";
import { dirname, isAbsolute, join, relative, resolve, sep } from "node:path";
import { createInterface } from "node:readline";

const windows = process.platform === "win32";
const fold = path => windows ? path.toLowerCase() : path;

function localPath(path) {
  if (typeof path !== "string" || !isAbsolute(path)) return;
  if (!windows) return resolve(path);
  // App Server can return an extended drive path for an ordinary local file.
  // Strip only that namespace spelling, before validating every component.
  if (/^\\\\\?\\[a-z]:\\/i.test(path)) {
    path = path.slice(4);
    if (path.includes("/")) return;
  }
  path = path.replaceAll("/", "\\");
  if (!/^[a-z]:\\/i.test(path)) return;
  const parts = path.slice(3).split("\\");
  if (path.length > 3 && parts.some(part => !part || /[. ]$/.test(part) ||
      /[<>:"|?*\x00-\x1f]/.test(part) ||
      /^(?:con|prn|aux|nul|com[1-9¹²³]|lpt[1-9¹²³]|conin\$|conout\$)(?:\.|$)/i.test(part))) return;
  return path;
}

function checkedPath(root, path, kind) {
  const base = localPath(root);
  const target = localPath(path);
  if (!base || !target) return;
  const rel = relative(base, target);
  if (!rel || isAbsolute(rel) || rel === ".." || rel.startsWith(".." + sep)) return;
  const info = lstatSync(target, { bigint: true });
  if (kind === "file" ? (!info.isFile() || info.nlink !== 1n) : !info.isDirectory()) return;
  if (fold(localPath(realpathSync.native(target)) ?? "") !== fold(target)) return;
  for (let parent = dirname(target); ; parent = dirname(parent)) {
    const attr = lstatSync(parent);
    if (attr.isSymbolicLink() || !attr.isDirectory()) return;
    if (dirname(parent) === parent) break;
  }
  return { path: target, dev: info.dev, ino: info.ino };
}

export function codexPathWithin(root, path, kind) {
  try { return Boolean(checkedPath(root, path, kind)); }
  catch { return false; }
}

export function sameCodexPath(root, observed, expected, kind) {
  try {
    const a = checkedPath(root, observed, kind);
    const b = checkedPath(root, expected, kind);
    return Boolean(a && b && fold(a.path) === fold(b.path) && a.ino === b.ino && a.dev === b.dev);
  } catch { return false; }
}

export function findCodex(explicit, env = process.env) {
  if (explicit !== undefined) {
    if (typeof explicit !== "string" || !isAbsolute(explicit) ||
        (process.platform === "win32" && !/\.exe$/i.test(explicit))) throw new Error("Codex CLI 路径无效");
    return explicit;
  }
  if (process.platform !== "win32") return "codex";
  const variant = process.arch === "arm64" ? "arm64" : "x64";
  const target = variant === "arm64" ? "aarch64-pc-windows-msvc" : "x86_64-pc-windows-msvc";
  for (const dir of (env.PATH ?? "").split(";").map(part => part.replace(/^"|"$/g, ""))) {
    if (!isAbsolute(dir)) continue;
    const native = join(dir, "codex.exe");
    if (existsSync(native)) return native;
    const scope = join(dir, "node_modules", "@openai");
    const platformPackage = "codex-win32-" + variant;
    const codexPackage = join(scope, "codex");
    for (const base of [codexPackage, join(scope, platformPackage), join(codexPackage, "node_modules", "@openai", platformPackage)]) {
      for (const folder of ["bin", "codex"]) {
        const candidate = join(base, "vendor", target, folder, "codex.exe");
        if (existsSync(candidate)) return candidate;
      }
    }
  }
  throw new Error("找不到原生 Codex CLI");
}

function connection(child) {
  const lines = createInterface({ input: child.stdout });
  const closed = new Promise(resolve => child.once("close", resolve));
  let active;
  let id = 0;
  const fail = error => active?.reject(error);
  child.on("error", fail);
  child.stdin.on("error", fail);
  child.on("exit", () => fail(new Error("Codex App Server 已退出")));
  lines.on("line", line => {
    if (!active) return;
    try {
      const message = JSON.parse(line);
      if (message.id !== active.id || message.method) return;
      if (message.error) fail(new Error("Codex App Server 拒绝了请求"));
      else active.resolve(message.result);
    } catch (error) { fail(error); }
  });

  function write(message) { child.stdin.write(JSON.stringify(message) + "\n"); }
  async function call(method, params) {
    const requestId = ++id;
    let timer;
    try {
      return await new Promise((resolve, reject) => {
        active = { id: requestId, resolve, reject };
        timer = setTimeout(() => reject(new Error("Codex App Server 响应超时")), 2800);
        write({ id: requestId, method, params });
      });
    } finally {
      clearTimeout(timer);
      active = undefined;
    }
  }

  async function close() {
    lines.close();
    child.stdin.destroy();
    child.stdout.destroy();
    child.kill();
    await closed;
  }
  return { call, write, close };
}

export async function withAppServer(binary, action, environment = process.env) {
  const { CODEX_THREAD_ID, CODEX_SESSION_ID, CODEX_APP_TOOLS_PIPE_PATH, ...env } = environment;
  const child = spawn(binary, ["app-server", "--disable", "hooks"], {
    env: { ...env, ATM_CODEX_ADAPTER: "1" },
    stdio: ["pipe", "pipe", "ignore"], windowsHide: true,
  });
  const { call, write, close } = connection(child);
  try {
    await call("initialize", { clientInfo: { name: "agent-title-manager", version: "0.1.0" }, capabilities: { experimentalApi: true } });
    write({ method: "initialized" });
    return await action(call);
  } finally { await close(); }
}
