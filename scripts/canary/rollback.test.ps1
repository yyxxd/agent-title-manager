# This rehearsal uses disposable files. It never opens a running application or a real data directory.
$ErrorActionPreference = 'Stop'
$root = Join-Path $env:TEMP ('atm-canary-rehearsal-' + [guid]::NewGuid().ToString('N'))
$vault = Join-Path $root 'vault'
$data = Join-Path $root 'data'
$install = Join-Path $root 'install'
$tool = Join-Path $PSScriptRoot 'rollback.ps1'
$null = New-Item -ItemType Directory -Path $root, $vault, $data, $install
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$acl = Get-Acl -LiteralPath $vault
$acl.SetSecurityDescriptorSddlForm("O:$sid" + "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;$sid)")
Set-Acl -LiteralPath $vault -AclObject $acl
$exe = Join-Path $install 'AgentTitleManager.exe'
$file = Join-Path $data 'engine.sqlite3'
$wal = "$file-wal"
$hook = Join-Path $root 'synthetic-hook.json'
Set-Content -LiteralPath $exe -Value 'disposable old binary marker'
Set-Content -LiteralPath $file -Value 'disposable original data'
Set-Content -LiteralPath $wal -Value 'disposable original WAL'
Set-Content -LiteralPath $hook -Value '{"hook":"original"}'
$pwshExe = (Get-Process -Id $PID).Path
$pipe = "AgentTitleManager.v1.$sid." + [guid]::NewGuid().ToString('N').Substring(0, 16)

function Invoke-Tool([string]$Action, [string[]]$Arguments, [int]$Exit = 0) {
    $result = & $pwshExe -NoProfile -File $tool -Action $Action -Vault $vault @Arguments 2>&1
    if ($LASTEXITCODE -ne $Exit) { throw "Unexpected $Action result: $result" }
    return $result
}

try {
    $orca = Join-Path $root 'synthetic-orca'
    $null = [IO.Directory]::CreateDirectory($orca)
    Set-Content -LiteralPath (Join-Path $orca 'agent-session-domain.db') -Value 'disposable Orca database'
    Set-Content -LiteralPath (Join-Path $orca 'agent-session-domain.db-wal') -Value 'disposable Orca WAL'
    Set-Content -LiteralPath (Join-Path $orca 'orchestration.db') -Value 'disposable ownership database'
    $writer = [IO.File]::Open((Join-Path $orca 'agent-session-domain.db'), [IO.FileMode]::Open, [IO.FileAccess]::ReadWrite, [IO.FileShare]::ReadWrite)
    try {
        $sourceCopy = & $pwshExe -NoProfile -File (Join-Path $PSScriptRoot 'source-snapshot.ps1') -OrcaProfile $orca -CanaryRoot $vault
    } finally { $writer.Dispose() }
    if ($LASTEXITCODE -or (Get-Content -LiteralPath "$sourceCopy-wal") -ne 'disposable Orca WAL') {
        throw 'Read-source snapshot did not preserve the WAL'
    }
    $live = @('-DataRoot', $data, '-OldExe', $exe, '-PipeName', $pipe, '-ConfirmedStopped')
    $before = Invoke-Tool Backup $live
    $oldHook = Invoke-Tool CaptureRegistration @('-RegistrationFiles', $hook)
    Set-Content -LiteralPath $hook -Value '{"hook":"fenced"}'
    $newHook = Invoke-Tool CaptureRegistration @('-RegistrationFiles', $hook)
    Invoke-Tool RestoreRegistration ($live + @('-RegistrationFiles', $hook, '-Snapshot', $oldHook, '-SnapshotAfter', $newHook)) | Out-Null
    if ((Get-Content -LiteralPath $hook) -cne '{"hook":"original"}') { throw 'Selected Hook restore failed' }
    $copy = Join-Path $vault 'restored-copy'
    Invoke-Tool RestoreCopy @('-Snapshot', $before, '-Destination', $copy) | Out-Null
    if ((Get-Content -LiteralPath (Join-Path $copy 'engine.sqlite3-wal')) -cne 'disposable original WAL') {
        throw 'Backup lost the WAL'
    }
    Set-Content -LiteralPath $file -Value 'disposable newer data'
    $after = Invoke-Tool Backup $live
    $holding = Join-Path $vault 'holding'
    $swap = $live + @('-Snapshot', $before, '-SnapshotAfter', $after, '-Destination', $holding)
    Set-Content -LiteralPath $file -Value 'not backed up'
    Invoke-Tool Rollback $swap 1 | Out-Null
    if ((Get-Content -LiteralPath $file) -cne 'not backed up' -or (Test-Path -LiteralPath $holding)) {
        throw 'Rejection moved live data'
    }
    Set-Content -LiteralPath $file -Value 'disposable newer data'
    Invoke-Tool Rollback ($swap + @('-RestoreAcls')) | Out-Null
    if ((Get-Content -LiteralPath $file) -cne 'disposable original data' -or
        (Get-Content -LiteralPath (Join-Path $holding 'engine.sqlite3')) -cne 'disposable newer data') {
        throw 'Rollback failed to restore original and preserve newer files'
    }
    Write-Output 'Synthetic backup, WAL restore, changed-live rejection and rollback passed'
} finally {
    $resolved = (Resolve-Path -LiteralPath $root).Path
    if ($resolved -cne $root -or (Get-Item -LiteralPath $resolved).Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw 'Temporary rehearsal path changed'
    }
    Remove-Item -LiteralPath $resolved -Recurse -Force
}
