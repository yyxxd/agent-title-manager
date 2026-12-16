# Windows 灰度演练与回滚

灰度二进制只在专用 Windows pipe 上提供登记、健康查询和受限试写。日常构建保持原入口。先用一次性副本演练，正式切换须另行放行。

## 隔离预检

```powershell
pwsh -NoProfile -File tests/acceptance/run-isolated.ps1 -Suite canary
pwsh -NoProfile -File tests/acceptance/run-isolated.ps1 -Suite all
pwsh -NoProfile -File scripts/canary/rollback.test.ps1
```

离线依赖缓存可用 `-DependencyProxy file:///…/cache/download`。验收使用临时 HOME、APPDATA、各 Agent 根、独立 ATM pipe 和 Orca 夹具。生产快照及真实 Agent 内容全程留在受保护的本地磁盘。

## 停写、备份与旧版复验

在获准的维护窗口停发旧 ATM 自动启动入口与四端 Hook 的新工作。用旧 ATM 菜单正常退出，确认已发给宿主的工作结清。Claude 已返回的 Hook、已经发出的宿主调用和 Orca 侧已接收的任务要分别查明终态。单凭 ATM 进程消失无法确认这些操作结清。只停选定路径和 PID 的组件，先记录每个入口和开机启动原值。

旧版登录启动只需在 ATM 设置中关闭它自己的开关。配置对应当前用户 `HKCU:\Software\Microsoft\Windows\CurrentVersion\Run` 的 `AgentTitleManager` 单值。检查待停进程可用以下命令，确认路径后在该实例托盘选择退出。若有独立任务计划或宿主自动拉起该实例，先暂停对应项再检查。旧版没有涵盖所有写入口的单一开关。

```powershell
Get-CimInstance Win32_Process -Filter "Name = 'AgentTitleManager.exe'" |
    Where-Object { $_.ExecutablePath -ieq $OldExe } |
    Select-Object ProcessId, ExecutablePath
```

以下变量只在本机维护 shell 赋值，使用规范绝对路径和确切 pipe 名。默认旧版 pipe 为 `AgentTitleManager.v1.<当前 SID>`，使用 `ATM_DATA_DIR` 的旧实例还带 16 位 profile 后缀。确认旧版安装、数据根及测试构建目录互不重叠。Vault 在同一卷的一处新建私有目录，避免同步盘和网络盘。

```powershell
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
function Set-PrivateAcl([string]$Path, [switch]$Directory) {
    $inherit = if ($Directory) { 'OICI' } else { '' }
    $acl = Get-Acl -LiteralPath $Path
    $acl.SetSecurityDescriptorSddlForm("O:$sid" + "D:P(A;$inherit;FA;;;SY)(A;$inherit;FA;;;$sid)")
    Set-Acl -LiteralPath $Path -AclObject $acl
}
$null = New-Item -ItemType Directory -Path $Vault
Set-PrivateAcl $Vault -Directory
$tool = '.\scripts\canary\rollback.ps1'
# $OldPipe 写入其实际精确值，采用不带命名管道前缀的名称。
$live = @{ DataRoot = $DataRoot; OldExe = $OldExe; PipeName = $OldPipe }
& $tool -Action Probe @live
$before = & $tool -Action Backup @live -Vault $Vault -ConfirmedStopped
$copy = Join-Path $Vault 'old-restore-check'
& $tool -Action RestoreCopy -Vault $Vault -Snapshot $before -Destination $copy
python -I .\scripts\canary\compare.py (Join-Path $before 'data\engine.sqlite3') (Join-Path $copy 'engine.sqlite3')
```

`Backup` 包含整个 ATM 数据树及旧程序目录，记录文件哈希以及各文件和目录的 ACL、所有权与继承状态。保留 SQLite 的 WAL、SHM 及其余伴随文件。实际旧版 schema 24 的八张表全部纳入比较，包含 `settings` 与 `ingress_cutover`，按旧主键比较全部原列，凭据只按密文字节核对。存在的新版对账与恢复队列也作比较。工具只输出差异计数。迁移前后比较结果应全零。

在停写前，用精确路径把四端注册文件和 ATM 登录启动单值保存到私有 vault。停写后、恢复前再捕获一次当前版本。两份快照分别保存原配置和维护期配置。工具恢复指定文件前会验证两份备份的哈希以及当前文件的哈希与 ACL。登录启动单值在核对两份清单后通过旧 ATM 自己的设置恢复。

```powershell
$beforeHooks = & $tool -Action CaptureRegistration -Vault $Vault -RegistrationFiles $HookFiles -CaptureStartup
# 停写、排空、备份后，在恢复前捕获维护期的精确注册文件。
$afterHooks = & $tool -Action CaptureRegistration -Vault $Vault -RegistrationFiles $HookFiles -CaptureStartup
& $tool -Action RestoreRegistration @live -Vault $Vault -Snapshot $beforeHooks -SnapshotAfter $afterHooks -RegistrationFiles $HookFiles -ConfirmedStopped
```

复验旧版时，只在第二份可丢弃还原副本上启动经哈希核对的旧程序。旧版会自动恢复队列，运行前需要操作系统隔离带外访问。可用单独本地 Windows 测试账户加文件 ACL 和出站隔离，或另一已验证的隔离环境。先证明该副本使用独立的 `ATM_DATA_DIR`、Agent 根、Orca 路径和 IPC，无法读取原目录或访问真实实例、外部网和用户凭据。仅设置环境变量无法限制旧队列中保留的绝对路径。隔离证明不足时，执行 SQLite 完整性、外键、逐键和程序文件哈希检查，旧程序启动留待隔离具备后进行。

也可直接用 0.9.2 基础提交的旧版设置和记录读取逻辑审计还原副本。工具先将副本导入私有临时目录，再以 `mode=ro` 和 `query_only` 打开。它不会进入旧程序的迁移、worker、IPC 或凭据解密流程，只汇报读取成功和汇总计数。安装文件的 Go 构建元数据带有 `vcs.modified=true`，这个命令证明基础源码可读取副本，不替代原安装二进制的验证。

```powershell
pwsh -NoProfile -File scripts/canary/legacy-audit.ps1 -Vault $Vault -Copy $copy -DependencyProxy $DependencyProxy
```

## 一次迁移和只登记

在隔离开发 shell 构建，使用不同的输出目录。固定灰度 bridge 文件名用于插件选路。

```powershell
go build -tags atm_canary -o "$Bin\atm-canary.exe" ./cmd/atm
go build -tags atm_canary -o "$Bin\atm-canary-bridge.exe" ./cmd/atm-bridge
& "$Bin\atm-canary.exe" --version
```

新建专用私有 `$Root`，ACL 与 Vault 相同。用 `RestoreCopy` 先在 Vault 做好还原并校验，再复制进 `$Root\data`，不使用链接。演练时 `$Root` 可以是 Vault 的一个新子目录。安装目录、真实 Agent profile、真实 IPC 和真实凭据均不得放入此根。所有可变数据都指向该根。下面的环境只传给指定进程。

```powershell
$envMap = @{
    SYSTEMROOT = [Environment]::GetFolderPath('Windows')
    ATM_DATA_DIR = (Join-Path $Root 'data')
    ATM_CANARY_CONFIG = (Join-Path $Root 'lease.json')
}
foreach ($name in 'HOME','USERPROFILE','APPDATA','LOCALAPPDATA','TEMP','TMP',
    'ORCA_USER_DATA_PATH','ORCA_E2E_HOME_DIR','CODEX_HOME','CLAUDE_CONFIG_DIR','PI_CODING_AGENT_DIR',
    'ANTIGRAVITY_CONFIG_DIR','ANTIGRAVITY_DATA_DIR','ANTIGRAVITY_APP_DATA_DIR','GEMINI_HOME') {
    $envMap[$name] = Join-Path $Root $name
    $null = New-Item -ItemType Directory -Path $envMap[$name] -Force
}
function New-CanaryLease([string]$Mode, [int]$Schema = 0, [hashtable]$Target, [hashtable]$Options = @{}) {
    $config = @{
        Root = $Root; DataDir = $envMap.ATM_DATA_DIR; Mode = $Mode
        Lease = [guid]::NewGuid().ToString('N')
        Expires = [DateTimeOffset]::UtcNow.AddMinutes(10).ToString('o')
        PreviousSchema = $Schema
    }
    if ($Target) { $config.Target = $Target }
    foreach ($key in $Options.Keys) { $config[$key] = $Options[$key] }
    $config | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath $envMap.ATM_CANARY_CONFIG -Encoding utf8NoBOM
    Set-PrivateAcl $envMap.ATM_CANARY_CONFIG
}
function Start-Canary([string]$Argument) {
    $info = [Diagnostics.ProcessStartInfo]::new()
    $info.FileName = Join-Path $Bin 'atm-canary.exe'
    $info.WorkingDirectory = $Root
    $info.UseShellExecute = $false
    $info.RedirectStandardOutput = $true
    $info.Environment.Clear()
    foreach ($key in $envMap.Keys) { $info.Environment[$key] = $envMap[$key] }
    $info.ArgumentList.Add($Argument)
    [Diagnostics.Process]::Start($info)
}

# $PreviousSchema 从待演练副本只读查询 PRAGMA user_version 得出，当前支持 24 至 26。
New-CanaryLease migrate $PreviousSchema
$migration = Start-Canary '--canary'
$migration.WaitForExit()
if ($migration.ExitCode -ne 0) { throw 'Canary migration failed' }
python -I .\scripts\canary\compare.py (Join-Path $before 'data\engine.sqlite3') (Join-Path $Root 'data\engine.sqlite3')

New-CanaryLease observe
$observer = Start-Canary '--canary'
$envMap.ATM_CANARY_PIPE = ($observer.StandardOutput.ReadLine() | ConvertFrom-Json).pipeNonce
```

迁移在独占锁下执行，不恢复旧任务。配置失效、过期、缺失或重用迁移租约时应退出。观察器只登记和报健康，此阶段核对扫描状态、旧锁和旧队列不变。用同一环境启动灰度 bridge，标准输入发送 `{"v":2,"method":"records.sources.health","params":{}}`。还可查 `records.sessions.list` 和 `records.sessions.detail`，发起 `records.reconcile` 进行对账。RPC 返回的 nonce 只给同一次测试的子进程，撤销后丢弃。

## 真实来源登记与自动命名

`observe-real` 接受逐项批准的 `ReadRoots`。只为已核对的 Agent 和 Orca 来源覆盖相应环境变量，普通 HOME、APPDATA、TEMP、ATM 数据和 bridge 保持在私有隔离根。Orca 的实际文件只读复制为带 WAL 的一致副本，SQLite 只打开副本。来源账号和隔离槽仍以正式 profile 的实际身份校验。不能从登记库证实归属的 folder 会话标记身份待核验。每次补拍后用新的观察租约与新的 `OrcaSnapshot` 路径。

```powershell
$envMap.ORCA_USER_DATA_PATH = $OrcaProfile
$snapshot = & .\scripts\canary\source-snapshot.ps1 -OrcaProfile $OrcaProfile -CanaryRoot $Root
$read = @{ ReadRoots = ($ApprovedReadRoots + @($OrcaProfile)); OrcaSnapshot = $snapshot }
New-CanaryLease observe-real -Options $read
$observer = Start-Canary '--canary'
$envMap.ATM_CANARY_PIPE = ($observer.StandardOutput.ReadLine() | ConvertFrom-Json).pipeNonce
```

`allow-live` 使用正式 inbox、模型 worker 和逐端许可。旧队列冻结，授权仅覆盖一条已核验的临时轮次。模型沿用恢复副本中已批准的 API 设置，显式匹配 API 地址，关闭模型回退和探测。以下示例使用 Pi。租约禁止填写候选标题或指向文件替身。

```powershell
# $target 取下一节的结构，只保留已核验的临时 Pi 目标，Title 用空字符串。
$target.Title = ''
$target.ProjectDir = $VerifiedTemporaryProject  # 私有根 projects 下新建的真实工作目录
$envMap.PI_CODING_AGENT_DIR = $TemporaryPiRoot
$liveOptions = $read.Clone()
$liveOptions.NativeWriteFile = $VerifiedTemporaryPiSessionFile
$liveOptions.Model = @{ Provider = 'api'; APIBaseURL = $ApprovedConfiguredApiBaseUrl }
# 在新的租约生成前，先撤销观察进程并等待退出。
New-CanaryLease allow-live -Target $target -Options $liveOptions
$worker = Start-Canary '--canary'
$envMap.ATM_CANARY_PIPE = ($worker.StandardOutput.ReadLine() | ConvertFrom-Json).pipeNonce
$envMap.ATM_CANARY_AUTOMATION = '1'  # 只传给该临时 Pi 进程
# 继续实际验收前核对临时 Pi 注册、完成轮次和同一模型候选的读回。
$revoke = Start-Canary '--canary-revoke'
$revoke.WaitForExit()
if ($revoke.ExitCode -ne 0) { throw 'Emergency revocation failed' }
```

Pi 进程内回读之后，ATM 还会从已核验的 JSONL 独立读取实际落盘的标题。文件头必须记录匹配的会话 ID、创建时间和工作目录。工作目录必须位于私有根 `projects` 下。发出一次原生写入许可后，冷却或回复丢失均不会产生第二次许可。未确认的操作保留待核验记录。

### 真实宿主后续门禁

| 入口 | 唯一写者 | 验证条件 |
| --- | --- | --- |
| Codex 原生 | 官方 App Server 的 `thread/name/set` | 使用专属 `CODEX_HOME`，固定临时项目、rollout 和官方可执行文件。插件持独占锁，在同一连接核对轮次、标题、路径并发送一次。ATM 另开只读查询确认。 |
| Claude 原生 | `UserPromptSubmit` Hook 的 `sessionTitle` | `Stop` 只提交稳定轮次，`SessionStart` 不写。使用专属 `CLAUDE_CONFIG_DIR` 和精确 JSONL。独立读回落盘结果。Hook 返回与宿主应用仍有时间差。 |
| AGY 原生 | 指定宿主的 `UpdateConversation` | 使用专属 `ANTIGRAVITY_DATA_DIR` 和精确 `transcript.jsonl`。固定 IPv4 loopback 服务、进程证明及私有令牌文件。官方 `GetConversation` 复核前后标题，禁用本地标注文件写入回退。 |
| Pi 原生 | 官方扩展调用 `setSessionName` | 固定临时文件、项目、空闲分支及轮次，独立读回 JSONL。 |
| Orca Chat 与 Bot | Orca 的 `chat rename` | 固定私有 runtime、profile、工作区、会话位置和自动标题来源。Bot 额外核对完整名单的 owner。即使返回 `changed=false` 也需独立读回 Orca 与原生标题。 |
| Orca Terminal | Orca 的 `terminal rename` | 固定 tab、pane、handle 和绑定代次。只接受确认的空标签。读回终端标签，并确认原生标题仍为原值。 |

非 Pi 原生端在租约中配置 `NativeAdapter = @{ Directory = $PrivateAgentPlugin; Node = $PrivateNodeExe }`。Codex 另填 `Codex`。AGY 另填 `AGYAddress`、`AGYSecretFile` 和 `AGYProcess = @{ Image = $PrivateServiceExe; PID = $ServicePid; Started = $CreationFileTime }`。所用模块、进程映像和会话路径都须在私有根内。令牌文件使用私有 ACL。

Orca 目标另填 `OrcaWriter` 的 `CLI`、`Profile`、`RuntimeID`、`Surface`、`Workspace`、`Handle`、`PaneKey`、`BotOwner` 与 `Process`。环境的 `ORCA_USER_DATA_PATH` 必须是同一私有 profile。两种进程证明的 `Started` 都取 Windows UTC FILETIME。Chat 的 `Handle` 留空，Terminal 必须提供 `Handle` 和 `PaneKey`。当前只接入可核对服务 PID 的私有命名管道。启动实际宿主前须证明旧观察器、插件和账户无法接入，协议回放只验证适配器。

读前复核有时间差，须确保临时会话没有并行写者。写请求超时、失去回执或读回不一致时，保留待核验证据。只允许查询状态，禁止重发。同一候选的原生插件与 Orca 只能有一个获得写许可。

## 单目标试写、复核与撤销

先在观察模式预热临时来源，再创建独立临时会话。仅允许 `verified`、`ready`、当轮新发现且没有历史写记录和手动锁的临时目标。使用隔离 DB 的 `session_sources.scope` 和当前 `session_registration_bindings.scope` 作为两个作用域，按 `session_registry.source_id=session_sources.source_id` 和 `session_registration_bindings.registry_id=session_registry.id` 联结。核对当前绑定代次、原生 ID、来源会话 ID 和两端当前标题。必要时同时指定来源登记版本和原生 Hook 版本。

```powershell
# $testCreatedAfter 在创建临时会话之前取 UtcNow.ToUnixTimeMilliseconds()。
$target = @{
    Agent = 'pi'; Entry = 'native'; SourceScope = $testSourceScope
    NativeID = $testNativeId; NativeScope = $testNativeScope; OrcaID = ''
    Generation = $testGeneration; CreatedAfter = $testCreatedAfter
    Revision = $testHostRevision; SourceRevision = $testRegistryRevision
    BeforeTitle = $testBeforeTitle; OrcaBeforeTitle = ''; Title = 'Canary smoke title'
}
Remove-Item -LiteralPath $envMap.ATM_CANARY_CONFIG
$observer.WaitForExit()
New-CanaryLease allow-test -Target $target
$worker = Start-Canary '--canary'
$envMap.ATM_CANARY_PIPE = ($worker.StandardOutput.ReadLine() | ConvertFrom-Json).pipeNonce
```

临时插件的 `atm-runtime.json` 只指向这个灰度 bridge。使用手动锁、错作用域、过期 nonce、改代次、重复 claim 或旧 token 验证零写。双端夹具验证需要把 `Entry` 改为 `orca` 或 `bot`，填写精确 `OrcaID` 和 `OrcaBeforeTitle`，并在租约顶层配置 `NativeTitleFile`、`OrcaTitleFile`，都放在 `$Root\title-fixtures` 中。独立读取两文件和 `title_operations` 的确认及尝试计数。没有宿主回执的记录应保留待回读状态。此适配器仅写独立 Orca 夹具，真实 Orca 端仍需证明专用 transport、目标身份和宿主写入保护。原生端在实际写调用前核对短时许可、可读基线和对应会话。宿主开始执行后的请求无法撤回，回读也无法把宿主方法变成条件写。下一阶段真实宿主执行前需独立证明隔离及宿主串行化边界。

撤销时移除租约文件，等专用进程退出，随后核对宿主在途与实际标题。灰度租约不可重启复用。异常终止时保留任务和令牌证据，换新的临时目标开展下一次演练，切勿盲目重派不确定的写。

## 可恢复回滚

有新的灰度数据时，先撤销、排空宿主、保存新的完整快照，然后以同卷 holding 目录保留当前树。下例只在换库获准后用于已明确的 ATM 数据树。若新旧二进制分别在独立目录，无需替换旧二进制。

```powershell
$live.CanaryExe = Join-Path $Bin 'atm-canary.exe'
$live.PipeName = @($OldPipe, $CanaryPipe)  # 两者均使用各自精确名称
$after = & $tool -Action Backup @live -Vault $Vault -ConfirmedStopped
$holding = Join-Path $Vault ('hold-' + [guid]::NewGuid().ToString('N'))
& $tool -Action Rollback @live -Vault $Vault -Snapshot $before -SnapshotAfter $after -Destination $holding -ConfirmedStopped
```

回滚前分别用 Backup 保存原数据根及实际灰度 `Root/data`，各自使用与本目录写者对应的精确 pipe 和进程位置。工具先比对当前树和后快照，校验旧还原数据，再留存新树并切换到旧数据。原位恢复需要原 ACL 时加 `-RestoreAcls`，先在隔离副本演练并确认所需授权。还原旧版前复核 schema、旧锁和完整性，按事先记录逐项恢复开机启动、Hook 与旧二进制路径。新记录与未确认结果保留于后快照和 holding，逐键核对后再决定如何迁回。旧版不认识新 schema，禁止覆盖回写或将旧队列无条件重放。
