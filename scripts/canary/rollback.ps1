[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateSet('Probe', 'CaptureRegistration', 'RestoreRegistration', 'Backup', 'RestoreCopy', 'Rollback')][string]$Action,
    [string]$DataRoot,
    [string]$OldExe,
    [string]$CanaryExe,
    [string[]]$PipeName,
    [string]$Vault,
    [string]$Snapshot,
    [string]$SnapshotAfter,
    [string]$Destination,
    [string[]]$RegistrationFiles,
    [switch]$CaptureStartup,
    [switch]$RestoreAcls,
    [switch]$ConfirmedStopped
)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false

function Assert-LocalPath([string]$Path, [bool]$Existing) {
    if ($Path -notmatch '^[A-Za-z]:\\' -or [IO.Path]::GetFullPath($Path) -cne $Path.TrimEnd('\')) {
        throw "Require a canonical absolute path: $Path"
    }
    if ($Existing -and -not (Test-Path -LiteralPath $Path)) { throw "Missing path: $Path" }
    for ($part = $Path; $part; $part = Split-Path -Parent $part) {
        $item = Get-Item -Force -LiteralPath $part -ErrorAction SilentlyContinue
        if ($item -and ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw 'A managed path contains a reparse point'
        }
    }
}

function Assert-NoReparseTree([string]$Path) {
    $directories = [Collections.Generic.Queue[string]]::new()
    $directories.Enqueue($Path)
    while ($directories.Count -gt 0) {
        foreach ($item in Get-ChildItem -Force -LiteralPath $directories.Dequeue()) {
            if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Reparse point inside copy' }
            if ($item.PSIsContainer) { $directories.Enqueue($item.FullName) }
        }
    }
}

function Assert-PrivateVault([string]$Path) {
    Assert-LocalPath $Path $true
    $acl = Get-Acl -LiteralPath $Path
    $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    if (-not $acl.AreAccessRulesProtected -or
        $acl.GetOwner([Security.Principal.SecurityIdentifier]).Value -ne $sid) {
        throw 'Vault must have protected ACLs and current-user ownership'
    }
    foreach ($rule in $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])) {
        if ($rule.AccessControlType -eq 'Allow' -and $rule.IdentityReference.Value -notin @($sid, 'S-1-5-18')) {
            throw 'Vault is readable outside its owner and SYSTEM'
        }
    }
}

function Assert-Stopped {
    $locations = @((Split-Path -Parent $OldExe), (Join-Path $DataRoot 'updates'))
    if ($CanaryExe) { $locations += Split-Path -Parent $CanaryExe }
    foreach ($process in Get-CimInstance Win32_Process -Filter "Name = 'AgentTitleManager.exe' OR Name = 'atm-canary.exe' OR Name = 'atm-bridge.exe' OR Name = 'atm-canary-bridge.exe' OR Name = 'atm-update.exe'") {
        if (-not $process.ExecutablePath) { throw 'Cannot determine ATM process identity' }
        if ($locations -icontains (Split-Path -Parent $process.ExecutablePath)) {
            throw 'An ATM process from the selected installation is active'
        }
    }
    $names = [IO.Directory]::EnumerateFiles('\\.\pipe\') | ForEach-Object { [IO.Path]::GetFileName($_) }
    foreach ($pipe in $PipeName) {
        if ($names -icontains $pipe) { throw 'A selected ATM pipe is active' }
    }
}

function Copy-FrozenTree([string]$Source, [string]$Target) {
    Assert-LocalPath $Source $true
    Assert-LocalPath $Target $false
    if (Test-Path -LiteralPath $Target) { throw 'Copy destination exists' }
    if ($Target.StartsWith($Source + '\', [StringComparison]::OrdinalIgnoreCase)) { throw 'Nested copy target' }
    Assert-NoReparseTree $Source
    robocopy $Source $Target /E /COPY:DAT /DCOPY:DAT /R:0 /W:0 /XJ /NFL /NDL /NJH /NJS /NP | Out-Null
    if ($LASTEXITCODE -ge 8) { throw "Copy failed ($LASTEXITCODE)" }
}

function Get-TreeManifest([string]$Root) {
    Assert-NoReparseTree $Root
    foreach ($item in (Get-ChildItem -File -Force -Recurse -LiteralPath $Root | Sort-Object FullName)) {
        [pscustomobject]@{
            path = [IO.Path]::GetRelativePath($Root, $item.FullName)
            size = $item.Length
            sha256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $item.FullName).Hash
        }
    }
}

function Get-AclManifest([string]$Root) {
    $items = @((Get-Item -Force -LiteralPath $Root)) + @(Get-ChildItem -Force -Recurse -LiteralPath $Root)
    foreach ($item in ($items | Sort-Object FullName)) {
        [pscustomobject]@{
            path = [IO.Path]::GetRelativePath($Root, $item.FullName)
            sddl = (Get-Acl -LiteralPath $item.FullName).Sddl
        }
    }
}

function Restore-TreeAcls([string]$Root, [string]$AclManifest) {
    Assert-LocalPath $AclManifest $true
    $access = Get-Content -LiteralPath $AclManifest -Raw | ConvertFrom-Json
    foreach ($record in $access) {
        $path = [IO.Path]::GetFullPath((Join-Path $Root $record.path))
        if ($path -ine $Root -and -not $path.StartsWith($Root + '\', [StringComparison]::OrdinalIgnoreCase)) {
            throw 'ACL entry escapes restored root'
        }
        Assert-LocalPath $path $true
        $acl = Get-Acl -LiteralPath $path
        $acl.SetSecurityDescriptorSddlForm($record.sddl)
        Set-Acl -LiteralPath $path -AclObject $acl
        if ((Get-Acl -LiteralPath $path).Sddl -ne $record.sddl) { throw 'ACL or ownership mismatch' }
    }
}

function Save-Registration([string]$Folder) {
    $files = @()
    foreach ($path in ($RegistrationFiles | Select-Object -Unique)) {
        Assert-LocalPath $path $true
        if ((Get-Item -LiteralPath $path).PSIsContainer) { throw 'Select individual registration files' }
        $copy = 'registration-' + $files.Count + '.copy'
        $hash = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash
        $sddl = (Get-Acl -LiteralPath $path).Sddl
        [IO.File]::Copy($path, (Join-Path $Folder $copy))
        if ((Get-FileHash -LiteralPath (Join-Path $Folder $copy) -Algorithm SHA256).Hash -ne $hash -or
            (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ne $hash -or
            (Get-Acl -LiteralPath $path).Sddl -ne $sddl) {
            throw 'Registration changed during backup'
        }
        $files += [pscustomobject]@{ path = $path; copy = $copy; sha256 = $hash; sddl = $sddl }
    }
    $startup = $null
    if ($CaptureStartup) {
        $key = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
        $registryKey = Get-Item -LiteralPath $key -ErrorAction SilentlyContinue
        $value = if ($registryKey) { $registryKey.GetValue('AgentTitleManager', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames) }
        $startup = [pscustomobject]@{ key = $key; name = 'AgentTitleManager'; value = $value; present = ($null -ne $value) }
        if ($registryKey) { $registryKey.Dispose() }
    }
    @{ files = $files; startup = $startup } | ConvertTo-Json -Depth 5 |
        Set-Content -LiteralPath (Join-Path $Folder 'registration.manifest.json') -Encoding utf8NoBOM
}

function Read-Registration([string]$Folder) {
    Assert-LocalPath $Folder $true
    if (-not $Folder.StartsWith($Vault + '\', [StringComparison]::OrdinalIgnoreCase)) { throw 'Inventory must be in the vault' }
    $manifest = Join-Path $Folder 'registration.manifest.json'
    Assert-LocalPath $manifest $true
    Get-Content -LiteralPath $manifest -Raw | ConvertFrom-Json
}

function Restore-Registration {
    $original = Read-Registration $Snapshot
    $current = Read-Registration $SnapshotAfter
    if ($Snapshot -ieq $SnapshotAfter -or -not $RegistrationFiles) { throw 'Specify two inventories and exact registration files' }
    $verified = foreach ($file in ($RegistrationFiles | Select-Object -Unique)) {
        Assert-LocalPath $file $true
        $old = @($original.files | Where-Object { $_.path -ieq $file })
        $new = @($current.files | Where-Object { $_.path -ieq $file })
        if ($old.Count -ne 1 -or $new.Count -ne 1 -or $old[0].copy -notmatch '^registration-[0-9]+\.copy$' -or
            $new[0].copy -notmatch '^registration-[0-9]+\.copy$') {
            throw 'A requested file is missing from a verified inventory'
        }
        $backup = Join-Path $Snapshot $old[0].copy
        $after = Join-Path $SnapshotAfter $new[0].copy
        Assert-LocalPath $backup $true
        Assert-LocalPath $after $true
        if ((Get-FileHash -LiteralPath $backup -Algorithm SHA256).Hash -ne $old[0].sha256 -or
            (Get-FileHash -LiteralPath $after -Algorithm SHA256).Hash -ne $new[0].sha256 -or
            (Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ne $new[0].sha256 -or
            (Get-Acl -LiteralPath $file).Sddl -ne $new[0].sddl) {
            throw 'A registration or its security changed after inventory'
        }
        [pscustomobject]@{ Path = $file; Backup = $backup; Original = $old[0]; Before = $new[0] }
    }
    foreach ($item in $verified) {
        Assert-Stopped
        if ((Get-FileHash -LiteralPath $item.Path -Algorithm SHA256).Hash -ne $item.Before.sha256 -or
            (Get-Acl -LiteralPath $item.Path).Sddl -ne $item.Before.sddl) { throw 'Registration changed before restore' }
        $stage = $item.Path + '.atm-restore-' + [guid]::NewGuid().ToString('N')
        try {
            [IO.File]::Copy($item.Backup, $stage)
            Set-Acl -LiteralPath $stage -AclObject (Get-Acl -LiteralPath $item.Path)
            [IO.File]::Replace($stage, $item.Path, [NullString]::Value)
            $acl = Get-Acl -LiteralPath $item.Path
            $acl.SetSecurityDescriptorSddlForm($item.Original.sddl)
            Set-Acl -LiteralPath $item.Path -AclObject $acl
            if ((Get-FileHash -LiteralPath $item.Path -Algorithm SHA256).Hash -ne $item.Original.sha256 -or
                (Get-Acl -LiteralPath $item.Path).Sddl -ne $item.Original.sddl) { throw 'Restored registration mismatch' }
        } finally {
            if ([IO.File]::Exists($stage)) { [IO.File]::Delete($stage) }
        }
    }
    Write-Output 'Selected registration files restored and both inventories preserved'
}

if ($Action -eq 'CaptureRegistration') {
    Assert-PrivateVault $Vault
    $inventory = Join-Path $Vault ('registration-' + [guid]::NewGuid().ToString('N'))
    $null = [IO.Directory]::CreateDirectory($inventory)
    Save-Registration $inventory
    Write-Output $inventory
    exit 0
}
if ($Action -ne 'RestoreCopy') {
    Assert-LocalPath $DataRoot $true
    Assert-LocalPath $OldExe $true
    if ($CanaryExe) { Assert-LocalPath $CanaryExe $true }
    $sidPattern = [regex]::Escape([Security.Principal.WindowsIdentity]::GetCurrent().User.Value)
    if (-not $PipeName -or @($PipeName -notmatch "^AgentTitleManager\.v1\.$sidPattern(?:\.[a-f0-9]{16}(?:\.[a-f0-9]{32})?)?$").Count) {
        throw 'Specify exact pipe names under the current Windows SID'
    }
}
if ($Action -eq 'Probe') {
    Assert-Stopped
    Write-Output 'Selected ATM pipe and installation process are absent'
    exit 0
}
Assert-PrivateVault $Vault
if ($Action -ne 'RestoreCopy') {
    foreach ($root in @($DataRoot, (Split-Path -Parent $OldExe))) {
        if ($Vault -ieq $root -or $Vault.StartsWith($root + '\', [StringComparison]::OrdinalIgnoreCase) -or
            $root.StartsWith($Vault + '\', [StringComparison]::OrdinalIgnoreCase)) {
            throw 'Vault must be outside live data and installation roots'
        }
    }
}
if ($Action -ne 'RestoreCopy' -and -not $ConfirmedStopped) {
    throw 'Confirm old native hooks, workers, and automatic restart were fenced before this step'
}
if ($Action -eq 'RestoreRegistration') {
    Assert-Stopped
    Restore-Registration
    exit 0
}
if ($Action -eq 'Backup') {
    Assert-Stopped
    $folder = Join-Path $Vault ('snapshot-' + [guid]::NewGuid().ToString('N'))
    [IO.Directory]::CreateDirectory($folder) | Out-Null
    foreach ($pair in @(@('data', $DataRoot), @('install', (Split-Path -Parent $OldExe)))) {
        $sourceHash = ConvertTo-Json -InputObject @(Get-TreeManifest $pair[1]) -Depth 4
        $copy = Join-Path $folder $pair[0]
        Copy-FrozenTree $pair[1] $copy
        $copyHash = ConvertTo-Json -InputObject @(Get-TreeManifest $copy) -Depth 4
        if ($sourceHash -cne $copyHash) { throw 'Backup file/hash mismatch' }
        $copyHash | Set-Content -LiteralPath (Join-Path $folder ($pair[0] + '.manifest.json')) -Encoding utf8NoBOM
        ConvertTo-Json -InputObject @(Get-AclManifest $pair[1]) -Depth 4 |
            Set-Content -LiteralPath (Join-Path $folder ($pair[0] + '.acl.json')) -Encoding utf8NoBOM
    }
    Save-Registration $folder
    Assert-Stopped
    Write-Output $folder
    exit 0
}

Assert-LocalPath $Snapshot $true
if (-not $Snapshot.StartsWith($Vault + '\', [StringComparison]::OrdinalIgnoreCase)) { throw 'Snapshot must be in the vault' }
$source = Join-Path $Snapshot 'data'
Assert-LocalPath $source $true
$manifestPath = Join-Path $Snapshot 'data.manifest.json'
Assert-LocalPath $manifestPath $true
$manifest = Get-Content -LiteralPath $manifestPath -Raw
$actual = ConvertTo-Json -InputObject @(Get-TreeManifest $source) -Depth 4
if ($manifest.Trim() -cne $actual.Trim()) { throw 'Snapshot hash mismatch' }
Assert-LocalPath $Destination $false
if ($Action -eq 'RestoreCopy') {
    if (-not $Destination.StartsWith($Vault + '\', [StringComparison]::OrdinalIgnoreCase)) { throw 'Restore only to a new vault copy' }
    Copy-FrozenTree $source $Destination
    $restored = ConvertTo-Json -InputObject @(Get-TreeManifest $Destination) -Depth 4
    if ($manifest.Trim() -cne $restored.Trim()) { throw 'Restored copy hash mismatch' }
    exit 0
}

Assert-Stopped
Assert-LocalPath $SnapshotAfter $true
if ($SnapshotAfter -ieq $Snapshot -or -not $SnapshotAfter.StartsWith($Vault + '\', [StringComparison]::OrdinalIgnoreCase)) {
    throw 'A separate post-canary snapshot from Backup is required'
}
$afterManifest = Join-Path $SnapshotAfter 'data.manifest.json'
$afterData = Join-Path $SnapshotAfter 'data'
Assert-LocalPath $afterManifest $true
Assert-LocalPath $afterData $true
$after = Get-Content -LiteralPath $afterManifest -Raw
$afterCopy = ConvertTo-Json -InputObject @(Get-TreeManifest $afterData) -Depth 4
if ($after.Trim() -cne $afterCopy.Trim()) { throw 'Post-canary snapshot hash mismatch' }
$live = ConvertTo-Json -InputObject @(Get-TreeManifest $DataRoot) -Depth 4
if ($after.Trim() -cne $live.Trim()) { throw 'Current data differs from the post-canary backup' }
if (-not $Destination.StartsWith($Vault + '\', [StringComparison]::OrdinalIgnoreCase) -or
    -not [IO.Path]::GetPathRoot($DataRoot).Equals([IO.Path]::GetPathRoot($Destination), [StringComparison]::OrdinalIgnoreCase)) {
    throw 'Rollback holding directory must be in the vault and on the same volume'
}
if (Test-Path -LiteralPath $Destination) { throw 'Rollback holding directory already exists' }
if ($Vault.StartsWith($DataRoot + '\', [StringComparison]::OrdinalIgnoreCase) -or $Vault -ieq $DataRoot) { throw 'Vault must be outside live data' }
$staging = Join-Path $Vault ('rollback-restore-' + [guid]::NewGuid().ToString('N'))
Copy-FrozenTree $source $staging
$prepared = ConvertTo-Json -InputObject @(Get-TreeManifest $staging) -Depth 4
if ($manifest.Trim() -cne $prepared.Trim()) { throw 'Rollback staging hash mismatch' }
Assert-NoReparseTree $DataRoot
Assert-Stopped
Move-Item -LiteralPath $DataRoot -Destination $Destination
$placed = $false
try {
    Move-Item -LiteralPath $staging -Destination $DataRoot
    $placed = $true
    if ($RestoreAcls) {
        Restore-TreeAcls $DataRoot (Join-Path $Snapshot 'data.acl.json')
    }
} catch {
    if ($placed -and (Test-Path -LiteralPath $DataRoot)) {
        Move-Item -LiteralPath $DataRoot -Destination $staging
    }
    if (-not (Test-Path -LiteralPath $DataRoot)) { Move-Item -LiteralPath $Destination -Destination $DataRoot }
    throw
}
Write-Output 'Snapshot restored and newer data preserved in the holding directory'
