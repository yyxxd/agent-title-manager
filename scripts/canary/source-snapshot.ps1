[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$OrcaProfile,
    [Parameter(Mandatory)][string]$CanaryRoot
)
$ErrorActionPreference = 'Stop'

function Assert-Canonical([string]$Path) {
    if ($Path -notmatch '^[A-Za-z]:\\' -or (Resolve-Path -LiteralPath $Path).Path -cne $Path) {
        throw 'Expected a canonical local path'
    }
    for ($part = $Path; $part; $part = Split-Path -Parent $part) {
        if ((Get-Item -LiteralPath $part -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) {
            throw 'Redirected snapshot path'
        }
    }
}
Assert-Canonical $OrcaProfile
Assert-Canonical $CanaryRoot
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$acl = Get-Acl -LiteralPath $CanaryRoot
if (-not $acl.AreAccessRulesProtected -or $acl.GetOwner([Security.Principal.SecurityIdentifier]).Value -ne $sid) {
    throw 'Use the private canary root'
}
foreach ($rule in $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])) {
    if ($rule.AccessControlType -eq 'Allow' -and $rule.IdentityReference.Value -notin @($sid, 'S-1-5-18')) {
        throw 'Snapshot root ACL is shared'
    }
}
if ($CanaryRoot -ieq $OrcaProfile -or $CanaryRoot.StartsWith($OrcaProfile + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Snapshot root must be outside the running profile'
}
$main = @('agent-session-domain.db', 'orchestration.db')
$names = $main + @($main | ForEach-Object { "$_-wal" })
function Get-SourceHashes {
    $hashes = [ordered]@{}
    foreach ($name in $main) {
        if (Test-Path -LiteralPath (Join-Path $OrcaProfile "$name-journal")) { throw 'Active rollback journal' }
    }
    foreach ($name in $names) {
        $path = Join-Path $OrcaProfile $name
        if ($name -notin $main -and -not (Test-Path -LiteralPath $path)) {
            $hashes[$name] = $null
            continue
        }
        Assert-Canonical $path
        if ((Get-Item -LiteralPath $path).PSIsContainer) { throw 'Expected a database file' }
        $hashes[$name] = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash
    }
    $hashes
}
$snapshot = Join-Path $CanaryRoot ('orca-snapshot-' + [guid]::NewGuid().ToString('N'))
$null = [IO.Directory]::CreateDirectory($snapshot)
try {
    $before = Get-SourceHashes
    foreach ($name in $names) {
        if (-not $before[$name]) { continue }
        $copy = Join-Path $snapshot $name
        [IO.File]::Copy((Join-Path $OrcaProfile $name), $copy)
        if ((Get-FileHash -LiteralPath $copy -Algorithm SHA256).Hash -ne $before[$name]) {
            throw 'Source changed during snapshot'
        }
    }
    if ((ConvertTo-Json (Get-SourceHashes) -Compress) -cne (ConvertTo-Json $before -Compress)) {
        throw 'Source changed during snapshot'
    }
    Write-Output (Join-Path $snapshot 'agent-session-domain.db')
} catch {
    foreach ($name in $names) {
        $path = Join-Path $snapshot $name
        if ([IO.File]::Exists($path)) { [IO.File]::Delete($path) }
    }
    [IO.Directory]::Delete($snapshot)
    throw
}
