package pluginmgr

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestClaudeVerifiedTitleUsesBundledObservation(t *testing.T) {
	bundle := os.Getenv("ATM_TEST_ADAPTER_BUNDLE")
	if bundle == "" {
		t.Skip("requires the explicitly supplied adapter release")
	}
	node, err := exec.LookPath("node.exe")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	host := t.TempDir()
	const id = "12345678-1234-1234-1234-123456789abc"
	const frame = `{"type":"custom-title","sessionId":"` + id + `","customTitle":"标题 A"}` + "\n"
	project := filepath.Join(host, "projects", "scratch")
	plugin := filepath.Join(bundle, "claude")
	writeFixture(t, filepath.Join(project, id+".jsonl"), frame)
	if title, err := adapterTitle(ctx, node, "claude", id, plugin, host); err != nil || title != "标题 A" {
		t.Fatalf("verified title %q, error %v", title, err)
	}
	sidecar := filepath.Join(project, id, "custom-title.json")
	writeFixture(t, sidecar, `{"customTitle":"手动标题 B"}`)
	if _, err := adapterTitle(ctx, node, "claude", id, plugin, host); err == nil {
		t.Fatal("conflicting native title sources were accepted")
	}
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(host, "projects", "duplicate", id+".jsonl"), frame)
	if _, err := adapterTitle(ctx, node, "claude", id, plugin, host); err == nil {
		t.Fatal("ambiguous native session files were accepted")
	}
}

func TestCodexSettledTitleReaderMatchesNativeRound(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	const id = "12345678-1234-1234-1234-123456789abc"
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "atm-runtime.json"), `{}`)
	writeFixture(t, filepath.Join(dir, "app-server.mjs"), `
export function findCodex() { return "fixture"; }
export function withAppServer(_, read) {
  return read(async (method, params) => {
    if (method !== "thread/read" || params.threadId !== "`+id+`") throw Error("wrong target");
    return {thread: { id: params.threadId, name: null }};
  });
}`)
	path := filepath.Join(dir, "history.mjs")
	for _, status := range []string{"completed", "inProgress"} {
		writeFixture(t, path, `export async function latestTurn() { return {id:"native-round",status:"`+status+`"}; }`)
		cmd := nativeTitleCommand(t.Context(), node, "codex", id, dir, "", dir, "", "", "evidence")
		title, revision, err := readNativeTitleResult(cmd)
		if status == "completed" && (err != nil || title != "" || revision != "native-round") {
			t.Fatalf("wrong completed evidence: %q / %q / %v", title, revision, err)
		}
		if status != "completed" && err == nil {
			t.Fatal("unsettled turn produced write evidence")
		}
	}
}
