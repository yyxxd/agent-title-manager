package engine

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"unicode/utf8"
)

// 走插件的实际 event.submit 和 API 请求序列化，只读取请求体，不建立连接。
func TestAGYRequestReachesNamingInput(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for the AGY adapter")
	}
	const script = `
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { identify, snapshot } from "../../plugins/antigravity/transcript.mjs";
import { processTurn } from "../../plugins/antigravity/index.mjs";
const root = process.argv[1], id = "fixture";
const dir = join(root, "brain", id, ".system_generated", "logs");
mkdirSync(dir, { recursive: true });
const path = join(dir, "transcript.jsonl");
const cases = JSON.parse(await new Promise(resolve => {
  let data = "";
  process.stdin.setEncoding("utf8").on("data", part => data += part).on("end", () => resolve(data));
}));
for (const content of cases) {
  writeFileSync(path, [
    {type:"USER_INPUT", source:"USER_EXPLICIT", step_index:1, content},
    {type:"PLANNER_RESPONSE", source:"MODEL", step_index:2, content:"是"}
  ].map(row => JSON.stringify(row)).join("\n"));
  const item = identify({conversationId:id, transcriptPath:path}, root);
  await processTurn({}, item, snapshot(item), async (method, params) => {
    if (method === "event.eligibility") return {epoch:0, observationVersion:""};
    if (method !== "event.submit") throw new Error(method);
    console.log(JSON.stringify(params));
    return {accepted:false};
  });
}`
	const intro = "根据材料核对最后的问题。\n"
	tasks := []string{"船闸能否让船只越过水位差？", "隧道是否能缩短山路？", "能否作为小学教材？", "是否适合桥梁设计课？"}
	var inputs []string
	for i, task := range tasks {
		inputs = append(inputs, intro+strings.Repeat("背景", 715+45*(i/2))+"\n"+task+"<ADDITIONAL_METADATA>private</ADDITIONAL_METADATA>")
	}
	raw, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", script, t.TempDir())
	cmd.Stdin = strings.NewReader(string(raw))
	cmd.Env = append(cmd.Environ(), "ATM_CANARY_CONFIG=", "ATM_CANARY_PIPE=")
	wire, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(string(wire)), "\n")
	if len(rows) != len(tasks) {
		t.Fatal("unexpected submission count", len(rows))
	}
	seen := map[string]bool{}
	for i, row := range rows {
		var event submission
		if json.Unmarshal([]byte(row), &event) != nil || event.validate() != nil || strings.Contains(row, "fullText") {
			t.Fatal("invalid or unbounded submission", i)
		}
		payload, err := makePrompt(event)
		if err != nil {
			t.Fatal(err)
		}
		policy, input, err := providerPrompt(payload, shortTitleLength, nil)
		if err != nil {
			t.Fatal(err)
		}
		req, err := makeAPIRequest(t.Context(), "https://example.invalid/v1/chat/completions", protocolChat, "fixture", policy, string(input), nil)
		if err != nil {
			t.Fatal(err)
		}
		var sent chatRequest
		err = json.NewDecoder(req.Body).Decode(&sent)
		req.Body.Close()
		if err != nil || len(sent.Messages) != 2 || sent.Messages[0].Content != policy || sent.Messages[1].Role != "user" {
			t.Fatal("invalid request", err)
		}
		var body struct {
			Goal  string `json:"original_goal"`
			Turns []turn `json:"recent_turns"`
		}
		message := sent.Messages[1].Content
		if json.Unmarshal([]byte(message), &body) != nil || len(body.Turns) != 2 || body.Turns[0].Role != "user" ||
			body.Turns[1].Text != "是" || strings.Contains(message, "private") || seen[message] {
			t.Fatal("wrong or reused input", i)
		}
		seen[message] = true
		for limit, text := range map[int]string{800: body.Goal, 1500: body.Turns[0].Text} {
			if !strings.HasPrefix(text, intro) || !strings.HasSuffix(text, tasks[i]) || utf8.RuneCountInString(text) > limit {
				t.Fatalf("case %d: lost request or exceeded budget %d", i, limit)
			}
		}
	}
}
