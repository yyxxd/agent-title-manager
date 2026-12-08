# 本地校验

- `go vet ./...`、`go test ./...`
- `pnpm --dir frontend` 分别执行 `lint`、`typecheck`、`build`、`test`
- `./packaging/read-release-notes.test.ps1`（验证 `packaging/read-release-notes.ps1`）
- `node scripts/check-architecture.mjs`

严禁触碰本机真实安装或推送发布。`internal/engine/naming*.md` 属于运行资产，勿作为规则删除。
