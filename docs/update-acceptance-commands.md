# 应用内更新隔离验收

使用工作树下的隔离安装、数据和 fixture 目录。为这一轮生成临时签名密钥，用同一测试公钥分别构建起点版本和较新版本，按 [fixture 指南](../tests/update-fixture/README.md) 准备安装包、签名清单和真实 schema 的标记数据。通过环境变量 `ATM_SIGNING_KEY` 把临时种子传给签名命令，签完即清除。见 [签名工具](../cmd/atm-sign/main.go)。

用起点版本的安装包带 `/S /NoIntegration /D=<隔离绝对路径>` 安装，`/D=` 置于最后。选择有空格的隔离目录可以顺带核对路径处理。运行 `node tests/update-fixture/server.mjs <fixture目录> 18765` 提供新版资产。在同一隔离环境启动 EXE，让 helper 和重启应用继承设置。以下 `$data` 和 `$install` 指向本轮隔离的绝对路径。

```powershell
$env:ATM_DATA_DIR = $data
$env:ATM_INSTALL_DIR = $install
$env:ATM_UPDATE_ISOLATED = '1'
$env:ATM_UPDATE_URL = 'http://127.0.0.1:18765/release'
& (Join-Path $install 'AgentTitleManager.exe')
```

真正的桌面验收从界面检查更新、确认安装并观察自动重启。检查结果提示、隔离 EXE 的 `--version`、`update-status.json`、标记会话和 SQLite 完整性。损坏候选安装包后再测失败路径，确认隔离旧版保留，界面能说明失败。单元测试和 `prepare` 可以验证部分交接，桌面验收证据来自实际界面及重启后的版本和数据。
