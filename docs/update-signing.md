# 应用内更新签名

应用以构建时注入的 Ed25519 公钥验证 Release 中的 `update-manifest.json`，更新 helper 在安装前重新核验。清单同时约束安装包和更新说明。字段及验证实现见 [清单与版本校验](../internal/update/update.go) 和 [交接校验](../internal/update/verify.go)。Windows 可执行文件的代码签名需单独查验。

生产签名种子仅由授权的发布负责人保管，通过仓库 Secret `UPDATE_SIGNING_SEED` 提供，配套公钥来自 Variable `UPDATE_PUBLIC_KEY`。签名种子只进入受控密钥存储和受授权的发布环境。发版工作流核对配对、注入公钥，并把经校验的 annotated tag 正文同步到签名清单及 GitHub Release。见 [发布工作流](../.github/workflows/release.yml)。

判断正式更新是否启用，要核对本次发布工作流、实际 Release 资产和正在运行的构建。桌面更新入口能否启用仅说明本机配置，成功验签才证明该候选资产可用。验收使用隔离构建、临时信任根和回环服务。见 [隔离验收](update-acceptance-commands.md)。

如获授权修复已发布说明，先验签原清单并核对安装包，保留原资产作为恢复依据，再替换签名清单和 Release 正文。切换失败后查验实际资产名和摘要，再决定恢复还是继续。历史 v0.4.1 的专用流程见 [修复工作流](../.github/workflows/repair-v0.4.1-notes.yml)。
