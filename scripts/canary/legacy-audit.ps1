[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Vault,
    [string]$Copy,
    [switch]$Fixture,
    [string]$DependencyProxy = 'off'
)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$base = '113f73b82a6044eb15ead365100b4880a74505ac'
$repo = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..\..')).Path
$vaultPath = (Resolve-Path -LiteralPath $Vault).Path
$copyPath = if ($Fixture) { $vaultPath } else { (Resolve-Path -LiteralPath $Copy).Path }
if ($vaultPath -cne $Vault -or (!$Fixture -and ($copyPath -cne $Copy -or
    -not $copyPath.StartsWith($vaultPath + '\', [StringComparison]::OrdinalIgnoreCase)))) {
    throw 'Audit only a restored copy within the private vault'
}
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$acl = Get-Acl -LiteralPath $vaultPath
if (-not $acl.AreAccessRulesProtected -or $acl.GetOwner([Security.Principal.SecurityIdentifier]).Value -ne $sid) {
    throw 'Protected personal vault required'
}
foreach ($rule in $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])) {
    if ($rule.AccessControlType -eq 'Allow' -and $rule.IdentityReference.Value -notin @($sid, 'S-1-5-18')) {
        throw 'Vault ACL is shared'
    }
}
for ($part = $copyPath; $part; $part = Split-Path -Parent $part) {
    if ((Get-Item -LiteralPath $part -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Redirected audit path' }
}
$scratch = Join-Path $vaultPath ('legacy-audit-' + [guid]::NewGuid().ToString('N'))
$src = Join-Path $scratch 'src'
$null = New-Item -ItemType Directory -Path $scratch, $src
$go = (Get-Command go.exe -CommandType Application).Source
$system = [Environment]::GetFolderPath('System')
try {
    $archive = Join-Path $scratch 'legacy.tar'
    git -C $repo archive "--output=$archive" $base
    tar.exe -xf $archive -C $src
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'legacy-audit.go.txt') -Destination (Join-Path $src 'internal\engine\canary_legacy_audit_test.go')
    $inputDb = Join-Path $copyPath 'engine.sqlite3'
    $auditDb = Join-Path $scratch 'engine.sqlite3'
    foreach ($suffix in '', '-wal', '-shm', '-journal') {
        if ($Fixture) { break }
        $item = Get-Item -LiteralPath ($inputDb + $suffix) -ErrorAction SilentlyContinue
        if (-not $item -and $suffix) { continue }
        if (-not $item -or $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Invalid audit database file' }
        if ($suffix -eq '-journal') { throw 'Cold audit requires a clean rollback-journal state' }
        Copy-Item -LiteralPath $item.FullName -Destination ($auditDb + $suffix)
    }
    $info = [Diagnostics.ProcessStartInfo]::new()
    $info.FileName = $go
    $info.WorkingDirectory = $src
    $info.UseShellExecute = $false
    $info.Environment.Clear()
    $envMap = @{
        ATM_LEGACY_AUDIT_DB = $auditDb; PATH = $system
        SYSTEMROOT = (Split-Path -Parent $system); WINDIR = (Split-Path -Parent $system); COMSPEC = (Join-Path $system 'cmd.exe')
        GOENV = 'off'; GOTOOLCHAIN = 'local'; GOWORK = 'off'; CGO_ENABLED = '0'
        GOPROXY = $DependencyProxy; GONOPROXY = 'none'; GOSUMDB = 'off'
    }
    foreach ($key in 'HOME','USERPROFILE','LOCALAPPDATA','APPDATA','TEMP','TMP','GOPATH','GOMODCACHE','GOCACHE','GOTMPDIR',
        'ATM_DATA_DIR','ORCA_USER_DATA_PATH','CODEX_HOME','CLAUDE_CONFIG_DIR','PI_CODING_AGENT_DIR','ANTIGRAVITY_CONFIG_DIR','ANTIGRAVITY_DATA_DIR','GEMINI_HOME') {
        $path = Join-Path $scratch $key
        $null = New-Item -ItemType Directory -Path $path
        $envMap[$key] = $path
    }
    foreach ($key in $envMap.Keys) { $info.Environment[$key] = $envMap[$key] }
    function Invoke-LegacyTest([string]$Pattern) {
        $info.ArgumentList.Clear()
        foreach ($argument in 'test','-count=1','-v','-run',$Pattern,'./internal/engine') { $info.ArgumentList.Add($argument) }
        $process = [Diagnostics.Process]::Start($info)
        try {
            $process.WaitForExit()
            if ($process.ExitCode) { throw 'Legacy source audit failed' }
        } finally { $process.Dispose() }
    }
    if ($Fixture) {
        $info.Environment['ATM_LEGACY_AUDIT_FIXTURE'] = '1'
        Invoke-LegacyTest '^TestCanaryLegacyAuditSeed$'
        $null = $info.Environment.Remove('ATM_LEGACY_AUDIT_FIXTURE')
    }
    Invoke-LegacyTest '^TestCanaryLegacyAudit$'
} finally {
    $resolved = (Resolve-Path -LiteralPath $scratch).Path
    if ($resolved -cne $scratch -or -not $resolved.StartsWith($vaultPath + '\legacy-audit-', [StringComparison]::OrdinalIgnoreCase) -or
        ((Get-Item -LiteralPath $scratch).Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Temporary audit root changed' }
    Remove-Item -LiteralPath $resolved -Recurse -Force
}
