import assert from "node:assert/strict";
import { link, mkdir, mkdtemp, realpath, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { codexPathWithin, sameCodexPath } from "../codex/app-server.mjs";

test("Codex accepts only the DOS extended spelling of the same fenced Windows object", {
  skip: process.platform !== "win32",
}, async t => {
  const temp = await mkdtemp(join(tmpdir(), "atm-codex-path-"));
  t.after(() => rm(temp, { recursive: true, force: true }));
  const canonical = await realpath(temp);
  const root = join(canonical, "sessions");
  const nested = join(root, "nested");
  const sibling = join(canonical, "sessions-other");
  await mkdir(nested, { recursive: true });
  await mkdir(sibling);
  const transcript = join(nested, "thread.jsonl");
  const other = join(nested, "other.jsonl");
  const outside = join(sibling, "thread.jsonl");
  for (const file of [transcript, other, outside]) await writeFile(file, "{}");

  const extended = path => "\\\\?\\" + path;
  assert.equal(sameCodexPath(root, extended(transcript), transcript, "file"), true);
  assert.equal(sameCodexPath(root, extended(nested), nested, "directory"), true);
  assert.equal(sameCodexPath(root, other, transcript, "file"), false);
  assert.equal(codexPathWithin(root, extended(outside), "file"), false);
  for (const invalid of [
    "\\\\?\\UNC\\localhost\\C$\\thread.jsonl", "\\\\localhost\\C$\\thread.jsonl",
    "\\\\.\\C:\\thread.jsonl", "\\\\?\\GLOBALROOT\\Device\\HarddiskVolume1\\thread.jsonl",
    "\\\\?\\Volume{fixture}\\thread.jsonl", "C:thread.jsonl", extended(transcript) + ":stream",
    extended(transcript) + "::$DATA", extended(join(nested, "nul.jsonl")),
    extended(nested) + "\\..\\nested\\thread.jsonl", nested + "\\.\\thread.jsonl",
    extended(transcript) + ".", extended(transcript.replaceAll("\\", "/")),
  ]) {
    assert.equal(codexPathWithin(root, invalid, "file"), false, invalid);
  }

  const junction = join(root, "redirect");
  await symlink(nested, junction, "junction");
  const redirected = join(junction, "thread.jsonl");
  assert.equal(codexPathWithin(root, extended(redirected), "file"), false);
  assert.equal(sameCodexPath(root, extended(redirected), transcript, "file"), false);
  const alias = join(root, "linked.jsonl");
  await link(transcript, alias);
  assert.equal(codexPathWithin(root, extended(alias), "file"), false);
  assert.equal(sameCodexPath(root, extended(transcript), transcript, "file"), false);
});
