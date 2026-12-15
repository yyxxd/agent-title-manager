[CmdletBinding()]
param(
    [ValidateSet('phase1', 'all', 'replay', 'registry', 'pi-native', 'canary')][string]$Suite = 'phase1',
    [string]$DependencyProxy = 'https://proxy.golang.org',
    [string]$PiSessionModule,
    [string]$PiModuleSHA256
)

$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..\..')).Path
$scratch = Join-Path $repo ('out\node_modules\atm-fixture-' + [Guid]::NewGuid().ToString('N'))

function Assert-LocalPath([string]$Path) {
    if ($Path -notmatch '^[A-Za-z]:\\') { throw "隔离目录必须位于本地盘符" }
    for ($part = $Path; $part; $part = Split-Path -Parent $part) {
        $item = Get-Item -Force -LiteralPath $part -ErrorAction SilentlyContinue
        if ($item -and ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw "隔离目录包含重解析点"
        }
    }
}

Assert-LocalPath $scratch
if ($Suite -eq 'pi-native') {
    if ($PiModuleSHA256 -notmatch '^[0-9a-fA-F]{64}$' -or
        $PiSessionModule -notmatch '^[A-Za-z]:\\.+\\dist\\core\\session-manager\.js$') {
        throw 'Pi 官方 SessionManager 必须使用明确的绝对模块路径和 SHA-256'
    }
    Assert-LocalPath $PiSessionModule
    if ((Get-FileHash -LiteralPath $PiSessionModule -Algorithm SHA256).Hash -ne $PiModuleSHA256) {
        throw 'Pi SessionManager 文件版本与核对记录不一致'
    }
}
$go = (Get-Command go.exe -CommandType Application).Source
$node = (Get-Command node.exe -CommandType Application).Source
$system = [Environment]::GetFolderPath('System')
New-Item -ItemType Directory -Path $scratch | Out-Null

try {
    $isolated = @{
        ATM_TEST_ISOLATION_ROOT = $scratch
        SYSTEMROOT = (Split-Path -Parent $system)
        WINDIR = (Split-Path -Parent $system)
        COMSPEC = (Join-Path $system 'cmd.exe')
        SYSTEMDRIVE = [IO.Path]::GetPathRoot($system).TrimEnd('\')
        PATH = ((Split-Path -Parent $go), (Split-Path -Parent $node), $system -join ';')
        PATHEXT = '.COM;.EXE;.BAT;.CMD'
        GOENV = 'off'
        GOTOOLCHAIN = 'local'
        GOWORK = 'off'
        GOPROXY = $DependencyProxy
        GONOPROXY = 'none'
        GOSUMDB = 'off'
        CGO_ENABLED = '0'
    }
    $folders = @{
        HOME = 'home'; USERPROFILE = 'home'; APPDATA = 'roaming'; LOCALAPPDATA = 'local'
        TEMP = 'tmp'; TMP = 'tmp'; GOCACHE = 'build'; GOTMPDIR = 'go-tmp'
        GOPATH = 'gopath'; GOMODCACHE = 'modules'
        CODEX_HOME = 'codex'; CLAUDE_CONFIG_DIR = 'claude'; PI_CODING_AGENT_DIR = 'pi'
        ANTIGRAVITY_CONFIG_DIR = 'agy-config'; ANTIGRAVITY_DATA_DIR = 'agy'; ANTIGRAVITY_APP_DATA_DIR = 'home\agy-app'
        GEMINI_HOME = 'home\gemini'; ORCA_USER_DATA_PATH = 'orca'; ORCA_E2E_HOME_DIR = 'orca-home'
        ATM_DATA_DIR = 'atm'; ATM_INSTALL_DIR = 'uninstalled'
    }
    foreach ($entry in $folders.GetEnumerator()) {
        $folder = Join-Path $scratch $entry.Value
        if (-not (Test-Path -LiteralPath $folder)) { New-Item -ItemType Directory -Path $folder | Out-Null }
        Assert-LocalPath $folder
        $isolated[$entry.Key] = $folder
    }
    $isolated.HOMEDRIVE = [IO.Path]::GetPathRoot($isolated.HOME).TrimEnd('\')
    $isolated.HOMEPATH = $isolated.HOME.Substring($isolated.HOMEDRIVE.Length)
    $isolated.ORCA_CLI_COMMAND = Join-Path $scratch 'no-orca.exe'
    $isolated.ATM_UPDATE_URL = 'http://127.0.0.1:1/'

    function Invoke-Isolated([string]$Exe, [string[]]$Arguments, [int]$ExpectedExit = 0) {
        $info = [Diagnostics.ProcessStartInfo]::new()
        $info.FileName = $Exe
        $info.WorkingDirectory = $repo
        $info.UseShellExecute = $false
        $info.Environment.Clear()
        foreach ($entry in $isolated.GetEnumerator()) { $info.Environment[$entry.Key] = $entry.Value }
        foreach ($arg in $Arguments) { $info.ArgumentList.Add($arg) }
        $process = [Diagnostics.Process]::Start($info)
        try {
            $process.WaitForExit()
            if ($process.ExitCode -ne $ExpectedExit) { throw "$([IO.Path]::GetFileName($Exe)) $($Arguments[0]) 失败 ($($process.ExitCode))" }
        } finally { $process.Dispose() }
    }

    Invoke-Isolated $node @('-e', 'const assert = require("node:assert/strict"); assert.equal(require("node:os").homedir(), process.env.USERPROFILE); assert.equal(process.env.HOME, process.env.USERPROFILE); console.log("isolated Node home verified")')
    Invoke-Isolated $go @('run', './tests/acceptance/isolation')
    if ($Suite -eq 'canary') {
        Invoke-Isolated $go @('test', '-count=1', '-tags', 'atm_canary', '-run', 'Canary', './cmd/atm', './cmd/atm-bridge', './internal/canary', './internal/engine', './internal/ipc', './internal/orcasync')
        Invoke-Isolated $go @('build', '-tags', 'atm_canary', '-o', (Join-Path $scratch 'atm-canary.exe'), './cmd/atm')
        Invoke-Isolated $go @('build', '-tags', 'atm_canary', '-o', (Join-Path $scratch 'atm-canary-bridge.exe'), './cmd/atm-bridge')
        Invoke-Isolated (Join-Path $scratch 'atm-canary.exe') @('--version')
        Invoke-Isolated (Join-Path $scratch 'atm-canary.exe') @('--canary') 1
        Invoke-Isolated $go @('build', '-o', (Join-Path $scratch 'atm-normal-check.exe'), './cmd/atm')
        Invoke-Isolated (Join-Path $scratch 'atm-normal-check.exe') @('--version')
        Invoke-Isolated (Join-Path $scratch 'atm-normal-check.exe') @('--canary') 1
        Invoke-Isolated $node @('--test', 'plugins/tests/canary-permit.test.mjs')
        Invoke-Isolated $node @('scripts/check-architecture.mjs')
    } elseif ($Suite -eq 'pi-native') {
        $isolated.PI_OFFLINE = '1'
        Invoke-Isolated $node @('./tests/acceptance/pi-native.mjs', $PiSessionModule, $PiModuleSHA256)
    } elseif ($Suite -eq 'registry') {
        Invoke-Isolated $go @('test', '-v', '-count=1', '-run', 'TestRegistryReplaySourceToDurableQueue', './cmd/atm')
    } elseif ($Suite -eq 'replay') {
        Invoke-Isolated $go @('test', '-v', '-count=1', '-run', 'Registration|SessionSource|Registry', './internal/engine', './internal/ipc', './internal/desktop')
    } elseif ($Suite -eq 'phase1') {
        Invoke-Isolated $go @('test', '-v', '-count=1', '-run', 'Registration|SessionSource|Registry', './internal/engine', './internal/ipc', './internal/desktop')
        Invoke-Isolated $go @('test', '-count=1', './internal/engine', './internal/ipc', './internal/desktop')
        Invoke-Isolated $go @('vet', './internal/engine', './internal/ipc', './internal/desktop')
        Invoke-Isolated $node @('scripts/check-architecture.mjs')
    } else {
        Invoke-Isolated $go @('test', '-count=1', './...')
        Invoke-Isolated $go @('vet', './...')
        $suites = (Get-ChildItem -LiteralPath (Join-Path $repo 'plugins/tests') -Filter '*.test.mjs').FullName
        Invoke-Isolated $node (@('--test') + $suites)
        Invoke-Isolated $node @('plugins/check-static.mjs')
        Invoke-Isolated $node @('scripts/check-architecture.mjs')
    }
} finally {
    $resolved = (Resolve-Path -LiteralPath $scratch).Path
    if ($resolved -ne $scratch -or -not $resolved.StartsWith($repo + '\out\node_modules\atm-fixture-', [StringComparison]::OrdinalIgnoreCase)) {
        throw '无法核验隔离目录的清理范围'
    }
    Assert-LocalPath $resolved
    Remove-Item -LiteralPath $resolved -Recurse -Force
}
